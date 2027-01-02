---
type: Architecture
title: Frontend
description: React and Inertia pages styled with Chakra UI v3, embedded in the Go application.
tags: [frontend, react, inertia, chakra-ui]
timestamp: 2027-01-02T00:00:00Z
---

# Technology

The Go application serves an Inertia React frontend. Vite builds the pages and styles from `pixshar-go/frontend`; the binary embeds the resulting manifest and assets. The browser renders interactive pages, uses the shared API client and uploads photo bytes directly to S3 using signed URLs.

Keep the frontend `tsconfig.json` paths and `vite.config.ts` aliases aligned so the standalone type check sees the same navigation, links, translations, and confirmation dialog as the browser.

# Styling and language

Chakra UI v3 and Emotion provide components, layout and styling. The theme defines semantic colors and named radii; component code uses those names rather than raw values. `bg`, `fg` and `border` are declared with `DEFAULT`, because a flat value removes Chakra's nested tokens (`fg.error`, `bg.panel`) from its own components. `fgMuted` and `fg.muted` are the same CSS variable and need the same value, as do `fgSubtle` and `fg.subtle`. The `PhotoGrid` virtualizer owns its measured geometry. English and German messages are in `pixshar-go/frontend/messages`, and the frontend uses `use-intl` through its compatibility adapter. The API answers in English only, so pages choose a translated message from the response status or error code and never show the API's text.

# Live updates and routes

The browser consumes server-sent events for photo and archive state. An album page, a Preview and a ZIP page hold one stream each, so several owner tabs fit in the six connections a browser opens to a site over plain HTTP. The full-size photo view identifies its photo by id, so photos that arrive or leave never swap the open one; a removed photo is replaced by a message while Next and Previous still lead to its neighbors. This holds for guests and for an owner whose photo was deleted in another window; an owner who deletes the open photo moves on to the next one. A refused download names its reason in a toast. The principal routes are `/auth/login`, `/admin`, `/admin/events/new`, `/admin/events/{id}`, `/admin/events/{id}/download`, `/admin/events/{id}/preview`, `/gallery/{slug}`, `/gallery/{slug}/view`, and `/gallery/{slug}/download`. Admin routes require a signed-in session. The ZIP chooser is shared, but its owner route and APIs require ownership of an active album, while the guest route uses a gallery cookie. Opened from Preview it carries `?from=preview`, so its back link returns there. The gallery view is shared the same way: an owner's Preview opens it at the admin route with the owner session, for drafts too. The guest link still asks the owner for the gallery password, so an owner can check it as a guest would. A guest link without an open gallery, whether mistyped, replaced, unpublished or expired, says there is no gallery there and shows no password form.

# Storefront preview

`PIXSHAR_STOREFRONT_ENABLED` enables the public German storefront at `/` and the read-only sample at `/demo`; both are off by default. Prices come from the server catalogue, and `/demo/qr` encodes only the configured origin and demo path. Policy URLs and the support address are configured separately. The purchase selector is available only in the isolated Stripe test mode; this does not enable customer sales.
