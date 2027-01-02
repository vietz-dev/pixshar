---
type: API
title: Upload API
description: Presigned direct-to-S3 upload reservations and durable completion.
tags: [api, upload, s3, presigned]
timestamp: 2026-07-03T00:00:00Z
---

# Flow

The administrator calls `POST /api/upload/events/{id}/photos/init`; a guest calls `POST /api/gallery/{slug}/upload/init` with a valid gallery cookie. Init accepts a `files` array containing names, extensions, content types, sizes and SHA-256 hashes, and returns reservations and signed PUT URLs. A paid album must be active, within its original-byte limit and free of a reconciliation hold. Its original and per-attempt staging budgets are reserved atomically before a length-bound PUT is signed; the grant cannot outlive the album. A response with `singleUse: true` requires the browser to send `If-None-Match: *` with the signed PUT; the storage service must enforce that signed precondition. Owner and guest retries each receive a fresh, separately reserved staging key. Guests may provide a photographer name; when the gallery requires one, initialization rejects an absent or whitespace-only name with `400` and code `GUEST_NAME_REQUIRED`. The browser sends photo bytes directly to private S3.

Init calls are limited per minute and web process: 50 per guest session, 500 for all guests of a gallery together, and 100 for the administrator per event. A call over a limit gets `429` with `Retry-After`, the whole seconds until that limit resets; one refused by the guest's own limit does not count toward the gallery's. The browser tells the person to wait, counts down, and repeats the call by itself after that time, or after a minute when the header is missing. Cancel ends the wait and leaves the photos not uploaded.

The order of `files` is the order the album shows them in. A browser sends at most 200 files per call, so it repeats one `uploadId` (lowercase letters, digits and hyphens, up to 64) in every call of an upload, including retries; files new to the album join the end of that upload. Without an `uploadId`, each call is an upload of its own. A file keeps the place and name of its first reservation.

The browser renews links near expiry for the next group of direct PUTs. If storage refuses a PUT with 403, the browser groups the affected photos into one init request and retries each PUT once with the replacement reservation. Renewals use the normal init limits and do not lengthen the lifetime of a signed link.

The matching `.../photos/complete` or `.../upload/complete` accepts `{ "photoIds": [...], "uploadTokens": { "photo-id": "token" } }`, up to 200 IDs. A guest should send each init response's `uploadToken` for single-photo completion; existing clients without tokens remain supported, and the worker probes all outstanding reservations. A single-photo completion verifies the staged object before responding. A multi-photo completion checks authorization and reservation metadata in one transaction, returns 202 after scheduling verification, and does not reread every object inside the request. Fenced worker probes verify the staged object's declared content type, size and SHA-256 against its reservation before adopting a guest staging key or queueing processing. Missing uploads and uploads that do not match the reservation remain eligible for retry until the reservation expires, then fail and are cleaned up.

If an album is on a payment hold, both init and complete reject new work with `403` and code `ALBUM_PAYMENT_HOLD`. Already signed PUT URLs keep their original expiry, but a successful PUT does not bypass the hold. The browser reports refused completion, and owner and guest upload recovery pauses while the hold applies. The hold does not delete photos or disable existing media and exports before the end of hosting.

The photo worker identifies the format from the verified bytes. A supported photo is processed even when its format differs from the declared one (for example, PNG bytes uploaded as `image/jpeg`). The published original retains its bytes and reserved object key but uses the detected content type, preserving the `image/heif` alias for detected HEIF uploads declared as `image/heif`. Single-photo attachments and Original ZIP entries use the submitted file name with the extension of the detected format; Compact ZIP entries use the same name with `.jpg`. See [Photo](/data-model/photos.md) for how names are kept unique. Positively identified invalid or unsupported images fail processing; temporary storage and converter errors remain retryable.

Guest reservations bind a distinct staging key to each upload attempt and its gallery session. Another session cannot confirm that reservation. Existing original keys are preserved on publication. If completion is interrupted or temporarily unavailable, the browser leaves the staged uploads awaiting confirmation rather than asking to upload them again; recovery probes can confirm them. `GET /api/upload/events/{id}/photos/status` and the corresponding stream expose processing progress to the administrator.

Guest upload reservations retain the submitted name. The reservation whose verified bytes are queued supplies the photo credit; completed photos are not renamed by later duplicate uploads. Legacy in-flight reservations retain their existing photo credit.
