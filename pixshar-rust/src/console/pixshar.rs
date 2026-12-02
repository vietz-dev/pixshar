use std::{
    sync::atomic::{AtomicBool, Ordering},
    time::Duration,
};

use laravel::config::Section;
use laravel::console::{Console, command};
use laravel::db;
use laravel::prelude::*;
use laravel::stream::{self, StreamExt as _};

use crate::config::pixshar::Pixshar;
use crate::gallery_password::{hash_password, random_bytes};
use crate::media::Media;
use crate::{archives, photo_jobs};

/// Provision the single administrator of a fresh Pixshar database.
#[command("pixshar:seed-admin")]
async fn seed_admin(settings: Section<Pixshar>, console: &mut Console) -> laravel::Result<()> {
    let email = settings
        .seed_email
        .clone()
        .filter(|val| val.contains('@'))
        .ok_or_else(|| laravel::Error::msg("Set ADMIN_EMAIL for fixture provisioning"))?
        .to_lowercase();
    let password = settings
        .seed_password
        .clone()
        .filter(|val| !val.is_empty())
        .ok_or_else(|| laravel::Error::msg("Set ADMIN_PASSWORD for fixture provisioning"))?;
    let hash = tokio::task::spawn_blocking(move || hash_password(&password))
        .await
        .map_err(|_| laravel::Error::msg("Admin password task failed"))??;
    let user = hex::encode(random_bytes::<16>()?);
    let account = hex::encode(random_bytes::<16>()?);
    let created = db::transaction(async |tx| {
        tx.query(r#"LOCK TABLE "user" IN SHARE ROW EXCLUSIVE MODE"#)
            .statement()
            .await?;
        if db::query!(tx, r#"SELECT EXISTS (SELECT 1 FROM "user")"#)
            .scalar::<bool>()
            .await?
            .unwrap_or(false)
        {
            return Ok(false);
        }
        db::query!(
            tx,
            r#"INSERT INTO "user" (id, email, "emailVerified", name, "createdAt", "updatedAt")
            VALUES ({user}, {email}, true, 'Admin', timezone('UTC', now()), timezone('UTC', now()))"#
        )
        .insert()
        .await?;
        db::query!(
            tx,
            r#"INSERT INTO account (id, "userId", "providerId", "accountId", password, "createdAt", "updatedAt")
            VALUES ({account}, {user}, 'credential', {user}, {hash}, timezone('UTC', now()), timezone('UTC', now()))"#
        )
        .insert()
        .await?;
        Ok(true)
    })
    .await?;
    console.line(if created {
        "Pixshar administrator created."
    } else {
        "An administrator already exists."
    });
    Ok(())
}

/// Import queued photo deliveries and interrupted archive builds after stopping the legacy workers.
#[command("pixshar:adopt-legacy-jobs")]
async fn adopt(#[arg(long)] legacy_drained: bool, console: &mut Console) -> laravel::Result<()> {
    if !legacy_drained {
        return Err(laravel::Error::msg(
            "Stop every legacy API and worker on the target database, then pass --legacy-drained",
        ));
    }
    let (photos, archives) = db::transaction(async |tx| {
        let photo_count = if tx
            .query("SELECT to_regclass('pgboss.job') IS NOT NULL")
            .scalar::<bool>()
            .await?
            .unwrap_or(false)
        {
            db::query!(
                tx,
                r#"
                WITH scheduled AS (SELECT data->>'photoId' AS id, min(start_after) AS wake, max(retry_count) AS retries
                  FROM pgboss.job WHERE name = 'photo-resize' AND state::text IN ('created','retry','active')
                  GROUP BY data->>'photoId')
                UPDATE photo p SET native_ready_at = GREATEST(timezone('UTC', now()), timezone('UTC', scheduled.wake)),
                    status = 'PENDING', attempts = GREATEST(p.attempts, scheduled.retries), native_lease_until = NULL
                FROM scheduled WHERE p.id = scheduled.id AND p.status IN ('PENDING','PROCESSING')
                    AND p.native_claim IS NULL AND p.native_ready_at IS NULL
                "#
            )
            .update()
            .await?
        } else {
            0
        };
        // A legacy upload may have landed with no delivery, or the legacy worker
        // may have lost its claim outside the live pg-boss table.
        db::query!(
            tx,
            r#"UPDATE photo SET status = 'PENDING', native_probe_at = timezone('UTC', now())
            WHERE status IN ('PENDING','PROCESSING') AND native_claim IS NULL AND native_ready_at IS NULL"#
        )
        .update()
        .await?;
        let archives = db::query!(
            tx,
            r#"UPDATE download_job SET status = 'QUEUED',
            "queuedAt" = timezone('UTC', now()), "updatedAt" = timezone('UTC', now()),
            native_revision = native_revision + 1
            WHERE status = 'BUILDING' AND native_claim IS NULL"#
        )
        .update()
        .await?;
        Ok((photo_count, archives))
    })
    .await?;
    console.line(format!(
        "Adopted {photos} photo deliveries and {archives} interrupted archive builds."
    ));
    Ok(())
}

/// Run the durable photo and archive workers.
#[command("pixshar:work", long_running)]
async fn work(#[arg(long)] once: bool, settings: Section<Pixshar>, media: Inject<Media>) -> laravel::Result<()> {
    if once {
        photo_jobs::recover_uploads(&media).await?;
        photo_jobs::process_one(&settings, &media).await?;
        archives::process_one(&settings, &media).await?;
        photo_jobs::cleanup(&media).await?;
        return Ok(());
    }

    let stopping = AtomicBool::new(false);
    let signal = async {
        stop_signal().await;
        stopping.store(true, Ordering::Relaxed);
    };
    let images = async {
        let workers = settings.workers.clamp(1, 8);
        let mut tasks = stream::iter((0..workers).map(|_| async {
            while !stopping.load(Ordering::Relaxed) {
                match photo_jobs::process_one(&settings, &media).await {
                    Ok(true) => continue,
                    Ok(false) => {}
                    Err(err) => tracing::error!(%err, "Pixshar photo queue"),
                }
                tokio::time::sleep(Duration::from_secs(1)).await;
            }
        }))
        .buffer_unordered(workers);
        while tasks.next().await.is_some() {}
    };
    let zips = async {
        while !stopping.load(Ordering::Relaxed) {
            match archives::process_one(&settings, &media).await {
                Ok(true) => continue,
                Ok(false) => {}
                Err(err) => tracing::error!(%err, "Pixshar archive queue"),
            }
            tokio::time::sleep(Duration::from_secs(1)).await;
        }
    };
    let cleanup = async {
        while !stopping.load(Ordering::Relaxed) {
            if let Err(err) = photo_jobs::recover_uploads(&media).await {
                tracing::error!(%err, "Pixshar upload recovery");
            }
            if let Err(err) = photo_jobs::cleanup(&media).await {
                tracing::error!(%err, "Pixshar object deletion queue");
            }
            tokio::time::sleep(Duration::from_secs(3)).await;
        }
    };
    let metrics = async {
        let mut tick = tokio::time::interval(Duration::from_secs(30));
        loop {
            tokio::select! {
                _ = tick.tick() => {
                    if let Err(error) = crate::ops::sample_storage().await {
                        tracing::warn!(%error, "Pixshar storage metrics");
                    }
                }
                _ = wait_for_stop(&stopping) => break,
            }
        }
    };
    tokio::join!(signal, images, zips, cleanup, metrics);
    Ok(())
}

async fn wait_for_stop(stopping: &AtomicBool) {
    while !stopping.load(Ordering::Relaxed) {
        tokio::time::sleep(Duration::from_secs(1)).await;
    }
}

#[cfg(unix)]
async fn stop_signal() {
    let mut term =
        tokio::signal::unix::signal(tokio::signal::unix::SignalKind::terminate()).expect("install SIGTERM listener");
    tokio::select! {
        _ = tokio::signal::ctrl_c() => {},
        _ = term.recv() => {},
    }
}

#[cfg(not(unix))]
async fn stop_signal() {
    let _ = tokio::signal::ctrl_c().await;
}
