use laravel::config::Section;
use laravel::prelude::*;
use laravel::rate_limit::{self, Limit};
use serde_json::json;

use super::{
    error,
    events::owner,
    gallery_access::guest_session,
    live::{Audience, download_stream},
};
use crate::{archives, config::pixshar::Pixshar, media::Media};

fn quality(request: &Request) -> &'static str {
    if request
        .uri()
        .query()
        .is_some_and(|query| query.split('&').any(|entry| entry == "quality=DISPLAY"))
    {
        "DISPLAY"
    } else {
        "ORIGINAL"
    }
}

pub async fn status(
    Params(id): Params<String>,
    settings: Section<Pixshar>,
    request: Request,
) -> laravel::Result<Response> {
    let admin = match owner(&id, &settings, &request, StatusCode::NOT_FOUND).await {
        Ok(admin) => admin,
        Err(response) => return Ok(response),
    };
    let key = format!("admin-download-status:{id}:{}", request.ip());
    if rate_limit::attempt(&key, Limit::per_minute(60)).await?.is_err() {
        return Ok(error(
            StatusCode::TOO_MANY_REQUESTS,
            "Too many requests. Please try again later.",
        ));
    }
    Ok(admin.respond(Json(archives::status(&id, quality(&request)).await?)))
}

pub async fn stream(
    Params(id): Params<String>,
    settings: Section<Pixshar>,
    request: Request,
) -> laravel::Result<Response> {
    if let Err(response) = owner(&id, &settings, &request, StatusCode::NOT_FOUND).await {
        return Ok(response);
    }
    download_stream(Audience::Admin(id), quality(&request), settings, request).await
}

pub async fn guest(
    Params(slug): Params<String>,
    settings: Section<Pixshar>,
    request: Request,
) -> laravel::Result<Response> {
    let event = match guest_session(&slug, &settings, &request).await {
        Ok(event) => event,
        Err(response) => return Ok(response),
    };
    let key = format!("guest-download:{slug}:{}", request.ip());
    if rate_limit::attempt(&key, Limit::per_minute(30)).await?.is_err() {
        return Ok(error(
            StatusCode::TOO_MANY_REQUESTS,
            "Too many requests. Please try again later.",
        ));
    }
    archives::ensure_display(&event.id, &settings).await?;
    let media = laravel::resolve::<Media>().await?;
    let payload = archives::guest_payload(&event.id, &slug, &media).await?;
    if payload["status"] == "READY" {
        crate::ops::count("pixshar_archive_downloads_total", "", "", 1);
    }
    Ok(Response::new(Json(payload)).with_header("cache-control", "private, no-store"))
}

pub async fn guest_stream(
    Params(slug): Params<String>,
    settings: Section<Pixshar>,
    request: Request,
) -> laravel::Result<Response> {
    let event = match guest_session(&slug, &settings, &request).await {
        Ok(event) => event,
        Err(response) => return Ok(response),
    };
    archives::ensure_display(&event.id, &settings).await?;
    download_stream(Audience::Guest { id: event.id, slug }, "DISPLAY", settings, request).await
}

pub async fn build_now(
    Params(id): Params<String>,
    settings: Section<Pixshar>,
    request: Request,
) -> laravel::Result<Response> {
    queue(&id, &settings, &request, false).await
}

pub async fn rebuild(
    Params(id): Params<String>,
    settings: Section<Pixshar>,
    request: Request,
) -> laravel::Result<Response> {
    queue(&id, &settings, &request, true).await
}

async fn queue(id: &str, settings: &Pixshar, request: &Request, all: bool) -> laravel::Result<Response> {
    let admin = match owner(id, settings, request, StatusCode::NOT_FOUND).await {
        Ok(admin) => admin,
        Err(response) => return Ok(response),
    };
    archives::queue_now(id, quality(request), all).await?;
    Ok(admin.respond(Json(json!({ "success": true }))))
}

pub async fn cancel(
    Params(id): Params<String>,
    settings: Section<Pixshar>,
    request: Request,
) -> laravel::Result<Response> {
    let admin = match owner(&id, &settings, &request, StatusCode::NOT_FOUND).await {
        Ok(admin) => admin,
        Err(response) => return Ok(response),
    };
    archives::cancel(&id, quality(&request)).await?;
    Ok(admin.respond(Json(json!({ "success": true }))))
}
