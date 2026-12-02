use laravel::config::Section;
use laravel::db;
use laravel::http::sse::{Event, EventStream};
use laravel::prelude::*;
use laravel::stream::{self, StreamExt as _};
use serde_json::{Value, json};
use tokio::sync::Semaphore;

use super::{admin_auth::admin_session, error};
use crate::{config::pixshar::Pixshar, media::Media, photo_jobs};

static BACKFILL: Semaphore = Semaphore::const_new(1);

pub async fn status(settings: Section<Pixshar>, request: Request) -> laravel::Result<Response> {
    let admin = match admin_session(&settings, &request).await {
        Ok(admin) => admin,
        Err(response) => return Ok(response),
    };
    let counts = db::query!(
        r#"
        SELECT jsonb_build_object('total', count(*), 'missing', count(*) FILTER (WHERE "placeholderDataUrl" IS NULL))
        FROM photo WHERE status = 'PROCESSED'
        "#
    )
    .scalar::<Value>()
    .await?
    .or_abort(500)?;
    Ok(admin.respond(Json(counts)))
}

#[derive(db::FromRow)]
struct Photo {
    id: String,
    thumb: String,
    event_id: String,
}

pub async fn start(settings: Section<Pixshar>, request: Request) -> laravel::Result<Response> {
    let admin = match admin_session(&settings, &request).await {
        Ok(admin) => admin,
        Err(response) => return Ok(response),
    };
    let Ok(permit) = BACKFILL.try_acquire() else {
        return Ok(error(StatusCode::CONFLICT, "Backfill already running"));
    };
    let media = laravel::resolve::<Media>().await?;
    let count = db::query!(
        r#"
        SELECT count(*) FROM photo WHERE status = 'PROCESSED' AND "placeholderDataUrl" IS NULL AND "thumbKey" <> ''
    "#
    )
    .scalar::<i64>()
    .await?
    .unwrap_or(0);
    let stream = EventStream::channel(async move |sender| {
        let _permit = permit;
        let mut processed = 0;
        let mut after = String::new();
        sender
            .send(Event::message(Json(json!({ "total": count, "processed": processed }))))
            .await?;
        while processed < count {
            let photos: Vec<Photo> = db::query!(
                r#"
                SELECT id, "thumbKey" AS thumb, "eventId" AS event_id FROM photo WHERE status = 'PROCESSED'
                    AND "placeholderDataUrl" IS NULL AND "thumbKey" <> '' AND id > {after}
                ORDER BY id LIMIT 10"#
            )
            .select_as()
            .await?;
            let Some(last) = photos.last() else {
                break;
            };
            after.clone_from(&last.id);
            processed += photos.len() as i64;
            let mut work = stream::iter(photos.into_iter().map(|photo| {
                let media = &media;
                async move {
                    if let Err(err) = generate(media, photo).await {
                        tracing::warn!(%err, "Pixshar backfill skipped an image");
                    }
                }
            }))
            .buffer_unordered(4);
            while work.next().await.is_some() {}
            sender
                .send(Event::message(Json(json!({ "total": count, "processed": processed }))))
                .await?;
        }
        sender
            .send(Event::message(Json(
                json!({ "total": count, "processed": processed, "done": true }),
            )))
            .await?;
        Ok(())
    });
    Ok(admin.respond(stream.without_end_event()))
}

async fn generate(media: &Media, Photo { id, thumb, event_id }: Photo) -> laravel::Result<()> {
    if !thumb.starts_with(&format!("{event_id}/{id}/")) {
        return Err(laravel::Error::msg("Thumbnail does not belong to photo"));
    }
    let bytes = media.read(&thumb, 4 * 1024 * 1024).await?;
    let value = tokio::task::spawn_blocking(move || photo_jobs::placeholder(&photo_jobs::decode_image(&bytes)?))
        .await
        .map_err(|_| laravel::Error::msg("Placeholder task failed"))??;
    db::query!(
        r#"UPDATE photo SET "placeholderDataUrl" = {value} WHERE id = {id}
       AND "thumbKey" = {thumb} AND "placeholderDataUrl" IS NULL"#
    )
    .update()
    .await?;
    Ok(())
}
