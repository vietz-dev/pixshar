#!/bin/sh
# Run only against the disposable container created below, never an existing bucket.
set -eu
cd "$(dirname "$0")/.."
image='pgsty/silo@sha256:e4c99e238f95c277084ff4ea3d1767cda5cd53739d1405d86f5bb6cfa5022d8f'
container=''
cleanup() { [ -z "$container" ] || docker rm -f "$container" >/dev/null 2>&1 || :; }
trap cleanup EXIT HUP INT TERM
container=$(docker run -d -e MINIO_ROOT_USER=rehearsal -e MINIO_ROOT_PASSWORD=rehearsal-secret "$image" server /data)
url='http://pixshar-privacy.localhost:9000'
# The container resolves the project-specific name to its own loopback address.
docker exec "$container" sh -c 'echo "127.0.0.1 pixshar-privacy.localhost" >> /etc/hosts'
mc() { docker exec "$container" mcli "$@"; }
probe() { docker exec "$container" curl --noproxy '*' "$@"; }
ready() {
  i=0
  until probe -fsS "$url/minio/health/ready" >/dev/null 2>&1; do
    i=$((i + 1)); [ "$i" -lt 60 ] || { echo 'Silo did not become ready' >&2; exit 1; }; sleep 1
  done
}
ready
mc alias set rehearsal "$url" rehearsal rehearsal-secret >/dev/null
mc mb rehearsal/photos >/dev/null
docker cp tests/fixtures/media/parity.jpg "$container:/tmp/parity.jpg"
mc cp /tmp/parity.jpg rehearsal/photos/parity.jpg >/dev/null
mc anonymous set download rehearsal/photos >/dev/null
signed() { mc share download --expire "$1" --json rehearsal/photos/parity.jpg | python3 -c 'import json,sys; print(json.load(sys.stdin)["share"])'; }
old=$(signed 1h)
expect() { actual=$(probe -sS -o /tmp/body -w '%{http_code}' "$2"); [ "$actual" = "$1" ] || { echo "Expected $1, got $actual" >&2; exit 1; }; }
bytes() { docker exec "$container" sh -c 'set -- $(sha256sum /tmp/parity.jpg /tmp/body); [ "$1" = "$3" ]'; }
expect 200 "$url/photos/parity.jpg"
expect 200 "$url/photos?list-type=2"
expect 200 "$old"
bytes
mc anonymous set none rehearsal/photos >/dev/null
expect 403 "$url/photos/parity.jpg"
expect 403 "$url/photos?list-type=2"
expect 200 "$old"
bytes
fresh=$(signed 59m)
[ "$fresh" != "$old" ] || { echo 'Fresh signed URL matches old URL' >&2; exit 1; }
expect 200 "$fresh"
bytes
docker restart "$container" >/dev/null
ready
expect 403 "$url/photos/parity.jpg"
expect 403 "$url/photos?list-type=2"
expect 200 "$old"
bytes
fresh=$(signed 59m)
[ "$fresh" != "$old" ] || { echo 'Fresh signed URL matches old URL' >&2; exit 1; }
expect 200 "$fresh"
bytes
echo 'Legacy unsigned GET and listing: 200; after removal and restart: 403. Distinct old and fresh signed GET: 200 with matching bytes.'
