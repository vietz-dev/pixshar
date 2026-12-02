use laravel::rate_limit::{self, Limit};
use std::collections::BTreeSet;

use laravel::prelude::*;
use laravel::{config::Section, db};
use serde::Deserialize;
use serde_json::{Value, json};

use super::{error, events::owner, gallery_access::guest_session};
use crate::{
    archives,
    config::pixshar::Pixshar,
    media::{Media, safe_filename},
};

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Selection {
    photo_ids: Vec<String>,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Credit {
    photo_ids: Vec<String>,
    photographer_name: String,
}

pub async fn update(
    Params(id): Params<String>,
    settings: Section<Pixshar>,
    request: Request,
) -> laravel::Result<Response> {
    let admin = match owner(&id, &settings, &request, StatusCode::FORBIDDEN).await {
        Ok(admin) => admin,
        Err(response) => return Ok(response),
    };
    let Some(input) = request
        .content()
        .and_then(|bytes| serde_json::from_slice::<Credit>(bytes).ok())
        .filter(|input| valid_selection(&input.photo_ids) && input.photographer_name.encode_utf16().count() <= 100)
    else {
        return Ok(error(
            StatusCode::BAD_REQUEST,
            "Invalid photographer or photo selection",
        ));
    };
    let name = input.photographer_name.trim();
    let name = (!name.is_empty()).then_some(name);
    let list = json!(input.photo_ids);
    let updated = db::query!(
        r#"
        UPDATE photo SET "photographerName" = {name}, "updatedAt" = timezone('UTC', now())
        WHERE "eventId" = {id} AND id IN (SELECT jsonb_array_elements_text({list}::jsonb))
        "#
    )
    .update()
    .await?;
    Ok(admin.respond(Json(json!({ "success": true, "updated": updated }))))
}

pub async fn destroy_many(
    Params(id): Params<String>,
    settings: Section<Pixshar>,
    request: Request,
) -> laravel::Result<Response> {
    let admin = match owner(&id, &settings, &request, StatusCode::FORBIDDEN).await {
        Ok(admin) => admin,
        Err(response) => return Ok(response),
    };
    let Some(input) = request
        .content()
        .and_then(|bytes| serde_json::from_slice::<Selection>(bytes).ok())
        .filter(|input| valid_selection(&input.photo_ids))
    else {
        return Ok(error(StatusCode::BAD_REQUEST, "Invalid photo IDs"));
    };
    let deleted = delete_selected(&id, &input.photo_ids, &settings).await?;
    Ok(admin.respond(Json(json!({ "success": true, "deleted": deleted }))))
}

pub async fn destroy(
    Params((id, photo)): Params<(String, String)>,
    settings: Section<Pixshar>,
    request: Request,
) -> laravel::Result<Response> {
    let admin = match owner(&id, &settings, &request, StatusCode::FORBIDDEN).await {
        Ok(admin) => admin,
        Err(response) => return Ok(response),
    };
    if delete_selected(&id, &[photo], &settings).await? == 0 {
        return Ok(error(StatusCode::NOT_FOUND, "Photo not found"));
    }
    Ok(admin.respond(Json(json!({ "success": true }))))
}

async fn delete_selected(id: &str, ids: &[String], settings: &Pixshar) -> laravel::Result<usize> {
    let list = json!(ids);

    let (keys, deleted) = db::transaction(async |tx| {
        let exists = db::query!(tx, "SELECT true FROM event WHERE id = {id} FOR UPDATE")
            .scalar::<bool>()
            .await?
            .unwrap_or(false);
        if !exists {
            return Ok((BTreeSet::new(), 0));
        }
        let rows = db::query!(
            tx,
            r#"
          DELETE FROM photo WHERE "eventId" = {id} AND id IN (SELECT jsonb_array_elements_text({list}::jsonb))
          RETURNING id, status, "originalKey", "displayKey", "thumbKey", native_upload_key
          "#
        )
        .select()
        .await?;
        let mut keys = BTreeSet::new();
        let mut affected = Vec::new();
        for row in &rows {
            let photo_id: String = row.try_get("id")?;
            let status: String = row.try_get("status")?;
            if status == "PROCESSED" {
                affected.push(photo_id.clone());
            }
            let photo_prefix = format!("{id}/{photo_id}/");
            for column in ["originalKey", "displayKey", "thumbKey", "native_upload_key"] {
                let key: Option<String> = row.try_get(column)?;
                if let Some(key) = key.filter(|key| key.starts_with(&photo_prefix)) {
                    keys.insert(key);
                }
            }
            db::query!(
                tx,
                r#"INSERT INTO pixshar_object_cleanup (key, prefix, scheduled_at)
                VALUES ({photo_prefix}, true, timezone('UTC', now()) + interval '16 minutes')
                ON CONFLICT DO NOTHING"#
            )
            .insert()
            .await?;
        }
        for key in &keys {
            db::query!(
                tx,
                "INSERT INTO pixshar_object_cleanup (key) VALUES ({key}) ON CONFLICT DO NOTHING"
            )
            .insert()
            .await?;
        }
        if !affected.is_empty() {
            db::query!(
                tx,
                r#"UPDATE event SET "processedPhotoCount" = (
                SELECT count(*) FROM photo WHERE "eventId" = {id} AND status = 'PROCESSED') WHERE id = {id}"#
            )
            .update()
            .await?;
            archives::schedule(tx, id, settings).await?;
            let deleted = json!(affected);
            db::query!(
                tx,
                r#"UPDATE download_archive_part p SET status = 'STALE'
              FROM download_job j WHERE p."jobId" = j.id AND j."eventId" = {id}
                AND EXISTS (SELECT 1 FROM download_archive_part_entry e WHERE e."partId" = p.id
                  AND e."photoId" IN (SELECT jsonb_array_elements_text({deleted}::jsonb)))"#
            )
            .update()
            .await?;
        }
        Ok((keys, rows.len()))
    })
    .await?;
    if !keys.is_empty() {
        let media = laravel::resolve::<Media>().await?;
        if let Err(err) = media.delete_many(&keys).await {
            tracing::warn!(%err, "Photo deletion queued for retry");
        }
    }
    Ok(deleted)
}

