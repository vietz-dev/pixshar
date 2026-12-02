use laravel::testing::prelude::*;

#[laravel::test]
async fn shared_gallery_url_resolves_to_its_inertia_page(app: Application) {
    app.get("/gallery/synthetic-gallery")
        .header("Accept-Language", "de-DE,de;q=0.9")
        .await
        .assert_ok()
        .assert_inertia()
        .component("GalleryGate")
        .equals("routeParams.slug", "synthetic-gallery")
        .equals("locale", "de");
}
