use laravel::config::Section;
use laravel::db;
use laravel::prelude::*;
use laravel::rate_limit::{self, Limit};
use serde::Deserialize;
use serde_json::{Value, json};

use super::{error, events::owner, gallery_access::guest_session};
use crate::config::pixshar::Pixshar;
use crate::gallery_password::random_bytes;
use crate::media::{MAX_PHOTO_BYTES, Media};

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Upload {
    files: Vec<UploadFile>,
    photographer_name: Option<String>,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct UploadFile {
    file_name: String,
    ext: String,
    content_type: String,
    size: i32,
    file_hash: String,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Complete {
    photo_ids: Vec<String>,
}

pub async fn init(
    Params(id): Params<String>,
    settings: Section<Pixshar>,
    request: Request,
) -> laravel::Result<Response> {
    let admin = match owner(&id, &settings, &request, StatusCode::NOT_FOUND).await {
        Ok(admin) => admin,
        Err(response) => return Ok(response),
    };
    let key = format!("admin-upload:{}", admin.id);
    initialize(&id, "ADMIN", &key, 100, &request).await
}

pub async fn guest_init(
    Params(slug): Params<String>,
    settings: Section<Pixshar>,
    request: Request,
) -> laravel::Result<Response> {
    let event = match guest_session(&slug, &settings, &request).await {
        Ok(event) => event,
        Err(response) => return Ok(response),
    };
    let key = format!("guest-upload:{}", event.id);
    initialize(&event.id, "GUEST", &key, 50, &request).await
}

async fn initialize(
    id: &str,
    actor: &'static str,
    key: &str,
    limit: u32,
    request: &Request,
) -> laravel::Result<Response> {
    if rate_limit::attempt(key, Limit::per_minute(limit)).await?.is_err() {
        return Ok(error(
            StatusCode::TOO_MANY_REQUESTS,
            "Too many uploads. Please try again later.",
        ));
    }
    let Some(input) = request
        .content()
        .and_then(|bytes| serde_json::from_slice::<Upload>(bytes).ok())
        .filter(|input| {
            (1..=200).contains(&input.files.len())
                && input.files.iter().all(valid_file)
                && input
                    .photographer_name
                    .as_ref()
                    .is_none_or(|name| name.encode_utf16().count() <= 100)
        })
    else {
        return Ok(error(StatusCode::BAD_REQUEST, "Invalid upload metadata"));
    };
    let name = input
        .photographer_name
        .as_deref()
        .map(str::trim)
        .filter(|name| !name.is_empty());
    let media = laravel::resolve::<Media>().await?;
    let mut photos = Vec::with_capacity(input.files.len());
    for file in input.files {
        photos.push(init_photo(id, name, actor, file, &media).await?);
    }
    Ok(Response::new(Json(json!({ "photos": photos }))).with_header("cache-control", "private, no-store"))
}

async fn init_photo(
    id: &str,
    name: Option<&str>,
    actor: &'static str,
    file: UploadFile,
    media: &Media,
) -> laravel::Result<Value> {
    let photo_id = hex::encode(random_bytes::<16>()?);
    let ext = image_extension(&file.content_type).expect("validated MIME type");
    let key = format!("{id}/{photo_id}/original.{ext}");
    let upload_key = format!("{id}/{photo_id}/incoming.{ext}");
    let hash = &file.file_hash;
    let size = file.size;
    let row = db::query!(r#"
        INSERT INTO photo (id, "eventId", "photographerName", "originalKey", "displayKey", "thumbKey",
            "uploadedBy", "fileHash", native_expected_size, native_upload_key, native_probe_at, "createdAt", "updatedAt")
        VALUES ({photo_id}, {id}, {name}, {key}, '', '', {actor}, {hash}, {size}, {upload_key}, timezone('UTC', now()) + interval '30 seconds', timezone('UTC', now()), timezone('UTC', now()))
        ON CONFLICT ("eventId", "fileHash") DO UPDATE SET
            native_expected_size = COALESCE(photo.native_expected_size, EXCLUDED.native_expected_size),
            native_upload_key = COALESCE(photo.native_upload_key,
              photo."eventId" || '/' || photo.id || '/incoming.' || {ext}),
            status = CASE WHEN photo.status = 'FAILED' THEN 'PENDING' ELSE photo.status END,
            native_probe_at = CASE WHEN photo.status IN ('PENDING','FAILED') AND photo.native_ready_at IS NULL
              THEN timezone('UTC', now()) + interval '30 seconds' ELSE photo.native_probe_at END,
            native_ready_at = CASE WHEN photo.status = 'FAILED' THEN NULL ELSE photo.native_ready_at END,
            attempts = CASE WHEN photo.status = 'FAILED' THEN 0 ELSE photo.attempts END,
            "lastError" = CASE WHEN photo.status = 'FAILED' THEN NULL ELSE photo."lastError" END
        RETURNING id, "originalKey", status, native_expected_size, native_upload_key
        "#).select_one().await?.or_abort(500)?;
    let photo_id: String = row.try_get("id")?;
    let stored_key: String = row.try_get("originalKey")?;
    let status: String = row.try_get("status")?;
    let expected_size: i32 = row.try_get("native_expected_size")?;
    let upload_key: String = row.try_get("native_upload_key")?;
    if status == "PROCESSED" || status == "PROCESSING" {
        return Ok(json!({ "fileHash": hash, "duplicate": true, "status": "DUPLICATE", "id": null }));
    }
    if expected_size != size || stored_key != format!("{id}/{photo_id}/original.{ext}") {
        return Err(laravel::abort_with(409, "Existing upload has different metadata"));
    }
    let url = media
        .upload_url(&upload_key, i64::from(size), &file.content_type)
        .await?;
    crate::ops::count("pixshar_photo_uploads_initiated_total", "actor", actor_label(actor), 1);
    Ok(json!({
        "fileHash": hash, "duplicate": false, "status": "PENDING", "id": photo_id,
        "uploadUrl": url, "contentType": file.content_type,
    }))
}

pub async fn complete(
    Params(id): Params<String>,
    settings: Section<Pixshar>,
    request: Request,
) -> laravel::Result<Response> {
    if let Err(response) = owner(&id, &settings, &request, StatusCode::NOT_FOUND).await {
        return Ok(response);
    }
    finish(&id, "ADMIN", &request).await
}

pub async fn guest_complete(
    Params(slug): Params<String>,
    settings: Section<Pixshar>,
    request: Request,
) -> laravel::Result<Response> {
    let event = match guest_session(&slug, &settings, &request).await {
        Ok(event) => event,
        Err(response) => return Ok(response),
    };
    finish(&event.id, "GUEST", &request).await
}

async fn finish(id: &str, actor: &'static str, request: &Request) -> laravel::Result<Response> {
    let Some(input) = request
        .content()
        .and_then(|bytes| serde_json::from_slice::<Complete>(bytes).ok())
        .filter(|input| {
            (1..=200).contains(&input.photo_ids.len())
                && input.photo_ids.iter().all(|id| !id.is_empty() && id.len() <= 64)
        })
    else {
        return Ok(error(StatusCode::BAD_REQUEST, "Invalid photo IDs"));
    };
    let media = laravel::resolve::<Media>().await?;
    for photo in &input.photo_ids {
        let row = db::query!(
            r#"SELECT COALESCE(native_upload_key, "originalKey") AS "originalKey", native_expected_size, status FROM photo WHERE id = {photo} AND "eventId" = {id}"#
        )
        .select_one()
        .await?;
        let Some(row) = row else {
            return Ok(error(StatusCode::NOT_FOUND, "Photo not found"));
        };
        let status: String = row.try_get("status")?;
        if status != "PENDING" {
            continue;
        }
        let key: String = row.try_get("originalKey")?;
        let expected: Option<i32> = row.try_get("native_expected_size")?;
        if !key.starts_with(&format!("{id}/{photo}/")) {
            return Ok(error(StatusCode::CONFLICT, "Original has invalid object scope"));
        }
        let size = media.size(&key).await?;
        if size.is_none_or(|size| {
            size <= 0 || size > MAX_PHOTO_BYTES || expected.is_some_and(|expected| size != i64::from(expected))
        }) {
            return Ok(error(
                StatusCode::CONFLICT,
                "Original was not uploaded with the expected size",
            ));
        }
    }
    let completed = db::transaction(async |tx| {
        let mut completed = 0;
        for photo in &input.photo_ids {
            completed += db::query!(
                tx,
                r#"UPDATE photo SET native_ready_at = COALESCE(native_ready_at, timezone('UTC', now()))
                WHERE id = {photo} AND "eventId" = {id} AND status = 'PENDING' AND native_ready_at IS NULL"#
            )
            .update()
            .await?;
        }
        Ok(completed)
    })
    .await?;
    crate::ops::count(
        "pixshar_photo_uploads_completed_total",
        "actor",
        actor_label(actor),
        completed,
    );
    Ok(Response::new((StatusCode::ACCEPTED, Json(json!({ "ok": true })))))
}

pub async fn status(
    Params(id): Params<String>,
    settings: Section<Pixshar>,
    request: Request,
) -> laravel::Result<Response> {
    if let Err(response) = owner(&id, &settings, &request, StatusCode::FORBIDDEN).await {
        return Ok(response);
    }
    let key = format!("upload-status:{id}:{}", request.ip());
    if rate_limit::attempt(&key, Limit::per_minute(60)).await?.is_err() {
        return Ok(error(
            StatusCode::TOO_MANY_REQUESTS,
            "Too many requests. Please try again later.",
        ));
    }
    Ok(Response::new(Json(counts(&id).await?)))
}

fn actor_label(actor: &'static str) -> &'static str {
    if actor == "ADMIN" { "admin" } else { "guest" }
}

pub(super) async fn counts(id: &str) -> laravel::Result<Value> {
    db::query!(
        r#"
        SELECT jsonb_build_object(
            'pending', count(*) FILTER (WHERE status IN ('PENDING','PROCESSING')),
            'processed', count(*) FILTER (WHERE status = 'PROCESSED'),
            'failed', count(*) FILTER (WHERE status = 'FAILED'),
            'total', count(*))
        FROM photo WHERE "eventId" = {id}
        "#
    )
    .scalar::<Value>()
    .await?
    .or_abort(500)
}

fn valid_file(file: &UploadFile) -> bool {
    image_extension(&file.content_type).is_some()
        && !file.file_name.is_empty()
        && file.file_name.encode_utf16().count() <= 255
        && (1..=10).contains(&file.ext.len())
        && (1..=MAX_PHOTO_BYTES).contains(&i64::from(file.size))
        && file.file_hash.len() == 64
        && file
            .file_hash
            .bytes()
            .all(|byte| matches!(byte, b'a'..=b'f' | b'0'..=b'9'))
}

fn image_extension(mime: &str) -> Option<&'static str> {
    match mime {
        "image/jpeg" => Some("jpg"),
        "image/png" => Some("png"),
        "image/webp" => Some("webp"),
        "image/heic" => Some("heic"),
        "image/heif" => Some("heif"),
        _ => None,
    }
}
