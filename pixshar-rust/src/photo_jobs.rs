use std::io::ErrorKind;
use std::{io::Cursor, path::Path};

use base64::{Engine as _, engine::general_purpose::STANDARD};
use image::{DynamicImage, ImageDecoder, ImageFormat, ImageReader, Limits, codecs::jpeg::JpegEncoder};
use laravel::db;
use serde::Deserialize;
use sha2::{Digest, Sha256};

use crate::archives;
use crate::config::pixshar::Pixshar;
use crate::gallery_password::random_bytes;
use crate::media::{MAX_PHOTO_BYTES, Media};

#[derive(Deserialize)]
struct Claim {
    id: String,
    #[serde(rename = "eventId")]
    event_id: String,
    #[serde(rename = "originalKey")]
    original_key: String,
    #[serde(rename = "fileHash")]
    file_hash: Option<String>,
    native_upload_key: Option<String>,
    native_expected_size: Option<i32>,
    attempts: i32,
}

struct Variants {
    display: Vec<u8>,
    thumb: Vec<u8>,
    placeholder: String,
}

pub async fn process_one(settings: &Pixshar, media: &Media) -> laravel::Result<bool> {
    let claim = hex::encode(random_bytes::<12>()?);
    let attempts = settings.processing_attempts.clamp(1, 20);
    db::query!(
        r#"
        UPDATE photo SET status = 'FAILED', "lastError" = 'Processing lease expired', native_claim = NULL
        WHERE status = 'PROCESSING' AND native_lease_until < timezone('UTC', now()) AND attempts >= {attempts}
        "#
    )
    .update()
    .await?;
    let payload = db::query!(
        r#"
        WITH next AS (SELECT id FROM photo
            WHERE (status = 'PENDING' AND native_ready_at <= timezone('UTC', now()))
              OR (status = 'PROCESSING' AND native_lease_until < timezone('UTC', now()) AND attempts < {attempts})
            ORDER BY native_ready_at, id FOR UPDATE SKIP LOCKED LIMIT 1)
        UPDATE photo p SET status = 'PROCESSING', attempts = attempts + 1, native_claim = {claim},
            native_lease_until = timezone('UTC', now()) + interval '5 minutes', "updatedAt" = timezone('UTC', now())
        FROM next WHERE p.id = next.id RETURNING to_jsonb(p)
        "#
    )
    .scalar::<serde_json::Value>()
    .await?;
    let Some(payload) = payload else {
        return Ok(false);
    };
    let photo: Claim = serde_json::from_value(payload).map_err(|error| laravel::Error::msg(error.to_string()))?;
    let started = std::time::Instant::now();
    let attempt = tokio::time::timeout(
        std::time::Duration::from_secs(240),
        process(&photo, &claim, settings, media),
    )
    .await
    .unwrap_or_else(|_| Err(laravel::Error::msg("Photo processing timed out")));
    crate::ops::record_worker("photo", attempt.is_ok(), started.elapsed());
    if let Err(failure) = attempt {
        let terminal = photo.attempts >= attempts || matches!(failure.status().as_u16(), 413 | 422);
        let status = if terminal { "FAILED" } else { "PENDING" };
        let details = if terminal {
            "Invalid, oversized, or unavailable original"
        } else {
            "Temporary image processing failure"
        };
        let id = &photo.id;
        let delay = 5 * (1_i32 << photo.attempts.clamp(0, 6));
        tracing::warn!(photo_id = %id, %failure, terminal, "Pixshar photo processing failed");
        db::query!(r#"
            UPDATE photo SET status = {status}, "lastError" = {details}, native_claim = NULL,
                native_ready_at = timezone('UTC', now()) + make_interval(secs => {delay}), "updatedAt" = timezone('UTC', now())
            WHERE id = {id} AND native_claim = {claim}
            "#).update().await?;
    }
    Ok(true)
}

async fn process(photo: &Claim, claim: &str, settings: &Pixshar, media: &Media) -> laravel::Result<()> {
    let id = &photo.id;
    let event = &photo.event_id;
    let prefix = format!("{event}/{id}/");
    let source = photo.native_upload_key.as_deref().unwrap_or(&photo.original_key);
    if !source.starts_with(&prefix) || !photo.original_key.starts_with(&prefix) {
        return Err(laravel::abort_with(422, "Invalid original object scope"));
    }
    let bytes = media.read(source, MAX_PHOTO_BYTES as usize).await?;
    if photo
        .native_expected_size
        .is_some_and(|size| size as usize != bytes.len())
    {
        return Err(laravel::abort_with(422, "Original size differs from initialization"));
    }
    let hash = hex::encode(Sha256::digest(&bytes));
    if photo.file_hash.as_ref().is_some_and(|claimed| claimed != &hash) {
        return Err(laravel::abort_with(422, "Original digest differs from initialization"));
    }
    let (bytes, variants) = tokio::task::spawn_blocking(move || {
        let image = decode_image(&bytes)?;
        let display = jpeg(&image.thumbnail(1920, 1920), 85)?;
        let thumb = jpeg(&image.thumbnail(400, 400), 80)?;
        let placeholder = placeholder(&image)?;
        Ok::<_, laravel::Error>((
            bytes,
            Variants {
                display,
                thumb,
                placeholder,
            },
        ))
    })
    .await
    .map_err(|_| laravel::Error::msg("Image decoder task failed"))??;
    let display = format!("{event}/{id}/display-{claim}.jpg");
    let thumb = format!("{event}/{id}/thumb-{claim}.jpg");
    let size =
        i32::try_from(bytes.len() + variants.display.len() + variants.thumb.len()).map_err(|_| laravel::abort(413))?;

    for key in [&display, &thumb] {
        register_cleanup(key, 360).await?;
    }
    if photo.native_upload_key.is_some() {
        let mime = original_content_type(&photo.original_key)
            .or_else(|| detected_content_type(&bytes))
            .ok_or_else(|| laravel::abort(422))?;
        media.put(&photo.original_key, mime, bytes).await?;
    }
    media.put(&display, "image/jpeg", variants.display).await?;
    media.put(&thumb, "image/jpeg", variants.thumb).await?;

    db::transaction(async |tx| {
        let exists = db::query!(tx, "SELECT true FROM event WHERE id = {event} FOR UPDATE")
            .scalar::<bool>()
            .await?
            .unwrap_or(false);
        if !exists {
            return Ok(());
        }
        let placeholder = &variants.placeholder;
        let updated = db::query!(
            tx,
            r#"
            UPDATE photo SET "displayKey" = {display}, "thumbKey" = {thumb}, "sizeBytes" = {size},
                "placeholderDataUrl" = {placeholder}, status = 'PROCESSED', "lastError" = NULL,
                "fileHash" = {hash}, native_claim = NULL, native_ready_at = NULL, native_lease_until = NULL,
                "updatedAt" = timezone('UTC', now())
            WHERE id = {id} AND native_claim = {claim} AND native_lease_until > timezone('UTC', now())
            "#
        )
        .update()
        .await?;
        if updated == 0 {
            return Ok(());
        }
        for key in [&display, &thumb] {
            db::query!(
                tx,
                "DELETE FROM pixshar_object_cleanup WHERE key = {key} AND NOT prefix"
            )
            .delete()
            .await?;
        }
        if let Some(key) = &photo.native_upload_key {
            db::query!(
                tx,
                r#"INSERT INTO pixshar_object_cleanup (key, scheduled_at)
                VALUES ({key}, timezone('UTC', now()) + interval '16 minutes') ON CONFLICT DO NOTHING"#
            )
            .insert()
            .await?;
        }
        db::query!(
            tx,
            r#"UPDATE event SET "processedPhotoCount" = "processedPhotoCount" + 1 WHERE id = {event}"#
        )
        .update()
        .await?;
        archives::schedule(tx, event, settings).await
    })
    .await
}

/// Discover a completed direct PUT after the client disconnects before /complete.
pub async fn recover_uploads(media: &Media) -> laravel::Result<()> {
    let rows = db::query!(r#"
        WITH next AS (SELECT id FROM photo
            WHERE status = 'PENDING' AND native_ready_at IS NULL AND native_probe_at <= timezone('UTC', now())
            ORDER BY native_probe_at, id FOR UPDATE SKIP LOCKED LIMIT 16)
        UPDATE photo p SET native_probe_at = timezone('UTC', now()) +
          CASE WHEN p."createdAt" < timezone('UTC', now()) - interval '1 day' THEN interval '1 hour' ELSE interval '1 minute' END
        FROM next WHERE p.id = next.id
        RETURNING p.id, "eventId", COALESCE(native_upload_key, "originalKey") AS source, native_expected_size
        "#).update_returning_all().await?;
    for row in rows {
        let id: String = row.try_get("id")?;
        let event: String = row.try_get("eventId")?;
        let source: String = row.try_get("source")?;
        let expected: Option<i32> = row.try_get("native_expected_size")?;
        if !source.starts_with(&format!("{event}/{id}/")) {
            continue;
        }
        match media.size(&source).await {
            Ok(Some(size))
                if (1..=MAX_PHOTO_BYTES).contains(&size) && expected.is_none_or(|value| i64::from(value) == size) =>
            {
                db::query!(
                    r#"UPDATE photo SET native_ready_at = timezone('UTC', now())
                    WHERE id = {id} AND status = 'PENDING' AND native_ready_at IS NULL"#
                )
                .update()
                .await?;
            }
            Ok(_) => {}
            Err(error) => tracing::warn!(%error, "Pixshar could not check for a completed upload"),
        }
    }
    Ok(())
}

pub async fn register_cleanup(key: &str, seconds: i32) -> laravel::Result<()> {
    db::query!(
        r#"INSERT INTO pixshar_object_cleanup (key, scheduled_at)
        VALUES ({key}, timezone('UTC', now()) + make_interval(secs => {seconds})) ON CONFLICT DO NOTHING"#
    )
    .insert()
    .await?;
    Ok(())
}

pub async fn cleanup(media: &Media) -> laravel::Result<()> {
    let rows = db::query!("SELECT key, prefix FROM pixshar_object_cleanup WHERE scheduled_at <= timezone('UTC', now()) ORDER BY scheduled_at LIMIT 32").select().await?;
    for row in rows {
        let key: String = row.try_get("key")?;
        let prefix: bool = row.try_get("prefix")?;
        let outcome = if prefix {
            media.delete_prefix(&key).await
        } else {
            media.delete(&key).await
        };
        if let Err(err) = outcome {
            tracing::warn!(%err, "Pixshar S3 cleanup will retry");
            db::query!("UPDATE pixshar_object_cleanup SET scheduled_at = timezone('UTC', now()) + interval '1 minute' WHERE key = {key} AND prefix = {prefix}").update().await?;
        } else {
            db::query!("DELETE FROM pixshar_object_cleanup WHERE key = {key} AND prefix = {prefix}")
                .delete()
                .await?;
        }
    }
    Ok(())
}

pub fn placeholder(image: &DynamicImage) -> laravel::Result<String> {
    Ok(format!(
        "data:image/jpeg;base64,{}",
        STANDARD.encode(jpeg(&image.thumbnail(18, 18), 60)?)
    ))
}

pub fn decode_image(bytes: &[u8]) -> laravel::Result<DynamicImage> {
    if is_heif(bytes) {
        return decode_heif(bytes);
    }
    let format = image::guess_format(bytes).map_err(|_| laravel::abort_with(422, "Unsupported image"))?;
    if !matches!(format, ImageFormat::Jpeg | ImageFormat::Png | ImageFormat::WebP) {
        return Err(laravel::abort_with(422, "Unsupported image"));
    }
    let invalid = |_| laravel::abort_with(422, "Invalid image");
    let mut image = ImageReader::with_format(Cursor::new(bytes), format);
    let mut limits = Limits::default();
    limits.max_image_width = Some(16000);
    limits.max_image_height = Some(16000);
    limits.max_alloc = Some(224 * 1024 * 1024);
    image.limits(limits.clone());
    let mut decoder = image.into_decoder().map_err(invalid)?;
    let (width, height) = decoder.dimensions();
    if !valid_dimensions(width, height) {
        return Err(laravel::abort_with(422, "Image dimensions exceed limits"));
    }
    limits.reserve(decoder.total_bytes()).map_err(invalid)?;
    decoder.set_limits(limits).map_err(invalid)?;
    let orientation = decoder.orientation().map_err(invalid)?;
    let mut image = DynamicImage::from_decoder(decoder).map_err(invalid)?;
    image.apply_orientation(orientation);
    Ok(image)
}

fn valid_dimensions(width: u32, height: u32) -> bool {
    width > 0 && height > 0 && width <= 16000 && height <= 16000 && u64::from(width) * u64::from(height) <= 45_000_000
}

fn is_heif(bytes: &[u8]) -> bool {
    bytes.get(4..8) == Some(b"ftyp")
        && bytes
            .get(8..12)
            .is_some_and(|brand| matches!(brand, b"heic" | b"heix" | b"hevc" | b"hevx" | b"mif1" | b"msf1"))
}

fn original_content_type(key: &str) -> Option<&'static str> {
    match Path::new(key).extension()?.to_str()? {
        "jpeg" | "jpg" => Some("image/jpeg"),
        "png" => Some("image/png"),
        "webp" => Some("image/webp"),
        "heic" => Some("image/heic"),
        "heif" => Some("image/heif"),
        _ => None,
    }
}

fn detected_content_type(bytes: &[u8]) -> Option<&'static str> {
    if is_heif(bytes) {
        Some("image/heif")
    } else {
        image::guess_format(bytes).ok().map(|format| format.to_mime_type())
    }
}

