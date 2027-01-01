---
type: Architecture
title: Storage
description: S3-compatible object storage with direct browser transfers and signed URLs.
tags: [storage, s3, minio, presigned-urls]
timestamp: 2026-07-11T00:00:00Z
---

# Object storage

All media lives in one S3-compatible bucket. Docker Compose includes Silo, a MinIO-compatible server; Helm expects an external bucket. The worker uses `S3_ENDPOINT` for object operations, while `S3_PUBLIC_ENDPOINT` can point browsers to a different reachable endpoint for signed URLs.

New native uploads use `{eventId}/{photoId}/incoming...` staging keys and `{eventId}/{photoId}/original.{ext}` for the published original. Worker-generated renditions use claim-specific keys under the photo prefix. Archive part keys live under `{eventId}/archive/` and include quality, part index, generation and claim identity. Existing valid original, rendition and archive keys are retained when migrating; old keys are not rewritten solely because their layout differs.

# Access and cleanup

The optional Garage stack omits Garage's anonymous website listener, including for buckets with an old website setting. Application keys need only read and write permissions. See the [Garage setup and upgrade instructions](../../README.md#optional-garage-storage) for clearing saved website settings without replacing the bucket or its keys.

Browsers PUT and GET directly to private S3 using signed URLs. PUT reservations last at most 15 minutes and generated GET URLs at most one hour; paid album grants are additionally bounded by expiry. Paid originals and each staging attempt reserve capacity before signing, and the worker verifies the received size and hash. Cleanup is queued in PostgreSQL so it can be retried after temporary storage failures. The paid-album worker also inventories object versions and multipart parts, holds uploads on reconciliation errors, and sweeps all versions and incomplete multipart uploads after expiry or deletion. Configure an S3 lifecycle policy for abandoned multipart uploads as an additional safeguard, and verify provider permissions and backup retention before paid activation. See [paid album operations](../../docs/paid-albums.md).
