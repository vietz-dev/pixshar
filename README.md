# Pixshar

Pixshar is a self-hostable, private event photo-sharing application. An administrator creates password-protected galleries; guests can browse and upload photos without creating accounts.

The application is a standalone Laravel Go binary. Its React frontend and PostgreSQL migrations are embedded at build time. Browsers upload and download photos directly from an S3-compatible bucket using short-lived signed URLs.

## Docker Compose

1. Copy `.env.example` to `.env`. Set a unique `APP_KEY`, `BETTER_AUTH_SECRET`, `GALLERY_ENCRYPTION_KEY`, and administrator credentials. The example database and S3 passwords are for local use only.
2. Start the stack with `docker compose up --build`.
3. Open `http://pixshar.localhost:8080` and sign in. The Compose stack initializes PostgreSQL, the S3 bucket and the administrator account before starting the application and worker.

For `APP_KEY`, prefix a randomly generated 32-byte base64 value with `base64:`. Keep it stable across restarts and replicas. Set `APP_URL` to the exact public application origin. Use HTTPS and set `PIXSHAR_SECURE_COOKIES=true` outside local development.

Compose uses PostgreSQL and Silo, a MinIO-compatible S3 server, with persistent volumes. Back up an existing MinIO volume before upgrading. The browser must be able to reach `S3_PUBLIC_ENDPOINT`; it may differ from the internal `S3_ENDPOINT`. Configure the bucket's CORS policy to allow the application origin to use GET, HEAD and PUT and to send the `If-None-Match` header for paid uploads. Do not make the bucket public: signed URLs provide access. Older Compose versions enabled anonymous bucket reads; this upgrade does not remove an existing bucket policy, so review it before relying on gallery privacy.

### Optional Garage storage

The separate `docker-compose.garage.yml` stack runs Garage without an anonymous website endpoint. For a fresh, single-node installation, set unique `GARAGE_RPC_SECRET` (32 bytes, hex-encoded) and `GARAGE_ADMIN_TOKEN` values in your environment or `.env`. Then start Garage and provision a private bucket:

```sh
docker compose -p pixshar-garage -f docker-compose.garage.yml up -d --wait garage
garage() { docker compose -p pixshar-garage -f docker-compose.garage.yml exec -T garage /garage "$@"; }
garage status
garage layout assign -z dc1 -c 1G <node-id-from-status>
garage layout apply --version 1
garage bucket create pixshar
garage key create pixshar-key
garage bucket allow --read --write pixshar --key pixshar-key
```

Keep the generated key ID and secret private. Configure a standalone Pixshar installation with those credentials, `S3_BUCKET=pixshar`, `S3_REGION=us-east-1`, `S3_FORCE_PATH_STYLE=true`, and Garage's S3 endpoint on port `3900` (for example, `http://pixshar-garage.localhost:3900` locally). Use the browser-reachable S3 endpoint for `S3_PUBLIC_ENDPOINT` and the CORS settings described above. Do not configure website hosting for the photo bucket.

For an existing Garage stack, use its original Compose project name and credentials. Do not create a new bucket, change the layout, or delete volumes. Recreate only the Garage container with the updated files, then clear any website setting saved on the existing bucket:

```sh
docker compose -f docker-compose.garage.yml up -d --wait --force-recreate garage
docker compose -f docker-compose.garage.yml exec -T garage /garage bucket website --deny pixshar
```

Pass the same `-p` flag to both commands if you used one when you created the stack. Remove any reverse-proxy route to the old website port `3902`. The S3 endpoint and existing application key remain unchanged.

## Reverse proxies and request limits

Pixshar limits how often one client address can call it, which slows down password guessing and keeps a single address from overloading the server. Each web process counts on its own:

| Action | Limit per client address |
| --- | --- |
| Wrong passwords for one gallery | 5 per minute |
| Unlock attempts across all galleries | 120 per minute |
| Loading one gallery's photos (opening it uses at least two) | 120 per minute |
| Opening one gallery's download page | 30 per minute |
| Single-photo downloads from one gallery | 60 per minute |
| Sign-in attempts | 3 in a row, then a pause of 10 seconds |
| Email verification and password reset, each | 5 per minute |

A refused guest request gets `429` with `Retry-After`. The gallery page then waits and opens by itself. Guests on the same venue Wi-Fi usually share one public address, and so these limits.

Behind a reverse proxy, every request comes from the proxy's address. Until you name that proxy, Pixshar ignores `X-Forwarded-For` and all your guests share one set of limits: five wrong passwords from one guest lock out the others. Set `PIXSHAR_TRUSTED_PROXIES` to the addresses or networks of your proxies, separated by commas:

```sh
PIXSHAR_TRUSTED_PROXIES=10.0.0.5,172.18.0.0/16
```

The proxy must add the client's address to `X-Forwarded-For`. List every proxy in the chain, such as a CDN and the proxy behind it. `*` trusts whichever host connects, so use it only when nothing but your proxy can reach Pixshar; otherwise a client can send its own `X-Forwarded-For` and avoid the limits. Pixshar does not start with an entry that is not an IP address, a network or `*`. Leave the setting empty when browsers connect to Pixshar directly.

