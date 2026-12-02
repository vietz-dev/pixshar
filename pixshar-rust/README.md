# Pixshar on Laravel Rust

The port runs Laravel Rust 0.1.4 with React and Inertia. It uses the original PostgreSQL schema and S3 bucket. Laravel owns the web routes, event creation and list, gallery unlock and reads, S3 read signing, and health. A private Bun service provides the remaining JSON and SSE routes. The existing worker still runs image processing and archive jobs. The transition and its parity checks are in [the catalog](../docs/laravel-rust-parity.md).

## Local fixture environment

Use a disposable local environment. The commands below assume ports 3000, 3001, 5432, 9000, 9001, 13001, 14000 and 18080 are free. The checkout needs Bun, Node 26, Docker Compose, Python 3 and rustup. Run from the repository root unless a command changes directories.

```sh
rustup toolchain install 1.100.1 --profile minimal --component rustfmt --component clippy
bun install --frozen-lockfile
npm --prefix pixshar-rust ci
python3 pixshar-rust/scripts/prepare-fixture.py
docker compose --env-file tmp/baseline.env -p pixshar-rust-fixture \
  -f docker-compose.yml -f pixshar-rust/compose.fixture.yml \
  up -d postgres minio minio-init
docker compose --env-file tmp/baseline.env -p pixshar-rust-fixture \
  -f docker-compose.yml -f pixshar-rust/compose.fixture.yml wait minio-init
docker compose -p pixshar-rust-fixture exec -T postgres createdb -U pixshar pixshar_rust_test
```

Generate Prisma, apply the legacy schema and seed the fixture admin.

```sh
cd apps/api
bun run db:generate
DATABASE_URL='postgresql://pixshar:pixshar@127.0.0.1:5432/pixshar?schema=public' bunx prisma migrate deploy
bun --env-file=../../tmp/baseline.env prisma/seed.ts
```

Run these commands in separate terminals from the indicated directories.

| Directory | Command |
| --- | --- |
| `apps/api` | `bun --env-file=../../tmp/baseline.env src/index.ts` |
| `apps/api` | `WORKER_METRICS_PORT=14000 bun --env-file=../../tmp/baseline.env src/worker.ts` |
| `apps/api` | `API_PORT=13001 API_URL=http://localhost:13001 WEB_URL=http://localhost:18080 BETTER_AUTH_URL=http://localhost:18080 bun --env-file=../../tmp/baseline.env src/index.ts` |
| `apps/web` | `bun run dev --hostname 127.0.0.1` for the baseline UI |
| `pixshar-rust` | `RUSTUP_TOOLCHAIN=1.100.1 cargo run --locked -- migrate --force` to apply the additive Laravel migrations |
| `pixshar-rust` | `npm run build && RUSTUP_TOOLCHAIN=1.100.1 cargo run --locked` |

Open `http://localhost:18080/auth/login`. The synthetic admin is `admin@example.com` with password `changeme`. The legacy URL is `http://localhost:3000/auth/login`.

## Verify

```sh
cd pixshar-rust
RUSTUP_TOOLCHAIN=1.100.1 cargo fmt --check
RUSTUP_TOOLCHAIN=1.100.1 cargo clippy --locked --all-targets -- -D warnings
RUSTUP_TOOLCHAIN=1.100.1 cargo test --locked
npm run types:check
npm run check
npm run build
cd ..
bunx playwright install chromium
```

Run API and browser checks sequentially. BetterAuth rate-limits repeated sign-in requests from the same IP, including suite setup.

```sh
bun run test
bun run test:e2e
PIXSHAR_TEST_WEB=http://localhost:18080 PIXSHAR_TEST_API=http://localhost:18080 bun run test
PIXSHAR_TEST_WEB=http://localhost:18080 PIXSHAR_TEST_API=http://localhost:18080 \
  PIXSHAR_TRANSITION_API=http://localhost:3001 PIXSHAR_SCREENSHOTS="$PWD/tmp/pixshar-previews/local" \
  bun run test:e2e
```

The transition test builds synthetic fixtures through both application APIs, verifies cookie and password compatibility, compares original bytes, exercises mobile upload and both archives, then removes the fixture events. Set `PIXSHAR_KEEP_FIXTURE=1` to retain fixtures after a successful run. Screenshots are optional and written to the stated directory.

## Private preview configuration

Run Laravel and the legacy API on loopback. Assign separate free private Tailscale Serve HTTPS ports for Laravel and the fixture S3 endpoint. Keep the bucket private and use the exact S3 Serve URL as `S3_PUBLIC_ENDPOINT` on both applications. Presigned URLs include the hostname and port in their signatures. Set the preview's exact origin as Laravel's `APP_URL` and the sidecar's `WEB_URL` and `BETTER_AUTH_URL`. Enable secure cookies and turn off app debug. Keep the original API, database, and worker ports bound locally. Tailscale Serve can be disabled per port without affecting other routes.

Proxy through the original public origin for a future migration rehearsal. Preserve the existing domain, S3 object keys, signing and encryption keys, and PostgreSQL IDs. Back up the database and bucket, verify the backup in isolation, and apply the Laravel migrations only to the intended copy. Maintain one compatible worker lifecycle across both web adapters. Existing media and archive parts do not need re-encoding. Active BetterAuth sessions still rely on the same legacy service and cookie configuration.
