# Laravel Go comparison with Pixshar Rust

The Rust behavior and UI reference is `53c7159939ad91345949122a6c31e96b47f54948`. Both variants are openable in the same editor and branch. The [Go runbook](../pixshar-go/README.md) contains build, fixture, and verification commands. The [Rust parity catalog](laravel-rust-parity.md) and [transition runbook](laravel-rust-transition.md) define the baseline.

## Preview

The synthetic admin is `admin@example.com` with password `changeme`. The shared comparison gallery password is `gallery-fixture`.

| Runtime | Admin fixture | Guest fixture |
| --- | --- | --- |
| Go loopback | [Admin](http://127.0.0.1:18110/admin/events/cb97d0bf42cc910036c63a451) | [Gallery](http://127.0.0.1:18110/gallery/pixshar-comparison) |
| Go Tailnet | [Admin](https://justins-macbook-air.taild72169.ts.net:18454/admin/events/cb97d0bf42cc910036c63a451) | [Gallery](https://justins-macbook-air.taild72169.ts.net:18454/gallery/pixshar-comparison) |
| Rust comparison loopback | [Admin](http://localhost:18113/admin/events/c861d9b41bd6f5ff981ffa383) | [Gallery](http://localhost:18113/gallery/pixshar-comparison) |

The existing Rust preview remains on its original addresses. A separate disposable Rust fixture provided the shared-seed comparison and restore source. Go web runs at loopback ports 18110 and 18111. Its PostgreSQL and MinIO run in Compose project `pixshar-go-fixture` at 15442 and 19012. The Rust comparison uses its own Compose project and ports 15444 and 19014. The Go Tailnet app and MinIO use separate Serve ports 18454 and 18455, with Funnel disabled. Go's local cookie is isolated by its IP host and its Tailnet identity and gallery names use `go_`. PostgreSQL, consoles, and scrape endpoints bind to loopback. Scoped S3 browser CORS allows the two Go preview origins.

Chromium PNGs are local artifacts in [Go loopback](../tmp/go/screenshots), [Go Tailnet](../tmp/go/screenshots-tailnet) and [Rust loopback](../tmp/go/screenshots-rust). Each directory includes admin detail, guest gallery, password gate and archive downloads at 1440 × 940 English desktop and 390 × 844 German mobile. The same Inertia React pages, Chakra styling and UI SDK components serve both variants.

## Status matrix

| Product path | Go implementation and evidence |
| --- | --- |
| Admin and guest sessions | BetterAuth scrypt/NFKC credentials, signed admin cookies and persisted session lifetime, session/account lists and scoped revocation, profile and password changes, disabled public flows, and per-gallery HS256 tokens. Shared API auth tests passed. Restore replayed one short and one persistent session, renewed the persistent row with its original token and decrypted the inherited gallery password. The inherited guest cookie returned the original gallery ID. |
| Event administration, guest gallery and photo mutations | Existing routes and frontend contracts for event CRUD, password rotation, guest unlock, bulk credit changes, deletes, failed-photo retry and private original download. Both variants passed the API and browser suites. |
| Signed uploads and publication | Admin and guest browser clients use bounded metadata batches and S3 PUT signatures. Complete validates object presence, scope and size. The worker verifies staged SHA-256, preserves originals at their contracted key and publishes JPEG variant keys with the claim identifier. Browser and API suites exercised real MinIO. |
| JPEG, PNG, WebP, HEIC and HEIF | ImageMagick 7.1.2-36 decoded all five accepted MIME inputs in the shared suite. Shared Chromium tests verified JPEG EXIF rotation/reflection and rotated HEIF, 1920/400-pixel output, compact ZIP CRC/pixels and SHA-256 preservation of originals. Both runtimes preserve historical original and variant keys. JPEG encoder bytes can differ for newly generated renditions. |
| Photo and download status | Laravel Go SSE emits initial and changed states, new photos, and 15-second heartbeats. Postgres is shared among Go replicas of one fixture. Authorization is rechecked during streams. Backfill uses a PostgreSQL advisory lock and emits progress while generating real thumbnail placeholders. |
| Original and compact ZIPs | Uncompressed ZIP entries and stable indices, versioned archive keys, a membership digest per sealed part, lazy compact jobs, cancellation, rebuild and deletion reconciliation. The shared browser suite checked incremental append, retained markers and second-generation ZIPs. The restore check verified both variants' downloaded bytes and part membership. |
| Worker restart and adoption | Custom PostgreSQL row queue preserves photo and archive state and imports active/retry/created pg-boss deliveries before launch. The shared rehearsal tested duplicate-safe adoption, landed uploads missing complete, terminal invalid input, explicit retry, simulated expired leases after a forced stop, two Go worker processes, cancellation and backfill. Go uses `FOR UPDATE SKIP LOCKED`, fenced publication and private temporary disk. |
| Operations | Public health, blocked unused Laravel endpoints and private metrics tested over separate listeners. Two photo processors and one archive processor per worker. Uploads cap at 50 MiB, 16,000 pixels per axis and 45 megapixels. Archive target is 2 GiB and per-part raw spool cap 4 GiB. SSE caps at 128 concurrent streams for five minutes. |

## Executed checks

- Both loopback runtimes passed 79 shared API checks and 23 shared Chromium checks each. Go Tailnet passed the two focused Chromium checks for uploads, bulk confirmation, orientation, real downloads and archive generations.
- Go passed `test -race ./...`, `vet ./...` and `mod verify`. A 17 MiB synthetic ZIP passed the real multipart S3 round trip and its entry checksum. Go also accepted a 200-file metadata batch and included both Content-Type and Content-Length in the signed PUT headers. A guest stream emitted three heartbeats over 30 seconds.
- Rust's frontend passed its typecheck, Vite Plus check and production build. Go and Rust asset manifests matched byte for byte.
- The matched restore compared five photos, 28 copied objects, both ZIP qualities, and the original admin and guest identifiers. The worker rehearsal passed adoption, retry, fencing and backfill against the isolated Go fixture.

## Comparison profile and boundaries

- Go 1.27.4 darwin/arm64, Laravel Go v0.1.1, official installer CLI 0.4.0. The running Go fixture uses a standard optimized `go build` executable with symbols. Rust fixture uses the existing Rust 1.100.1 debug build. Use matched release profiles and the same workload when measuring later.
- Node 26.8.1, Bun 1.4.3, the same Vite production client bundle configuration, and ImageMagick 7.1.2-36 with HEIC delegates for Go. Rust's Rust-side image library produces its own JPEG encodings. Existing restored media and ZIPs remain byte-identical.
- The auth SDK's default credential and cookie formats support restore. The namespaced Tailnet preview uses a separate cookie namespace. Session identity always reads the database row. Browser session-data cache fields expire on profile and session-cookie updates. Configured OAuth, outbound mail and valid external reset tickets are outside the Pixshar fixture.
- Product quotas are per-process. SSE uses bounded database polling with one-second intervals. Go metrics include HTTP status counts, elapsed-time sums, unlock outcomes, photo processing counts and queue gauges. The metrics names and coverage differ from Rust's complete dashboard series.
- Multipart S3 upload handles ZIPs above 16 MiB. A hard process kill can leave an incomplete S3 multipart upload. Configure abort-incomplete-multipart lifecycle on the eventual bucket. Limits, throughput and resource peak under sustained load on hosted S3, Linux native processing, and actual production ingress are separate acceptance work.
- The restore rehearsal copied a synthetic Rust fixture using the legacy-shaped schema and separately exercised pg-boss adoption with a synthetic delivery table. The authenticated preview and comparison use private local/Tailnet listeners. Production and Helm are outside this run.