## Build and run the binary

Use Go 1.27.5, Node 26.8.1 and ImageMagick with JPEG, PNG, WebP and HEIF support. Set the environment values in `.env.example`, including `DATABASE_URL`, `S3_ENDPOINT`, and `PIXSHAR_MAGICK` when the executable is named `convert` rather than `magick`.

```sh
npm ci --prefix pixshar-go/frontend
sh pixshar-go/scripts/build-frontend.sh
go -C pixshar-go build -o ../pixshar ./
./pixshar pixshar:migrate
./pixshar pixshar:seed
./pixshar serve
# In a separate process, using the same environment:
./pixshar pixshar:work
```

The build script generates `pixshar-go/resources/public/build` before Go compiles the embedded assets. The binary can then run without the frontend source or migration files. The worker needs writable temporary disk for image and archive processing.

## Hosted opt-in mode

By default (`PIXSHAR_HOSTED_MODE=false`), Pixshar runs in single-admin self-hosted mode with public sign-up and password reset disabled. Setting `PIXSHAR_HOSTED_MODE=true` enables email-verified album owner sign-up (`/auth/signup`, where owners choose their first password after opening the verification link on any device, with non-mutating link-preview checks) and password recovery (`/auth/forgot-password`), with strict per-owner album isolation and draft/publish share controls. Hosted mode fails closed unless a mail transport is configured: either SMTP (`SMTP_HOST`, `SMTP_PORT`, `SMTP_FROM`, with `SMTP_TLS=true` required for non-local hosts) or `PIXSHAR_MAIL_OUTBOX_DIR` for local testing. Turning `PIXSHAR_HOSTED_MODE` back off immediately rejects owner sign-in and active owner sessions while hosted mode is disabled (without deleting stored session rows) while preserving seeded admin and guest gallery access.

Paid album creation and manual payment attestation are separately disabled by default. Review [paid album operations](docs/paid-albums.md), including payment verification, storage permissions, seven-day cleanup and backup retention, before enabling them.

## Existing installations

When switching from the legacy runtime, back up PostgreSQL and the bucket and verify the backups. Stop all old writers. Keep the existing database, bucket, object keys, public domain, `BETTER_AUTH_SECRET`, `GALLERY_ENCRYPTION_KEY`, and cookie configuration. Supply a stable `APP_KEY` for the Go application. Run `pixshar:migrate`, then `pixshar:adopt-legacy-jobs --legacy-drained`, before starting Go web and worker processes against the same data. The adoption command requires the old writers to be drained; it is not a deployment command. If the switch also installs usage metering for the first time, follow the [first metering upgrade procedure](docs/usage-monitoring.md#first-metering-upgrade) as well.

For a switch from the legacy runtime, the existing database must already have all eight legacy migrations. The Go migration initializes an empty database and adds native worker columns, but does not apply missing historical migrations to a partial legacy schema. It accepts the existing Prisma-style `?schema=public` database URL; other schema names are not supported. Review the [Helm chart](helm/pixshar/README.md) before upgrading: the application now uses one image and one web service, while the worker runs the same image with a different command. An existing Go installation also needs the [first metering upgrade procedure](docs/usage-monitoring.md#first-metering-upgrade) before its initial usage snapshot.

Existing MinIO or Silo buckets may retain legacy anonymous photo access. Follow the [operator privacy cutover and disposable rehearsal](docs/minio-privacy-cutover.md) before treating an existing bucket as private.

## Checks

After installing frontend dependencies, run `npm --prefix pixshar-go/frontend run types:check` to check frontend TypeScript without starting the app or building assets.

The CI workflow checks lint and formatting, builds the frontend and Go binary, runs Go vet and race tests, exercises the API and browser suites against disposable PostgreSQL and S3-compatible services, builds the image, and renders the Helm chart. The original 79 checks now comprise 73 API cases and six Go archive-planner checks, including the 2 GiB boundary with 2,000 real-photo objects. It also checks large-photo processing with a 512 MiB worker limit. See the [CI and Fly guide](docs/ci-fly.md) for the shared gate commands and local fallback.

The Go metrics listener binds to loopback by default. See [usage and local monitoring](docs/usage-monitoring.md) for durable usage facts, their limitations, and a private Prometheus/Alertmanager example. The previous Compose Prometheus/Grafana services and Helm ServiceMonitor are not included in this version.

## Releases and Kubernetes

Conventional commit subjects drive release-please: `fix:` produces a patch release, `feat:` a minor release, and `chore:`, `docs:` and `test:` do not trigger a release. When a release PR is merged, the release workflow verifies the tagged commit, publishes its tested image to `ghcr.io/<owner>/pixshar`, and packages the Helm chart. Separately, a disabled-by-default workflow can deploy verified main to Fly after the [activation prerequisites](docs/ci-fly.md#activation-prerequisites) are met.

See [helm/pixshar/README.md](helm/pixshar/README.md) for database, storage, ingress and secret configuration. [Fly.io preparation](docs/fly-io.md) describes the process configuration and the choices still needed before deployment.
