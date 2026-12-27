---
type: Decision
title: Per-gallery JWT cookies for guests
description: Guests authenticate with a short-lived JWT cookie scoped to one event, rather than user accounts.
tags: [decision, auth, guests, jwt]
timestamp: 2026-07-03T00:00:00Z
---

# Decision

Guests unlock a gallery by entering a password. On success, they receive a single `HttpOnly` JWT cookie scoped to that one event's slug. No user account is created. No email is collected.

# Rationale

**Zero friction:** The core guest experience is "receive a link and a password → see photos." Any account creation step (email, verification, password choice) adds friction that causes guests to give up. For event photography, where guests arrive at the URL moments after the photographer shares it, conversion matters.

**No guest accounts:** Pixshar does not require guest email addresses or store guest account credentials. Photo credits can still contain a guest-provided name.

**Simplicity:** Supporting user accounts would require password reset flows, email delivery, session management, and account merge logic (what happens when the same guest attends two events?). A per-event cookie avoids all of this.

**Per-event scoping:** The signed JWT identifies an event and the server checks it against the requested gallery. The cookie path is `/`; the token, not the browser path, enforces event scope.

# Update, 27 December 2026

Changing a gallery password now invalidates its previously issued guest cookies. Per-guest revocation remains unavailable, and already issued direct object URLs remain valid until expiry.

# Trade-offs Accepted

- **No "my photos" view:** Guests cannot log in elsewhere and see all photos they've uploaded across multiple events. This was explicitly out of scope for Pixshar's target use case.
- **Password sharing:** The gallery password is a shared secret. If a guest shares the link + password, anyone can access the gallery. For private event photography this is the same model as sharing a Google Photos album link — accepted.
- **Historical trade-off:** Guest cookies originally remained valid until expiry after a password change. The update above replaces that behavior.

# Alternatives Considered

**Magic link per guest:** Admin enters guest emails; each receives a unique link. Rejected: requires email infrastructure (SMTP), complicates the self-hosting setup, and adds admin overhead per event.

**Standard user accounts:** Guests sign up. Rejected: see "No friction" above, and Pixshar would become a user-management product rather than a photo-sharing product.

# Citations

[1] [Auth architecture](/architecture/auth.md)
[2] [Gallery API](/api/gallery-api.md)
