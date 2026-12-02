use base64::{Engine as _, engine::general_purpose::URL_SAFE_NO_PAD};
use hmac::{Hmac, KeyInit as _, Mac as _};
use laravel::axum::{body::Body, extract::Request as RawRequest};
use laravel::config::Section;
use laravel::cookie::{Cookie, SameSite};
use laravel::db::{self, col};
use laravel::prelude::*;
use laravel::rate_limit::{self, Limit};
use laravel::storage;
use laravel::stream::{self, StreamExt as _, TryStreamExt as _};
use serde::{Deserialize, Serialize};
use serde_json::json;
use sha2::Sha256;

use super::admin_auth::valid_origin;
use super::{error, validation::JsonFields};
use crate::config::pixshar::Pixshar;
use crate::gallery_password::verify_password;

const SESSION_SECONDS: i64 = 7 * 24 * 60 * 60;
const CLOCK_TOLERANCE_SECONDS: i64 = 60;

#[derive(db::FromRow, Serialize)]
pub(super) struct GalleryInfo {
    pub id: String,
    name: String,
    description: Option<String>,
}

#[derive(db::FromRow)]
struct GalleryCredential {
    id: String,
    password_hash: String,
}

#[derive(db::FromRow)]
struct GalleryPhoto {
    id: String,
    photographer_name: Option<String>,
    thumb_key: String,
    display_key: String,
    status: String,
    placeholder_data_url: Option<String>,
}

#[derive(Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
struct GallerySession {
    event_id: String,
    exp: i64,
}

#[derive(Deserialize)]
struct JwtHeader {
    alg: String,
}

pub async fn show(Params(slug): Params<String>) -> laravel::Result<Response> {
    let info = db::table("event")
        .select(["id", "name", "description"])
        .filter(col("slug").eq(slug))
        .first::<GalleryInfo>()
        .await?;

    Ok(match info {
        Some(info) => Response::new(Json(info)),
        None => error(StatusCode::NOT_FOUND, "Gallery not found"),
    })
}

pub(super) async fn guest_session(slug: &str, settings: &Pixshar, request: &Request) -> Result<GalleryInfo, Response> {
    if !valid_origin(settings, request) {
        return Err(error(StatusCode::FORBIDDEN, "Invalid origin"));
    }
    let Some(token) = request.cookie(&format!("gallery_{slug}")) else {
        return Err(error(StatusCode::UNAUTHORIZED, "Gallery session required"));
    };
    let Some(session) = settings
        .gallery_signing_key
        .as_deref()
        .filter(|secret| secret.len() >= 32)
        .and_then(|secret| verify_gallery_session(secret, &token))
    else {
        return Err(error(StatusCode::UNAUTHORIZED, "Invalid gallery session"));
    };
    let Some(event) = db::table("event")
        .select(["id", "name", "description"])
        .filter(col("slug").eq(slug) & col("id").eq(session.event_id.as_str()))
        .first::<GalleryInfo>()
        .await
        .map_err(|error| {
            tracing::error!(%error, "Gallery session lookup failed");
            super::error(StatusCode::SERVICE_UNAVAILABLE, "Gallery storage unavailable")
        })?
    else {
        return Err(error(StatusCode::UNAUTHORIZED, "Invalid gallery session"));
    };

    Ok(event)
}

pub async fn gallery(
    Params(slug): Params<String>,
    settings: Section<Pixshar>,
    request: Request,
) -> laravel::Result<Response> {
    let event = match guest_session(&slug, &settings, &request).await {
        Ok(event) => event,
        Err(response) => return Ok(response),
    };

    let rate_key = format!("gallery-fetch:{slug}:{}", request.ip());
    if rate_limit::attempt(&rate_key, Limit::per_minute(120)).await?.is_err() {
        return Ok(error(
            StatusCode::TOO_MANY_REQUESTS,
            "Too many requests. Please try again later.",
        ));
    }

    let rows = db::table("photo")
        .select([
            "id",
            "photographerName as photographer_name",
            "thumbKey as thumb_key",
            "displayKey as display_key",
            "status",
            "placeholderDataUrl as placeholder_data_url",
        ])
        .filter(col("eventId").eq(event.id.as_str()) & col("status").eq("PROCESSED"))
        .order_by(col("createdAt").desc())
        .get::<GalleryPhoto>()
        .await?;
    let photos: Vec<_> = stream::iter(rows.into_iter().map(|photo| photo_payload(&event.id, photo)))
        .buffered(16)
        .try_collect()
        .await?;

    Ok(Response::new(Json(json!({
        "id": event.id,
        "slug": slug,
        "name": event.name,
        "description": event.description,
        "photos": photos,
    })))
    .with_header("cache-control", "private, no-store"))
}

