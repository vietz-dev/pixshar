use laravel::{
    config::Section,
    db,
    prelude::*,
    rate_limit::{self, Limit},
};
use serde::Deserialize;
use serde_json::{Value, json};

use super::{
    admin_auth::{auth_error, dont_remember, issue_session, private_json, session_cookie, sign_token},
    admin_sessions::require,
};
use crate::{
    config::pixshar::Pixshar,
    gallery_password::{hash_password, verify_password},
};

pub async fn index(settings: Section<Pixshar>, request: Request) -> laravel::Result<Response> {
    let admin = match require(&settings, &request, false).await {
        Ok(admin) => admin,
        Err(response) => return Ok(response),
    };
    let user = admin.id;
    let accounts = db::query!(
        r#"
        SELECT COALESCE(jsonb_agg(jsonb_build_object(
            'id', id, 'accountId', "accountId", 'providerId', "providerId", 'userId', "userId",
            'createdAt', to_char("createdAt", 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'),
            'updatedAt', to_char("updatedAt", 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'),
            'scopes', CASE WHEN scope IS NULL THEN '[]'::jsonb WHEN scope = '' THEN '[""]'::jsonb
                ELSE to_jsonb(string_to_array(scope, ',')) END) ORDER BY "createdAt", id), '[]'::jsonb)
        FROM account WHERE "userId" = {user}
    "#
    )
    .scalar::<Value>()
    .await?
    .or_abort(500)?;
    Ok(private_json(accounts))
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Selection {
    provider_id: Option<String>,
    account_id: Option<String>,
}

pub async fn show(settings: Section<Pixshar>, request: Request) -> laravel::Result<Response> {
    let admin = match require(&settings, &request, false).await {
        Ok(admin) => admin,
        Err(response) => return Ok(response),
    };
    let Some(selection) = request
        .uri()
        .query()
        .and_then(|query| serde_urlencoded::from_str::<Selection>(query).ok())
    else {
        return Ok(account_not_found());
    };
    let Some(account) = selection.account_id else {
        return Ok(account_not_found());
    };
    let user = admin.id;
    let provider = selection.provider_id;
    let count = db::query!(
        r#"SELECT count(*) FROM account WHERE "userId" = {user} AND "accountId" = {account}
        AND ({provider}::text IS NULL OR "providerId" = {provider})"#
    )
    .scalar::<i64>()
    .await?;
    Ok(match count.unwrap_or(0) {
        0 => account_not_found(),
        1 => bad(
            "PROVIDER_NOT_CONFIGURED",
            "Account is not associated with a configured social provider.",
        ),
        _ => bad(
            "AMBIGUOUS_ACCOUNT",
            "Multiple accounts share this account ID. Pass a providerId to disambiguate.",
        ),
    })
}

pub async fn destroy(settings: Section<Pixshar>, request: Request) -> laravel::Result<Response> {
    let admin = match require(&settings, &request, true).await {
        Ok(admin) => admin,
        Err(response) => return Ok(response),
    };
    let Some(Selection {
        provider_id: Some(provider),
        account_id: account,
    }) = request.content().and_then(|body| serde_json::from_slice(body).ok())
    else {
        return Ok(bad("VALIDATION_ERROR", "Provider is required"));
    };
    let user = admin.id;
    db::transaction(async |tx| {
        db::query!(tx, r#"SELECT id FROM "user" WHERE id = {user} FOR UPDATE"#)
            .scalar::<String>()
            .await?
            .or_abort(401)?;
        let count = db::query!(tx, r#"SELECT count(*) FROM account WHERE "userId" = {user}"#)
            .scalar::<i64>()
            .await?
            .unwrap_or(0);
        if count == 1 {
            return Ok(bad(
                "FAILED_TO_UNLINK_LAST_ACCOUNT",
                "You can't unlink your last account",
            ));
        }
        let removed = db::query!(
            tx,
            r#"DELETE FROM account WHERE id = (
            SELECT id FROM account WHERE "userId" = {user} AND "providerId" = {provider}
              AND ({account}::text IS NULL OR "accountId" = {account}) ORDER BY "createdAt", id LIMIT 1
        )"#
        )
        .delete()
        .await?;
        Ok(if removed == 0 { account_not_found() } else { success() })
    })
    .await
}

pub async fn update_profile(settings: Section<Pixshar>, request: Request) -> laravel::Result<Response> {
    let admin = match require(&settings, &request, false).await {
        Ok(admin) => admin,
        Err(response) => return Ok(response),
    };
    let Some(Value::Object(input)) = request.content().and_then(|body| serde_json::from_slice(body).ok()) else {
        return Ok(bad("BODY_MUST_BE_AN_OBJECT", "Body must be an object"));
    };
    if input
        .get("email")
        .is_some_and(|value| !value.is_null() && value.as_str() != Some(""))
    {
        return Ok(bad("EMAIL_CAN_NOT_BE_UPDATED", "Email can not be updated"));
    }
    let name = input.get("name");
    let image = input.get("image");
    if name.is_none() && image.is_none() {
        return Ok(Response::new((
            StatusCode::BAD_REQUEST,
            Json(json!({ "message": "No fields to update" })),
        )));
    }
    if name.is_some_and(|value| !value.is_string()) || image.is_some_and(|value| !value.is_null() && !value.is_string())
    {
        return Ok(bad("VALIDATION_ERROR", "Invalid profile fields"));
    }
    let replace_image = image.is_some();
    let name = name.and_then(Value::as_str);
    let image = image.and_then(Value::as_str);
    let user = admin.id;
    db::query!(
        r#"UPDATE "user" SET name = COALESCE({name}, name),
        image = CASE WHEN {replace_image} THEN {image} ELSE image END,
        "updatedAt" = timezone('UTC', now()) WHERE id = {user}"#
    )
    .update()
    .await?;
    Ok(success())
}

#[derive(Deserialize)]
struct PasswordInput {
    password: String,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct ChangePassword {
    current_password: String,
    new_password: String,
    #[serde(default)]
    revoke_other_sessions: bool,
}

pub async fn check_password(settings: Section<Pixshar>, request: Request) -> laravel::Result<Response> {
    let admin = match require(&settings, &request, false).await {
        Ok(admin) => admin,
        Err(response) => return Ok(response),
    };
    if !password_attempt(&admin.id).await? {
        return Ok(too_many());
    }
    let Some(PasswordInput { password }) = request.content().and_then(|body| serde_json::from_slice(body).ok()) else {
        return Ok(bad("VALIDATION_ERROR", "Password is required"));
    };
    let valid = match credential(&admin.id).await? {
        Some((_, stored)) => verify(password, stored).await?,
        None => false,
    };
    Ok(if valid {
        success()
    } else {
        bad("INVALID_PASSWORD", "Invalid password")
    })
}

pub async fn change_password(settings: Section<Pixshar>, request: Request) -> laravel::Result<Response> {
    let admin = match require(&settings, &request, false).await {
        Ok(admin) => admin,
        Err(response) => return Ok(response),
    };
    if !password_attempt(&admin.id).await? {
        return Ok(too_many());
    }
    let Some(input) = request
        .content()
        .and_then(|body| serde_json::from_slice::<ChangePassword>(body).ok())
    else {
        return Ok(bad("VALIDATION_ERROR", "Current and new passwords are required"));
    };
    match input.new_password.encode_utf16().count() {
        0..=7 => return Ok(bad("PASSWORD_TOO_SHORT", "Password too short")),
        129.. => return Ok(bad("PASSWORD_TOO_LONG", "Password too long")),
        _ => {}
    }
    let Some((account, stored)) = credential(&admin.id).await? else {
        return Ok(bad("CREDENTIAL_ACCOUNT_NOT_FOUND", "Credential account not found"));
    };
    if !verify(input.current_password, stored.clone()).await? {
        return Ok(bad("INVALID_PASSWORD", "Invalid password"));
    }
    let replacement = tokio::task::spawn_blocking(move || hash_password(&input.new_password))
        .await
        .map_err(|_| laravel::Error::msg("Password task failed"))??;
    let user = &admin.id;
    let remember = !dont_remember(&settings, &request);
    let secret = settings.gallery_signing_key.as_deref().or_abort(503)?;
    let result = db::transaction(async |tx| {
        let changed = db::query!(
            tx,
            r#"UPDATE account SET password = {replacement}, "updatedAt" = timezone('UTC', now())
            WHERE id = {account} AND "userId" = {user} AND password = {stored}"#
        )
        .update()
        .await?;
        if changed != 1 {
            return Ok(None);
        }
        let token = if input.revoke_other_sessions {
            db::query!(tx, r#"DELETE FROM session WHERE "userId" = {user}"#)
                .delete()
                .await?;
            Some(issue_session(tx, user, true, &request).await?)
        } else {
            None
        };
        Ok(Some(token))
    })
    .await?;
    let Some(token) = result else {
        return Ok(bad("INVALID_PASSWORD", "Invalid password"));
    };
    let response = private_json(json!({ "token": token, "user": admin.user }));
    Ok(if let Some(token) = token {
        let cookie = session_cookie(&settings, sign_token(&token, secret));
        response.with_cookie(if remember { cookie.max_age(7.days()) } else { cookie })
    } else {
        response
    })
}

async fn credential(user: &str) -> laravel::Result<Option<(String, String)>> {
    let row = db::query!(
        r#"SELECT id, password FROM account WHERE "userId" = {user}
        AND "providerId" = 'credential' AND password IS NOT NULL ORDER BY "createdAt", id LIMIT 1"#
    )
    .select_one()
    .await?;
    row.map(|row| Ok((row.try_get("id")?, row.try_get("password")?)))
        .transpose()
}

async fn verify(password: String, stored: String) -> laravel::Result<bool> {
    if password.len() > 1024 {
        return Ok(false);
    }
    tokio::task::spawn_blocking(move || verify_password(&password, &stored))
        .await
        .map_err(|_| laravel::Error::msg("Password task failed"))
}

async fn password_attempt(user: &str) -> laravel::Result<bool> {
    Ok(
        rate_limit::attempt(&format!("admin-password:{user}"), Limit::per_minute(10))
            .await?
            .is_ok(),
    )
}

fn success() -> Response {
    private_json(json!({ "status": true }))
}
fn account_not_found() -> Response {
    bad("ACCOUNT_NOT_FOUND", "Account not found")
}
fn bad(code: &str, message: &str) -> Response {
    auth_error(StatusCode::BAD_REQUEST, code, message)
}
fn too_many() -> Response {
    auth_error(StatusCode::TOO_MANY_REQUESTS, "TOO_MANY_REQUESTS", "Too many requests")
}
