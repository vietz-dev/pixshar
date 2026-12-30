---
type: Data Model
title: Album entitlements
description: Fixed purchase snapshots, upload reservations and expiration cleanup for paid hosted albums.
tags: [album, quota, retention]
---

# Catalogue and activation

Paid albums are opt-in. The server snapshots one versioned gross-EUR offer per album: 5 GB for 90 or 365 days and 25 GB for 90 or 365 days. A purchase remains pending until a trusted verified payment activation records its start and fixed expiry. Existing legacy albums that do not require a paid entitlement retain their previous behavior. There are no automatic extensions, renewals or overages.

Manual attestation is independently disabled by default; when enabled, a verified installation administrator records a unique external payment reference and is responsible for independently verifying payment. The activation and reminder schedule are transactional and an identical retry cannot reset the term. The manual path is not a payment-provider integration.

Test-mode Stripe attempts snapshot the buyer, amount, currency and tax basis in `pixshar_checkout_payment`. Purchases retain buyer information if their event is deleted. `pixshar_stripe_event`, `pixshar_stripe_capture` and `pixshar_stripe_dispute` record verified events, captures and disputes; `pixshar_payment_notification` is a retryable outbox. Reconciliation claims pending sessions with leases, but a provider-reported payment waits for matching signed webhook evidence. Duplicate or mismatched captures and uncertain adverse outcomes are held for review. Refund and dispute holds stop new uploads and photo-worker claims without deleting photos or blocking active media and exports. Stripe test activation is separately disabled by default and must remain held pending the documented proof and seller decisions.

# Usage and lifecycle

An event-row lock serializes original-byte reservations and per-attempt staging reservations before direct-to-private-S3 upload grants are signed. Accepted originals consume the purchased limit; renditions, archive parts, old versions and incomplete multipart parts are tracked for internal storage cost rather than customer quota. The worker reconciles storage with processed originals and staging reservations and pauses new uploads on drift or scan failure, while permitting active-album export. Abandoned and deleted photo reservations are released only after the relevant cleanup safeguards.

The fixed expiry caps grants and gates reads, writes and worker publication. The worker schedules reminders for 30, 7 and 1 day before expiry, then removes expired media and archive records and repeatedly purges their object versions and multipart uploads. The operational deadline is seven days; storage or worker failures are retryable and require monitoring. Purchase cleanup state survives deletion of a purchased album. Backups and restore need independent operator controls; see [paid album operations](../../docs/paid-albums.md).
