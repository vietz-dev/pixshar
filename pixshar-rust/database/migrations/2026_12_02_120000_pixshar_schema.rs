use laravel::db::AnyTransaction;

const BASELINE: &[&str] = &[
    include_str!("../../../apps/api/prisma/migrations/20260626134925_init/migration.sql"),
    include_str!("../../../apps/api/prisma/migrations/20260627000000_add_photo_size_bytes/migration.sql"),
    include_str!("../../../apps/api/prisma/migrations/20260627000001_remove_photo_queue_cols/migration.sql"),
    include_str!("../../../apps/api/prisma/migrations/20260702214417_add_placeholder_data_url/migration.sql"),
    include_str!("../../../apps/api/prisma/migrations/20260703000000_add_event_password/migration.sql"),
    include_str!("../../../apps/api/prisma/migrations/20260703072134_multi_part_archive/migration.sql"),
    include_str!("../../../apps/api/prisma/migrations/20260705000000_incremental_archive_parts/migration.sql"),
    include_str!("../../../apps/api/prisma/migrations/20260710000000_download_job_quality/migration.sql"),
];

pub async fn migrate(tx: &mut AnyTransaction<'_>) -> laravel::Result<()> {
    let existing = tx.query("SELECT to_regclass('public.event') IS NOT NULL")
        .scalar::<bool>().await?.unwrap_or(false);
    if !existing {
        for migration in BASELINE {
            tx.query(*migration).unprepared().await?;
        }
    }
    Ok(())
}
