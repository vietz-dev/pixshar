use base64::{Engine as _, engine::general_purpose::STANDARD};
use hmac::{Hmac, KeyInit as _, Mac as _};
use laravel::config::Section;
use laravel::cookie::{Cookie, SameSite};
use laravel::db;
use laravel::http::Method;
use laravel::prelude::*;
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
    #[serde(rename = "callbackURL")]
    callback_url: Option<String>,
}

pub(super) struct AdminSession {
    pub id: String,
    pub(super) session: Value,
    pub(super) user: Value,
    pub(super) fresh: bool,
    short_lived: bool,
    refresh_due: bool,
    seconds_left: i64,
}

impl AdminSession {
    pub fn respond(self, response: impl IntoResponse) -> Response {
        Response::new(response).with_header("cache-control", "private, no-store")
    }
}

pub(super) async fn admin_session(settings: &Pixshar, request: &Request) -> Result<AdminSession, Response> {
    require_session(settings, request, false).await
}

pub(super) async fn require_session(
    settings: &Pixshar,
    request: &Request,
    skip_refresh: bool,
) -> Result<AdminSession, Response> {
    if !valid_origin(settings, request) {
        return Err(error(StatusCode::FORBIDDEN, "Invalid origin"));
    }
    let Some(token) = read_token(settings, request) else {
        return Err(error(StatusCode::UNAUTHORIZED, "Unauthorized"));
    };
    load_session(settings, request, &token, skip_refresh)
        .await
        .map_err(|error| {
            tracing::error!(%error, "Admin session lookup failed");
            super::error(StatusCode::SERVICE_UNAVAILABLE, "Session storage unavailable")
        })?
        .map(|(session, _)| session)
        .ok_or_else(|| error(StatusCode::UNAUTHORIZED, "Unauthorized"))
}

pub async fn sign_in(settings: Section<Pixshar>, request: Request) -> laravel::Result<Response> {
    if !valid_origin(&settings, &request) {
        return Ok(error(StatusCode::FORBIDDEN, "Invalid origin"));
    }
    let is_form = request
        .header("content-type")
        .is_some_and(|value| value.split(';').next() == Some("application/x-www-form-urlencoded"));
    let form = request.content().and_then(|bytes| {
        if is_form {
            serde_urlencoded::from_bytes::<Login>(bytes).ok()
        } else {
            serde_json::from_slice::<Login>(bytes).ok()
        }
    });
    if is_form
        && request.content().is_some_and(|body| {
            serde_urlencoded::from_bytes::<std::collections::HashMap<String, String>>(body)
                .is_ok_and(|fields| fields.contains_key("rememberMe"))
        })
    {
        return Ok(auth_error(
            StatusCode::BAD_REQUEST,
            "VALIDATION_ERROR",
            "[body.rememberMe] Invalid input: expected boolean, received string",
        ));
    }
    let Some(form) = form.filter(|input| {
        input.email.len() <= 254
            && input.email.contains('@')
            && !input.password.is_empty()
            && input.password.len() <= 1024
    }) else {
        return Ok(error(StatusCode::BAD_REQUEST, "Invalid email or password"));
    };
    let Some(secret) = settings.gallery_signing_key.as_deref().filter(|key| key.len() >= 32) else {
        return Ok(error(StatusCode::SERVICE_UNAVAILABLE, "Session signing unavailable"));
    };
    let email = form.email.to_lowercase();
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
    let valid = password_task(move || verify_password(&form.password, &hash)).await?;
    let Some(row) = credential.filter(|_| valid) else {
        return Ok(auth_error(
            StatusCode::UNAUTHORIZED,
            "INVALID_EMAIL_OR_PASSWORD",
            "Invalid email or password",
        ));
    };
    let user_id: String = row.try_get("id")?;
    if let Some(callback) = form.callback_url.as_deref()
        && !valid_callback(&settings, callback)
    {
        return Ok(auth_error(
            StatusCode::FORBIDDEN,
            "INVALID_CALLBACK_URL",
            "Invalid callbackURL",
        ));
    }
    let remember = form.remember_me != Some(false);
    let token = db::transaction(async |tx| issue_session(tx, &user_id, remember, &request).await).await?;
    let session = find_session(&token).await?.or_abort(500)?;
    let mut body = json!({ "redirect": form.callback_url.as_ref().is_some_and(|url| !url.is_empty()),
        "token": token, "user": session.user });
    let response = if let Some(callback) = form.callback_url {
        body["url"] = json!(callback);
        private_json(body).with_header("location", callback)
    } else {
        private_json(body)
    };
    Ok(with_session_cookies(
        response, &settings, &token, secret, remember, true,
    ))
}

pub(super) async fn password_task<T: Send + 'static>(task: impl FnOnce() -> T + Send + 'static) -> laravel::Result<T> {
    static HASH_SLOTS: tokio::sync::Semaphore = tokio::sync::Semaphore::const_new(4);
    let permit = HASH_SLOTS.acquire().await.expect("auth hash semaphore is never closed");
    tokio::task::spawn_blocking(move || {
        let _permit = permit;
        task()
    })
    .await
    .map_err(|_| laravel::Error::msg("Password task failed"))
}

