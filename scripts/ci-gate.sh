#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/ci-env.sh
project=${PIXSHAR_CI_PROJECT:?Set PIXSHAR_CI_PROJECT to a unique disposable Compose project}
image=${PIXSHAR_CI_IMAGE:-pixshar-ci}
compose=(docker compose -p "$project" -f tests/ci-compose.yml)
output=${PIXSHAR_CI_OUTPUT:-/tmp}
mkdir -p "$output"

case "${1:-}" in
  dependencies)
    npm ci --prefix pixshar-go/frontend
    bun install --frozen-lockfile
    ;;
  lint)
    bun run lint
    bun run format:check
    ;;
  garage)
    PIXSHAR_GARAGE_TEST_PROJECT="$project-garage" bash tests/garage-privacy.sh
    ;;
  build)
    sh pixshar-go/scripts/build-frontend.sh
    go -C pixshar-go build -o "$output/pixshar" .
    go -C pixshar-go vet ./...
    ;;
  services)
    "${compose[@]}" up -d --wait postgres s3 stripe-mock
    "${compose[@]}" run --rm s3-init
    "${compose[@]}" exec -T postgres createdb -U pixshar pixshar_app_check
    ;;
  race)
    PIXSHAR_WORKER_TEST=1 PIXSHAR_STRIPE_MOCK_TEST=1 PIXSHAR_TEST_MULTIPART=1 S3_BUCKET=pixshar-go-worker-check \
      DATABASE_URL="$PIXSHAR_WORKER_DATABASE_URL" go -C pixshar-go test -race -count=1 ./...
    ;;
  image)
    BUILDX_NO_DEFAULT_ATTESTATIONS=1 docker build -t "$image" .
    CGO_ENABLED=0 go -C pixshar-go test -c -o "$output/pixshar-worker.test" ./pixshar
    PIXSHAR_WORKER_TEST=1 DATABASE_URL="$PIXSHAR_WORKER_DATABASE_URL" \
      docker run --rm --network host --add-host pixshar-ci.localhost:127.0.0.1 --memory=512m --cpus=1 \
        -e PIXSHAR_WORKER_TEST -e PIXSHAR_TEST_MAGICK -e DATABASE_URL -e S3_ENDPOINT -e S3_ACCESS_KEY \
        -e S3_SECRET_KEY -e S3_REGION -e S3_BUCKET -e S3_FORCE_PATH_STYLE -e BETTER_AUTH_SECRET \
        -e APP_URL -e GALLERY_ENCRYPTION_KEY \
        -v "$output/pixshar-worker.test:/test/worker.test:ro" -v "$PWD/pixshar-go/pixshar/testdata:/test/testdata:ro" \
        -w /test --entrypoint /test/worker.test "$image" -test.v -test.run '^TestApprovedLargePhotosProduceDisplayAndThumbnail$'
    ;;
  journeys)
    export PIXSHAR_TEST_BROWSER_RUN="$output/browser-results"
    "$output/pixshar" pixshar:migrate
    "$output/pixshar" pixshar:seed
    "$output/pixshar" pixshar:work >"$output/pixshar-worker.log" 2>&1 & worker=$!
    "$output/pixshar" serve >"$output/pixshar-web.log" 2>&1 & web=$!
    trap 'kill "$web" "$worker" 2>/dev/null || true; wait "$web" "$worker" 2>/dev/null || true' EXIT
    ready() {
      for ((i=0; i<30; i++)); do
        if curl -fsS "$APP_URL/up" >/dev/null; then return; fi
        kill -0 "$web"
        sleep 1
      done
      return 1
    }
    ready
    bun run test
    kill "$web"
    wait "$web" || true
    "$output/pixshar" serve >"$output/pixshar-web.log" 2>&1 & web=$!
    ready
    bun run test:e2e
    kill "$web"
    wait "$web" || true
    export PIXSHAR_HOSTED_MODE=true PIXSHAR_PAID_ALBUMS_ENABLED=true PIXSHAR_MANUAL_ALBUM_ACTIVATION_ENABLED=false PIXSHAR_MAIL_OUTBOX_DIR="$output/mail-outbox"
    "$output/pixshar" serve >"$output/pixshar-web.log" 2>&1 & web=$!
    ready
    bun run test tests/api/album-entitlements.test.ts
    kill "$web"
    wait "$web" || true
    "$output/pixshar" serve >"$output/pixshar-web.log" 2>&1 & web=$!
    ready
    bun run test:e2e tests/e2e/paid-album-quota.spec.ts
    kill "$web"
    wait "$web" || true
    "$output/pixshar" serve >"$output/pixshar-web.log" 2>&1 & web=$!
    ready
    bun run test:e2e tests/e2e/payment-states.spec.ts
    kill "$web"
    wait "$web" || true
    "$output/pixshar" serve >"$output/pixshar-web.log" 2>&1 & web=$!
    ready
    bun run test:e2e tests/e2e/draft-policy.spec.ts
    kill "$web"
    wait "$web" || true
    "$output/pixshar" serve >"$output/pixshar-web.log" 2>&1 & web=$!
    ready
    bun run test:e2e tests/e2e/payment-holds.spec.ts
    kill "$web"
    wait "$web" || true
    export PIXSHAR_SUPPORT_EMAIL=support@example.com
    "$output/pixshar" serve >"$output/pixshar-web.log" 2>&1 & web=$!
    ready
    bun run test:e2e tests/e2e/receipt-actions.spec.ts
    kill "$web"
    wait "$web" || true
    unset PIXSHAR_SUPPORT_EMAIL
    export PIXSHAR_MANUAL_ALBUM_ACTIVATION_ENABLED=true
    "$output/pixshar" serve >"$output/pixshar-web.log" 2>&1 & web=$!
    ready
    bun run test tests/api/album-entitlements.test.ts
    ;;
  helm)
    secrets=(--set secrets.appKey=test --set secrets.betterAuthSecret=test --set secrets.adminPassword=test --set secrets.s3AccessKey=test --set secrets.s3SecretKey=test --set secrets.galleryEncryptionKey=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef)
    helm lint helm/pixshar "${secrets[@]}"
    helm template pixshar helm/pixshar "${secrets[@]}" --set postgres.enabled=true --set postgres.auth.password=test >/dev/null
    helm template pixshar helm/pixshar "${secrets[@]}" --set externalDatabase.existingSecret=mydb-app >/dev/null
    helm template pixshar helm/pixshar "${secrets[@]}" --set externalDatabase.existingSecret=mydb --set externalDatabase.existingSecretUrlKey= --set externalDatabase.host=db.example.com >/dev/null
    helm template pixshar helm/pixshar "${secrets[@]}" --set api.highAvailability.enabled=true --set httpRoute.enabled=true >/dev/null
    helm template pixshar helm/pixshar "${secrets[@]}" --set 'config.trustedProxies=10.42.0.0/16\,192.0.2.10' --show-only templates/configmap.yaml | grep -Fx '  PIXSHAR_TRUSTED_PROXIES: "10.42.0.0/16,192.0.2.10"' >/dev/null
    ;;
  bundle)
    docker image inspect "$image" --format '{{.Id}}' > "$output/image-id.txt"
    git rev-parse HEAD > "$output/commit.txt"
    docker save "$image" -o "$output/image.tar"
    (cd "$output" && sha256sum image.tar > image.tar.sha256)
    ;;
  clean)
    "${compose[@]}" down -v --remove-orphans
    ;;
  all)
    trap './scripts/ci-gate.sh clean' EXIT
    for step in dependencies lint garage build services race image journeys helm; do ./scripts/ci-gate.sh "$step"; done
    ;;
  *) echo "Usage: $0 {dependencies|lint|garage|build|services|race|image|journeys|helm|bundle|clean|all}" >&2; exit 2 ;;
esac
