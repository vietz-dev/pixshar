#!/bin/sh
set -eu
go_root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$go_root/frontend"
npm run build -- --outDir "$go_root/resources/public/build" --emptyOutDir
