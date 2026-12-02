use laravel::testing::prelude::*;

#[laravel::test]
async fn operational_metrics_and_unused_framework_routes_are_private(app: Application) {
    for path in [
        "/metrics",
        "/metrics/",
        "/%6detrics",
        "/_workflow/resume",
        "/broadcasting/auth",
    ] {
        app.get(path)
            .await
            .assert_not_found()
            .assert_header("x-frame-options", "DENY");
    }
}

#[laravel::test]
async fn public_unlock_requires_json_without_exposing_gallery_data(app: Application) {
    app.post("/api/gallery/example/unlock")
        .header("Content-Type", "text/plain")
        .await
        .assert_status(400)
        .assert_json_path("error.issues.0.path.0", "password")
        .assert_json_path("error.issues.0.received", "undefined");
}
