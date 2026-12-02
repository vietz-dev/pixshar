use laravel::testing::prelude::*;

#[laravel::test]
async fn health_preserves_both_existing_paths(app: Application) {
    for path in ["/health", "/api/health"] {
        app.get(path).await.assert_ok().assert_json(json!({ "status": "ok" }));
    }
}
