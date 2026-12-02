use std::{collections::HashSet, time::Duration};

use laravel::config::Section;
use laravel::http::sse::{Event, EventStream};
use laravel::prelude::*;
use serde_json::{Value, json};
use tokio::sync::Semaphore;

use super::{error, events::owner, gallery_access::guest_session, photo_admin, uploads};
use crate::{archives, config::pixshar::Pixshar, media::Media};

static STREAMS: Semaphore = Semaphore::const_new(128);
const HEARTBEAT_TICKS: u16 = 15;
const MAX_TICKS: u16 = 300;

pub(super) enum Audience {
    Admin(String),
    Guest { id: String, slug: String },
}

impl Audience {
    pub fn id(&self) -> &str {
        match self {
            Self::Admin(id) | Self::Guest { id, .. } => id,
        }
    }

    async fn authorized(&self, settings: &Pixshar, request: &Request) -> bool {
        match self {
            Self::Admin(id) => owner(id, settings, request, StatusCode::FORBIDDEN).await.is_ok(),
            Self::Guest { slug, .. } => guest_session(slug, settings, request).await.is_ok(),
        }
    }
}

pub async fn photos(
    Params(id): Params<String>,
    settings: Section<Pixshar>,
    request: Request,
) -> laravel::Result<Response> {
    if let Err(response) = owner(&id, &settings, &request, StatusCode::FORBIDDEN).await {
        return Ok(response);
    }
    photo_stream(Audience::Admin(id), settings, request).await
}

pub async fn guest_photos(
    Params(slug): Params<String>,
    settings: Section<Pixshar>,
    request: Request,
) -> laravel::Result<Response> {
    let event = match guest_session(&slug, &settings, &request).await {
        Ok(event) => event,
        Err(response) => return Ok(response),
    };
    photo_stream(Audience::Guest { id: event.id, slug }, settings, request).await
}

async fn photo_stream(audience: Audience, settings: Section<Pixshar>, request: Request) -> laravel::Result<Response> {
    let Ok(permit) = STREAMS.try_acquire() else {
        return Ok(error(StatusCode::SERVICE_UNAVAILABLE, "Too many active streams"));
    };
    let media = laravel::resolve::<Media>().await?;
    let id = audience.id();
    let mut seen: HashSet<_> = photo_admin::published(id)
        .await?
        .into_iter()
        .filter_map(|photo| photo["id"].as_str().map(str::to_owned))
        .collect();
    let stream = EventStream::channel(async move |sender| {
        let _permit = permit;
        let id = audience.id();
        let mut previous = Value::Null;
        for tick in 0..MAX_TICKS {
            if tick % HEARTBEAT_TICKS == 0 {
                if !audience.authorized(&settings, &request).await {
                    break;
                }
                sender.send(Event::new("keep-alive", "ping")).await?;
            }
            if matches!(audience, Audience::Admin(_)) {
                let counts = uploads::counts(id).await?;
                if counts != previous {
                    sender.send(Event::new("photo-status", Json(counts.clone()))).await?;
                    previous = counts;
                }
            }
            for mut photo in photo_admin::published(id).await? {
                let Some(photo_id) = photo["id"].as_str() else {
                    continue;
                };
                if !seen.insert(photo_id.to_owned()) {
                    continue;
                }
                for (key, url) in [("thumbKey", "thumbUrl"), ("displayKey", "displayUrl")] {
                    let key = photo[key].as_str().or_abort(500)?;
                    photo[url] = json!(media.download_url(key, None).await?);
                }
                if let Some(item) = photo.as_object_mut() {
                    item.remove("thumbKey");
                    item.remove("displayKey");
                }
                sender.send(Event::new("photo-new", Json(photo))).await?;
            }
            tokio::time::sleep(Duration::from_secs(1)).await;
        }
        Ok(())
    });
    Ok(Response::new(stream.without_end_event()).with_header("cache-control", "no-store"))
}

pub(super) async fn download_stream(
    audience: Audience,
    quality: &'static str,
    settings: Section<Pixshar>,
    request: Request,
) -> laravel::Result<Response> {
    let Ok(permit) = STREAMS.try_acquire() else {
        return Ok(error(StatusCode::SERVICE_UNAVAILABLE, "Too many active streams"));
    };
    let media = laravel::resolve::<Media>().await?;
    let stream = EventStream::channel(async move |sender| {
        let _permit = permit;
        let id = audience.id();
        let mut previous = Value::Null;
        for tick in 0..MAX_TICKS {
            if tick % HEARTBEAT_TICKS == 0 {
                if !audience.authorized(&settings, &request).await {
                    break;
                }
                sender.send(Event::new("keep-alive", "ping")).await?;
            }
            let update = match &audience {
                Audience::Admin(_) => archives::status(id, quality).await?,
                Audience::Guest { .. } => json!([
                    archives::status(id, "DISPLAY").await?,
                    archives::status(id, "ORIGINAL").await?,
                ]),
            };
            if update != previous {
                let data = match &audience {
                    Audience::Admin(_) => update.clone(),
                    Audience::Guest { slug, .. } => archives::guest_payload(id, slug, &media).await?,
                };
                sender.send(Event::new("download-status", Json(data))).await?;
                previous = update;
            }
            tokio::time::sleep(Duration::from_secs(1)).await;
        }
        Ok(())
    });
    Ok(Response::new(stream.without_end_event()).with_header("cache-control", "no-store"))
}
