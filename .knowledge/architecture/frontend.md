---
type: Architecture
title: Frontend
description: React and Inertia pages styled with Chakra UI v3, embedded in the Go application.
tags: [frontend, react, inertia, chakra-ui]
timestamp: 2026-09-20T00:00:00Z
---

# Technology

The Go application serves an Inertia React frontend. Vite builds the pages and styles from `pixshar-go/frontend`; the binary embeds the resulting manifest and assets. The browser renders interactive pages, uses the shared API client and uploads photo bytes directly to S3 using signed URLs.

# Styling and language

Chakra UI v3 and Emotion provide components, layout and styling. The theme defines semantic colors and named radii; component code uses those names rather than raw values. The `PhotoGrid` virtualizer owns its measured geometry. English and German messages are in `pixshar-go/frontend/messages`, and the frontend uses `use-intl` through its compatibility adapter.

# Live updates and routes

The browser consumes server-sent events for photo and archive state. The principal routes are `/auth/login`, `/admin`, `/admin/events/new`, `/admin/events/{id}`, `/gallery/{slug}`, `/gallery/{slug}/view`, and `/gallery/{slug}/download`. Admin routes require an admin session; gallery contents require a gallery cookie.
