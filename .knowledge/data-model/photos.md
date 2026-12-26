---
type: Data Model
title: Photo
description: A gallery photo and its durable processing state.
tags: [data-model, photo, processing]
timestamp: 2026-07-03T00:00:00Z
---

# Photo

A photo row is created during upload reservation and retains the event ID, photographer credit, original/display/thumbnail keys, uploader, file hash, status and timestamps. `(eventId, fileHash)` provides deduplication. Existing IDs and object keys are preserved during migration.

New native reservations also use `native_upload_key` and `native_expected_size`. `native_ready_at`, `native_claim` and `native_lease_until` schedule and fence processing. `attempts` and `lastError` record retry history. The `sizeBytes` value is a media aggregate, not just the original file size.

# Lifecycle

`PENDING` includes uploads awaiting completion or a retry. A worker claims a ready row as `PROCESSING`; a successful fenced publish sets `PROCESSED` and the rendition keys. Invalid image data can become `FAILED`. Operational failures return to `PENDING` with bounded backoff, and expired claims can be reclaimed.

Only processed photos appear in newly planned archives. See [Image Processing](/architecture/image-processing.md), [Storage](/architecture/storage.md) and [Upload API](/api/upload-api.md).
