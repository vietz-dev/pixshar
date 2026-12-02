use laravel::prelude::*;
use serde_json::{Value, json};

use crate::http::handlers::{events, gallery_access, legacy};

pub fn routes(route: &mut Router) {
    route.get("/health", health);
    route.get("/events", events::index);
    route.post("/events", events::store);
    route.get("/gallery/{slug}/info", gallery_access::show);
    route.get("/gallery/{slug}", gallery_access::gallery);
    route.post("/gallery/{slug}/unlock", gallery_access::store);
    route.any("/{*path}", legacy::forward);
}

pub fn operational_routes(route: &mut Router) {
    route.get("/health", health);
    route.get("/metrics", legacy::forward);
}

async fn health() -> Json<Value> {
    Json(json!({ "status": "ok" }))
}
