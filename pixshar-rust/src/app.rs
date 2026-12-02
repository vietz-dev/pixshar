use laravel::foundation::ApplicationBuilder;
use laravel::{Application, inertia, model};

use crate::http::{auth_limits, middleware::HandleInertiaRequests};
use crate::models::User;
use crate::{config::pixshar::Pixshar, ops, routes};

pub fn configure() -> ApplicationBuilder {
    Application::configure()
        .with_migrations(laravel::db::migrations!("database/migrations"))
        .with_schema(laravel::db::schema!("database/schema"))
        .with_auth(|auth, _| {
            auth.session::<model::Users<User>>();
        })
        .with_routing(|routing, _| {
            routing
                .web(routes::web::routes)
                .api(routes::api::routes)
                .routes(routes::api::operational_routes)
                .health("/up");
        })
        .with_middleware(|middleware, config| {
            let proxy_rules = &config.section::<Pixshar>().trusted_proxies;
            if !proxy_rules.is_empty() {
                middleware.trust_proxies(
                    proxy_rules
                        .split(',')
                        .map(str::trim)
                        .filter(|rule| !rule.is_empty() && *rule != "*"),
                );
            }
            middleware.append(ops::security_headers);
            middleware.api(|api| {
                api.prepend(ops::measure);
                api.append(auth_limits::limit);
            });
            middleware.web(|web| {
                web.prepend(ops::measure);
                web.append(inertia::middleware(HandleInertiaRequests));
            });
        })
}

pub fn create() -> Application {
    configure().create()
}