fn decode_heif(bytes: &[u8]) -> laravel::Result<DynamicImage> {
    let dir = tempfile::tempdir().map_err(|error| laravel::Error::msg(error.to_string()))?;
    let source = dir.path().join("input.heic");
    let output = dir.path().join("output.jpg");
    std::fs::write(&source, bytes).map_err(|error| laravel::Error::msg(error.to_string()))?;

    let mut converter = if cfg!(target_os = "macos") {
        let metadata = dir.path().join("dimensions.txt");
        let mut probe = std::process::Command::new("/usr/bin/sips");
        probe.args(["-g", "pixelWidth", "-g", "pixelHeight"]).arg(&source);
        run_heif(&mut probe, Some(&metadata))?;
        let text = std::fs::read_to_string(metadata).map_err(heif_io)?;
        let dimension = |label: &str| {
            text.lines().find_map(|line| {
                line.trim()
                    .strip_prefix(label)
                    .and_then(|value| value.trim().parse::<u32>().ok())
            })
        };
        if !matches!((dimension("pixelWidth:"), dimension("pixelHeight:")), (Some(w), Some(h)) if valid_dimensions(w, h))
        {
            return Err(laravel::abort_with(422, "Invalid or oversized HEIF image"));
        }
        let mut command = std::process::Command::new("/usr/bin/sips");
        command
            .args(["-s", "format", "jpeg"])
            .arg(&source)
            .arg("--out")
            .arg(&output);
        command
    } else {
        let mut command = std::process::Command::new("heif-dec");
        command.env_remove("LIBHEIF_SECURITY_LIMITS").arg(&source).arg(&output);
        command
    };
    run_heif(&mut converter, None)?;
    use std::io::Read as _;
    let mut image = Vec::new();
    std::fs::File::open(output)
        .map_err(heif_io)?
        .take((MAX_PHOTO_BYTES + 1) as u64)
        .read_to_end(&mut image)
        .map_err(heif_io)?;
    if image.len() as i64 > MAX_PHOTO_BYTES || is_heif(&image) {
        return Err(laravel::abort_with(422, "Invalid HEIF conversion output"));
    }
    decode_image(&image)
}

