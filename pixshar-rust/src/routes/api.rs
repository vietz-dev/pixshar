use laravel::prelude::*;
use serde_json::{Value, json};

use crate::http::handlers::{admin_auth, backfill, downloads, events, gallery_access, live, photo_admin, uploads};

pub fn routes(route: &mut Router) {
    route.get("/health", health);
    route.post("/auth/sign-in/email", admin_auth::sign_in);
    route.get("/auth/get-session", admin_auth::show);
    route.post("/auth/sign-out", admin_auth::sign_out);
    route.post("/auth/sign-up/email", admin_auth::disabled);
    route.get("/events", events::index);
    route.post("/events", events::store);
    route.get("/events/{id}", events::show);
    route.delete("/events/{id}", events::destroy);
    route.patch("/events/{id}/password", events::update_password);
    route.get("/gallery/{slug}/info", gallery_access::show);
    route.get("/gallery/{slug}", gallery_access::gallery);
    route.post("/gallery/{slug}/unlock", gallery_access::store);
    route.post("/upload/events/{id}/photos/init", uploads::init);
    route.post("/upload/events/{id}/photos/complete", uploads::complete);
    route.get("/upload/events/{id}/photos/status", uploads::status);
    route.post("/gallery/{slug}/upload/init", uploads::guest_init);
    route.post("/gallery/{slug}/upload/complete", uploads::guest_complete);
    route.get("/upload/events/{id}/photos/status/stream", live::photos);
    route.get("/gallery/{slug}/photos/stream", live::guest_photos);
    route.get("/events/{id}/photos/{photo}/download", photo_admin::download);
    route.get("/gallery/{slug}/photos/{photo}/download", photo_admin::guest_download);
    route.patch("/events/{id}/photos", photo_admin::update);
    route.delete("/events/{id}/photos", photo_admin::destroy_many);
    route.delete("/events/{id}/photos/{photo}", photo_admin::destroy);
    route.post("/events/{id}/photos/retry", photo_admin::retry);
    route.get("/events/{id}/download/status", downloads::status);
    route.get("/events/{id}/download/status/stream", downloads::stream);
    route.post("/events/{id}/download/build-now", downloads::build_now);
    route.post("/events/{id}/download/rebuild-all", downloads::rebuild);
    route.post("/events/{id}/download/cancel", downloads::cancel);
    route.get("/gallery/{slug}/download", downloads::guest);
    route.get("/gallery/{slug}/download/stream", downloads::guest_stream);
    route.get("/admin/backfill/status", backfill::status);
    route.post("/admin/backfill/start", backfill::start);
    route.any("/{*path}", missing);
}

pub fn operational_routes(route: &mut Router) {
    route.get("/health", health).middleware(crate::ops::measure);
}

async fn health() -> Json<Value> {
    Json(json!({ "status": "ok" }))
}

async fn missing() -> Response {
    Response::new((StatusCode::NOT_FOUND, Json(json!({ "error": "Not found" }))))
}
