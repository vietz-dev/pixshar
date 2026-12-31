# Usage and local monitoring

Pixshar keeps usage facts in PostgreSQL. They support reconciliation and capacity planning; they are not a payment ledger or evidence that a guest received a download. `pixshar_usage_fact` records an album identifier, a source identifier, a kind, a nonnegative unit value and the observation time. It does not contain filenames, signed URLs, addresses or provider payment identifiers; order source identifiers refer to internal checkout records. Restrict database access and backups as for the other private application data. Facts survive album deletion; include them in the installation's data-retention and deletion policy.

Order facts count checkout attempts, not successful sales; activation facts count paid activations. Quota reservations and successfully processed uploads count original bytes, and expiries count albums whose expiry cleanup began. Upload bytes do not represent network traffic or failed uploads. Each download-link fact counts signed attachment links placed in a response; a repeated request can issue more links. It does not establish that a transfer started or finished. Preview image links are excluded. Object, tracked-original and multipart storage samples are byte snapshots taken when inventory reconciliation succeeds, not byte-hours or provider billing. A missing sample is not zero storage. The original sample includes only tracked, processed originals. The object snapshot includes stored object versions; multipart bytes are separate. Do not add original bytes to the object total: originals are already part of that total.

Lifecycle and inventory facts are written in the associated transaction and deduplicated by kind and source; link facts are written after signing and before the response. Existing orders, activations, original reservations, processed photos with known original size and already-started expiry cleanup are backfilled during migration. The observation time of a backfilled reservation is migration time, not its original reservation time; a backfilled photo uses its last update time, which need not be its processing time. Earlier download links and unavailable storage history cannot be reconstructed. Purge and reconciliation can lag the actual expiry or storage changes.

For example, aggregate recorded activity by kind and day without exposing individual album identifiers:

```sql
SELECT date_trunc('day', observed_at) AS day, kind, sum(units) AS units
FROM pixshar_usage_fact
WHERE kind IN ('order', 'activation', 'upload_processed', 'download_link', 'expiry')
GROUP BY 1, 2 ORDER BY 1, 2;
```

## Private metrics and alerts

Set `PIXSHAR_METRICS_PORT=9091` for the process to expose `/metrics`; `PIXSHAR_METRICS_HOST` defaults to `127.0.0.1`. Keep this listener and the monitoring services private. Give web and worker processes distinct local ports and scrape both if both run on the same host. Operational counters are per-process and reset on restart; PostgreSQL-backed gauges and usage totals persist. Inventory sizes are the latest successful samples, not live S3 readings. HTTP latency uses cumulative Prometheus histogram buckets. Labels use registered route patterns, a bounded HTTP method and status, never album, photo, storage or payment identifiers. Webhook outcome counts describe requests, including retries, rather than distinct payments.

`monitoring/prometheus.example.yml`, `monitoring/alerts.yml` and `monitoring/alertmanager.example.yml` show a local Prometheus and Alertmanager route. Run both with their HTTP listeners bound to loopback, and configure the webhook URL for a trusted private receiver that pages or notifies an operator. The example receiver address is a placeholder, not a notification service. Configure the scrape target for each process and verify the whole route before relying on alerts. `PixsharReconciliationRequired` fires after five minutes when an inventory is blocked or a checkout requires review; inspect private records to identify the affected album or order. The metrics contain no identifiers for that purpose. Protect receiver credentials separately and do not put them in the example files.

Fly integration is not configured by these examples. No public metrics listener, external alert receiver or hosted monitoring service is enabled automatically.
