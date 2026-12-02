use laravel::config::Section;

#[derive(Clone, Section)]
pub struct Pixshar {
    #[env("PIXSHAR_LEGACY_API", default = "http://127.0.0.1:3001")]
    pub legacy_api: String,
    #[env("BETTER_AUTH_SECRET")]
    pub gallery_signing_key: Option<String>,
    #[env("GALLERY_ENCRYPTION_KEY")]
    pub gallery_encryption_key: Option<String>,
    #[env("PIXSHAR_SECURE_COOKIES", default = true)]
    pub secure_cookies: bool,
}
