# Pixshar parity catalog

Baseline commit `c6f58c091ba4723288c3ade179df8b9c1d0184f0`. Sources are paths at that commit unless noted. Checks start with disposable PostgreSQL and S3. Use independently seeded data and credentials.

| ID | Source | Observable acceptance and reproducible check | Port status |
| --- | --- | --- | --- |
| AUTH | `apps/api/src/lib/auth.ts`, `routes/auth.ts`, `middleware/requireAdmin.ts`, `apps/web/src/app/auth/login` | Seeded admin can sign in, fetch session, sign out and return to login. Wrong credentials fail and unauthenticated callers cannot administer. Public registration is disabled. Run `tests/api/auth.test.ts` and `tests/e2e/admin-login.spec.ts`. | BetterAuth service through Laravel. API and browser sign-in verified. Sign-out covered by transition test. |
| EVENTS | `apps/api/src/routes/events.ts`, `apps/web/src/app/admin` | List, create, open, change the gallery password and delete events. Preserve unique slug, admin ID, password hash and encrypted reveal value. Invalid creation and duplicate slug fail. Deletion removes photos and stored objects. Run `tests/api/events.test.ts` and `tests/e2e/event-management.spec.ts`. | List and create native. Detail, password change and delete use the legacy service. API and browser tests cover core CRUD and duplicate rejection. |
| GATE | `apps/api/src/routes/gallery.ts`, `middleware/requireGallerySession.ts`, `apps/web/src/app/gallery/[slug]/page.tsx` | Existing gallery link reaches a password gate. Public info discloses only intended metadata. Unknown slug and bad password fail. Successful unlock scopes a signed cookie to the event with expiry. A guest cookie cannot access another event or admin. Run `tests/api/gallery.test.ts` and `tests/e2e/gallery-flow.spec.ts`. | Native. API and browser password/access tests and legacy-cookie transfer verified. |
| VIEW | `apps/web/src/app/gallery/[slug]/view/page.tsx`, `components/{PhotoGrid,Lightbox,LazyImage}.tsx`, `apps/api/src/routes/gallery.ts` | Responsive gallery shows processed photos, photographer credits, image placeholders, filters, live refresh and keyboard lightbox. Single photo download preserves the original and respects gallery access; verify with two guests, two events and multiple photos. | Native gallery metadata and S3 signing. Single-photo original download uses the legacy service. Transition test compares bytes and exercises keyboard entry. |
| UPLOAD | `apps/api/src/routes/{upload,gallery}.ts`, `lib/{uploadInit,s3,validate}.ts`, `apps/web/src/lib/uploadClient.ts` | Admin and guest select or drop multiple images, guest supplies name, SHA-256 dedups per event. Init returns presigned PUT URLs. Confirm starts processing for landed objects only. Validate type and 50 MiB limit, progress, duplicate, retry and mismatched event. Run `tests/api/upload.test.ts`. | Legacy service through Laravel. API and browser tests verify presigned transfer, completion, guest attribution and dedup. |
| RESIZE | `apps/api/src/jobs/photoResize.ts`, `services/imageProcessor.ts`, `lib/pgboss.ts`, `worker.ts` | Queue survives restart and handles eligible uploads with retries. Original, display and thumb use existing keys. Counts, errors and SSE reflect status. Run `tests/api/photo-lifecycle.test.ts`, check S3 variants and restart with a pending synthetic job. | Legacy worker. Lifecycle suite verifies processing, variants and cleanup. Crash recovery and multi-replica stress remain open. |
| PHOTO-ADMIN | `apps/api/src/routes/{events,upload}.ts`, `apps/web/src/app/admin/events/[id]/page.tsx` | Filter and select photos; download original, bulk edit photographer credit, retry failed items, delete one or many and update gallery counts and archive reconciliation. Exercise with selected photos across two events to check scope. | Legacy service through Laravel. Delete verified by lifecycle suite. Cross-event credit update and confirmation keyboard behavior covered by transition test. Failed-job retry and bulk delete need dedicated coverage. |
| ARCHIVE | `apps/api/src/services/{downloadJob,archivePlanner}.ts`, `routes/{events,gallery}.ts`, `apps/web/src/app/gallery/[slug]/download` | Independent compact and original ZIPs debounce, queue and build; status and SSE expose progress; admin can force, cancel or rebuild. Stable part number/membership and incremented generation support incremental updates and downloaded ticks. Download both variants and inspect ZIP bytes after append and delete. Run `tests/api/{archivePlanner,download}.test.ts` and `tests/e2e/download-page.spec.ts`. | Legacy worker and routes through Laravel. API suite verifies jobs and variants. Transition downloads both populated ZIP variants and checks browser download tracking. |
| OPS | `apps/api/src/index.ts`, `routes/{metrics,backfill}.ts`, `worker.ts`, `docker-compose.yml`, `helm/pixshar` | Health and metrics available on their operational ingress, backfill requires admin. Graceful shutdown, multiple workers, storage settings and deployments maintain service behavior. Probe both health endpoints, metrics and backfill with and without auth. Run `tests/api/health.test.ts`. | Health native, metrics and backfill forwarded. Health, metrics and backfill access checked. Backfill write, Helm deployment and failover remain open. |
| LOCALE | `apps/web/messages/{de,en}.json`, `src/i18n/request.ts` | Existing German and English flows remain usable. Check keyboard, touch viewport, empty, loading and error states in the rendered browser. | Existing English and German catalogs. German locale prop proven in Rust. Desktop keyboard, mobile loading, error and empty states checked in Chromium. |
| DATA | `apps/api/prisma/schema.prisma` and eight migrations, `lib/{auth,crypto,s3}.ts` | Run Prisma migrations in a disposable database, seed synthetic legacy user, event and photos through old interfaces, then point the port at the copy. Existing IDs, URLs, credentials, admin ownership, cookie semantics, media keys, job parts, and external API callers remain compatible. Verify original bytes and screenshot unchanged share URLs. | Verified in both directions. Additive migrations on a separate restored synthetic database preserved IDs, S3 keys and display byte digests. |

