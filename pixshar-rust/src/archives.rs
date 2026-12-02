use std::{
    collections::{HashMap, HashSet},
    fs::File,
    io::Write as _,
    path::Path,
};

use laravel::db::{self, AnyTransaction};
use laravel::prelude::*;
use serde::Deserialize;
use serde_json::{Value, json};
use sha1::{Digest, Sha1};
use zip::{CompressionMethod, ZipWriter, write::SimpleFileOptions};

use crate::config::pixshar::Pixshar;
use crate::gallery_password::random_bytes;
use crate::media::{MAX_PHOTO_BYTES, Media, safe_filename};
use crate::photo_jobs::register_cleanup;

pub const QUALITIES: [&str; 2] = ["DISPLAY", "ORIGINAL"];

pub async fn schedule(tx: &mut AnyTransaction<'_>, event_id: &str, settings: &Pixshar) -> laravel::Result<()> {
    for quality in QUALITIES {
        let job = hex::encode(random_bytes::<16>()?);
        let debounce = settings.debounce_seconds.clamp(1, 3600) as i32;
        let ceiling = settings.debounce_ceiling.clamp(i64::from(debounce), 7200) as i32;
        db::query!(tx, r#"
          INSERT INTO download_job (id, "eventId", quality, status, "debounceUntil", "debounceStartedAt", "createdAt", "updatedAt")
          VALUES ({job}, {event_id}, {quality}::text::"ArchiveQuality", 'DEBOUNCING',
                   timezone('UTC', now()) + make_interval(secs => {debounce}),
                   timezone('UTC', now()), timezone('UTC', now()), timezone('UTC', now()))
          ON CONFLICT ("eventId", quality) DO UPDATE SET
            status = CASE WHEN download_job.status = 'BUILDING' THEN 'BUILDING'::"DownloadJobStatus"
                ELSE 'DEBOUNCING'::"DownloadJobStatus" END,
            native_revision = download_job.native_revision + 1,
            "debounceStartedAt" = CASE WHEN download_job.status = 'DEBOUNCING'
                THEN COALESCE(download_job."debounceStartedAt", timezone('UTC', now()))
                ELSE timezone('UTC', now()) END,
            "debounceUntil" = LEAST(EXCLUDED."debounceUntil",
              (CASE WHEN download_job.status = 'DEBOUNCING'
                THEN COALESCE(download_job."debounceStartedAt", timezone('UTC', now()))
                ELSE timezone('UTC', now()) END) + make_interval(secs => {ceiling})),
            "failureReason" = NULL, "updatedAt" = timezone('UTC', now())
          "#).insert().await?;
    }
    Ok(())
}

#[derive(Deserialize)]
struct Build {
    id: String,
    #[serde(rename = "eventId")]
    event_id: String,
    quality: String,
    native_revision: i64,
    native_last_index: i32,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Part {
    id: String,
    part_index: i32,
    key: String,
    size_bytes: i64,
    photo_count: i32,
    status: String,
    generation: i32,
    membership_sig: String,
    #[serde(default)]
    members: Vec<String>,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Photo {
    id: String,
    original_key: String,
    display_key: String,
    photographer_name: Option<String>,
}

impl Photo {
    fn source(&self, quality: &str) -> &str {
        if quality == "DISPLAY" {
            &self.display_key
        } else {
            &self.original_key
        }
    }

    fn filename(&self, slug: &str) -> String {
        let name = safe_filename(
            self.photographer_name
                .as_deref()
                .filter(|name| !name.is_empty())
                .unwrap_or("unknown"),
        )
        .to_lowercase();
        format!("{slug}/{name}/{}.jpg", safe_filename(&self.id))
    }
}

struct Plan<'a> {
    index: i32,
    existing: Option<&'a Part>,
    members: Vec<&'a Photo>,
}

pub async fn process_one(settings: &Pixshar, media: &Media) -> laravel::Result<bool> {
    let claim = hex::encode(random_bytes::<12>()?);
    let next = db::query!(
        r#"
        WITH next AS (SELECT id FROM download_job
            WHERE status = 'QUEUED'
                OR (status = 'DEBOUNCING' AND "debounceUntil" <= timezone('UTC', now()))
                OR (status = 'BUILDING' AND native_lease_until <= timezone('UTC', now()))
            ORDER BY COALESCE("queuedAt", "debounceUntil", "createdAt"), id FOR UPDATE SKIP LOCKED LIMIT 1)
        UPDATE download_job j SET status = 'BUILDING', native_claim = {claim},
            native_lease_until = timezone('UTC', now()) + interval '10 minutes',
            "updatedAt" = timezone('UTC', now()), "uploadProgress" = 0, "processedPhotos" = 0
        FROM next WHERE j.id = next.id RETURNING to_jsonb(j)
        "#
    )
    .scalar::<Value>()
    .await?;
    let Some(next) = next else {
        return Ok(false);
    };
    let job: Build = deserialize(next)?;
    let started = std::time::Instant::now();
    let result = tokio::time::timeout(
        std::time::Duration::from_secs(540),
        reconcile(&job, &claim, settings, media),
    )
    .await
    .unwrap_or_else(|_| Err(laravel::Error::msg("Archive build timed out")));
    crate::ops::record_worker("archive", result.is_ok(), started.elapsed());
    if let Err(failure) = result {
        let id = &job.id;
        let revision = job.native_revision;
        tracing::warn!(job_id = %id, %failure, "Pixshar archive build failed");
        db::query!(
            r#"
            UPDATE download_job SET status = CASE WHEN native_revision = {revision}
                THEN 'FAILED'::"DownloadJobStatus" ELSE 'QUEUED'::"DownloadJobStatus" END,
                native_claim = NULL, native_lease_until = NULL, "failureReason" = 'Archive build failed',
                "updatedAt" = timezone('UTC', now())
            WHERE id = {id} AND native_claim = {claim}
            "#
        )
        .update()
        .await?;
    }
    Ok(true)
}

async fn reconcile(job: &Build, claim: &str, settings: &Pixshar, media: &Media) -> laravel::Result<()> {
    let event_id = &job.event_id;
    let id = &job.id;
    let slug = db::query!("SELECT slug FROM event WHERE id = {event_id}")
        .scalar::<String>()
        .await?
        .or_abort(404)?;
    let rows = db::query!(
        r#"
        SELECT jsonb_build_object('id', id, 'originalKey', "originalKey", 'displayKey', "displayKey",
            'photographerName', "photographerName") AS payload
        FROM photo WHERE "eventId" = {event_id} AND status = 'PROCESSED' ORDER BY "createdAt", id
        "#
    )
    .select()
    .await?;
    let photos: Vec<Photo> = rows
        .into_iter()
        .map(|row| deserialize(row.try_get("payload")?))
        .collect::<laravel::Result<_>>()?;
    let parts = load_parts(id).await?;
    let prefix = format!("{event_id}/");
    let quality = &job.quality;
    let max = settings.part_bytes.clamp(1, 4_294_967_296);
    let max = max - (max / 10).min(4 * 1024 * 1024);
    let mut plans = Vec::new();
    let mut assigned = HashSet::new();
    let lookup: HashMap<_, _> = photos.iter().map(|photo| (&photo.id, photo)).collect();
    for part in &parts {
        let members: Vec<_> = part.members.iter().filter_map(|id| lookup.get(id).copied()).collect();
        assigned.extend(members.iter().map(|photo| &photo.id));
        if part.status != "READY" || members.len() != part.members.len() || part.key.is_empty() {
            plans.push(Plan {
                index: part.part_index,
                existing: Some(part),
                members,
            });
        }
    }

    let mut index = job
        .native_last_index
        .max(parts.last().map_or(0, |part| part.part_index));
    let mut size = 0;
    let mut pending = Vec::new();
    for photo in photos.iter().filter(|photo| !assigned.contains(&photo.id)) {
        let key = photo.source(quality);
        if !key.starts_with(&format!("{prefix}{}/", photo.id)) {
            return Err(laravel::Error::msg("Invalid archive object scope"));
        }
        let length = media.size(key).await?.or_abort(404)?;
        let bytes = u64::try_from(length).map_err(|_| laravel::Error::msg("Invalid archive size"))?
            + 512
            + 2 * photo.filename(&slug).len() as u64;
        if !pending.is_empty() && size + bytes > max {
            index += 1;
            plans.push(Plan {
                index,
                existing: None,
                members: std::mem::take(&mut pending),
            });
            size = 0;
        }
        pending.push(photo);
        size += bytes;
    }
    if !pending.is_empty() {
        index += 1;
        plans.push(Plan {
            index,
            existing: None,
            members: pending,
        });
    }

    let photo_count = i32::try_from(photos.len()).unwrap_or(i32::MAX);
    let mut planned_done = 0;
    let planned: usize = plans.iter().map(|part| part.members.len()).sum();
    db::query!(r#"UPDATE download_job SET "photoCount" = {photo_count} WHERE id = {id} AND native_claim = {claim}"#)
        .update()
        .await?;
    for plan in plans {
        if !lease_valid(job, claim).await? {
            break;
        }
        let next = publish_part(job, claim, &slug, &prefix, &plan, media).await?;
        if !next {
            break;
        }
        planned_done += plan.members.len();
        let done = i32::try_from(planned_done).unwrap_or(i32::MAX);
        let progress = (100 * planned_done / planned.max(1)) as i32;
        db::query!(r#"
            UPDATE download_job SET "processedPhotos" = {done}, "uploadProgress" = {progress}, "updatedAt" = timezone('UTC', now())
            WHERE id = {id} AND native_claim = {claim}
            "#).update().await?;
    }

    let revision = job.native_revision;
    db::query!(r#"
        UPDATE download_job SET status = CASE WHEN native_revision = {revision}
            THEN 'READY'::"DownloadJobStatus" ELSE 'DEBOUNCING'::"DownloadJobStatus" END,
            "partCount" = (SELECT count(*) FROM download_archive_part WHERE "jobId" = {id} AND key <> ''),
            "totalSizeBytes" = (SELECT COALESCE(sum("sizeBytes"),0) FROM download_archive_part WHERE "jobId" = {id} AND key <> ''),
            "uploadProgress" = CASE WHEN native_revision = {revision} THEN 100 ELSE 0 END,
            "processedPhotos" = CASE WHEN native_revision = {revision} THEN {photo_count} ELSE 0 END,
            "heartbeatAt" = timezone('UTC', now()), "updatedAt" = timezone('UTC', now()),
            native_claim = NULL, native_lease_until = NULL
        WHERE id = {id} AND native_claim = {claim} AND native_lease_until > timezone('UTC', now())
        "#).update().await?;
    Ok(())
}

async fn lease_valid(job: &Build, claim: &str) -> laravel::Result<bool> {
    let id = &job.id;
    let revision = job.native_revision;
    Ok(db::query!(
        r#"SELECT true FROM download_job
        WHERE id = {id} AND native_claim = {claim} AND native_revision = {revision}
          AND native_lease_until > timezone('UTC', now())"#
    )
    .scalar::<bool>()
    .await?
    .unwrap_or(false))
}

async fn publish_part(
    job: &Build,
    claim: &str,
    slug: &str,
    prefix: &str,
    plan: &Plan<'_>,
    media: &Media,
) -> laravel::Result<bool> {
    let id = &job.id;
    let revision = job.native_revision;
    let part_id = match plan.existing {
        Some(part) => part.id.clone(),
        None => hex::encode(random_bytes::<16>()?),
    };
    let index = plan.index;
    let mut ids: Vec<_> = plan.members.iter().map(|photo| photo.id.as_str()).collect();
    ids.sort_unstable();
    let membership = hex::encode(Sha1::digest(ids.join(",")));
    let count = i32::try_from(ids.len()).unwrap_or(i32::MAX);
    let generation = plan.existing.map_or(1, |part| part.generation.saturating_add(1));
    let key = format!("{prefix}archive/{}-part-{index}-g{generation}-{claim}.zip", job.quality);
    let size = if count == 0 {
        0
    } else {
        let spool = tempfile::NamedTempFile::new().map_err(zip_error)?;
        let size = write_zip(spool.path(), &plan.members, &job.quality, slug, prefix, media).await?;
        register_cleanup(&key, 660).await?;
        media.put_file(&key, spool.path()).await?;
        size
    };
    let published = db::transaction(async |tx| {
        let allowed = db::query!(
            tx,
            r#"SELECT true FROM download_job WHERE id = {id}
            AND native_claim = {claim} AND native_revision = {revision}
            AND native_lease_until > timezone('UTC', now()) FOR UPDATE"#
        )
        .scalar::<bool>()
        .await?
        .unwrap_or(false);
        if !allowed {
            return Ok(false);
        }
        if let Some(part) = plan.existing.filter(|part| !part.key.is_empty()) {
            let previous = &part.key;
            db::query!(
                tx,
                "INSERT INTO pixshar_object_cleanup (key) VALUES ({previous}) ON CONFLICT DO NOTHING"
            )
            .insert()
            .await?;
        }
        if count == 0 {
            db::query!(tx, "DELETE FROM download_archive_part WHERE id = {part_id}")
                .delete()
                .await?;
            return Ok(true);
        }
        db::query!(
            tx,
            r#"
          INSERT INTO download_archive_part (id, "jobId", "partIndex", key, "sizeBytes", status, "membershipSig",
            generation, "photoCount", "createdAt", "updatedAt")
          VALUES ({part_id}, {id}, {index}, {key}, {size}, 'READY', {membership}, {generation}, {count},
                  timezone('UTC', now()), timezone('UTC', now()))
          ON CONFLICT ("jobId", "partIndex") DO UPDATE SET key = EXCLUDED.key, "sizeBytes" = EXCLUDED."sizeBytes",
              status = 'READY', "membershipSig" = EXCLUDED."membershipSig", generation = EXCLUDED.generation,
              "photoCount" = EXCLUDED."photoCount", "updatedAt" = EXCLUDED."updatedAt"
          "#
        )
        .insert()
        .await?;
        db::query!(
            tx,
            r#"DELETE FROM download_archive_part_entry WHERE "partId" = {part_id}"#
        )
        .delete()
        .await?;
        for &photo_id in &ids {
            let entry = hex::encode(random_bytes::<16>()?);
            db::query!(
                tx,
                r#"INSERT INTO download_archive_part_entry (id, "partId", "photoId")
                VALUES ({entry}, {part_id}, {photo_id})"#
            )
            .insert()
            .await?;
        }
        db::query!(
            tx,
            "DELETE FROM pixshar_object_cleanup WHERE key = {key} AND NOT prefix"
        )
        .delete()
        .await?;
        db::query!(
            tx,
            "UPDATE download_job SET native_last_index = GREATEST(native_last_index, {index}) WHERE id = {id}"
        )
        .update()
        .await?;
        Ok(true)
    })
    .await?;
    Ok(published)
}

async fn write_zip(
    path: &Path,
    photos: &[&Photo],
    quality: &str,
    slug: &str,
    prefix: &str,
    media: &Media,
) -> laravel::Result<i64> {
    let mut writer = ZipWriter::new(File::create(path).map_err(zip_error)?);
    let options = SimpleFileOptions::default().compression_method(CompressionMethod::Stored);
    let safe_slug = safe_filename(slug);
    let mut total = 0_usize;
    for photo in photos {
        let key = photo.source(quality);
        if !key.starts_with(&format!("{prefix}{}/", photo.id)) {
            return Err(laravel::Error::msg("Invalid archive object scope"));
        }
        writer
            .start_file(photo.filename(&safe_slug), options)
            .map_err(zip_error)?;
        let mut bytes = media.stream(key).await?;
        let mut file_bytes = 0_usize;
        while let Some(chunk) = bytes.try_next().await.map_err(zip_error)? {
            file_bytes += chunk.len();
            total += chunk.len();
            if file_bytes > MAX_PHOTO_BYTES as usize || total > 4_294_967_296_usize {
                return Err(laravel::Error::msg("Archive spool size limit exceeded"));
            }
            writer.write_all(&chunk).map_err(zip_error)?;
        }
    }
    let file = writer.finish().map_err(zip_error)?;
    let size = file.metadata().map_err(zip_error)?.len();
    i64::try_from(size).map_err(zip_error)
}

fn zip_error(error: impl std::fmt::Display) -> laravel::Error {
    laravel::Error::msg(format!("ZIP archive: {error}"))
}

async fn load_parts(id: &str) -> laravel::Result<Vec<Part>> {
    db::query!(r#"
       SELECT to_jsonb(p) || jsonb_build_object('members', COALESCE((
           SELECT jsonb_agg(e."photoId" ORDER BY e."photoId") FROM download_archive_part_entry e WHERE e."partId" = p.id), '[]'::jsonb)) AS part
       FROM download_archive_part p WHERE p."jobId" = {id} ORDER BY p."partIndex"
       "#).select().await?.into_iter().map(|row| deserialize(row.try_get("part")?)).collect()
}

fn deserialize<T: serde::de::DeserializeOwned>(value: Value) -> laravel::Result<T> {
    serde_json::from_value(value).map_err(|error| laravel::Error::msg(error.to_string()))
}

pub fn message(status: &str) -> &'static str {
    match status {
        "DEBOUNCING" => "Waiting for uploads to settle.",
        "QUEUED" => "Queued for building.",
        "BUILDING" => "Building archive…",
        "READY" => "Archive ready for download.",
        "FAILED" => "Archive build failed.",
        "CANCELLED" => "Archive build was cancelled.",
        _ => "No archive created yet.",
    }
}

pub async fn status(event: &str, quality: &str) -> laravel::Result<Value> {
    let item = db::query!(
        r#"
        SELECT jsonb_build_object('quality', quality, 'status', status, 'photoCount', "photoCount",
          'processedPhotos', "processedPhotos", 'uploadProgress', "uploadProgress", 'totalSizeBytes', "totalSizeBytes",
          'partCount', "partCount", 'debounceUntil', to_char("debounceUntil", 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'),
          'failureReason', "failureReason", 'updatedAt', to_char("updatedAt", 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'))
        FROM download_job WHERE "eventId" = {event} AND quality = {quality}::text::"ArchiveQuality"
        "#
    )
    .scalar::<Value>()
    .await?;
    let count = db::query!(r#"SELECT count(*) FROM photo WHERE "eventId" = {event} AND status = 'PROCESSED'"#)
        .scalar::<i64>()
        .await?
        .unwrap_or(0);
    let mut value = item.unwrap_or_else(|| {
        json!({
            "quality": quality, "status": "NONE", "photoCount": 0, "processedPhotos": 0, "uploadProgress": 0,
            "totalSizeBytes": null, "partCount": 0, "debounceUntil": null, "failureReason": null, "updatedAt": null,
        })
    });
    value["message"] = json!(message(value["status"].as_str().unwrap_or("NONE")));
    value["totalPhotos"] = json!(count);
    Ok(value)
}

pub async fn ensure_display(event: &str, settings: &Pixshar) -> laravel::Result<()> {
    let id = hex::encode(random_bytes::<16>()?);
    let debounce = settings.debounce_seconds.clamp(1, 3600) as i32;
    db::query!(r#"
        INSERT INTO download_job (id, "eventId", quality, status, "debounceUntil", "debounceStartedAt", "createdAt", "updatedAt")
        VALUES ({id}, {event}, 'DISPLAY', 'DEBOUNCING', timezone('UTC', now()) + make_interval(secs => {debounce}),
                timezone('UTC', now()), timezone('UTC', now()), timezone('UTC', now()))
        ON CONFLICT ("eventId", quality) DO NOTHING
        "#).insert().await?;
    Ok(())
}

pub async fn guest_payload(event: &str, slug: &str, media: &Media) -> laravel::Result<Value> {
    let display = variant_payload(event, slug, "DISPLAY", media).await?;
    let original = variant_payload(event, slug, "ORIGINAL", media).await?;
    let mut output = display.clone();
    output["defaultQuality"] = json!("DISPLAY");
    output["variants"] = json!({ "DISPLAY": display, "ORIGINAL": original });
    Ok(output)
}

async fn variant_payload(event: &str, slug: &str, quality: &str, media: &Media) -> laravel::Result<Value> {
    let Some(id) = db::query!(
        r#"SELECT id FROM download_job WHERE "eventId" = {event}
        AND quality = {quality}::text::"ArchiveQuality""#
    )
    .scalar::<String>()
    .await?
    else {
        return Ok(json!({ "status": "NONE", "parts": [], "partCount": 0, "photoCount": 0,
            "totalSizeBytes": 0, "building": false, "message": message("NONE") }));
    };
    let state = status(event, quality).await?;
    let job_status = state["status"].as_str().unwrap_or("NONE");
    let parts: Vec<_> = load_parts(&id)
        .await?
        .into_iter()
        .filter(|part| !part.key.is_empty())
        .collect();
    let building =
        matches!(job_status, "QUEUED" | "BUILDING" | "DEBOUNCING") || parts.iter().any(|part| part.status == "STALE");
    let status = if !parts.is_empty() {
        "READY"
    } else {
        match job_status {
            "FAILED" | "CANCELLED" => "FAILED",
            "DEBOUNCING" => "DEBOUNCING",
            "BUILDING" | "QUEUED" => "BUILDING",
            _ => "NONE",
        }
    };
    let msg = if status == "READY" && building {
        "Some parts are still being prepared."
    } else {
        message(status)
    };
    let total = parts.len();
    let base = if quality == "DISPLAY" {
        format!("{}-kompakt", safe_filename(slug))
    } else {
        safe_filename(slug)
    };
    let mut payload = Vec::with_capacity(total);
    let mut size = 0;
    let mut photo_count = 0;
    for part in parts {
        let index = part.part_index;
        let filename = if total == 1 {
            format!("{base}.zip")
        } else {
            format!("{base}-part-{index}-of-{total}.zip")
        };
        let url = media.download_url(&part.key, Some(&filename)).await?;
        size += part.size_bytes;
        photo_count += part.photo_count;
        payload.push(json!({ "index": index, "url": url, "sizeBytes": part.size_bytes,
            "photoCount": part.photo_count, "membershipSig": part.membership_sig, "rebuilding": part.status == "STALE" }));
    }
    Ok(
        json!({ "status": status, "parts": payload, "partCount": total, "photoCount": photo_count,
        "totalSizeBytes": size, "building": building, "message": msg, "debounceUntil": state["debounceUntil"],
        "processedPhotos": state["processedPhotos"], "uploadProgress": state["uploadProgress"] }),
    )
}

pub async fn queue_now(event: &str, quality: &str, rebuild: bool) -> laravel::Result<()> {
    db::transaction(async |tx| {
        let job = db::query!(
            tx,
            r#"UPDATE download_job SET status = 'QUEUED', "queuedAt" = timezone('UTC', now()),
            native_claim = NULL, native_lease_until = NULL, native_revision = native_revision + 1,
            "updatedAt" = timezone('UTC', now()), "failureReason" = NULL
            WHERE "eventId" = {event} AND quality = {quality}::text::"ArchiveQuality"
              AND ({rebuild} OR status IN ('DEBOUNCING','QUEUED','FAILED','CANCELLED'))
            RETURNING id"#
        )
        .scalar::<String>()
        .await?;
        if rebuild && let Some(id) = job {
            db::query!(
                tx,
                r#"UPDATE download_archive_part SET status = 'STALE' WHERE "jobId" = {id}"#
            )
            .update()
            .await?;
        }
        Ok(())
    })
    .await
}

pub async fn cancel(event: &str, quality: &str) -> laravel::Result<()> {
    db::query!(
        r#"UPDATE download_job SET status = 'CANCELLED', native_revision = native_revision + 1,
        native_claim = NULL, native_lease_until = NULL, "updatedAt" = timezone('UTC', now())
        WHERE "eventId" = {event} AND quality = {quality}::text::"ArchiveQuality"
          AND status IN ('DEBOUNCING','QUEUED','BUILDING')"#
    )
    .update()
    .await?;
    Ok(())
}
