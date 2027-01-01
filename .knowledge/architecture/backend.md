---
type: Architecture
title: Backend
description: Laravel Go serves pages and the API; a separate process handles photo and archive work.
tags: [backend, go, laravel, postgres]
timestamp: 2027-01-01T00:00:00Z
---

# Runtime

The standalone Go binary serves both the Inertia frontend and API. Its compiled frontend and eight SQL migrations are embedded in the binary. PostgreSQL stores application and worker state; S3-compatible storage holds original photos, renditions and archives.

# Processes

`serve` handles HTTP requests and gallery/admin authorization. `pixshar:work` runs two photo processors, an archive processor, upload-recovery probes and object cleanup, plus paid-album inventory reconciliation, abandoned-reservation release, expiry and deleted-album purge, export reminders, Stripe session reconciliation (`reconcileStripePayment`) and retryable payment notifications (`sendPaymentNotification`). Both processes use the same binary and database. PostgreSQL row claims, leases and fenced publication coordinate worker replicas.

PostgreSQL also retains idempotent usage facts for album lifecycle and capacity planning; the private metrics endpoint exposes bounded operational series. See [usage and local monitoring](../../docs/usage-monitoring.md) for what the facts and metrics do and do not measure.

Stripe Checkout is test-only and off by default. Server-owned purchase snapshots drive the hosted session; return URLs and provider lookup alone never activate an album. Signed, matching paid webhook evidence is required, and test-mode Stripe activation is separately disabled by default and must remain held pending provider, tax and receipt, reconciliation and adverse-event proof. Refund and dispute events place upload holds without deleting media. See [paid album operations](../../docs/paid-albums.md).

# Live updates

SSE endpoints provide photo and archive updates. Each web process shares one photo-state watcher per active gallery and notifies its photo streams when the snapshot changes. The snapshot includes the album's slug, status and password version, so streams recheck a guest's access as soon as one of them changes. Archive status still polls per stream. Stream slots and the per-guest session limit are per process.

# Input and responses

The Go route handlers validate external input and use scoped admin or gallery authorization. Failures use an appropriate HTTP status and an `{ error: string }` response where the endpoint contract calls for one.
