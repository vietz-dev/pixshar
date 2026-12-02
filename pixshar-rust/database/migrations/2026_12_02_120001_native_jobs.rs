use laravel::db::AnyTransaction;

pub async fn migrate(tx: &mut AnyTransaction<'_>) -> laravel::Result<()> {
    tx.query(r#"
        ALTER TABLE photo
            ADD COLUMN native_ready_at timestamp,
            ADD COLUMN native_claim text,
            ADD COLUMN native_lease_until timestamp,
            ADD COLUMN native_expected_size integer;
        ALTER TABLE download_job
            ADD COLUMN native_claim text,
            ADD COLUMN native_lease_until timestamp,
            ADD COLUMN native_revision bigint NOT NULL DEFAULT 0;
        CREATE INDEX pixshar_media_schedule ON photo (native_ready_at, native_lease_until)
            WHERE status IN ('PENDING','PROCESSING');
        CREATE TABLE pixshar_object_cleanup (
            key text NOT NULL,
            prefix boolean NOT NULL DEFAULT false,
            scheduled_at timestamp NOT NULL DEFAULT timezone('UTC', now()),
            PRIMARY KEY (key, prefix)
        );
        "#).unprepared().await?;
    Ok(())
}
