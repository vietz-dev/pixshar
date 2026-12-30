#!/usr/bin/env bash
# Disposable local/CI fixture settings. Never use these values for an installation.
export APP_URL=http://pixshar-ci.localhost:38100
export APP_KEY=base64:dGVzdC1vbmx5LWtleS1mb3ItcGl4c2hhci0wMDAwMDA=
export BETTER_AUTH_SECRET=disposable-ci-secret-at-least-thirty-two-bytes
export GALLERY_ENCRYPTION_KEY=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
export ADMIN_EMAIL=admin@example.com ADMIN_PASSWORD=changeme
export SERVER_HOST=127.0.0.1 SERVER_PORT=38100 SESSION_DRIVER=memory CACHE_STORE=memory
export PIXSHAR_SECURE_COOKIES=false PIXSHAR_MAGICK=convert PIXSHAR_TEST_MAGICK=convert
export DOWNLOAD_DEBOUNCE_SECONDS=1 DOWNLOAD_MAX_WAIT_SECONDS=2
export DATABASE_URL=postgresql://pixshar:pixshar-ci-password@pixshar-ci.localhost:35432/pixshar_app_check
export S3_ENDPOINT=http://pixshar-ci.localhost:39000 S3_PUBLIC_ENDPOINT=http://pixshar-ci.localhost:39000
export S3_ACCESS_KEY=pixshar-ci-access S3_SECRET_KEY=pixshar-ci-secret S3_BUCKET=pixshar-ci
export S3_REGION=us-east-1 S3_FORCE_PATH_STYLE=true
export PIXSHAR_TEST_API="$APP_URL" PIXSHAR_TEST_WEB="$APP_URL"
export PIXSHAR_TEST_S3_ENDPOINT="$S3_ENDPOINT" PIXSHAR_TEST_S3_ACCESS_KEY="$S3_ACCESS_KEY"
export PIXSHAR_TEST_S3_SECRET_KEY="$S3_SECRET_KEY" PIXSHAR_TEST_S3_BUCKET="$S3_BUCKET"
export PIXSHAR_WORKER_DATABASE_URL=postgresql://pixshar:pixshar-ci-password@pixshar-ci.localhost:35432/pixshar_worker_check
export PIXSHAR_WORKER_S3_ENDPOINT="$S3_ENDPOINT"
export PIXSHAR_STRIPE_MOCK_ENDPOINT=http://pixshar-ci.localhost:31211
