---
type: API
title: Gallery API
description: Guest gallery unlock, photo access, uploads and archive downloads.
tags: [api, gallery, guests]
timestamp: 2027-01-01T00:00:00Z
---

# Gallery access

`GET /api/gallery/{slug}/info` returns public gallery information for non-`DRAFT` galleries; paid albums must also have an active entitlement. `POST /api/gallery/{slug}/unlock` checks the same access conditions and the password before issuing a signed per-event `gallery_{slug}` cookie. Other gallery endpoints require that cookie, check the event's active access and reject a token for another event. The current cookie path is `/`; the signed event identifier enforces scope.

Each process allows five wrong passwords per minute per gallery and client address. In-flight checks temporarily reserve slots so simultaneous guesses cannot exceed that allowance; correct passwords release their slots. A separate ceiling of 120 unlock attempts per minute per client address across galleries bounds password hashing.

`GET /api/gallery/{slug}` returns gallery metadata including `guestNameRequired`, processed photos with signed S3 URLs, and album-scoped `photoCounts` (`{ total, pending, processed, failed }`). `GET /api/gallery/{slug}/photos/stream` streams `photo-new` updates, `photo-removed` updates (`{ ids }`, the photos an owner deleted) and album-scoped `photo-status` count snapshots from the shared per-album watcher (counts reflect the whole album, not only one guest's uploads). `GET /api/gallery/{slug}/photos/{photo}/download` provides a signed original-photo download, or `404` once the photo is deleted.

# Uploads and archives

Guests reserve direct S3 PUTs through `POST /api/gallery/{slug}/upload/init` and confirm photo IDs through `POST /api/gallery/{slug}/upload/complete`; see [Upload API](/api/upload-api.md). `GET /api/gallery/{slug}/download` returns DISPLAY and ORIGINAL archive variants and their parts. The matching `/download/stream` endpoint sends archive updates.

Signed GET URLs last at most one hour and PUT grants at most 15 minutes; paid-album grants end no later than the entitlement expiry. A valid cookie from another gallery does not grant access.

Guest upload policy: `GET /api/gallery/{slug}/upload/policy` requires the event-scoped guest session and returns `{ "guestNameRequired": boolean }` without photo metadata. The response is private and not cacheable.
