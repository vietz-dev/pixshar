use laravel::config::Section;
use laravel::db;
use laravel::prelude::*;
use laravel::rate_limit::{self, Limit};
use serde::{Deserialize, Deserializer};
use serde_json::Value;

use super::legacy::{self, error};
use crate::config::pixshar::Pixshar;
use crate::gallery_password::{encrypt_password, hash_password, random_bytes};

#[derive(Deserialize)]
struct NewEvent {
    name: String,
    slug: String,
    #[serde(default, deserialize_with = "read_description")]
    description: Option<String>,
    password: String,
}

fn read_description<'de, D: Deserializer<'de>>(deserializer: D) -> Result<Option<String>, D::Error> {
    String::deserialize(deserializer).map(Some)
}

pub async fn index(settings: Section<Pixshar>, request: Request) -> laravel::Result<Response> {
    let admin = match legacy::admin_session(&settings, &request).await {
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

pub async fn store(settings: Section<Pixshar>, request: Request) -> laravel::Result<Response> {
    let Some(input) = request
        .content()
        .and_then(|bytes| serde_json::from_slice::<NewEvent>(bytes).ok())
        .filter(valid)
    else {
        // Keep the existing API's field-level error envelope for external clients.
        return Ok(legacy::forward(settings, request.into_http()).await);
    };
    let admin = match legacy::admin_session(&settings, &request).await {
        Ok(admin) => admin,
        Err(response) => return Ok(response),
    };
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
    let NewEvent {
        name,
        slug,
        description,
        password,
    } = input;
    let description = description.filter(|text| !text.is_empty());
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

fn valid(input: &NewEvent) -> bool {
    (1..=200).contains(&input.name.encode_utf16().count())
        && (1..=100).contains(&input.slug.len())
        && input
            .slug
            .bytes()
            .all(|byte| matches!(byte, b'a'..=b'z' | b'0'..=b'9' | b'-'))
        && input
            .description
            .as_ref()
            .is_none_or(|text| text.encode_utf16().count() <= 1000)
        && (1..=128).contains(&input.password.encode_utf16().count())
}
