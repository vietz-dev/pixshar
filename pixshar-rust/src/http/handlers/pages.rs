use laravel::inertia::{self, Page, props};
use laravel::prelude::*;

pub async fn login() -> Page {
    inertia::render("Login", props! {})
}

pub async fn events() -> Page {
    inertia::render("Events", props! {})
}

pub async fn new_event() -> Page {
    inertia::render("NewEvent", props! {})
}

pub async fn event(Params(id): Params<String>) -> Page {
    inertia::render("Event", props! { routeParams => serde_json::json!({ "id": id }) })
}

pub async fn tools() -> Page {
    inertia::render("Tools", props! {})
}

pub async fn gallery_gate(Params(slug): Params<String>) -> Page {
    gallery_page("GalleryGate", slug)
}

pub async fn gallery(Params(slug): Params<String>) -> Page {
    gallery_page("Gallery", slug)
}

pub async fn downloads(Params(slug): Params<String>) -> Page {
    gallery_page("Downloads", slug)
}

fn gallery_page(component: &'static str, slug: String) -> Page {
    inertia::render(component, props! { routeParams => serde_json::json!({ "slug": slug }) })
}
