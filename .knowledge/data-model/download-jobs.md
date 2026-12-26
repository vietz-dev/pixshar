---
type: Data Model
title: Download Jobs
description: Per-gallery, per-quality archive jobs and immutable part membership.
tags: [data-model, download, archive, queue]
timestamp: 2026-07-11T00:00:00Z
---

# Jobs and parts

Each event can have a DISPLAY and an ORIGINAL `DownloadJob`. A job records its status, photo and part counts, progress and debounce timestamps. `DownloadArchivePart` stores each part's index, key, size, generation and membership signature; entry rows record photo membership. Sealed parts retain their indices and membership across append reconciliations.

# Worker claims

The Go worker claims eligible jobs with `native_claim`, `native_revision` and `native_lease_until`. It renews a live lease only after observed progress. `native_dirty` records photos arriving during the running snapshot, so the snapshot can finish before another reconcile. Deletion or an administrative invalidation advances the revision and fences stale publication.

A successful build becomes `READY`, or returns to `DEBOUNCING` when the snapshot became dirty. An operational archive error returns to a debounced retry. Expired claims can be reclaimed. Existing legacy status values, including `FAILED` and `CANCELLED`, remain in the schema and API.

See [Archive Generation](/architecture/archive-generation.md) and [Durable Queue](/decisions/durable-queue.md).
