---
type: Data Model
title: Photo
description: A gallery photo and its durable processing state.
tags: [data-model, photo, processing]
timestamp: 2026-07-03T00:00:00Z
---

# Photo

A photo row is created during upload reservation and retains the event ID, photographer credit, original/display/thumbnail keys, uploader, file hash, status and timestamps. `(eventId, fileHash)` provides deduplication. Existing IDs and object keys are preserved during migration.

New native reservations also use `native_upload_key` and `native_expected_size`. `native_received_at` records that the browser confirmed a batch whose bytes are not verified yet. `native_ready_at`, `native_claim` and `native_lease_until` schedule and fence processing. `attempts` and `lastError` record retry history. The `sizeBytes` value is a media aggregate, not just the original file size.

`createdAt` is the start of the upload the photo belongs to, shared by all its photos. `native_upload_id` identifies that upload when it spans several requests, and `native_upload_position` is the photo's place in it.

`native_file_name` is the submitted file name without its extension, made safe as a single path segment. It is unique in the album regardless of case, format and photographer (`IMG_4821`, `IMG_4821 (2)`) and never changes, because ZIP parts are built at different times and must not overwrite each other's photos when unpacked together. `native_original_format` is the format the worker detected. Photos from before these columns existed download under their ID with the extension of their object key.

# Lifecycle

`PENDING` includes uploads awaiting completion or a retry. One that is neither confirmed nor ready is an unsent reservation: it is not counted or listed as a photo, and the row is deleted once it expires with nothing stored. A worker claims a ready row as `PROCESSING`; a successful fenced publish sets `PROCESSED` and the rendition keys. Invalid image data can become `FAILED`; the owner can remove failed photos together. Operational failures return to `PENDING` with bounded backoff, and expired claims can be reclaimed.

Only processed photos appear in newly planned archives. See [Image Processing](/architecture/image-processing.md), [Storage](/architecture/storage.md) and [Upload API](/api/upload-api.md).
