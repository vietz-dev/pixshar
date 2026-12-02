use laravel::{config::Section, db, prelude::*};
use serde_json::{Value, json};

use super::{
    admin_auth::{AdminSession, auth_error, private_json, refresh_disabled, require_session},
    validation::auth_fields,
};
use crate::config::pixshar::Pixshar;

pub(super) async fn require(settings: &Pixshar, request: &Request, fresh: bool) -> Result<AdminSession, Response> {
    // Account-info's schema strips unknown query fields in the legacy SDK.
    let skip_refresh = request.path() != "/api/auth/account-info" && refresh_disabled(request);
    let admin = require_session(settings, request, skip_refresh)
        .await
        .map_err(|response| {
            if response.status() == StatusCode::UNAUTHORIZED {
                auth_error(StatusCode::UNAUTHORIZED, "UNAUTHORIZED", "Unauthorized")
            } else {
                response
            }
        })?;
    if fresh && !admin.fresh {
        return Err(auth_error(
            StatusCode::FORBIDDEN,
            "SESSION_NOT_FRESH",
            "Session is not fresh",
        ));
    }
    Ok(admin)
}

pub async fn index(settings: Section<Pixshar>, request: Request) -> laravel::Result<Response> {
    let admin = match require(&settings, &request, true).await {
        Ok(admin) => admin,
        Err(response) => return Ok(response),
    };
    let user = admin.id;
    let sessions = db::query!(
        r#"
        SELECT COALESCE(jsonb_agg(jsonb_build_object(
            'id', id, 'token', token, 'userId', "userId", 'ipAddress', "ipAddress", 'userAgent', "userAgent",
            'expiresAt', to_char("expiresAt", 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'),
            'createdAt', to_char("createdAt", 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'),
            'updatedAt', to_char("updatedAt", 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"')) ORDER BY "createdAt", id), '[]'::jsonb)
        FROM session WHERE "userId" = {user} AND "expiresAt" > timezone('UTC', now())
    "#
    )
    .scalar::<Value>()
    .await?
    .or_abort(500)?;
    Ok(private_json(sessions))
}

pub async fn destroy(settings: Section<Pixshar>, request: Request) -> laravel::Result<Response> {
    let input = match auth_fields(&request, [("token", "string", true)]) {
        Ok(input) => input,
        Err(response) => return Ok(response),
    };
    let admin = match require(&settings, &request, false).await {
        Ok(admin) => admin,
        Err(response) => return Ok(response),
    };
    let user = admin.id;
    let token = input["token"].as_str().or_abort(500)?;
    db::query!(r#"DELETE FROM session WHERE "userId" = {user} AND token = {token}"#)
        .delete()
        .await?;
    Ok(private_json(json!({ "status": true })))
}

pub async fn destroy_all(settings: Section<Pixshar>, request: Request) -> laravel::Result<Response> {
    let admin = match require(&settings, &request, false).await {
        Ok(admin) => admin,
        Err(response) => return Ok(response),
    };
    let user = admin.id;
    db::query!(r#"DELETE FROM session WHERE "userId" = {user}"#)
        .delete()
        .await?;
    Ok(private_json(json!({ "status": true })))
}

pub async fn destroy_others(settings: Section<Pixshar>, request: Request) -> laravel::Result<Response> {
    let admin = match require(&settings, &request, false).await {
        Ok(admin) => admin,
        Err(response) => return Ok(response),
    };
    let user = admin.id;
    let token = admin.session["token"].as_str().or_abort(500)?;
    db::query!(
        r#"DELETE FROM session WHERE "userId" = {user} AND token <> {token}
        AND "expiresAt" > timezone('UTC', now())"#
    )
    .delete()
    .await?;
    Ok(private_json(json!({ "status": true })))
}

pub async fn update(settings: Section<Pixshar>, request: Request) -> Response {
    match require(&settings, &request, false).await {
        Ok(_) => Response::new((
            StatusCode::BAD_REQUEST,
            Json(json!({ "message": "No fields to update" })),
        )),
        Err(response) => response,
    }
}

pub async fn post_show() -> Response {
    auth_error(
        StatusCode::METHOD_NOT_ALLOWED,
        "METHOD_NOT_ALLOWED_DEFER_SESSION_REQUIRED",
        "POST method requires deferSessionRefresh to be enabled in session config",
    )
}
