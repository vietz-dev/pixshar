use std::sync::LazyLock;

use laravel::axum::body::{Body, to_bytes};
use laravel::axum::extract::Request as RawRequest;
use laravel::config::Section;
use laravel::http::{HeaderMap, HeaderValue, client, header};
use laravel::prelude::*;
use serde::Deserialize;
use serde_json::json;

use crate::config::pixshar::Pixshar;

const MAX_REQUEST_SIZE: usize = 100 * 1024 * 1024;

static CLIENT: LazyLock<client::Client> = LazyLock::new(|| {
    client::Client::new()
        .connect_timeout(5.seconds())
        .timeout(90.seconds())
        .configure_transport(|transport| transport.redirect(client::reqwest::redirect::Policy::none()))
});

pub async fn forward(settings: Section<Pixshar>, raw: RawRequest) -> Response {
    let request = Request::from_http(raw);
    let ip = request.ip();
    let (mut parts, body) = request.into_http().into_parts();
    let path_and_query = parts
        .uri
        .path_and_query()
        .map_or(parts.uri.path(), |value| value.as_str());
    let target = format!("{}{path_and_query}", settings.legacy_api.trim_end_matches('/'));
    let content_type = parts
        .headers
        .get(header::CONTENT_TYPE)
        .and_then(|value| value.to_str().ok())
        .unwrap_or("application/octet-stream")
        .to_owned();

    remove_hop_headers(&mut parts.headers);
    for name in [header::HOST, header::ACCEPT_ENCODING, header::CONTENT_LENGTH] {
        parts.headers.remove(name);
    }
    parts.headers.remove("x-forwarded-for");
    parts.headers.remove("x-real-ip");

    let mut upstream = CLIENT
        .request(parts.method, target)
        .headers(
            parts
                .headers
                .iter()
                .filter_map(|(name, value)| Some((name.as_str(), value.to_str().ok()?))),
        )
        .header("x-forwarded-for", ip.to_string());

    let Ok(bytes) = to_bytes(body, MAX_REQUEST_SIZE).await else {
        return error(StatusCode::PAYLOAD_TOO_LARGE, "Request body too large");
    };
    if !bytes.is_empty() {
        upstream = upstream.body(bytes, content_type);
    }

    match upstream.stream().await {
        Ok(stream) => {
            let status = stream.status();
            let mut headers = stream.headers().clone();
            remove_hop_headers(&mut headers);
            let mut response = laravel::axum::response::Response::new(Body::from_stream(stream.chunks()));
            *response.status_mut() = status;
            *response.headers_mut() = headers;
            Response::from_http(response)
        }
        Err(_) => error(StatusCode::BAD_GATEWAY, "Pixshar API unavailable"),
    }
}

fn remove_hop_headers(headers: &mut HeaderMap) {
    if let Some(value) = headers.remove(header::CONNECTION)
        && let Ok(value) = value.to_str()
    {
        for name in value.split(',') {
            headers.remove(name.trim());
        }
    }

    for name in [
        "proxy-connection",
        "keep-alive",
        "transfer-encoding",
        "upgrade",
        "te",
        "trailer",
        "proxy-authenticate",
        "proxy-authorization",
    ] {
        headers.remove(name);
    }
}

pub(super) fn error(status: StatusCode, message: &str) -> Response {
    Response::new((status, Json(json!({ "error": message }))))
}

#[derive(Deserialize)]
struct SessionPayload {
    user: SessionUser,
}

#[derive(Deserialize)]
struct SessionUser {
    id: String,
}

pub(super) struct AdminSession {
    pub id: String,
    cookies: Vec<HeaderValue>,
}

impl AdminSession {
    pub fn respond(self, response: impl IntoResponse) -> Response {
        let mut response = Response::new(response).with_header("cache-control", "private, no-store");
        for cookie in self.cookies {
            response.headers_mut().append(header::SET_COOKIE, cookie);
        }
        response
    }
}

pub(super) async fn admin_session(settings: &Pixshar, request: &Request) -> Result<AdminSession, Response> {
    let Some(cookie) = request.header("cookie") else {
        return Err(error(StatusCode::UNAUTHORIZED, "Unauthorized"));
    };
    let url = format!("{}/api/auth/get-session", settings.legacy_api.trim_end_matches('/'));
    let response = CLIENT
        .get(url)
        .header("cookie", cookie)
        .send()
        .await
        .map_err(|_| error(StatusCode::BAD_GATEWAY, "Pixshar API unavailable"))?;
    if response.status() == StatusCode::UNAUTHORIZED {
        return Err(error(StatusCode::UNAUTHORIZED, "Unauthorized"));
    }
    let payload = response
        .json::<Option<SessionPayload>>()
        .map_err(|_| error(StatusCode::BAD_GATEWAY, "Pixshar session service unavailable"))?;
    let session = payload.ok_or_else(|| error(StatusCode::UNAUTHORIZED, "Unauthorized"))?;
    let cookies = response.headers().get_all(header::SET_COOKIE).iter().cloned().collect();

    Ok(AdminSession {
        id: session.user.id,
        cookies,
    })
}
