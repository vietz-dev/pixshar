# Pixshar project instructions

## Knowledge bundle

Start with `.knowledge/index.md` for the architecture, data model, API and decision records. Update the bundle when a significant change makes it stale; use `/knowledge-housekeeping` when available.

## Product and architecture

Pixshar is a self-hostable, private event photo-sharing application. An administrator creates password-protected galleries; guests unlock a gallery and can upload without an account.

- The application is Laravel Go, backed by PostgreSQL and S3-compatible storage. The Go executable embeds its SQL migrations and built React assets.
- The frontend uses React, Inertia and Chakra UI v3. The Go server serves both pages and API routes.
- Browsers transfer photos directly to S3 using time-limited signed URLs. Do not proxy photo bytes through the web server.
- Guest gallery cookies are scoped to one event. Preserve compatible existing sessions, gallery links, IDs, object keys and encryption secrets when changing storage or authentication.
- Photo and archive work uses PostgreSQL-backed leases and fenced publication. A worker runs as a separate process of the same image.
- `pixshar-go/frontend` contains the pages, theme, translations and API client; `pixshar-go/pixshar` contains the domain and embedded migrations; `pixshar-go/resources` contains the HTML template and embedded assets.
- Docker Compose provides local PostgreSQL and Silo storage. The Helm chart supports external PostgreSQL and S3.

## Build and verification

Use Go 1.27.5, Node 26.8.1 and ImageMagick with JPEG, PNG, WebP and HEIF support. Generate frontend assets before a Go build or test:

```sh
npm ci --prefix pixshar-go/frontend
sh pixshar-go/scripts/build-frontend.sh
go -C pixshar-go build ./...
go -C pixshar-go vet ./...
go -C pixshar-go test -race ./...
```

The full gate additionally runs the API and browser suites against disposable PostgreSQL and S3-compatible services, tests the 512 MiB worker envelope, builds the production image, and lints/renders Helm. `.github/workflows/verify.yml`, `scripts/ci-gate.sh`, `scripts/ci-env.sh`, and `tests/ci-compose.yml` define the complete environment and commands. The tests share live services, so run each suite serially and use a fresh web process between suites to clear per-process rate limits.

See `README.md` for local startup and migration. Drain old writers before running `pixshar:adopt-legacy-jobs --legacy-drained`; do not run it against a live installation without an explicit cutover plan and verified backups.

## Coding conventions

- Use TypeScript strict mode; do not introduce `any`. Use Chakra UI v3 components, semantic tokens and named radii instead of inline styles or raw colors. Chakra skills are vendored under `.agents/skills/`.
- Keep `PhotoGrid`'s measured container and cell boxes unchanged: its virtualizer positions rows from an estimate.
- Validate untrusted inputs and preserve `{ error: string }` responses on failure. Keep S3 keys and gallery authorization scoped to their event and photo.
- Keep temporary converter and storage failures retryable; only positively identified invalid images are final. Archive leases must represent progress, and publication must stay fenced against cancellation or deletion.
- Conventional commit subjects drive release-please: `fix:` is a patch, `feat:` is a minor release, and `chore:`, `docs:` and `test:` do not trigger a release. Label behavior changes honestly.
