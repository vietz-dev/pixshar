use std::{path::Path, time::Duration};

use aws_sdk_s3::{
    Client,
    config::{BehaviorVersion, Credentials, Region},
    presigning::PresigningConfig,
    primitives::ByteStream,
    types::{Delete, ObjectIdentifier},
};
use laravel::config::Section;
use laravel::container::singleton;

pub const MAX_PHOTO_BYTES: i64 = 50 * 1024 * 1024;

#[derive(Clone)]
pub struct Media {
    bucket: String,
    internal: Option<Client>,
    public: Option<Client>,
}

#[derive(Clone, Section)]
struct S3Settings {
    #[env("S3_BUCKET")]
    bucket: Option<String>,
    #[env("S3_ENDPOINT")]
    endpoint: Option<String>,
    #[env("S3_PUBLIC_ENDPOINT")]
    public: Option<String>,
    #[env("S3_ACCESS_KEY")]
    key: Option<String>,
    #[env("S3_SECRET_KEY")]
    secret: Option<String>,
    #[env("S3_REGION", default = "us-east-1")]
    region: String,
    #[env("S3_FORCE_PATH_STYLE", default = false)]
    path_style: bool,
}

#[singleton]
async fn media(settings: Section<S3Settings>) -> laravel::Result<Media> {
    let build = |url: &str, path_style| {
        let credentials = Credentials::new(
            settings.key.as_ref()?.clone(),
            settings.secret.as_ref()?.clone(),
            None,
            None,
            "pixshar",
        );
        Some(Client::from_conf(
            aws_sdk_s3::Config::builder()
                .behavior_version(BehaviorVersion::latest())
                .region(Region::new(settings.region.clone()))
                .endpoint_url(url)
                .force_path_style(path_style)
                .credentials_provider(credentials)
                .request_checksum_calculation(aws_sdk_s3::config::RequestChecksumCalculation::WhenRequired)
                .build(),
        ))
    };
    Ok(Media {
        bucket: settings.bucket.clone().unwrap_or_default(),
        internal: settings.endpoint.as_deref().and_then(|url| build(url, true)),
        public: settings
            .public
            .as_deref()
            .filter(|url| !url.is_empty())
            .or(settings.endpoint.as_deref())
            .and_then(|url| build(url, settings.path_style)),
    })
}

impl Media {
    fn internal(&self) -> laravel::Result<&Client> {
        self.internal
            .as_ref()
            .ok_or_else(|| laravel::Error::msg("Pixshar S3 credentials missing"))
    }

    fn public(&self) -> laravel::Result<&Client> {
        self.public
            .as_ref()
            .ok_or_else(|| laravel::Error::msg("Pixshar S3 browser endpoint missing"))
    }

    pub async fn download_url(&self, key: &str, filename: Option<&str>) -> laravel::Result<String> {
        let disposition = filename.map(|name| format!("attachment; filename=\"{name}\""));
        let url = self
            .public()?
            .get_object()
            .bucket(&self.bucket)
            .key(key)
            .set_response_content_disposition(disposition)
            .presigned(presign(3600))
            .await
            .map_err(|e| s3_error("sign download", e))?;
        Ok(url.uri().to_string())
    }

    pub async fn upload_url(&self, key: &str, size: i64, mime: &str) -> laravel::Result<String> {
        let url = self
            .public()?
            .put_object()
            .bucket(&self.bucket)
            .key(key)
            .content_type(mime)
            .content_length(size)
            .presigned(presign(900))
            .await
            .map_err(|e| s3_error("sign upload", e))?;
        Ok(url.uri().to_string())
    }

    pub async fn size(&self, key: &str) -> laravel::Result<Option<i64>> {
        match self
            .internal()?
            .head_object()
            .bucket(&self.bucket)
            .key(key)
            .send()
            .await
        {
            Ok(object) => Ok(object.content_length()),
            Err(err) if err.as_service_error().is_some_and(|e| e.is_not_found()) => Ok(None),
            Err(err) => Err(s3_error("read metadata", err)),
        }
    }

