use laravel::config::filesystems::{Filesystems, S3Disk};
use laravel::config::{self, Env};

#[config::section]
fn filesystems(env: &Env) -> Filesystems {
    let mut filesystems = Filesystems::from_env(env);

    if let Some(bucket) = env.get::<String>("S3_BUCKET") {
        let region = env.get::<String>("S3_REGION").unwrap_or_else(|| "us-east-1".to_owned());
        let mut disk = S3Disk::new(bucket, region);
        if let Some(endpoint) = env
            .get::<String>("S3_PUBLIC_ENDPOINT")
            .filter(|value| !value.is_empty())
            .or_else(|| env.get("S3_ENDPOINT"))
        {
            disk = disk.endpoint(endpoint);
        }
        if let (Some(key), Some(secret)) = (env.get::<String>("S3_ACCESS_KEY"), env.get::<String>("S3_SECRET_KEY")) {
            disk = disk.credentials(key, secret);
        }
        if env.get::<bool>("S3_FORCE_PATH_STYLE").unwrap_or(false) {
            disk = disk.path_style();
        }
        filesystems.add_disk("gallery_media", disk);
    }
    filesystems
}
