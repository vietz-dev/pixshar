#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

fixture=$(mktemp -d)
project=${PIXSHAR_GARAGE_TEST_PROJECT:-pixshar-garage-privacy-$$}
GARAGE_RPC_SECRET=$(openssl rand -hex 32)
GARAGE_ADMIN_TOKEN=$(openssl rand -hex 32)
export GARAGE_RPC_SECRET GARAGE_ADMIN_TOKEN
cat >"$fixture/ports.yml" <<'YAML'
services:
  garage:
    ports: !override
      - '127.0.0.1::3900'
      - '127.0.0.1::3902'
YAML
compose=(docker compose --env-file /dev/null -p "$project" -f docker-compose.garage.yml -f "$fixture/ports.yml")
cleanup() {
  "${compose[@]}" down -v
  rm -rf "$fixture"
}
trap cleanup EXIT

"${compose[@]}" up -d --wait --wait-timeout 60 garage
garage() { "${compose[@]}" exec -T garage /garage "$@"; }
node=$(garage status | awk '/NO ROLE ASSIGNED/ {print $1}')
garage layout assign -z dc1 -c 1G "$node"
garage layout apply --version 1
garage bucket create pixshar
key=$(garage key create pixshar-key)
access=$(awk '/^Key ID:/ {print $3}' <<< "$key")
secret=$(awk '/^Secret key:/ {print $3}' <<< "$key")
test -n "$access"
test -n "$secret"
garage bucket allow --read --write pixshar --key pixshar-key

host=pixshar-garage.localhost
s3_port=$("${compose[@]}" port garage 3900 | cut -d: -f2)
web_port=$("${compose[@]}" port garage 3902 | cut -d: -f2)
photo=tests/fixtures/media/parity.jpg
object=76dca41e-aba1-4b71-a044-46e859c31232/15ffe898-2097-46ec-99d8-6d63ba3fa50f/original.jpg
s3_url="http://$host:$s3_port/pixshar/$object"
request() { curl --silent --show-error --noproxy '*' --max-time 10 "$@"; }
signed() {
  printf 'user = "%s:%s"\n' "$access" "$secret" |
    request --config - --aws-sigv4 'aws:amz:us-east-1:s3' --fail \
      --resolve "$host:$s3_port:127.0.0.1" "$@" "$s3_url"
}
signed --upload-file "$photo" --header 'Content-Type: image/jpeg'
signed --output "$fixture/download.jpg"
cmp "$photo" "$fixture/download.jpg"

# Garage privacy: knowing a photo key must not grant access, even if an old volume has website publishing enabled.
garage bucket website --allow pixshar
status=$(request --resolve "$host:$s3_port:127.0.0.1" --output /dev/null --write-out '%{http_code}' "$s3_url")
if [[ $status != 403 ]]; then
  echo "Expected unsigned S3 GET to return 403; got $status" >&2
  exit 1
fi

error=0
status=$(request --resolve "$host:$web_port:127.0.0.1" --header 'Host: pixshar.web.garage.localhost' \
  --output /dev/null --write-out '%{http_code}' "http://$host:$web_port/$object" 2>/dev/null) || error=$?
# Depending on Docker's port forwarding, no listener means refused, closed or reset.
if [[ $status != 000 || ! $error =~ ^(7|52|56)$ ]]; then
  echo "Expected no Garage website listener; got HTTP $status (curl exit $error)" >&2
  exit 1
fi
printf 'Signed photo PUT and GET matched; unsigned S3 GET returned 403; no website listener served the photo.\n'
