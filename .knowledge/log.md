# Pixshar Knowledge Bundle — Update Log

## 2027-01-02
* **Change**: The owner's photo stream also carries both ZIP states, so an album page or Preview holds one connection. Updated [admin API](/api/admin-api.md) and [frontend](/architecture/frontend.md).
* **Change**: A gallery link that leads nowhere says so instead of asking for a password, and the ZIP page opened from Preview leads back to it. Updated [gallery API](/api/gallery-api.md) and [frontend](/architecture/frontend.md).
* **Change**: Share links spell letters such as ø, æ and ł as plain letters instead of hyphens. Updated [events](/data-model/events.md).
* **Change**: The owner's album page drops photos deleted in another window, and the full-size view explains a refused download. Updated [frontend](/architecture/frontend.md) and [admin API](/api/admin-api.md).

## 2027-01-01
* **Change**: Unsent upload reservations are no longer counted as photos and are deleted on expiry, owners can remove failed photos, and the browser refuses unsupported files, asks before a running upload is left and measures its speed. Updated [upload API](/api/upload-api.md), [admin API](/api/admin-api.md) and [photos](/data-model/photos.md).
* **Change**: Owners preview an album, including a draft, with their own session instead of the gallery password. Updated [admin API](/api/admin-api.md) and [frontend](/architecture/frontend.md).
* **Change**: Albums keep the order photos were picked in, and originals download under their own file name and real extension. Updated [photos](/data-model/photos.md), [upload API](/api/upload-api.md), [gallery API](/api/gallery-api.md) and [archive generation](/architecture/archive-generation.md).
* **Change**: Suggested share links keep German letters readable and are never empty. Updated [events](/data-model/events.md).
* **Change**: Refused guest requests carry `Retry-After`, and guest pages wait and load again by themselves. Access changes wake photo streams at once. A canceled rebuild is no longer announced to guests. Updated [gallery API](/api/gallery-api.md) and [backend](/architecture/backend.md).
* **Change**: Album names are trimmed, and photo batches of 1,000 IDs are accepted. Updated [admin API](/api/admin-api.md).
* **Change**: Pages translate API errors by status or code, and the theme keeps Chakra's nested color tokens. Updated [frontend](/architecture/frontend.md).

## 2026-12-30
* **Change**: Guest upload starts are limited per gallery session, with a higher ceiling for the whole gallery. Updated [upload API](/api/upload-api.md).
* **Update**: Distinguished wrong-password limits from total unlock limits in the [gallery API](/api/gallery-api.md).

## 2026-12-27
* **Update**: Clarified which decoder failures are final in [image processing](/architecture/image-processing.md).

## 2026-12-26
* **Update**: Corrected [admin API](/api/admin-api.md), [upload API](/api/upload-api.md), [event status](/data-model/events.md), and Silo storage references in [overview](/overview.md), [storage](/architecture/storage.md), [bucket decision](/decisions/single-s3-bucket.md), and [presigned URL decision](/decisions/presigned-urls.md).

## 2026-12-25
* **Change**: Updated the architecture and API records for the standalone Laravel Go binary, embedded assets and migrations, PostgreSQL worker claims, deferred batch verification, and progress-based archive leases. The former Bun and Rust implementations remain in Git history.
* **Correction**: Gallery cookies use path `/` and are scoped by their signed event claim. Password changes do not immediately revoke existing guest cookies. Existing valid object keys remain supported.

## 2026-09-20
* **Change**: The web app migrated to **Chakra UI v3** for components and layout, replacing inline styles and undeclared CSS variables. A single theme module now owns all colors, radii, fonts, shadows and gradients behind semantic token names; overlays share one dialog primitive; toasts moved to Chakra's toaster. Dark mode stays deferred but is now a one-file change. Updated [frontend](/architecture/frontend.md).

## 2026-07-03
* **Initialization**: Created foundational OKF bundle covering product overview, architecture, data model, API, and architectural decisions.
* **Creation**: Added [overview](/overview.md), [frontend](/architecture/frontend.md), [backend](/architecture/backend.md), [storage](/architecture/storage.md), [auth](/architecture/auth.md), [image processing](/architecture/image-processing.md), [archive generation](/architecture/archive-generation.md).
* **Creation**: Added data model concepts for [events](/data-model/events.md), [photos](/data-model/photos.md), [download jobs](/data-model/download-jobs.md).
* **Creation**: Added API concepts for [gallery](/api/gallery-api.md), [admin](/api/admin-api.md), [upload](/api/upload-api.md).
* **Creation**: Added decision records for [presigned URLs](/decisions/presigned-urls.md), [gallery sessions](/decisions/gallery-sessions.md), [single S3 bucket](/decisions/single-s3-bucket.md), [durable queue](/decisions/durable-queue.md), [multi-part archive](/decisions/multi-part-archive.md).

## 2026-07-05
* **Change**: Archive parts are now **incremental and immutable**. A build no longer rewrites the whole archive on every upload — it appends only newly-uploaded photos as new parts and rebuilds a part in place only when a photo inside it is deleted. Updated [archive generation](/architecture/archive-generation.md), [multi-part archive decision](/decisions/multi-part-archive.md), [download jobs](/data-model/download-jobs.md).
* **Change**: Part identity: each part carries a `membershipSig` (content identity for client download-tracking) and a `generation` (versioned S3 key for old/new coexistence during a rebuild). New `DownloadArchivePartEntry` join table records durable part membership.
* **Change**: Admin controls split — `POST /download/build-now` (skip debounce, keep FIFO) and `POST /download/rebuild-all` (membership-preserving full rebuild) replace `POST /download/build`.

## 2026-07-11
* **Promotion**: [Download-Varianten](/decisions/download-variants.md) shipped — moved from `concepts/` to a Decision. Every event now always builds **two** archive variants, Kompakt (`DISPLAY`, from the display images) and Original (`ORIGINAL`), as two independent per-`quality` `DownloadJob`s. Kompakt is the guest default (opt-in Original); the Kompakt job is created lazily for pre-existing events.
* **Change**: `DownloadJob` gains `quality` with `@@unique([eventId, quality])`; parts inherit the variant; S3 archive keys gain a `{quality}-part-…` segment (legacy `gallery-part-…` = ORIGINAL). Updated [download jobs](/data-model/download-jobs.md), [storage](/architecture/storage.md).
* **Change**: The build trigger fans out over both variants (upload enqueues both; deletion stales both), the FIFO claim key is now `(event, quality)`, and the orphan sweep is variant-scoped. Updated [archive generation](/architecture/archive-generation.md).
* **Change**: `GET /api/gallery/:slug/download` returns both variants in one payload (Kompakt default); admin status/build-now/rebuild-all/cancel take a `?quality=` selector; the admin panel renders two per-variant panels and the guest page a Kompakt/Original toggle. Updated [gallery API](/api/gallery-api.md), [admin API](/api/admin-api.md).
