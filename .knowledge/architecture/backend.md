---
type: Architecture
title: Backend
description: Laravel Go serves pages and the API; a separate process handles photo and archive work.
tags: [backend, go, laravel, postgres]
timestamp: 2026-07-03T00:00:00Z
---

# Runtime

The standalone Go binary serves both the Inertia frontend and API. Its compiled frontend and eight SQL migrations are embedded in the binary. PostgreSQL stores application and worker state; S3-compatible storage holds original photos, renditions and archives.

# Processes

`serve` handles HTTP requests and gallery/admin authorization. `pixshar:work` runs two photo processors, an archive processor, upload-recovery probes and object cleanup. Both processes use the same binary and database. PostgreSQL row claims, leases and fenced publication coordinate worker replicas.

# Live updates

SSE endpoints provide photo and archive updates. The current implementation polls gallery state per viewer; it does not use a shared PostgreSQL notification fan-out. Connection limits are per process.

# Input and responses

The Go route handlers validate external input and use scoped admin or gallery authorization. Failures use an appropriate HTTP status and an `{ error: string }` response where the endpoint contract calls for one.
