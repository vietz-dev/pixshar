---
type: Data Model
title: Event
description: The core gallery entity — a named, password-protected collection of photos.
tags: [data-model, event, gallery]
timestamp: 2026-07-03T00:00:00Z
---

# What an Event Is

An **Event** is the central entity in Pixshar. It represents one occasion (a wedding, a birthday, a corporate event) for which the photographer has set up a private gallery. Everything else — photos, archive jobs, gallery sessions — belongs to an event.

# Fields

| Field | Type | Description |
|---|---|---|
| `id` | String (cuid) | Internal unique identifier |
| `slug` | String (unique) | URL-safe identifier used in all public URLs (`/gallery/{slug}`) |
| `name` | String | Human-readable display name shown to guests |
| `description` | String? | Optional note displayed on the gallery cover page |
| `passwordHash` | String | scrypt hash of the gallery password |
| `status` | String | `DRAFT` (hidden from guests until published) or `READY` (default on creation; photo processing does not overwrite it) |
| `guestNameRequired` | Boolean | Whether guests must provide a nonblank name when starting an upload; defaults to false for existing and new galleries |
| `createdById` | String | FK to the owner/admin User who created the event; all owner APIs scope to this column |
| `createdAt` | DateTime | Creation timestamp |

# Slug Constraints

Slugs must be lowercase, URL-safe, and globally unique across the installation. The admin UI auto-generates slugs from the event name but allows manual override. It spells German umlauts and ß as `ae`, `oe`, `ue` and `ss`, drops other accents, spells letters such as ø, æ and ł as `o`, `ae` and `l`, and suggests `album-` plus six random characters when a name has no Latin letter or digit, such as a Japanese name. Existing slugs are never rewritten. Attempting to create two events with the same slug returns a `409 Conflict`.

# Event Status vs Photo Status

The event status is retained for compatibility and does not track processing. Individual processing status is tracked on each [Photo](/data-model/photos.md) row and reported through the photo-status endpoint.

# Lifecycle

1. Owner or admin creates the event via `POST /api/events` (optionally as `DRAFT`, then publishes via `PATCH /api/events/:id`).
2. Guests unlock a published gallery by submitting the password to `POST /api/gallery/:slug/unlock` (guest photographer name follows the gallery setting).
3. The owner can update share settings (`slug`, `password`, `name`, `description`, `guestNameRequired`) or print a password-free QR code (`GET /api/events/:id/qr`).
4. An owner can delete the event (`DELETE /api/events/:id`); media cleanup is queued for retry, and purchased albums retain a cleanup record until their object prefix is verified empty. Paid albums also lose access at entitlement expiry; the worker purges their media and archive records and sweeps object versions and multipart uploads. See [Album entitlements](/data-model/album-entitlements.md) for retention and backup requirements.

# Citations

[1] [Photos data model](/data-model/photos.md)
[2] [Download Jobs data model](/data-model/download-jobs.md)
[3] [Admin API](/api/admin-api.md)
