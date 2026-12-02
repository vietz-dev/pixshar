pub mod admin_accounts;
pub mod admin_auth;
pub mod admin_sessions;
pub mod auth_availability;
pub mod downloads;
pub mod events;
pub mod gallery_access;
pub mod live;
pub mod pages;
pub mod photo_admin;
pub mod uploads;

pub mod backfill;
mod validation;

pub(super) fn error(status: laravel::http::StatusCode, message: &str) -> laravel::http::Response {
    laravel::http::Response::new((status, laravel::prelude::Json(serde_json::json!({ "error": message }))))
}