    pub async fn stream(&self, key: &str) -> laravel::Result<ByteStream> {
        Ok(self
            .internal()?
            .get_object()
            .bucket(&self.bucket)
            .key(key)
            .send()
            .await
            .map_err(|err| s3_error("read object", err))?
            .body)
    }

    pub async fn read(&self, key: &str, max_bytes: usize) -> laravel::Result<Vec<u8>> {
        let mut body = self.stream(key).await?;
        let mut bytes = Vec::new();
        while let Some(chunk) = body.try_next().await.map_err(|e| s3_error("read bytes", e))? {
            if bytes.len().saturating_add(chunk.len()) > max_bytes {
                return Err(laravel::abort_with(413, "Object exceeds size limit"));
            }
            bytes.extend_from_slice(&chunk);
        }
        Ok(bytes)
    }

    pub async fn put(&self, key: &str, mime: &str, bytes: Vec<u8>) -> laravel::Result<()> {
        self.write(key, mime, bytes.into()).await
    }

    pub async fn put_file(&self, key: &str, path: &Path) -> laravel::Result<()> {
        let body = ByteStream::from_path(path).await.map_err(|e| s3_error("open ZIP", e))?;
        self.write(key, "application/zip", body).await
    }

    async fn write(&self, key: &str, mime: &str, body: ByteStream) -> laravel::Result<()> {
        self.internal()?
            .put_object()
            .bucket(&self.bucket)
            .key(key)
            .body(body)
            .content_type(mime)
            .send()
            .await
            .map_err(|e| s3_error("write object", e))?;
        Ok(())
    }

    pub async fn delete(&self, key: &str) -> laravel::Result<()> {
        self.internal()?
            .delete_object()
            .bucket(&self.bucket)
            .key(key)
            .send()
            .await
            .map_err(|e| s3_error("delete object", e))?;
        Ok(())
    }

    pub async fn delete_many<'a>(&self, keys: impl IntoIterator<Item = &'a String>) -> laravel::Result<()> {
        let keys: Vec<_> = keys.into_iter().collect();
        for batch in keys.chunks(1000) {
            let objects = batch
                .iter()
                .map(|key| ObjectIdentifier::builder().key(key.as_str()).build())
                .collect::<Result<Vec<_>, _>>()
                .map_err(|error| s3_error("prepare object deletion", error))?;
            let delete = Delete::builder()
                .set_objects(Some(objects))
                .quiet(true)
                .build()
                .map_err(|error| s3_error("prepare batch deletion", error))?;
            let response = self
                .internal()?
                .delete_objects()
                .bucket(&self.bucket)
                .delete(delete)
                .send()
                .await
                .map_err(|error| s3_error("delete objects", error))?;
            if !response.errors().is_empty() {
                return Err(laravel::Error::msg("Some Pixshar objects could not be deleted"));
            }
        }
        Ok(())
    }

    pub async fn delete_prefix(&self, prefix: &str) -> laravel::Result<()> {
        self.delete_many(&self.keys(prefix).await?).await
    }

    pub async fn keys(&self, prefix: &str) -> laravel::Result<Vec<String>> {
        let mut pages = self
            .internal()?
            .list_objects_v2()
            .bucket(&self.bucket)
            .prefix(prefix)
            .into_paginator()
            .send();
        let mut keys = Vec::new();
        while let Some(page) = pages.next().await {
            let page = page.map_err(|e| s3_error("list objects", e))?;
            keys.extend(
                page.contents()
                    .iter()
                    .filter_map(|object| object.key().map(str::to_owned)),
            );
        }
        Ok(keys)
    }
}

pub fn safe_filename(name: &str) -> String {
    name.chars()
        .map(|ch| {
            if ch.is_ascii_alphanumeric() || matches!(ch, '-' | '_') {
                ch
            } else {
                '_'
            }
        })
        .collect()
}

fn presign(seconds: u64) -> PresigningConfig {
    PresigningConfig::expires_in(Duration::from_secs(seconds)).expect("valid S3 signing interval")
}

fn s3_error(operation: &str, error: impl std::fmt::Display) -> laravel::Error {
    laravel::Error::msg(format!("S3 {operation} failed: {error}"))
}