async fn photo_payload(event_id: &str, photo: GalleryPhoto) -> laravel::Result<serde_json::Value> {
    let prefix = format!("{event_id}/{}/", photo.id);
    if !photo.thumb_key.starts_with(&prefix) || !photo.display_key.starts_with(&prefix) {
        return Err(laravel::Error::msg("Gallery variants do not belong to photo"));
    }
    let disk = storage::disk("gallery_media")?;
    let (thumb, display) = tokio::try_join!(
        disk.temporary_url(&photo.thumb_key, 1.hours()),
        disk.temporary_url(&photo.display_key, 1.hours()),
    )?;
    Ok(json!({
        "id": photo.id,
        "photographerName": photo.photographer_name,
        "thumbUrl": thumb,
        "displayUrl": display,
        "status": photo.status,
        "placeholderDataUrl": photo.placeholder_data_url,
    }))
}

pub async fn store(
    Params(slug): Params<String>,
    settings: Section<Pixshar>,
    request: RawRequest,
) -> laravel::Result<Response> {
    let (parts, body) = request.into_parts();
    let request = Request::from_http(RawRequest::from_parts(parts, Body::empty()));
    if !valid_origin(&settings, &request) {
        return Ok(error(StatusCode::FORBIDDEN, "Invalid origin"));
    }
    let mut fields = match JsonFields::from_request(&request, body).await {
        Ok(fields) => fields,
        Err(response) => return Ok(response),
    };
    let password = fields.string("password", 1, 128, false);
    if let Err(response) = fields.finish() {
        return Ok(response);
    }

    let Some(event) = db::table("event")
        .select(["id", "passwordHash as password_hash"])
        .filter(col("slug").eq(slug.as_str()))
        .first::<GalleryCredential>()
        .await?
    else {
        return Ok(error(StatusCode::NOT_FOUND, "Gallery not found"));
    };

    let rate_key = format!("gallery-unlock:{slug}:{}", request.ip());
    if rate_limit::attempt(&rate_key, Limit::per_minute(5)).await?.is_err() {
        return Ok(error(
            StatusCode::TOO_MANY_REQUESTS,
            "Too many attempts. Please try again later.",
        ));
    }

    let Some(secret) = settings.gallery_signing_key.as_deref().filter(|key| key.len() >= 32) else {
        return Ok(error(StatusCode::SERVICE_UNAVAILABLE, "Gallery sign-in unavailable"));
    };

    let valid = tokio::task::spawn_blocking(move || verify_password(&password, &event.password_hash)).await;
    let valid = valid.unwrap_or(false);
    crate::ops::count(
        "pixshar_gallery_unlocks_total",
        "result",
        if valid { "success" } else { "failure" },
        1,
    );
    if !valid {
        return Ok(error(StatusCode::UNAUTHORIZED, "Invalid password"));
    }

    let expires = laravel::now().timestamp().as_second() + SESSION_SECONDS;
    let token = sign_gallery_session(secret, &event.id, expires);
    let cookie = Cookie::new(format!("gallery_{slug}"), token)
        .http_only(true)
        .same_site(SameSite::Lax)
        .path("/")
        .secure(settings.secure_cookies)
        .max_age(7.days());

    Ok(Response::new(Json(json!({ "success": true }))).with_cookie(cookie))
}

fn sign_gallery_session(secret: &str, event_id: &str, expires: i64) -> String {
    let header = URL_SAFE_NO_PAD.encode(br#"{"alg":"HS256"}"#);
    let claims = URL_SAFE_NO_PAD.encode(
        serde_json::to_vec(&GallerySession {
            event_id: event_id.to_owned(),
            exp: expires,
        })
        .expect("gallery claims serialize"),
    );
    let data = format!("{header}.{claims}");
    let mut mac = Hmac::<Sha256>::new_from_slice(secret.as_bytes()).expect("HMAC supports arbitrary key lengths");
    mac.update(data.as_bytes());
    let signature = URL_SAFE_NO_PAD.encode(mac.finalize().into_bytes());

    format!("{data}.{signature}")
}

fn verify_gallery_session(secret: &str, token: &str) -> Option<GallerySession> {
    let (data, signature) = token.rsplit_once('.')?;
    let mut mac = Hmac::<Sha256>::new_from_slice(secret.as_bytes()).ok()?;
    mac.update(data.as_bytes());
    mac.verify_slice(&URL_SAFE_NO_PAD.decode(signature).ok()?).ok()?;

    let (header, claims) = data.split_once('.')?;
    let header: JwtHeader = serde_json::from_slice(&URL_SAFE_NO_PAD.decode(header).ok()?).ok()?;
    if header.alg != "HS256" {
        return None;
    }
    let session: GallerySession = serde_json::from_slice(&URL_SAFE_NO_PAD.decode(claims).ok()?).ok()?;
    let now = laravel::now().timestamp().as_second();
    (session.exp > now - CLOCK_TOLERANCE_SECONDS).then_some(session)
}
