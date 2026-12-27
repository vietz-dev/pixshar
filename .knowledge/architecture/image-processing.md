---
type: Architecture
title: Image Processing
description: PostgreSQL-backed photo claims and ImageMagick processing in a separate Go worker.
tags: [image-processing, queue, worker, postgres]
timestamp: 2026-12-27T00:00:00Z
---

# Processing

The Go worker claims pending photos with PostgreSQL `FOR UPDATE SKIP LOCKED` and a two-minute lease. It reads the original from S3, verifies staged upload metadata and bytes, and invokes ImageMagick to create a display rendition and thumbnail. The worker publishes the original and renditions only while it still owns the claim, then schedules both archive qualities.

Two photo processors run per worker. ImageMagick is limited per command to 96 MiB of memory, 96 MiB of mapped memory, 1 GiB of temporary disk and one thread. Input is capped at 50 MiB and 16,000 pixels per axis. The previous 45-megapixel cap is removed; the 48.8- and 60.2-megapixel fixtures are exercised together in a 512 MiB Linux container.

# Retry and recovery

Temporary converter, filesystem and object-store failures return the photo to `PENDING` with bounded backoff instead of exhausting a fixed attempt count. Positively identified invalid image data is marked `FAILED`. When an older decoder reports a PNG short read or returns no image without a cause, the worker checks the local PNG or HEIC container for truncation. An inconclusive or incomplete diagnostic stays retryable. Expired claims can be reclaimed after a crash. Staged originals are checked again before publication, including size and SHA-256; a mismatch stays pending for recovery rather than publishing unverified bytes.

Upload reservation probes and object cleanup also run in the worker. Before adopting old queued deliveries, stop legacy writers and run `pixshar:adopt-legacy-jobs --legacy-drained`.
