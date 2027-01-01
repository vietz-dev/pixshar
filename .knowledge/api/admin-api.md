---
type: API
title: Admin API
description: Admin-only endpoints for event CRUD, photo management, processing status, and archive control.
tags: [api, admin]
timestamp: 2027-01-02T00:00:00Z
---

# Authentication

All owner endpoints require a valid BetterAuth session cookie obtained via `POST /api/auth/sign-in/email`. By default (self-hosted mode), only seeded `ADMIN` accounts are active and public sign-up is disabled. When `PIXSHAR_HOSTED_MODE=true`, verified `OWNER` accounts can also sign in and manage only their own albums. Installation-wide maintenance endpoints (`/api/admin/backfill/*`) require `ADMIN` role.

# Event Management

## GET /api/events
Returns an array of events owned by the signed-in user (`createdById = session.userId`) with summary info (id, slug, name, status and photo counts).

## POST /api/events
**Body:** `{ name, slug, password, description?, status? }`  
Creates a new event owned by the signed-in user. `status` defaults to `READY` and also accepts `DRAFT`. Slug must be unique and lowercase. Returns `409` on slug conflict. Spaces around a name are removed, and a name of only spaces is refused; the same applies to updates.

## GET /api/events/:id
Returns owner-scoped event details. Active albums include photos with presigned URLs, without private worker fields; pending and expired paid albums return no photos and report `accessState`, with the expired gallery password omitted. Archive status is a separate endpoint.

## GET /api/events/:id/preview
Returns an active album in the shape guests receive from `GET /api/gallery/{slug}`, including for a `DRAFT`. It needs the owner session and no gallery cookie. The page at `/admin/events/:id/preview` uses it together with the owner's photo stream, upload and download endpoints, so previewing neither asks for the gallery password nor opens a draft to guests.

## PATCH /api/events/:id
**Body:** `{ name?, slug?, description?, status?, password?, guestNameRequired? }`

Owner-scoped update for editing share settings (slug, name, description, password) and choosing whether guest uploads require a name, as well as publishing or reverting between `DRAFT` and `READY`. Password updates share the same hashing, encryption, and guest-cookie version bump as `PATCH /api/events/:id/password`.

## GET /api/events/:id/qr
Owner-scoped endpoint returning a `image/png` QR code encoding only `{APP_URL}/gallery/{slug}` (never the gallery password).

## DELETE /api/events/:id
Deletes the event and its photo and archive rows. Storage cleanup is scheduled and retried, including versioned objects and incomplete multipart uploads. A purchased album retains its detached purchase and cleanup state until the prefix is verified empty. This is irreversible.

## PATCH and DELETE /api/events/:id/photos
**Body:** `{ photoIds, photographerName? }` with up to 1,000 IDs; IDs outside the album are skipped. `PATCH` sets or clears the photographer and returns `updated`; `DELETE` returns `deleted`. The owner page sends 200 photos at a time, so that deleting many stored files stays within the 30-second request limit.

## DELETE /api/events/:id/photos/failed
Owner-scoped. Deletes every photo whose status is `FAILED` when the request runs, schedules its storage cleanup and returns `{ success, deleted }`. Photos being uploaded again are left alone.

## POST /api/events/:id/photos/retry
Owner-scoped. Requeues failed photos that were stored before signed uploads had their own staging key, and returns `{ success, requeued }`. Photos uploaded since then cannot be retried and count as zero; remove and upload them again.

# Paid album entitlements

`GET /api/album-offers` publishes the versioned gross-EUR catalogue. `POST /api/events/:id/purchase` creates an owner-scoped immutable offer snapshot or returns the same snapshot on retry. `GET /api/events/:id/entitlement` returns that snapshot, the paid and expiry times, current original-byte reservations, the storage reconciliation hold and a `paymentHold` flag. Payment holds stop new uploads but leave existing media and exports available until expiry; pending or expired purchases cannot access media.

