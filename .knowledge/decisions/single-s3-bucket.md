---
type: Decision
title: Single S3 bucket with path prefixes
description: All events share one S3 bucket, organized by event ID in the key path.
tags: [decision, storage, s3, bucket]
timestamp: 2026-07-03T00:00:00Z
---

# Decision

All events and all photo variants (originals, display, thumbs, archives) live in one S3 bucket. The bucket key is always prefixed with the event ID:

```
{eventId}/{photoId}/original.{ext}
{eventId}/{photoId}/incoming...
{eventId}/{photoId}/go-...-display.jpg
{eventId}/{photoId}/go-...-thumb.jpg
{eventId}/archive/...
```

# Rationale

**One set of credentials:** A single bucket means one IAM policy, one access key pair, and one set of environment variables (`S3_BUCKET`, `S3_ACCESS_KEY`, `S3_SECRET_KEY`). Creating a new event requires no IAM changes.

**Event cleanup:** Deleting an event schedules cleanup under its `{eventId}/` prefix. Cleanup retries storage failures rather than making the database deletion and every object deletion one atomic operation.

**Self-hosting simplicity:** Minio's bucket creation happens once at startup via the `minio-init` container. No automation is needed to provision per-event buckets.

**No S3 bucket limits:** AWS accounts have a default limit of 100 S3 buckets. A busy installation with thousands of events would hit this limit if each event had its own bucket.

# Trade-offs Accepted

- **IAM granularity:** The application's shared credentials span the bucket. Separate per-event credentials and policies would require additional provisioning.
- **Bucket-level encryption/retention policies:** Cannot be set per-event. Accepted for the same reason.

# Alternatives Considered

**One bucket per event:** Provides stronger isolation and simpler per-event IAM. Rejected due to the AWS bucket count limit and the operational overhead of bucket creation/deletion on every event lifecycle.

# Citations

[1] [Storage architecture](/architecture/storage.md)
[2] [Presigned URLs decision](/decisions/presigned-urls.md)
