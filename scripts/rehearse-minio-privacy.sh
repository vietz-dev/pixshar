#!/bin/sh
# Run only against the disposable container created below, never an existing bucket.
set -eu
cd "$(dirname "$0")/.."
image='pgsty/silo@sha256:e4c99e238f95c277084ff4ea3d1767cda5cd53739d1405d86f5bb6cfa5022d8f'
name="pixshar-privacy-rehearsal-$$"
port=$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()')
host=pixshar-privacy.localhost
work=$(mktemp -d "${TMPDIR:-/tmp}/pixshar-privacy.XXXXXX")
cleanup() { docker rm -f "$name" >/dev/null 2>&1 || :; rm -rf "$work"; }
trap cleanup EXIT HUP INT TERM
docker run -d --name "$name" --add-host "$host:127.0.0.1" -p "127.0.0.1:$port:$port" -e MINIO_ROOT_USER=rehearsal -e MINIO_ROOT_PASSWORD=rehearsal-secret "$image" server /data --address ":$port" >/dev/null
url="http://$host:$port"
i=0
until curl --noproxy '*' -fsS "$url/minio/health/ready" >/dev/null 2>&1; do
  i=$((i + 1)); [ "$i" -lt 60 ] || { echo 'Silo did not become ready' >&2; exit 1; }; sleep 1
done
mc() { docker exec "$name" mcli "$@"; }
mc alias set rehearsal "$url" rehearsal rehearsal-secret >/dev/null
mc mb rehearsal/photos >/dev/null
docker cp tests/fixtures/media/parity.jpg "$name:/tmp/parity.jpg"
mc cp /tmp/parity.jpg rehearsal/photos/parity.jpg >/dev/null
mc anonymous set download rehearsal/photos >/dev/null
signed() { mc share download --expire 1h --json rehearsal/photos/parity.jpg | python3 -c 'import json,sys; print(json.load(sys.stdin)["share"])'; }
old=$(signed)
status() { curl --noproxy '*' -sS -o "$work/body" -w '%{http_code}' "$1"; }
expect() { actual=$(status "$2"); [ "$actual" = "$1" ] || { echo "Expected $1, got $actual" >&2; exit 1; }; }
expect 200 "$url/photos/parity.jpg"
expect 200 "$url/photos?list-type=2"
expect 200 "$old"
cmp tests/fixtures/media/parity.jpg "$work/body"
mc anonymous set none rehearsal/photos >/dev/null
expect 403 "$url/photos/parity.jpg"
expect 403 "$url/photos?list-type=2"
expect 200 "$old"
cmp tests/fixtures/media/parity.jpg "$work/body"
fresh=$(signed)
expect 200 "$fresh"
cmp tests/fixtures/media/parity.jpg "$work/body"
docker restart "$name" >/dev/null
i=0
until curl --noproxy '*' -fsS "$url/minio/health/ready" >/dev/null 2>&1; do
  i=$((i + 1)); [ "$i" -lt 60 ] || { echo 'Silo did not restart' >&2; exit 1; }; sleep 1
done
expect 403 "$url/photos/parity.jpg"
expect 403 "$url/photos?list-type=2"
expect 200 "$old"
cmp tests/fixtures/media/parity.jpg "$work/body"
fresh=$(signed)
expect 200 "$fresh"
cmp tests/fixtures/media/parity.jpg "$work/body"
echo 'Legacy unsigned GET and listing: 200; after removal and restart: 403. Old and fresh signed GET: 200 with matching bytes.'