Stripe test checkout is disabled by default. When explicitly configured for hosted paid albums, `POST /api/events/:id/checkout` is owner-scoped and returns a hosted test-session URL. `GET /api/events/:id/payment` reports payment status, review and checkout availability, whether a recorded Stripe activation can be checked for a receipt, and the configured support address. `GET /api/events/:id/receipt` checks that activation against the test-mode provider payment and returns only a verified Stripe-hosted receipt URL; missing or unverifiable receipts are not returned. Both reads are owner-scoped and non-cacheable. The signed webhook activation route is off by default and can be enabled only for configured test checkout. Keep it held pending checkout, tax and receipt, reconciliation, refund and dispute proof; a return URL never activates an album.

`GET /api/admin/draft-refund-policy` returns the clearly provisional policy to signed-in installation administrators only; it is not approved customer-facing terms.

Manual verified-payment attestation is disabled unless both paid albums and manual activation are explicitly enabled. `POST /api/admin/album-purchases/:id/verify-paid` requires a verified installation administrator, `verified: true` and a stable payment reference; a trusted administrator must verify payment outside Pixshar. A repeated reference for the same purchase is idempotent and a reference used for another purchase conflicts. `GET /api/admin/album-purchases/:id/inventory` exposes internal versioned-object and multipart byte totals and reconciliation status to installation administrators only. See [paid album operations](../../docs/paid-albums.md) for retention and safety gates.

# Processing Status & SSE

## GET /api/upload/events/:id/photos/status
Returns current counts: `{ total, pending, processed, failed }`, without reservations whose file has not arrived. Used for the admin progress bar.

## GET /api/upload/events/:id/photos/status/stream
The one SSE stream behind the album page and its Preview. It sends `photo-status`, `photo-new` and `photo-removed` like the guest photo stream, plus `download-status` with the DownloadJob state of each variant, told apart by `quality`. It does not replay events missed while disconnected, so the album page refetches the event on reconnect. The owner’s `photo-status` includes `canRetryFailed`, which reports whether any failed photo meets the retry endpoint’s photo eligibility rules. Keep new owner updates on this stream: over plain HTTP a browser opens at most six connections to a site across all tabs, and every open stream holds one. Each Go web process shares a photo watcher per active gallery; archive status still polls per stream.

# Archive Control

Every action and status endpoint takes a `?quality=DISPLAY|ORIGINAL` selector (default `ORIGINAL`) and targets **one** variant. Each event has two archives (Kompakt / Original); the admin UI renders two independent per-variant panels. See [Download-Varianten](/decisions/download-variants.md).

## GET /api/events/:id/download
Returns both variants and their currently visible ZIP parts with time-limited signed links. The owner needs an active album and an owner session, not a guest gallery cookie. The album page's download chooser uses this endpoint; the SSE counterpart at `/api/events/:id/download/stream` updates the chooser when parts change.

## GET /api/events/:id/download/status?quality=…
Returns the selected variant's DownloadJob state with all progress fields. Unlike the gallery-facing endpoint, this returns `quality`, `totalPhotos`, `partCount`, `totalSizeBytes`, `debounceUntil`, and `failureReason` for the admin UI's detailed panel.

## POST /api/events/:id/download/build-now?quality=…
Skips the debounce wait and queues the pending reconcile immediately for that variant. Only the timer is skipped — it still routes through QUEUED → the FIFO claim. No-op if nothing is pending.

## POST /api/events/:id/download/rebuild-all?quality=…
Marks every part of that variant `STALE` and reconciles, regenerating each part's bytes from its stored membership (membership preserved, so guests aren't forced to re-download unchanged parts).

## POST /api/events/:id/download/cancel?quality=…
Cancels a QUEUED/BUILDING/DEBOUNCING job for that variant. Already-committed (immutable) parts stay downloadable, and the guest payload stops announcing a rebuild.

## GET /api/events/:id/download/status/stream?quality=…
SSE stream for real-time build progress of the selected variant (server-filtered by `quality`), pushed on state changes. The pages read the same states from the owner's photo stream above; this one remains for pages loaded before that change.

# Auth Routes

The Go application exposes BetterAuth-compatible authentication endpoints, including `sign-in/email`, `sign-out` and `get-session`, while retaining the existing credential and session formats.

# Citations

[1] [Gallery API](/api/gallery-api.md)
[2] [Upload API](/api/upload-api.md)
[3] [Auth architecture](/architecture/auth.md)