pub(super) async fn issue_session(
    tx: &mut db::AnyTransaction<'_>,
    user_id: &str,
    remember: bool,
    request: &Request,
) -> laravel::Result<String> {
    let session_id = hex::encode(random_bytes::<16>()?);
    let token = hex::encode(random_bytes::<32>()?);
    let ip = request.ip().to_string();
    let user_agent = request
        .header("user-agent")
        .map(|agent| agent.chars().take(512).collect::<String>());
    let hours = if remember { 168_i32 } else { 24_i32 };
    db::query!(
        tx,
        r#"
        INSERT INTO session (id, "userId", token, "expiresAt", "createdAt", "updatedAt", "ipAddress", "userAgent")
        VALUES ({session_id}, {user_id}, {token}, timezone('UTC', now()) + make_interval(hours => {hours}),
                timezone('UTC', now()), timezone('UTC', now()), {ip}, {user_agent})
        "#
    )
    .insert()
    .await?;
    Ok(token)
}

pub(super) fn dont_remember(settings: &Pixshar, request: &Request) -> bool {
    settings.gallery_signing_key.as_deref().is_some_and(|secret| {
        request
            .cookie(&dont_remember_name(settings))
            .is_some_and(|value| verify_token(&value, secret) == Some("true"))
    })
}

fn with_session_cookies(
    response: Response,
    settings: &Pixshar,
    token: &str,
    secret: &str,
    remember: bool,
    clear_marker: bool,
) -> Response {
    let cookie = session_cookie(settings, sign_token(token, secret));
    let marker = dont_remember_name(settings);
    if !remember {
        response
            .with_cookie(cookie)
            .with_cookie(auth_cookie(settings, marker, sign_token("true", secret)))
    } else {
        let response = response.with_cookie(cookie.max_age(7.days()));
        if clear_marker {
            response.with_cookie(auth_cookie(settings, marker, String::new()).max_age(0.seconds()))
        } else {
            response
        }
    }
}

pub(super) fn refresh_profile_cookie(
    response: Response,
    settings: &Pixshar,
    request: &Request,
    admin: &AdminSession,
) -> laravel::Result<Response> {
    let secret = settings.gallery_signing_key.as_deref().or_abort(503)?;
    let token = admin.session["token"].as_str().or_abort(500)?;
    let remember = !admin.short_lived && !dont_remember(settings, request);
    let response = with_session_cookies(response, settings, token, secret, remember, false);
    Ok(expire_session_cache(response, settings, request))
}

fn expire_session_cache(mut response: Response, settings: &Pixshar, request: &Request) -> Response {
    let cache = format!("{}better-auth.session_data", cookie_prefix(settings));

    // Legacy cache snapshots carry the bearer token and can outlive a database revocation.
    let mut names = std::collections::BTreeSet::from([cache.as_str()]);
    for header in request.headers().get_all("cookie") {
        if let Ok(header) = header.to_str() {
            for (name, _) in header.split(';').filter_map(|pair| pair.trim().split_once('=')) {
                if name
                    .strip_prefix(cache.as_str())
                    .and_then(|suffix| suffix.strip_prefix('.'))
                    .is_some_and(|index| !index.is_empty() && index.bytes().all(|byte| byte.is_ascii_digit()))
                {
                    names.insert(name);
                }
            }
        }
    }
    for name in names {
        response = response.with_cookie(auth_cookie(settings, name.to_owned(), String::new()).max_age(0.seconds()));
    }
    response
}

pub(super) fn valid_callback(settings: &Pixshar, url: &str) -> bool {
    use laravel::http::client::reqwest::Url;
    if url.starts_with('/') && !url.starts_with("//") && !url.contains(['\\', '\r', '\n']) {
        return true;
    }
    Url::parse(url)
        .ok()
        .zip(Url::parse(&settings.origin).ok())
        .is_some_and(|(url, origin)| url.origin() == origin.origin())
}

pub(super) fn refresh_disabled(request: &Request) -> bool {
    // BetterAuth coerces query strings with JavaScript truthiness, including "false".
    request.uri().query().is_some_and(|query| {
        let fields: Vec<(String, String)> = serde_urlencoded::from_str(query).unwrap_or_default();
        let mut values = fields.into_iter().filter(|(name, _)| name == "disableRefresh");
        values
            .next()
            .is_some_and(|(_, value)| !value.is_empty() || values.next().is_some())
    })
}

