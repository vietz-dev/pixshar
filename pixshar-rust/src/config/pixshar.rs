use laravel::config::Section;

#[derive(Clone, Section)]
pub struct Pixshar {
    #[env("PIXSHAR_TRUSTED_PROXIES", default = "")]
    pub trusted_proxies: String,
    #[env("APP_URL", default = "http://localhost:18080")]
    pub origin: String,
    #[env("BETTER_AUTH_SECRET")]
    pub gallery_signing_key: Option<String>,
    #[env("GALLERY_ENCRYPTION_KEY")]
    pub gallery_encryption_key: Option<String>,
    #[env("PIXSHAR_SECURE_COOKIES", default = true)]
    pub secure_cookies: bool,
    #[env("DOWNLOAD_DEBOUNCE_SECONDS", default = 60)]
    pub debounce_seconds: i64,
    #[env("DOWNLOAD_MAX_WAIT_SECONDS", default = 120)]
    pub debounce_ceiling: i64,
    #[env("DOWNLOAD_MAX_PART_BYTES", default = 2147483648)]
    pub part_bytes: u64,
    #[env("PROCESS_MAX_ATTEMPTS", default = 4)]
    pub processing_attempts: i32,
    #[env("WORKER_CONCURRENCY", default = 2)]
    pub workers: usize,
    #[env("ADMIN_EMAIL")]
    pub seed_email: Option<String>,
    #[env("ADMIN_PASSWORD")]
    pub seed_password: Option<String>,
}