## Scope evidence

Use app code and executed tests to adjudicate dated notes in `CLAUDE.md` and `README.md`. The running schema is PostgreSQL. pg-boss owns resize jobs, and the upload API uses init/complete, unlike the early single-upload route in the briefing. `.knowledge/concepts/` describes candidate cloud export, KEDA and ZIP TTL work. `BACKLOG.md` is planning evidence. The parity catalog follows active implementations.

The initial transition design retains the existing database schema and S3 object keys, including case-sensitive fields and archive part membership. Apply new framework migrations separately. Preserve the active BetterAuth and gallery signing semantics until a compatible replacement is verified. For a synthetic transition, run the old deployment against its own fixture database and bucket, verify the existing share URL, bring up the new application against the same disposable fixture services and compare API payloads and object bytes.


## Route inventory

Paths below are relative to the existing public origin. The first column identifies the active implementation in the baseline.

| Source | Paths and access | Runtime in the port |
| --- | --- | --- |
| `apps/web/src/app/page.tsx` and `auth/login` | `/` redirects to `/admin`. `/auth/login` is public. | Laravel Inertia |
| `apps/web/src/app/admin` | `/admin`, `/admin/events/new`, `/admin/events/{id}`, `/admin/tools`. API access requires the admin session. | Laravel Inertia |
| `apps/web/src/app/gallery` | `/gallery/{slug}`, `/gallery/{slug}/view`, `/gallery/{slug}/download`. Private data requires the scoped JWT cookie. | Laravel Inertia |
| `apps/api/src/routes/auth.ts` | `/api/auth/*` forwards BetterAuth methods for sign-in, session and sign-out. No public registration is configured. | Bun service |
| `apps/api/src/routes/gallery.ts` | `GET /api/gallery/{slug}/info`, `POST /api/gallery/{slug}/unlock`, `GET /api/gallery/{slug}` | Laravel and existing Postgres/S3 |
| `apps/api/src/routes/gallery.ts` | Under `/api/gallery/{slug}`: `POST upload/init`, `POST upload/complete`, `GET photos/stream`, `GET photos/{photoId}/download`, `GET download`, `GET download/stream`. Guest-scoped. | Bun service and worker |
| `apps/api/src/routes/events.ts` | `GET /api/events`, `POST /api/events`. Admin session required. | Laravel and BetterAuth session check |
| `apps/api/src/routes/events.ts` | Under `/api/events/{id}`: detail and delete, `PATCH password`, `PATCH photos`, `DELETE photos`, `DELETE photos/{photoId}`, `POST photos/retry`, `GET photos/{photoId}/download`, `GET download/status`, `GET download/status/stream`, `POST download/build-now`, `POST download/rebuild-all`, `POST download/cancel`. Admin session required. | Bun service and worker |
| `apps/api/src/routes/upload.ts` | Under `/api/upload/events/{id}/photos`: `POST init`, `POST complete`, `GET status`, `GET status/stream`. Admin session required. | Bun service and worker |
| `apps/api/src/routes/backfill.ts` | `GET /api/admin/backfill/status`, `POST /api/admin/backfill/start`. Admin session required. | Bun service |
| `apps/api/src/index.ts`, `routes/metrics.ts`, `worker.ts` | `/health`, `/api/health`, `/metrics`, worker health and metrics on the worker's own listener. Keep operational ingress private. | Laravel health, Bun API and worker metrics |

