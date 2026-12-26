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

Browsers PUT and GET directly to S3 using signed URLs. PUT reservations last 15 minutes; generated GET URLs last one hour. The bucket must allow browser CORS for the application origin but need not be public. Cleanup is queued in PostgreSQL so it can be retried after temporary storage failures. Configure an S3 lifecycle policy for abandoned multipart uploads, which can remain after a forced process termination.
