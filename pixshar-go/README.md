# Pixshar with Laravel Go

Pixshar runs from this directory on the same branch as the [Laravel Rust app](../pixshar-rust/README.md). See the [parity matrix and local evidence](../docs/laravel-go-parity.md) for the routes, private preview links, screenshots, and measured limits.

## Build and start

Use Go 1.27.4 and Node 26.8.1. Install ImageMagick 7 with JPEG, PNG, WebP and HEIF delegates for the worker. The preview used 7.1.2-36 on macOS ARM64. The Go module pins the first Laravel Go beta line at `go.laravel.com v0.1.1`. The upstream starter was generated with Laravel CLI 0.4.0, built with Go and npm, and started with its `serve` command. [Laravel Go announcement](https://laravel.com/blog/introducing-laravel-for-go) · [Installation](https://laravel.com/go/docs/installation) · [Inertia](https://laravel.com/go/docs/inertia)

From the repository root, install the shared frontend dependencies if needed and build both the Go executable and its frontend output.

```sh
npm --prefix pixshar-rust ci
pixshar-go/scripts/build-frontend.sh
mkdir -p tmp/go
GOTOOLCHAIN=go1.27.4 go -C pixshar-go build -o ../tmp/go/pixshar-go .
```

The Vite build uses `pixshar-rust/resources/js/app.tsx` and its page resolver, React pages, CSS, navigation adapters and UI SDK confirmation component. The Rust build already sources the Chakra theme, tokens, layout components, API clients and `de.json` / `en.json` from `apps/web`. Go uses that same build configuration with an explicit destination. Only the server-side Inertia HTML template and route registration differ. Go serves its compiled frontend assets from `pixshar-go/public`. Node and Bun are build and test dependencies. The web process uses its own PostgreSQL/S3 clients, and only the Go worker invokes ImageMagick.

Create a new fixture directory and use free ports. The commands below reproduce the local port layout in a fresh environment. The name `pixshar` in this Compose project identifies a bucket in its own MinIO volume.

```sh
python3 pixshar-rust/scripts/prepare-native-fixture.py tmp/go/fixture \
  --postgres 15442 --s3 19012 --s3-console 19013 \
  --web 18110 --web-metrics 18410 --worker-metrics 18411
source tmp/go/fixture/environment
docker compose -p pixshar-go-fixture -f docker-compose.yml \
  -f pixshar-rust/compose.fixture.yml -f pixshar-go/compose.fixture.yml up -d --wait postgres minio
docker compose -p pixshar-go-fixture -f docker-compose.yml \
  -f pixshar-rust/compose.fixture.yml -f pixshar-go/compose.fixture.yml run --rm minio-init

unset DB_CONNECTION
export APP_URL=http://127.0.0.1:18110
export PIXSHAR_TEST_API="$APP_URL" PIXSHAR_TEST_WEB="$APP_URL"
export SESSION_DRIVER=memory CACHE_STORE=memory SESSION_COOKIE=pixshar_go_session
cd pixshar-go
../tmp/go/pixshar-go pixshar:migrate
../tmp/go/pixshar-go pixshar:seed
../tmp/go/pixshar-go route:list
../tmp/go/pixshar-go serve
```

In a second terminal, source the same fixture environment from the repository root and start the worker.

```sh
source tmp/go/fixture/environment
unset DB_CONNECTION
export SESSION_DRIVER=memory CACHE_STORE=memory
cd pixshar-go
PIXSHAR_METRICS_PORT="$PIXSHAR_FIXTURE_WORKER_METRICS_PORT" ../tmp/go/pixshar-go pixshar:work
```

The loopback port distinguishes the Go host from Rust's `localhost` fixture. Cookies are host-scoped, so use the exact URLs in the runbook. For private HTTPS, start a second Go web listener on loopback with an exact Tailnet `APP_URL`, the distinct HTTPS `S3_PUBLIC_ENDPOINT`, `PIXSHAR_SECURE_COOKIES=true`, `PIXSHAR_COOKIE_PREFIX=go_`, `SESSION_COOKIE=pixshar_go_tailnet`, and `SESSION_SECURE_COOKIE=true`. Keep `S3_ENDPOINT` on loopback for internal object requests. Set `PIXSHAR_FIXTURE_S3_ORIGINS` to the comma-separated exact browser origins on the isolated MinIO service. The live preview trusts only its loopback Tailnet proxy. Use [Tailscale Serve](https://tailscale.com/kb/1312/serve) on separate free HTTPS ports for the web and S3 listeners.

## Verify

From the repository root, source the fixture environment and use the exact Go browser origin.

```sh
source tmp/go/fixture/environment
export PIXSHAR_TEST_API=http://127.0.0.1:18110 PIXSHAR_TEST_WEB=http://127.0.0.1:18110
GOTOOLCHAIN=go1.27.4 go -C pixshar-go test -race ./...
GOTOOLCHAIN=go1.27.4 go -C pixshar-go vet ./...
bunx vitest run
bun run test:e2e
node pixshar-go/scripts/seed-comparison.mjs > tmp/go/comparison.json
node pixshar-go/scripts/capture-comparison.mjs tmp/go/comparison.json tmp/go/screenshots
```

Use the same comparison seed script against a fresh Rust fixture started with its runbook. It uploads the same five checked-in synthetic files under the same gallery slug, account, labels and password. The assigned IDs are independent. Compare generated media geometry and rendered pixels using the shared orientation check. Compare original and restored bytes with SHA-256.

## Rehearse upload recovery

Use the Go start steps above with a new fixture directory, free ports and a dedicated Compose project such as `pixshar-upload-fix-go`. Apply `pixshar:migrate` before starting web and worker. From the repository root, source that fixture's environment, set `PIXSHAR_TEST_API` to the exact Go origin and run the rehearsal. It verifies the local Postgres and MinIO port mappings before writing fixtures.

```sh
node pixshar-go/scripts/rehearse-uploads.mjs pixshar-upload-fix-go-postgres-1
```

The rehearsal covers guest resumption of an admin upload, isolation between two sessions and events, staged size and byte checks, abandoned guest PUT recovery, atomic failed-row adoption, rollback of conflicting batches, rejection of imported sibling-photo object keys and the owned/missing/foreign status contract. It downloads the completed originals from MinIO to verify the bytes.

For the expiry and worker-outage cases, leave the fixture web running and keep its workers stopped. Pass the built binary as the second argument. The rehearsal owns its workers and its temporary loopback S3 proxy. The proxy holds a genuine MinIO 404 for guest staging and a wrong-hash response for canonical staging across the end of the grace period. A valid signed PUT lands in MinIO before each deadline. The rehearsal checks that recovery retries and publishes each original once with matching bytes. It also stops a worker, ages the grant and cleanup timestamps for real signed PUTs, and starts two workers. The proxy injects a temporary 503 for one staged object. An expired HTTP Complete stays rejected. Fresh missing or invalid results allow cleanup, and revoked and deleted uploads stay unpublished.

```sh
unset DB_CONNECTION
export SESSION_DRIVER=memory CACHE_STORE=memory
node pixshar-go/scripts/rehearse-uploads.mjs \
  pixshar-upload-fix-recovery-postgres-1 "$PWD/tmp/go-guest-recovery-fixture/pixshar-go"
```

The 15-minute HTTP expiry limits new guest actions. The worker records PostgreSQL time before its S3 check. The worker can release a reservation for missing or invalid bytes when that check started after the latest signed PUT deadline and its one-minute grace period, and its claim and the reservation still match. An earlier check or a storage error keeps the recovery record and stage for retry. Go streams the object once to verify Complete or recovery and reads it again for image processing. Rust's first check uses HEAD. Include the difference in S3 request and byte counts when comparing end-to-end performance.

After the rehearsal exits, start a worker with the same fixture environment to run the focused shared API checks. Use 300 ms between status polls to stay within the Go endpoint's 60 requests per minute during the 15-second media test.

```sh
bunx vitest run --expect.poll.interval=300 tests/api/upload.test.ts \
  tests/api/native-contract.test.ts tests/api/photo-lifecycle.test.ts tests/api/media-formats.test.ts
```

## Rehearse restore and worker takeover

To compare a matched restore, start a Rust fixture with Compose project `pixshar-go-rust-check`, seed it with the script, and let both archive qualities reach READY. Once tests and other writes to that fixture have completed, point the restore rehearsal at that Rust origin. It uses a fresh database and bucket within the Go fixture, copies the comparison gallery objects, starts an isolated Go origin and replays cookies issued before the PostgreSQL dump. The rehearsal compares five photos and both ZIPs using the actual application URLs, then stops the temporary Go web process. The database and bucket names are printed for inspection.

```sh
source tmp/go/rust-fixture/environment
node pixshar-go/scripts/verify-restore.mjs \
  pixshar-go-rust-check-postgres-1 pixshar-go-fixture-postgres-1 \
  http://127.0.0.1:19012 "$PWD/tmp/go/pixshar-go" 18114
```

Run the shared worker rehearsal against a fresh Go database named `pixshar_go_worker_check`, bucket `pixshar-go-worker-check`, and web listener `18115`. Keep the worker off before the rehearsal. Use the same environment for the web process and the script, with a matching `APP_URL`, `PIXSHAR_TEST_API`, worker metrics port `18415`, source and destination S3 endpoints, and both credentials. Provision its private bucket, run `pixshar:migrate` and `pixshar:seed`, and import a drained pg-boss schema or create its synthetic delivery table first.

```sql
CREATE SCHEMA pgboss;
CREATE TABLE pgboss.job (
  name text, data jsonb, state text, retry_count int, start_after timestamptz
);
```

```sh
export PIXSHAR_REHEARSAL_ROOT="$PWD/pixshar-go"
export PIXSHAR_REHEARSAL_BINARY="$PWD/tmp/go/pixshar-go"
node pixshar-rust/scripts/rehearse-worker.mjs pixshar-go-fixture-postgres-1
PIXSHAR_TEST_MULTIPART=1 S3_BUCKET=pixshar-go-worker-check \
  go -C pixshar-go test -count=1 -run TestMultipartArchiveAgainstFixture -v ./pixshar
```

For a real handover, use the PostgreSQL/S3 snapshot, writer drain, original secrets, and domain rules in the [Rust transition runbook](../docs/laravel-rust-transition.md). Run Go's `pixshar:migrate` and `pixshar:adopt-legacy-jobs --legacy-drained` on the isolated copy. The SQL migration takes a PostgreSQL advisory lock and preserves IDs and old object keys. Run web and workers against the same Go-owned database and store.

## Prepare the private Go preview update

The existing Tailnet mappings still point HTTPS 18454 to Go web at `127.0.0.1:18111` and HTTPS 18455 to its MinIO at `127.0.0.1:19012`. The current recovery work does not change those mappings. The local Go listener on 18110 and the Tailnet Go listener share the comparison database and worker.

Once the recovery fix is accepted, check that the source tree is clean at the accepted revision and build a separate binary from it. The recovery changes use the existing frontend assets. Keep the existing binary path for rollback. A clean Go build records the source revision in its metadata.

```sh
git status --short --branch
GOTOOLCHAIN=go1.27.4 go -C pixshar-go build -o ../tmp/go/pixshar-go-accepted .
go version -m tmp/go/pixshar-go-accepted
/Applications/Tailscale.app/Contents/MacOS/Tailscale serve status
```

At cutover, drain the Go listeners and old Go worker for that fixture before migration. An old worker can discard expired recovery records. Preserve the existing Go database, bucket, secrets, cookie names and S3 endpoints. The local comparison uses `tmp/go/fixture/environment` and `tmp/go/fixture/go.env`. The Tailnet listener uses the same base environment and `tmp/go/fixture/tailnet.env`. From `pixshar-go/`, source the base environment, clear the Rust-only `DB_CONNECTION`, and run the accepted binary's `pixshar:migrate`. Restart both Go listeners with their respective environment files and the same loopback ports. Start `pixshar:work` with the base environment and the existing worker metrics port. Keep both Serve proxy targets. Verify local and private health, the synthetic admin and guest gallery, and a signed upload/download through HTTPS. The Rust services use their own configuration.
