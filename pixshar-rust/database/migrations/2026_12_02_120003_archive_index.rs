use laravel::db::AnyTransaction;

pub async fn migrate(tx: &mut AnyTransaction<'_>) -> laravel::Result<()> {
    tx.query(r#"
        ALTER TABLE download_job ADD COLUMN native_last_index integer NOT NULL DEFAULT 0;
        UPDATE download_job SET native_last_index = COALESCE(
            (SELECT max("partIndex") FROM download_archive_part WHERE "jobId" = download_job.id), 0);
        "#).unprepared().await?;
    Ok(())
}
