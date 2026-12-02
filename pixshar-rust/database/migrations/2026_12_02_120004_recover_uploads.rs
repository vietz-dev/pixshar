use laravel::db::AnyTransaction;

pub async fn migrate(tx: &mut AnyTransaction<'_>) -> laravel::Result<()> {
    tx.query(r#"
        ALTER TABLE photo ADD COLUMN native_probe_at timestamp;
        UPDATE photo SET native_probe_at = timezone('UTC', now()) WHERE status = 'PENDING' AND native_ready_at IS NULL;
        CREATE INDEX pixshar_upload_probe ON photo (native_probe_at)
          WHERE status = 'PENDING' AND native_ready_at IS NULL;
    "#).unprepared().await?;
    Ok(())
}
