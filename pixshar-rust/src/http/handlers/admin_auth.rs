use base64::{Engine as _, engine::general_purpose::STANDARD};
use hmac::{Hmac, KeyInit as _, Mac as _};
use laravel::config::Section;
use laravel::cookie::{Cookie, SameSite};
use laravel::db;
use laravel::http::Method;
use laravel::prelude::*;
use laravel::rate_limit::{self, Limit};
use serde::Deserialize;
use serde_json::{Value, json};
use sha2::Sha256;

use super::error;
use crate::config::pixshar::Pixshar;
use crate::gallery_password::{random_bytes, verify_password};

const DUMMY_HASH: &str = concat!(
    "00000000000000000000000000000000:",
    "0000000000000000000000000000000000000000000000000000000000000000",
    "0000000000000000000000000000000000000000000000000000000000000000",
);

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Login {
    email: String,
    password: String,
    remember_me: Option<bool>,
}

pub(super) struct AdminSession {
    pub id: String,
    session: Value,
    user: Value,
}

impl AdminSession {
    pub fn respond(self, response: impl IntoResponse) -> Response {
        Response::new(response).with_header("cache-control", "private, no-store")
    }
}

pub(super) async fn admin_session(settings: &Pixshar, request: &Request) -> Result<AdminSession, Response> {
    if !valid_origin(settings, request) {
        return Err(error(StatusCode::FORBIDDEN, "Invalid origin"));
    }
    let Some(token) = read_token(settings, request) else {
        return Err(error(StatusCode::UNAUTHORIZED, "Unauthorized"));
    };
    find_session(token)
        .await
        .map_err(|error| {
            tracing::error!(%error, "Admin session lookup failed");
            super::error(StatusCode::SERVICE_UNAVAILABLE, "Session storage unavailable")
        })?
        .ok_or_else(|| error(StatusCode::UNAUTHORIZED, "Unauthorized"))
}

pub async fn sign_in(settings: Section<Pixshar>, request: Request) -> laravel::Result<Response> {
    if !valid_origin(&settings, &request) {
        return Ok(error(StatusCode::FORBIDDEN, "Invalid origin"));
    }
    let Some(form) = request
        .content()
        .and_then(|bytes| serde_json::from_slice::<Login>(bytes).ok())
        .filter(|input| {
            input.email.len() <= 254
                && input.email.contains('@')
                && !input.password.is_empty()
                && input.password.len() <= 1024
        })
    else {
        return Ok(error(StatusCode::BAD_REQUEST, "Invalid email or password"));
    };
    let Some(secret) = settings.gallery_signing_key.as_deref().filter(|key| key.len() >= 32) else {
        return Ok(error(StatusCode::SERVICE_UNAVAILABLE, "Session signing unavailable"));
    };
    let email = form.email.to_lowercase();
    let ip = request.ip().to_string();
    let rate_key = format!("admin-login:{ip}");
    if rate_limit::attempt(&rate_key, Limit::per_minute(20)).await?.is_err() {
        return Ok(error(
            StatusCode::TOO_MANY_REQUESTS,
            "Too many requests. Please try again later.",
        ));
    }
    let credential = db::query!(
        r#"
        SELECT u.id, a.password FROM "user" u JOIN account a ON a."userId" = u.id
        WHERE u.email = {email} AND a."providerId" = 'credential' AND a.password IS NOT NULL
        "#
    )
    .select_one()
    .await?;
    let hash = credential
        .as_ref()
        .map(|row| row.try_get::<String>("password"))
        .transpose()?
        .unwrap_or_else(|| DUMMY_HASH.to_owned());
    let valid = tokio::task::spawn_blocking(move || verify_password(&form.password, &hash))
        .await
        .map_err(|_| laravel::Error::msg("Password verification failed"))?;
    let Some(row) = credential.filter(|_| valid) else {
        return Ok(Response::new((
            StatusCode::UNAUTHORIZED,
            Json(json!({
                "error": "Invalid email or password",
                "message": "Invalid email or password",
                "code": "INVALID_EMAIL_OR_PASSWORD",
            })),
        )));
    };
    let user_id: String = row.try_get("id")?;
    let session_id = hex::encode(random_bytes::<16>()?);
    let token = hex::encode(random_bytes::<32>()?);
    let user_agent = request
        .header("user-agent")
        .map(|agent| agent.chars().take(512).collect::<String>());
    db::query!(
        r#"
        INSERT INTO session (id, "userId", token, "expiresAt", "createdAt", "updatedAt", "ipAddress", "userAgent")
        VALUES ({session_id}, {user_id}, {token}, timezone('UTC', now()) + interval '7 days',
                timezone('UTC', now()), timezone('UTC', now()), {ip}, {user_agent})
        "#
    )
    .insert()
    .await?;
    let session = find_session(token.clone()).await?.or_abort(500)?;
    let mut cookie = session_cookie(&settings, sign_token(&token, secret));
    let remember_name = dont_remember_name(&settings);
    let response = private_json(json!({ "redirect": false, "token": token, "user": session.user }));
    if form.remember_me == Some(false) {
        let marker = auth_cookie(&settings, remember_name, sign_token("true", secret));
        Ok(response.with_cookie(cookie).with_cookie(marker))
    } else {
        cookie = cookie.max_age(7.days());
        let marker = auth_cookie(&settings, remember_name, String::new()).max_age(0.seconds());
        Ok(response.with_cookie(cookie).with_cookie(marker))
    }
}

