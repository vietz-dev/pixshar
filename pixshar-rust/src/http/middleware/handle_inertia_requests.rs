use laravel::inertia::{self, Props, props};
use laravel::prelude::*;

pub struct HandleInertiaRequests;

impl inertia::Middleware for HandleInertiaRequests {
    async fn share(&self, request: &Request) -> laravel::Result<Props> {
        let language = request.header("accept-language").unwrap_or_default();
        let primary = language.split([',', ';', '-']).next().unwrap_or_default().trim();
        let locale = if primary.eq_ignore_ascii_case("de") { "de" } else { "en" };

        Ok(props! { locale })
    }

    fn error_page(&self) -> Option<&str> {
        Some("Error")
    }
}
