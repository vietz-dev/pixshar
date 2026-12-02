use laravel::db::AnyTransaction;

pub async fn migrate(tx: &mut AnyTransaction<'_>) -> laravel::Result<()> {
    tx.query("ALTER TABLE photo ADD COLUMN native_upload_key text").unprepared().await?;
    Ok(())
}