pub async fn show(settings: Section<Pixshar>, request: Request) -> laravel::Result<Response> {
    let Some(token) = read_token(&settings, &request) else {
        return Ok(private_json(Value::Null));
    };
    let secret = settings.gallery_signing_key.as_deref().or_abort(503)?;
    let dont_remember = request
        .cookie(&dont_remember_name(&settings))
        .is_some_and(|value| verify_token(&value, secret) == Some("true"));
    let skip_refresh = request
        .uri()
        .query()
        .is_some_and(|query| query.split('&').any(|field| field == "disableRefresh=true"));
    let updated = if dont_remember || skip_refresh {
        0
    } else {
        db::query!(
            r#"UPDATE session SET "expiresAt" = timezone('UTC', now()) + interval '7 days',
            "updatedAt" = timezone('UTC', now()) WHERE token = {token}
            AND "expiresAt" > timezone('UTC', now())
            AND "expiresAt" <= timezone('UTC', now()) + interval '6 days'"#
        )
        .update()
        .await?
    };
    let Some(session) = find_session(token.clone()).await? else {
        return Ok(private_json(Value::Null));
    };
    let mut response = private_json(json!({ "session": session.session, "user": session.user }));
    if updated != 0 {
        response = response.with_cookie(session_cookie(&settings, sign_token(&token, secret)).max_age(7.days()));
    }
    Ok(response)
}

pub async fn sign_out(settings: Section<Pixshar>, request: Request) -> laravel::Result<Response> {
    if !valid_origin(&settings, &request) {
        return Ok(error(StatusCode::FORBIDDEN, "Invalid origin"));
    }
    if let Some(token) = read_token(&settings, &request) {
        db::query!("DELETE FROM session WHERE token = {token}").delete().await?;
    }
    let mut response = private_json(json!({ "success": true }))
        .with_cookie(session_cookie(&settings, String::new()).max_age(0.seconds()));
    for suffix in ["session_data", "dont_remember"] {
        let name = format!("{}better-auth.{suffix}", cookie_prefix(&settings));
        response = response.with_cookie(
            Cookie::new(name, "")
                .secure(settings.secure_cookies)
                .path("/")
                .max_age(0.seconds()),
        );
    }
    Ok(response)
}

pub async fn disabled() -> Response {
    error(StatusCode::FORBIDDEN, "Email and password sign up is not enabled")
}

pub(super) fn valid_origin(settings: &Pixshar, request: &Request) -> bool {
    if matches!(*request.method(), Method::GET | Method::HEAD | Method::OPTIONS) {
        return true;
    }
    match request.header("origin") {
        Some(origin) => origin == settings.origin.trim_end_matches('/'),
        None => request.header("sec-fetch-site") != Some("cross-site"),
    }
}

async fn find_session(token: String) -> laravel::Result<Option<AdminSession>> {
    let row = db::query!(
        r#"
        SELECT u.id, to_jsonb(u) || jsonb_build_object(
            'createdAt', to_char(u."createdAt", 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'),
            'updatedAt', to_char(u."updatedAt", 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"')
        ) AS person, to_jsonb(s) || jsonb_build_object(
            'expiresAt', to_char(s."expiresAt", 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'),
            'createdAt', to_char(s."createdAt", 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'),
            'updatedAt', to_char(s."updatedAt", 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"')
        ) AS session FROM session s JOIN "user" u ON s."userId" = u.id
        WHERE s.token = {token} AND s."expiresAt" > timezone('UTC', now())
        "#
    )
    .select_one()
    .await?;
    row.map(|row| {
        Ok(AdminSession {
            id: row.try_get("id")?,
            session: row.try_get("session")?,
            user: row.try_get("person")?,
        })
    })
    .transpose()
}

fn private_json(value: Value) -> Response {
    Response::new(Json(value)).with_header("cache-control", "private, no-store")
}

fn read_token(settings: &Pixshar, request: &Request) -> Option<String> {
    let key = settings.gallery_signing_key.as_deref().filter(|key| key.len() >= 32)?;
    let signed = request.cookie(&cookie_name(settings))?;
    verify_token(&signed, key).map(str::to_owned)
}

fn cookie_prefix(settings: &Pixshar) -> &'static str {
    if settings.secure_cookies { "__Secure-" } else { "" }
}

fn cookie_name(settings: &Pixshar) -> String {
    format!("{}better-auth.session_token", cookie_prefix(settings))
}

fn dont_remember_name(settings: &Pixshar) -> String {
    format!("{}better-auth.dont_remember", cookie_prefix(settings))
}

fn session_cookie(settings: &Pixshar, value: String) -> Cookie {
    auth_cookie(settings, cookie_name(settings), value)
}

fn auth_cookie(settings: &Pixshar, name: String, value: String) -> Cookie {
    Cookie::new(name, value)
        .secure(settings.secure_cookies)
        .http_only(true)
        .same_site(SameSite::Lax)
        .path("/")
}

fn sign_token(token: &str, secret: &str) -> String {
    let mut signer = Hmac::<Sha256>::new_from_slice(secret.as_bytes()).expect("HMAC key length");
    signer.update(token.as_bytes());
    format!("{token}.{}", STANDARD.encode(signer.finalize().into_bytes()))
}

fn verify_token<'a>(signed: &'a str, secret: &str) -> Option<&'a str> {
    let (token, signature) = signed.rsplit_once('.')?;
    if token.is_empty() || token.len() > 128 {
        return None;
    }
    let signature = STANDARD.decode(signature).ok()?;
    let mut signer = Hmac::<Sha256>::new_from_slice(secret.as_bytes()).ok()?;
    signer.update(token.as_bytes());
    signer.verify_slice(&signature).ok().map(|()| token)
}
