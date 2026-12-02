use laravel::prelude::*;

use crate::http::handlers::pages;

pub fn routes(route: &mut Router) {
    route.redirect("/", "/admin");
    route.get("/auth/login", pages::login);
    route.get("/admin", pages::events);
    route.get("/admin/events/new", pages::new_event);
    route.get("/admin/events/{id}", pages::event);
    route.get("/admin/tools", pages::tools);
    route.get("/gallery/{slug}", pages::gallery_gate);
    route.get("/gallery/{slug}/view", pages::gallery);
    route.get("/gallery/{slug}/download", pages::downloads);

    route.fallback(async || laravel::abort(404));
}
