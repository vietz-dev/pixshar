---
type: Data Model
title: Album entitlements
description: Fixed purchase snapshots, upload reservations and expiration cleanup for paid hosted albums.
tags: [album, quota, retention]
---

# Catalogue and activation

Paid albums are opt-in. The server snapshots one versioned gross-EUR offer per album: 5 GB for 90 or 365 days and 25 GB for 90 or 365 days. A purchase remains pending until a trusted verified payment activation records its start and fixed expiry. Existing legacy albums that do not require a paid entitlement retain their previous behavior. There are no automatic extensions, renewals or overages.

Manual attestation is independently disabled by default; when enabled, a verified installation administrator records a unique external payment reference and is responsible for independently verifying payment. The activation and reminder schedule are transactional and an identical retry cannot reset the term. The manual path is not a payment-provider integration.

# Usage and lifecycle

An event-row lock serializes original-byte reservations and per-attempt staging reservations before direct-to-private-S3 upload grants are signed. Accepted originals consume the purchased limit; renditions, archive parts, old versions and incomplete multipart parts are tracked for internal storage cost rather than customer quota. The worker reconciles storage with processed originals and staging reservations and pauses new uploads on drift or scan failure, while permitting active-album export. Abandoned and deleted photo reservations are released only after the relevant cleanup safeguards.

The fixed expiry caps grants and gates reads, writes and worker publication. The worker schedules reminders for 30, 7 and 1 day before expiry, then removes expired media and archive records and repeatedly purges their object versions and multipart uploads. The operational deadline is seven days; storage or worker failures are retryable and require monitoring. Purchase cleanup state survives deletion of a purchased album. Backups and restore need independent operator controls; see [paid album operations](../../docs/paid-albums.md).