pub async fn retry(
    Params(id): Params<String>,
    settings: Section<Pixshar>,
    request: Request,
) -> laravel::Result<Response> {
    let admin = match owner(&id, &settings, &request, StatusCode::NOT_FOUND).await {
        Ok(admin) => admin,
        Err(response) => return Ok(response),
    };
    let count = db::query!(
        r#"UPDATE photo SET status = 'PENDING', native_ready_at = timezone('UTC',now()),
        native_claim = NULL, native_lease_until = NULL, attempts = 0, "lastError" = NULL
        WHERE "eventId" = {id} AND status = 'FAILED'"#
    )
    .update()
    .await?;
    Ok(admin.respond(Json(json!({ "success": true, "requeued": count }))))
}

pub async fn download(
    Params((event, photo)): Params<(String, String)>,
    settings: Section<Pixshar>,
    request: Request,
) -> laravel::Result<Response> {
    if let Err(response) = owner(&event, &settings, &request, StatusCode::FORBIDDEN).await {
        return Ok(response);
    }
    limited_download(&event, &photo, false, &request).await
}

pub async fn guest_download(
    Params((slug, photo)): Params<(String, String)>,
    settings: Section<Pixshar>,
    request: Request,
) -> laravel::Result<Response> {
    let event = match guest_session(&slug, &settings, &request).await {
        Ok(event) => event,
        Err(response) => return Ok(response),
    };
    limited_download(&event.id, &photo, true, &request).await
}

async fn limited_download(event: &str, photo: &str, guest: bool, request: &Request) -> laravel::Result<Response> {
    let key = format!("photo-download:{guest}:{event}:{}", request.ip());
    if rate_limit::attempt(&key, Limit::per_minute(60)).await?.is_err() {
        return Ok(error(
            StatusCode::TOO_MANY_REQUESTS,
            "Too many requests. Please try again later.",
        ));
    }
    original(event, photo, guest).await
}

async fn original(event: &str, photo: &str, guest: bool) -> laravel::Result<Response> {
    let row = db::query!(
        r#"SELECT "originalKey", "photographerName" FROM photo
      WHERE "eventId" = {event} AND id = {photo} AND (NOT {guest} OR status = 'PROCESSED')"#
    )
    .select_one()
    .await?;
    let Some(row) = row else {
        return Ok(error(StatusCode::NOT_FOUND, "Photo not found"));
    };
    let key: String = row.try_get("originalKey")?;
    if !key.starts_with(&format!("{event}/{photo}/")) {
        return Ok(error(StatusCode::NOT_FOUND, "Photo not found"));
    }
    let credit: Option<String> = row.try_get("photographerName")?;
    let name = safe_filename(credit.as_deref().filter(|name| !name.is_empty()).unwrap_or("photo"));
    let filename = format!("{name}-{}.jpg", safe_filename(photo));
    let media = laravel::resolve::<Media>().await?;
    let url = media.download_url(&key, Some(&filename)).await?;
    crate::ops::count(
        "pixshar_photo_downloads_total",
        "actor",
        if guest { "guest" } else { "admin" },
        1,
    );
    Ok(Response::new(Json(json!({ "url": url }))).with_header("cache-control", "private, no-store"))
}

pub(super) async fn published(event: &str) -> laravel::Result<Vec<Value>> {
    db::query!(
        r#"SELECT jsonb_build_object('id', id, 'photographerName', "photographerName",
        'thumbKey', "thumbKey", 'displayKey', "displayKey", 'placeholderDataUrl', "placeholderDataUrl") AS payload
        FROM photo WHERE "eventId" = {event} AND status = 'PROCESSED' ORDER BY "createdAt", id"#
    )
    .select()
    .await?
    .into_iter()
    .map(|row| row.try_get("payload"))
    .collect()
}

fn valid_selection(ids: &[String]) -> bool {
    !ids.is_empty() && ids.iter().all(|id| !id.is_empty() && id.len() <= 64)
}