pub async fn show(settings: Section<Pixshar>, request: Request) -> laravel::Result<Response> {
    let Some(token) = read_token(&settings, &request) else {
        return Ok(private_json(Value::Null));
    };
    let Some((session, renewed)) = load_session(&settings, &request, &token, refresh_disabled(&request)).await? else {
        return Ok(clear_session_cookies(private_json(Value::Null), &settings, &request));
    };
    let mut response = private_json(json!({ "session": session.session, "user": session.user }));
    if renewed {
        let secret = settings.gallery_signing_key.as_deref().or_abort(503)?;
        response = response
            .with_cookie(session_cookie(&settings, sign_token(&token, secret)).max_age(session.seconds_left.seconds()));
        response = expire_session_cache(response, &settings, &request);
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
    Ok(clear_session_cookies(
        private_json(json!({ "success": true })),
        &settings,
        &request,
    ))
}

fn clear_session_cookies(response: Response, settings: &Pixshar, request: &Request) -> Response {
    let response = response
        .with_cookie(session_cookie(settings, String::new()).max_age(0.seconds()))
        .with_cookie(auth_cookie(settings, dont_remember_name(settings), String::new()).max_age(0.seconds()));
    expire_session_cache(response, settings, request)
}

async fn load_session(
    settings: &Pixshar,
    request: &Request,
    token: &str,
    skip_refresh: bool,
) -> laravel::Result<Option<(AdminSession, bool)>> {
    let mut session = find_session(token).await?;
    let mut renewed = false;
    if session.as_ref().is_some_and(|row| row.refresh_due && !row.short_lived)
        && !skip_refresh
        && !dont_remember(settings, request)
    {
        renewed = db::transaction(async |tx| {
            // Check expiry using a new statement clock after acquiring the row lock.
            let locked = db::query!(tx, "SELECT 1 FROM session WHERE token = {token} FOR UPDATE")
                .scalar::<i32>()
                .await?;
            if locked.is_none() {
                return Ok(false);
            }
            let changed = db::query!(
                tx,
                r#"UPDATE session SET "expiresAt" = timezone('UTC', statement_timestamp()) + interval '7 days',
                   "updatedAt" = timezone('UTC', statement_timestamp())
                   WHERE token = {token}
                     AND "expiresAt" > timezone('UTC', statement_timestamp())
                     AND "expiresAt" <= timezone('UTC', statement_timestamp()) + interval '6 days'
                     AND "expiresAt" - "createdAt" > interval '24 hours'"#
            )
            .update()
            .await?;
            Ok(changed != 0)
        })
        .await?;
        session = find_session(token).await?;
    }
    if session.is_none() {
        db::query!(
            r#"DELETE FROM session WHERE token = {token} AND "expiresAt" <= timezone('UTC', statement_timestamp())"#
        )
        .delete()
        .await?;
    }
    Ok(session.map(|row| (row, renewed)))
}

pub async fn disabled() -> Response {
    auth_error(
        StatusCode::BAD_REQUEST,
        "EMAIL_PASSWORD_SIGN_UP_DISABLED",
        "Email and password sign up is not enabled",
    )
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

async fn find_session(token: &str) -> laravel::Result<Option<AdminSession>> {
    let row = db::query!(
        r#"
        SELECT u.id, s."createdAt" > timezone('UTC', statement_timestamp()) - interval '24 hours' AS fresh,
        s."expiresAt" <= timezone('UTC', statement_timestamp()) + interval '6 days' AS refresh_due,
        floor(extract(epoch from (s."expiresAt" - timezone('UTC', statement_timestamp()))))::bigint AS seconds_left,
        s."expiresAt" - s."createdAt" <= interval '24 hours' AS short_lived,
        to_jsonb(u) || jsonb_build_object(
            'createdAt', to_char(u."createdAt", 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'),
            'updatedAt', to_char(u."updatedAt", 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"')
        ) AS person, to_jsonb(s) || jsonb_build_object(
            'expiresAt', to_char(s."expiresAt", 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'),
            'createdAt', to_char(s."createdAt", 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'),
            'updatedAt', to_char(s."updatedAt", 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"')
        ) AS session FROM session s JOIN "user" u ON s."userId" = u.id
        WHERE s.token = {token} AND s."expiresAt" > timezone('UTC', statement_timestamp())
        "#
    )
    .select_one()
    .await?;
    row.map(|row| {
        Ok(AdminSession {
            id: row.try_get("id")?,
            session: row.try_get("session")?,
            user: row.try_get("person")?,
            fresh: row.try_get("fresh")?,
            short_lived: row.try_get("short_lived")?,
            refresh_due: row.try_get("refresh_due")?,
            seconds_left: row.try_get("seconds_left")?,
        })
    })
    .transpose()
}

pub(super) fn auth_error(status: StatusCode, code: &str, message: &str) -> Response {
    Response::new((status, Json(json!({ "message": message, "code": code }))))
        .with_header("cache-control", "private, no-store")
}

pub(super) fn private_json(value: Value) -> Response {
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

pub(super) fn session_cookie(settings: &Pixshar, value: String) -> Cookie {
    auth_cookie(settings, cookie_name(settings), value)
}

fn auth_cookie(settings: &Pixshar, name: String, value: String) -> Cookie {
    Cookie::new(name, value)
        .secure(settings.secure_cookies)
        .http_only(true)
        .same_site(SameSite::Lax)
        .path("/")
}

pub(super) fn sign_token(token: &str, secret: &str) -> String {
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