fn run_heif(command: &mut std::process::Command, capture: Option<&Path>) -> laravel::Result<()> {
    use std::process::Stdio;
    use std::time::{Duration, Instant};

    let stdout = match capture {
        Some(file) => Stdio::from(std::fs::File::create(file).map_err(heif_io)?),
        None => Stdio::null(),
    };
    let mut child = command
        .stdin(Stdio::null())
        .stdout(stdout)
        .stderr(Stdio::null())
        .spawn()
        .map_err(|error| {
            if error.kind() == ErrorKind::NotFound {
                laravel::Error::msg("Install the HEIF decoder")
            } else {
                heif_io(error)
            }
        })?;
    let limit = Instant::now() + Duration::from_secs(25);
    loop {
        if let Some(status) = child.try_wait().map_err(heif_io)? {
            return if status.success() {
                Ok(())
            } else {
                Err(laravel::abort_with(422, "Invalid HEIF image"))
            };
        }
        if Instant::now() >= limit {
            let _ = child.kill();
            let _ = child.wait();
            return Err(laravel::abort_with(422, "HEIF decoder exceeded its time limit"));
        }
        std::thread::sleep(Duration::from_millis(25));
    }
}

fn heif_io(error: std::io::Error) -> laravel::Error {
    laravel::Error::msg(error.to_string())
}

fn jpeg(image: &DynamicImage, quality: u8) -> laravel::Result<Vec<u8>> {
    let mut encoded = Vec::new();
    JpegEncoder::new_with_quality(&mut encoded, quality)
        .encode_image(image)
        .map_err(|_| laravel::abort_with(422, "Image encoding failed"))?;
    Ok(encoded)
}
