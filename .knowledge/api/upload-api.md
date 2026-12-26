---
type: API
title: Upload API
description: Presigned direct-to-S3 upload reservations and durable completion.
tags: [api, upload, s3, presigned]
timestamp: 2026-07-03T00:00:00Z
---

# Flow

The administrator calls `POST /api/upload/events/{id}/photos/init`; a guest calls `POST /api/gallery/{slug}/upload/init` with a valid gallery cookie. Init accepts a `files` array containing names, extensions, content types, sizes and SHA-256 hashes, and returns reservations and signed PUT URLs. Guests also provide a photographer name. The browser sends photo bytes directly to S3.

The matching `.../photos/complete` or `.../upload/complete` accepts `{ "photoIds": [...] }`, up to 200 IDs. A single-photo completion verifies the staged object before responding. A multi-photo completion checks authorization and reservation metadata in one transaction, returns 202 after durably queueing, and does not reread every object inside the request. The worker verifies the selected object's type, size and SHA-256 before publishing it; a mismatch cannot become a published photo and remains retryable.

Guest reservations bind a staging key to the gallery session. Another session cannot confirm that reservation. Existing original keys are preserved on publication, and recovery probes handle interrupted completion requests. `GET /api/upload/events/{id}/photos/status` and the corresponding stream expose processing progress to the administrator.