The login's “Forgot?” text has no reset action at the baseline. Event editing is the gallery-password change in the live route. The project already runs uploads, downloads and gallery pages that older setup notes list as planned. The frontend audit also found a guest upload area advertising a drop action without handling it. The shared React component now handles the drop and offers a keyboard-operable picker.

## Compatibility and observed boundaries

- Preserve the Prisma tables and their original identifiers, timestamps, account relationships, object keys and archive membership. New events use opaque 25-character IDs. Event creation stores the same NFKC scrypt parameters and AES-GCM `enc1` envelope as the existing application. Laravel signs HS256 guest cookies with the existing key and checks gallery identity and expiry. The test verifies both applications can consume the other's data.
- The beta's native rate limiter replenishes quota gradually. The legacy limiter uses fixed windows. Native auth includes the gallery slug and caller IP in its key. Configure trusted proxies for a future multi-user deployment. The local Tailnet preview uses loopback forwarding.
- The restored-copy check used `pg_dump -Fc` of the disposable database, excluding Laravel tables added during development. `pg_restore` into `pixshar_restore_20261202` succeeded. Running `migrate --force` applied the three Laravel migrations to that copy. The old gallery slug returned the same event ID, photo IDs and display SHA-256 digests from both copies. The check used the same private fixture bucket.
- The full Rust replacement still requires native BetterAuth compatibility for admin accounts and sessions, mutation and streaming routes, photo-processing and archive workers, backfill, and operational deployment manifests. These paths currently execute the existing services through the Laravel gateway. The rollout and independent device checks remain separate.


## Executed verification

| Target | Command or check | Result |
| --- | --- | --- |
| Baseline `c6f58c0` | `bun run test` | 67 API tests passed. |
| Baseline `c6f58c0` | `bun run test:e2e` | 20 browser tests passed, 2 archive cases skipped. |
| Laravel app | `cargo build --locked`, `cargo run --locked -- migrate --force`, `cargo run --locked -- route:list`, server start | Build and route listing completed. Three migrations applied to both the fixture and restored databases. Health returned 200 locally and through Tailnet. |
| Laravel app | `cargo fmt --check`, `cargo clippy --locked --all-targets -- -D warnings`, `cargo test --locked` | Format and Clippy passed. Two Rust HTTP and Inertia tests passed. |
| React app | `npm run types:check`, `npm run check`, `npm run build` | Typecheck, format, lint and production bundle passed. |
| Laravel HTTP API | `PIXSHAR_TEST_WEB=http://localhost:18080 PIXSHAR_TEST_API=http://localhost:18080 bun run test` | 67 API tests passed. |
| Laravel local browser | `bun run test:e2e` with the port and baseline variables in the runbook | 21 browser tests passed, 2 original archive cases skipped. The added transition test uses two real fixture photos and downloads both ZIP variants. |
| Tailnet browser | Transition spec with both test origins set to the HTTPS Serve URL | Passed Chromium desktop and 390 × 844 touch emulation on this Mac. The browser uploaded directly through the separate TLS S3 endpoint. Anonymous object access returned 403. |
| Restored PostgreSQL copy | Synthetic snapshot, schema migration and gallery comparison | Same event ID, photo IDs and display SHA-256 digests. |

The archive suites use an empty fixture for two legacy cases. Those cases can skip when no usable ZIP is produced. The filled-event transition test checks both ZIP variants, the original photo bytes, part membership counts, and the download's browser tracking. The admin archive cards can show a progress numerator of zero after an archive is ready. This reflects the inherited worker payload and UI.

See the [start and tests runbook](../pixshar-rust/README.md) and [frontend decision](laravel-rust-frontend.md).
