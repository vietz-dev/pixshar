use laravel::{axum::response::Html, config::Section, http::client::reqwest::Url, prelude::*};
use serde::Deserialize;
use serde_json::{Value, json};

use super::{
    admin_auth::{auth_error, valid_callback},
    admin_sessions::require,
};
use crate::config::pixshar::Pixshar;

pub async fn health() -> Json<Value> {
    Json(json!({ "ok": true }))
}

pub async fn error_page() -> Response {
    Response::new(Html(
        "<!doctype html><html lang=\"en\"><title>Authentication error</title><h1>Authentication error</h1></html>",
    ))
    .with_header("cache-control", "no-store")
}

pub async fn disabled(settings: Section<Pixshar>, request: Request) -> Response {
    if matches!(
        request.path().trim_end_matches('/'),
        "/api/auth/change-email" | "/api/auth/delete-user"
    ) && let Err(response) = require(&settings, &request, false).await
    {
        return response;
    }
    match request.path().trim_end_matches('/') {
        "/api/auth/change-email" => bad("CHANGE_EMAIL_DISABLED", "Change email is disabled"),
        "/api/auth/send-verification-email" => {
            bad("VERIFICATION_EMAIL_NOT_ENABLED", "Verification email isn't enabled")
        }
        "/api/auth/request-password-reset" => bad("RESET_PASSWORD_DISABLED", "Reset password isn't enabled"),
        "/api/auth/reset-password" => bad("INVALID_TOKEN", "Invalid token"),
        "/api/auth/verify-email" => auth_error(StatusCode::UNAUTHORIZED, "INVALID_TOKEN", "Invalid token"),
        "/api/auth/sign-in/social" => provider_not_found(),
        "/api/auth/delete-user/callback" => auth_error(StatusCode::NOT_FOUND, "NOT_FOUND", "Not found"),
        _ => Response::new(StatusCode::NOT_FOUND),
    }
}

pub async fn link(settings: Section<Pixshar>, request: Request) -> Response {
    match require(&settings, &request, false).await {
        Ok(_) => provider_not_found(),
        Err(response) => response,
    }
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Provider {
    provider_id: String,
}

pub async fn token(settings: Section<Pixshar>, request: Request) -> Response {
    if let Err(response) = require(&settings, &request, false).await {
        return response;
    }
    match request
        .content()
        .and_then(|body| serde_json::from_slice::<Provider>(body).ok())
    {
        Some(Provider { provider_id }) => bad(
            "PROVIDER_NOT_SUPPORTED",
            &format!("Provider {provider_id} is not supported."),
        ),
        None => bad("VALIDATION_ERROR", "Provider is required"),
    }
}

pub async fn provider_callback(settings: Section<Pixshar>) -> Response {
    Response::new(StatusCode::FOUND).with_header(
        "location",
        format!(
            "{}/api/auth/error?error=state_not_found",
            settings.origin.trim_end_matches('/')
        ),
    )
}

#[derive(Deserialize)]
struct Callback {
    #[serde(rename = "callbackURL")]
    url: String,
}

pub async fn reset_callback(settings: Section<Pixshar>, request: Request) -> Response {
    let Some(Callback { url }) = request
        .uri()
        .query()
        .and_then(|query| serde_urlencoded::from_str::<Callback>(query).ok())
    else {
        return bad("VALIDATION_ERROR", "Callback URL is required");
    };
    if !valid_callback(&settings, &url) {
        return auth_error(StatusCode::FORBIDDEN, "INVALID_CALLBACK_URL", "Invalid callbackURL");
    }
    let Some(mut target) = Url::parse(&settings.origin)
        .ok()
        .and_then(|origin| origin.join(&url).ok())
    else {
        return bad("INVALID_CALLBACK_URL", "Invalid callbackURL");
    };
    target.query_pairs_mut().append_pair("error", "INVALID_TOKEN");
    Response::new(StatusCode::FOUND).with_header("location", target.as_str())
}

fn bad(code: &str, message: &str) -> Response {
    auth_error(StatusCode::BAD_REQUEST, code, message)
}

fn provider_not_found() -> Response {
    auth_error(StatusCode::NOT_FOUND, "PROVIDER_NOT_FOUND", "Provider not found")
}
