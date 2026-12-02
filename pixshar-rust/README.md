# Pixshar on Laravel Rust

The application runs Laravel Rust 0.1.4 with React and Inertia. The web process owns HTML, API, authentication and SSE. A separate instance of the same binary runs image, archive and object-cleanup jobs. PostgreSQL holds the original application tables and the new durable claims. Private S3 holds uploads and downloads. Bun is used for the integration test runner.

## Fresh local fixture

Run the following from the repository root with Node 26, Python 3, Docker Compose, Bun and rustup available. On macOS, the worker uses the system `sips` decoder for HEIC and HEIF. On Linux, provide a maintained libheif `heif-dec` with its default security limits and a compatible HEVC decoder. Use a worker-level memory, CPU and scratch-space limit for image decoding and ZIP creation. [libheif CLI documentation](https://github.com/strukturag/libheif#usage)

```sh
rustup toolchain install 1.100.1 --profile minimal --component rustfmt --component clippy
bun install --frozen-lockfile
npm --prefix pixshar-rust ci
npm --prefix pixshar-rust run build
python3 pixshar-rust/scripts/prepare-native-fixture.py tmp/pixshar-native
source tmp/pixshar-native/environment

docker compose -p pixshar-native-fixture   -f docker-compose.yml -f pixshar-rust/compose.fixture.yml   up -d postgres minio minio-init
docker compose -p pixshar-native-fixture   -f docker-compose.yml -f pixshar-rust/compose.fixture.yml ps -a
docker exec pixshar-native-fixture-postgres-1 createdb -U pixshar pixshar_rust_test

cd pixshar-rust
RUSTUP_TOOLCHAIN=1.100.1 cargo build --locked
./target/debug/pixshar-rust migrate --force
./target/debug/pixshar-rust pixshar:seed-admin
./target/debug/pixshar-rust
```

The first Compose command waits for Postgres and MinIO health. The second initializes the private bucket and reports its exit code. Open the `APP_URL` printed in the environment. The example provisions a synthetic admin `admin@example.com` with password `changeme`. Provisioning keeps any existing administrator and requires real credentials to be supplied explicitly outside a fixture.

Start the worker in a second terminal from the repository root.

```sh
source tmp/pixshar-native/environment
cd pixshar-rust
PIXSHAR_METRICS_PORT="$PIXSHAR_FIXTURE_WORKER_METRICS_PORT" ./target/debug/pixshar-rust pixshar:work
```

For parallel runs, use a unique Compose project and fixture directory and pass distinct ports to `prepare-native-fixture.py --help`. Vitest creates a private per-run bootstrap cookie file. Playwright uses a separate per-run directory for storage state, downloads and reports. The setup removes its credential files after the suite.

## Verification

```sh
source tmp/pixshar-native/environment
cd pixshar-rust
export RUSTUP_TOOLCHAIN=1.100.1
cargo fmt --check
cargo clippy --locked --all-targets -- -D warnings
DATABASE_URL="$PIXSHAR_TEST_DATABASE_URL" cargo test --locked
npm run types:check
npm run check
npm run build
cd ..

bunx playwright install chromium
bun run test
PIXSHAR_SCREENSHOTS="$PWD/tmp/pixshar-previews/native-local" bun run test:e2e
```

The test fixture uses short archive debounce and a 3,000-byte target so the browser tests exercise more than one part. The API tests use real presigned PUT/GET URLs and download ZIPs. Python reads the CRC, entry path and bytes. Use the same HTTPS origin for `PIXSHAR_TEST_API` and `PIXSHAR_TEST_WEB` when repeating the browser suite through Tailnet. The tests use the private loopback `PIXSHAR_TEST_OPERATIONS` URL for the scrape check.

The [parity catalog](../docs/laravel-rust-parity.md) maps the implemented paths and executed evidence to the old code. The [transition runbook](../docs/laravel-rust-transition.md) covers restoring old fixtures, transferring pending jobs and setting up a private preview.
