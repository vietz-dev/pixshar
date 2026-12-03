#!/bin/sh
set -eu
go_root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$go_root/../pixshar-rust"
npm run build -- --outDir "$go_root/public/build" --emptyOutDir
cp public/favicon.ico "$go_root/public/favicon.ico"
