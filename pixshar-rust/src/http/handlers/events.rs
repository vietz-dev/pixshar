use laravel::axum::{body::Body, extract::Request as RawRequest};
use laravel::config::Section;
use laravel::db;
use laravel::prelude::*;
use laravel::rate_limit::{self, Limit};
use laravel::stream::{self, StreamExt as _, TryStreamExt as _};
use serde::Deserialize;
use serde_json::{Value, json};

use super::admin_auth::{AdminSession, admin_session};
use super::{error, validation::JsonFields};
use crate::config::pixshar::Pixshar;
use crate::gallery_password::{decrypt_password, encrypt_password, hash_password, random_bytes};
use crate::media::Media;

pub async fn index(settings: Section<Pixshar>, request: Request) -> laravel::Result<Response> {
    let admin = match admin_session(&settings, &request).await {
        Ok(admin) => admin,
        Err(response) => return Ok(response),
    };
    let key = format!("events-index:{}", request.ip());
    if rate_limit::attempt(&key, Limit::per_minute(60)).await?.is_err() {
        return Ok(error(
            StatusCode::TOO_MANY_REQUESTS,
            "Too many requests. Please try again later.",
        ));
    }

    let rows = db::query!(
        r#"
        SELECT to_jsonb(event) - 'passwordHash' || jsonb_build_object(
            'createdAt', to_char("createdAt", 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'),
            'updatedAt', to_char("updatedAt", 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'),
            '_count', jsonb_build_object('photos', (
                SELECT count(*) FROM photo WHERE "eventId" = event.id
            ))
        ) AS payload
        FROM event
        ORDER BY "createdAt" DESC
        "#
    )
    .select()
    .await?;
    let events = rows
        .iter()
        .map(|row| row.try_get::<Value>("payload"))
        .collect::<Result<Vec<_>, _>>()?;

    Ok(admin.respond(Json(events)))
}

pub async fn store(settings: Section<Pixshar>, request: RawRequest) -> laravel::Result<Response> {
    let (parts, body) = request.into_parts();
    let request = Request::from_http(RawRequest::from_parts(parts, Body::empty()));
    let admin = match admin_session(&settings, &request).await {
        Ok(admin) => admin,
        Err(response) => return Ok(response),
    };
    let mut fields = match JsonFields::from_request(&request, body).await {
        Ok(fields) => fields,
        Err(response) => return Ok(response),
    };
    let name = fields.string("name", 1, 200, false);
    let slug = fields.slug();
    let description = fields.string("description", 0, 1000, true);
    let password = fields.string("password", 1, 128, false);
    if let Err(response) = fields.finish() {
        return Ok(response);
    }
    let key = format!("events-store:{}", request.ip());
    if rate_limit::attempt(&key, Limit::per_minute(50)).await?.is_err() {
        return Ok(error(
            StatusCode::TOO_MANY_REQUESTS,
            "Too many requests. Please try again later.",
        ));
    }

    let Some(encryption_key) = settings.gallery_encryption_key.clone() else {
        return Ok(error(
            StatusCode::SERVICE_UNAVAILABLE,
            "Gallery password storage unavailable",
        ));
    };
    let id = format!("c{}", hex::encode(random_bytes::<12>()?));
    let description = (!description.is_empty()).then_some(description);
    let (hashed, encrypted) = tokio::task::spawn_blocking(move || {
        Ok::<_, laravel::Error>((hash_password(&password)?, encrypt_password(&password, &encryption_key)?))
    })
    .await
    .map_err(|_| laravel::Error::msg("Gallery password task failed"))??;
    let owner = admin.id.as_str();
    let now = laravel::now().timestamp().as_millisecond();
    let created = db::query!(
        r#"
        INSERT INTO event (
            id, slug, name, description, "passwordHash", password, status, "createdById", "createdAt", "updatedAt"
        )
        VALUES (
            {id}, {slug}, {name}, {description}, {hashed}, {encrypted}, 'READY', {owner},
            to_timestamp({now}::double precision / 1000) AT TIME ZONE 'UTC',
            to_timestamp({now}::double precision / 1000) AT TIME ZONE 'UTC'
        )
        ON CONFLICT (slug) DO NOTHING
        RETURNING to_jsonb(event) - 'passwordHash' || jsonb_build_object(
            'createdAt', to_char("createdAt", 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'),
            'updatedAt', to_char("updatedAt", 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"')
        ) AS payload
        "#
    )
    .scalar::<Value>()
    .await?;

    Ok(match created {
        Some(event) => admin.respond((StatusCode::CREATED, Json(event))),
        None => admin.respond(error(StatusCode::CONFLICT, "Slug already exists")),
    })
}

pub(super) async fn owner(
    id: &str,
    settings: &Pixshar,
    request: &Request,
    missing: StatusCode,
) -> Result<AdminSession, Response> {
    let admin = admin_session(settings, request).await?;
    let owner = db::query!(r#"SELECT "createdById" FROM event WHERE id = {id}"#)
        .scalar::<String>()
        .await
        .map_err(|err| {
            tracing::error!(%err, "Event ownership lookup failed");
            error(StatusCode::SERVICE_UNAVAILABLE, "Event storage unavailable")
        })?;
    match owner {
        Some(id) if id == admin.id => Ok(admin),
        None if missing == StatusCode::NOT_FOUND => Err(error(missing, "Event not found")),
        _ => Err(error(StatusCode::FORBIDDEN, "Forbidden")),
    }
}

pub async fn show(
    Params(id): Params<String>,
    settings: Section<Pixshar>,
    request: Request,
) -> laravel::Result<Response> {
    let admin = match owner(&id, &settings, &request, StatusCode::NOT_FOUND).await {
        Ok(admin) => admin,
        Err(response) => return Ok(response),
    };
    let key = format!("event-detail:{id}:{}", request.ip());
    if rate_limit::attempt(&key, Limit::per_minute(60)).await?.is_err() {
        return Ok(error(
            StatusCode::TOO_MANY_REQUESTS,
            "Too many requests. Please try again later.",
        ));
    }
    let mut event = db::query!(
        r#"
        SELECT to_jsonb(event) - 'passwordHash' || jsonb_build_object(
            'createdAt', to_char("createdAt", 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'),
            'updatedAt', to_char("updatedAt", 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'))
        FROM event WHERE id = {id}
        "#
    )
    .scalar::<Value>()
    .await?
    .or_abort(404)?;
    if let Some(password) = event["password"].as_str().filter(|password| !password.is_empty()) {
        event["password"] = json!(decrypt_password(password, settings.gallery_encryption_key.as_deref())?);
    }
    let photos = db::query!(r#"
        SELECT to_jsonb(photo) - ARRAY['native_ready_at','native_claim','native_lease_until','native_expected_size','native_upload_key','native_probe_at'] ||
          jsonb_build_object('createdAt', to_char("createdAt", 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'),
                             'updatedAt', to_char("updatedAt", 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"')) AS payload
        FROM photo WHERE "eventId" = {id} ORDER BY "createdAt" DESC, id
        "#).select().await?;
    let media = laravel::resolve::<Media>().await?;
    let photos: Vec<Value> = stream::iter(photos.into_iter().map(|row| {
        let media = &media;
        async move {
            let mut photo: Value = row.try_get("payload")?;
            for (key, url) in [("thumbKey", "thumbUrl"), ("displayKey", "displayUrl")] {
                photo[url] = match photo[key].as_str().filter(|key| !key.is_empty()) {
                    Some(key) => json!(media.download_url(key, None).await?),
                    None => json!(""),
                };
            }
            Ok::<_, laravel::Error>(photo)
        }
    }))
    .buffered(16)
    .try_collect()
    .await?;
    event["photos"] = json!(photos);
    Ok(admin.respond(Json(event)))
}

#[derive(Deserialize)]
struct ChangePassword {
    password: String,
}

pub async fn update_password(
    Params(id): Params<String>,
    settings: Section<Pixshar>,
    request: Request,
) -> laravel::Result<Response> {
    let admin = match owner(&id, &settings, &request, StatusCode::NOT_FOUND).await {
        Ok(admin) => admin,
        Err(response) => return Ok(response),
    };
    let Some(input) = request
        .content()
        .and_then(|bytes| serde_json::from_slice::<ChangePassword>(bytes).ok())
        .filter(|input| (1..=128).contains(&input.password.encode_utf16().count()))
    else {
        return Ok(error(StatusCode::BAD_REQUEST, "Invalid password"));
    };
    let key = settings.gallery_encryption_key.clone().or_abort(503)?;
    let (hashed, encrypted) = tokio::task::spawn_blocking(move || {
        Ok::<_, laravel::Error>((
            hash_password(&input.password)?,
            encrypt_password(&input.password, &key)?,
        ))
    })
    .await
    .map_err(|_| laravel::Error::msg("Gallery password task failed"))??;
    let owner = &admin.id;
    db::query!(
        r#"
        UPDATE event SET "passwordHash" = {hashed}, password = {encrypted}, "updatedAt" = timezone('UTC', now())
        WHERE id = {id} AND "createdById" = {owner}
        "#
    )
    .update()
    .await?;
    Ok(admin.respond(Json(json!({ "success": true }))))
}

pub async fn destroy(
    Params(id): Params<String>,
    settings: Section<Pixshar>,
    request: Request,
) -> laravel::Result<Response> {
    let admin = match owner(&id, &settings, &request, StatusCode::NOT_FOUND).await {
        Ok(admin) => admin,
        Err(response) => return Ok(response),
    };
    let prefix = format!("{id}/");
    db::transaction(async |tx| {
        let owner = &admin.id;
        db::query!(tx, r#"DELETE FROM event WHERE id = {id} AND "createdById" = {owner}"#)
            .delete()
            .await?;
        // A previously issued upload URL can outlive the event. Sweep again after its lifetime.
        db::query!(
            tx,
            r#"INSERT INTO pixshar_object_cleanup (key, prefix, scheduled_at)
            VALUES ({prefix}, true, timezone('UTC', now()) + interval '16 minutes')
            ON CONFLICT (key, prefix) DO NOTHING"#
        )
        .insert()
        .await?;
        Ok(())
    })
    .await?;
    let media = laravel::resolve::<Media>().await?;
    if let Err(err) = media.delete_prefix(&prefix).await {
        tracing::warn!(%err, "Event object cleanup will retry");
    }
    Ok(admin.respond(Json(json!({ "success": true }))))
}
