---
type: Architecture
title: Authentication & Authorization
description: BetterAuth-compatible admin sessions and per-gallery JWT cookies.
tags: [auth, betterauth, jwt, sessions]
timestamp: 2026-07-03T00:00:00Z
---

# Authentication layers

The Go application implements the existing BetterAuth-compatible credential and session formats using PostgreSQL user, account, session, and verification rows. By default (self-hosted mode, `PIXSHAR_HOSTED_MODE=false`), `pixshar:seed` creates the initial `ADMIN` account, public registration and recovery are disabled, and only `ADMIN` accounts can sign in or hold active sessions.

When hosted opt-in mode is enabled (`PIXSHAR_HOSTED_MODE=true`), users register `OWNER` accounts by email (`POST /api/auth/sign-up/email`) without storing a password before mailbox proof; `GET /api/auth/verify-email` is strictly non-mutating for link-preview safety, and `POST /api/auth/verify-email` verifies the single-use SHA-256-hashed token and sets the mailbox holder's chosen password on any device. Password recovery (`POST /api/auth/request-password-reset`, `POST /api/auth/reset-password`) uses single-use hashed tokens, revokes all prior sessions, and serializes with in-flight sign-in. Hosted mode fails closed unless either TLS-enforced SMTP (`SMTP_HOST` + `SMTP_FROM`; `SMTP_TLS=false` is rejected for non-local hosts) or `PIXSHAR_MAIL_OUTBOX_DIR` is configured. Disabling `PIXSHAR_HOSTED_MODE` immediately rejects `OWNER` sign-in and active `OWNER` sessions while the mode is off (without permanently deleting stored session rows, which would become active again if hosted mode is re-enabled before expiry) while preserving seeded `ADMIN` and guest access. `ADMIN_EMAIL` is reserved at public signup, and `pixshar:seed` refuses to promote an existing `OWNER` account.

All owner endpoints scope album reads, writes, photo operations, archive controls, SSE streams, and QR generation strictly to `event.createdById = session.userId`. The owner ZIP chooser uses the same signed session as the owner API. Laravel's web cookie middleware leaves the Pixshar session token and remember preference in their existing format so Pixshar can validate them. Installation-wide backfill endpoints require `native_role = 'ADMIN'`.

A successful gallery password check issues a signed JWT in an HttpOnly, SameSite=Lax `gallery_{slug}` cookie. The cookie has path `/`, but its token identifies one event and the server checks that event and its password version on each protected gallery request. A password change advances the version and revokes older guest cookies; existing versionless cookies remain valid until that gallery's password changes. Guests do not have user accounts. Secure cookies are controlled by `PIXSHAR_SECURE_COOKIES`.

Keep `BETTER_AUTH_SECRET`, the public origin and cookie configuration stable when migrating existing installations. `GALLERY_ENCRYPTION_KEY` protects stored gallery passwords; changing it without a migration makes existing encrypted passwords unreadable. Laravel also requires a stable `APP_KEY` for its own encrypted cookies.

See [Gallery Sessions](/decisions/gallery-sessions.md) and [Gallery Password Encryption](/decisions/gallery-password-encryption.md).
