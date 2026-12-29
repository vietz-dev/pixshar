---
type: API
title: Gallery API
description: Guest gallery unlock, photo access, uploads and archive downloads.
tags: [api, gallery, guests]
timestamp: 2026-07-03T00:00:00Z
---

# Gallery access

`GET /api/gallery/{slug}/info` returns public gallery information for non-`DRAFT` galleries (`404` while an album is in `DRAFT`). `POST /api/gallery/{slug}/unlock` checks the password and issues a signed per-event `gallery_{slug}` cookie. Other gallery endpoints require that cookie, verify the event is not in `DRAFT`, and reject a token for another event. The current cookie path is `/`; the signed event identifier enforces scope.

`GET /api/gallery/{slug}` returns gallery metadata including `guestNameRequired`, processed photos with signed S3 URLs, and album-scoped `photoCounts` (`{ total, pending, processed, failed }`). `GET /api/gallery/{slug}/photos/stream` streams `photo-new` updates and album-scoped `photo-status` count snapshots from the shared per-album watcher (counts reflect the whole album, not only one guest's uploads). `GET /api/gallery/{slug}/photos/{photo}/download` provides a signed original-photo download.

# Uploads and archives

Guests reserve direct S3 PUTs through `POST /api/gallery/{slug}/upload/init` and confirm photo IDs through `POST /api/gallery/{slug}/upload/complete`; see [Upload API](/api/upload-api.md). `GET /api/gallery/{slug}/download` returns DISPLAY and ORIGINAL archive variants and their parts. The matching `/download/stream` endpoint sends archive updates.

Signed GET URLs last one hour and PUT reservations last 15 minutes. A valid cookie from another gallery does not grant access.

Guest upload policy: `GET /api/gallery/{slug}/upload/policy` requires the event-scoped guest session and returns `{ "guestNameRequired": boolean }` without photo metadata. The response is private and not cacheable.
