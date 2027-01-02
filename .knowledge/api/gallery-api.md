---
type: API
title: Gallery API
description: Guest gallery unlock, photo access, uploads and archive downloads.
tags: [api, gallery, guests]
timestamp: 2027-01-02T00:00:00Z
---

# Gallery access

`GET /api/gallery/{slug}/info` returns public gallery information for non-`DRAFT` galleries; paid albums must also have an active entitlement. Any other slug returns the same `404`, so a draft cannot be told apart from a link that never existed. `POST /api/gallery/{slug}/unlock` checks the same access conditions and the password before issuing a signed per-event `gallery_{slug}` cookie. Other gallery endpoints require that cookie, check the event's active access and reject a token for another event. The current cookie path is `/`; the signed event identifier enforces scope.

Each process allows five wrong passwords per minute per gallery and client address. In-flight checks temporarily reserve slots so simultaneous guesses cannot exceed that allowance; correct passwords release their slots. A separate ceiling of 120 unlock attempts per minute per client address across galleries bounds password hashing.

Loading a gallery's photos is limited to 120 requests per minute per gallery and client address, and its download page to 30. These refusals and a refused unlock answer `429` with `Retry-After`; the gallery and download pages wait that long and load again by themselves. `PIXSHAR_TRUSTED_PROXIES` decides which address counts as the client; the [README](../../README.md#reverse-proxies-and-request-limits) lists all limits.

`GET /api/gallery/{slug}` returns gallery metadata including `guestNameRequired`, processed photos with signed S3 URLs, and album-scoped `photoCounts` (`{ total, pending, processed, failed }`). `GET /api/gallery/{slug}/photos/stream` streams `photo-new` updates, `photo-removed` updates (`{ ids }`, the photos an owner deleted) and album-scoped `photo-status` count snapshots from the shared per-album watcher (counts reflect the whole album, not only one guest's uploads). Changing the gallery password, share link or status wakes this stream within about a second, and it then closes for guests who lost access. `GET /api/gallery/{slug}/photos/{photo}/download` provides a signed original-photo download under the photo's stored file name, or `404` once the photo is deleted.

Photos are listed newest upload first, and within one upload in the order picked. Each listed or streamed photo carries `createdAt` and `uploadPosition`, because photos finish processing in any order and an open page has to insert each one at its place.

# Uploads and archives

Guests reserve direct S3 PUTs through `POST /api/gallery/{slug}/upload/init` and confirm photo IDs through `POST /api/gallery/{slug}/upload/complete`; see [Upload API](/api/upload-api.md). `GET /api/gallery/{slug}/download` returns DISPLAY and ORIGINAL archive variants and their parts. The matching `/download/stream` endpoint sends archive updates. `building` and a part's `rebuilding` are true only while a job is waiting or running, so a canceled or failed rebuild leaves the finished parts without announcing a newer version.

Signed GET URLs last at most one hour and PUT grants at most 15 minutes; paid-album grants end no later than the entitlement expiry. A valid cookie from another gallery does not grant access.

Guest upload policy: `GET /api/gallery/{slug}/upload/policy` requires the event-scoped guest session and returns `{ "guestNameRequired": boolean }` without photo metadata. The response is private and not cacheable.
