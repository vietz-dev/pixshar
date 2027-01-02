---
type: Architecture
title: Archive Generation
description: PostgreSQL-backed incremental ZIP builds with progress leases and fenced publication.
tags: [archive, zip, download, queue, quality]
timestamp: 2026-07-11T00:00:00Z
---

# Variants and parts

Each gallery can have DISPLAY and ORIGINAL download jobs. A part keeps its index and stored photo membership across rebuilds; newly processed photos are assigned to new parts. The planner uses actual S3 object sizes, ZIP overhead and a safety margin against `DOWNLOAD_MAX_PART_BYTES` (default 2 GiB). A single photo larger than the target gets its own part.

Entries are named `{gallery}/{photographer}/{file name}`, with the original format's extension in ORIGINAL and `.jpg` in DISPLAY. Parts built before photos had stored file names keep their `{photo id}.jpg` entries until they are rebuilt.

The Go worker fetches each source object and writes a ZIP in store mode to temporary disk. It uploads the completed file to S3, using multipart upload above 16 MiB, and commits the part only while its claim, revision and lease remain valid. Existing sealed parts remain available while new parts build. Old objects are scheduled for later cleanup.

# Scheduling and recovery

Photo completion debounces both variants. A photo arriving during a build marks the job dirty without canceling its current snapshot. After that snapshot finishes, a later reconcile incorporates the new photo. Deletions and explicit invalidations advance the revision so an obsolete builder cannot publish. Changing or clearing a processed photo's photographer credit advances both revisions and marks only parts containing changed photos stale, because the credit appears in the ZIP path. Saving the same credit does not schedule a build.

A claimed archive gets a two-minute lease. The worker checks its claim every 20 seconds and extends the lease only when it has made progress, such as scanning records, reading photos or uploading bytes. An expired or invalidated claim cannot publish; stalled builds can be reclaimed. Storage failures return the job to a debounced retry rather than making the archive permanently failed.

Deleting a processed photo fences running builders and removes affected and historical archive objects before reporting success, so issued URLs no longer retrieve them. Parts with verified unaffected membership remain available; affected or unverified parts are rebuilt. If deletion fails, the photo stays and the API reports an error. A durable intent makes the next archive status read reconcile affected parts and schedule repair, including after a transaction rollback. See [Download Jobs](/data-model/download-jobs.md) and [Multi-part Archive](/decisions/multi-part-archive.md).
