---
type: Architecture
title: Authentication & Authorization
description: BetterAuth-compatible admin sessions and per-gallery JWT cookies.
tags: [auth, betterauth, jwt, sessions]
timestamp: 2026-07-03T00:00:00Z
---

# Authentication layers

The Go application implements the existing BetterAuth-compatible credential and session formats using PostgreSQL user, account and session rows. The seed command creates the initial administrator; public registration is disabled. Admin handlers validate the signed session cookie and its stored session.

A successful gallery password check issues a signed JWT in an HttpOnly, SameSite=Lax `gallery_{slug}` cookie. The cookie has path `/`, but its token identifies one event and the server checks that event and its password version on each protected gallery request. A password change advances the version and revokes older guest cookies; existing versionless cookies remain valid until that gallery's password changes. Guests do not have user accounts. Secure cookies are controlled by `PIXSHAR_SECURE_COOKIES`.

Keep `BETTER_AUTH_SECRET`, the public origin and cookie configuration stable when migrating existing installations. `GALLERY_ENCRYPTION_KEY` protects stored gallery passwords; changing it without a migration makes existing encrypted passwords unreadable. Laravel also requires a stable `APP_KEY` for its own encrypted cookies.

See [Gallery Sessions](/decisions/gallery-sessions.md) and [Gallery Password Encryption](/decisions/gallery-password-encryption.md).
