#!/bin/bash
# Build everything ctf-bench needs. Safe to rerun.
set -euo pipefail
cd "$(dirname "$0")"
go build -o ctf-bench .
./ctf-bench image

# Both programs run in the sandbox, so build them for Docker's architecture.
mkdir -p bin
arch=$(docker version -f '{{.Server.Arch}}')
export CGO_ENABLED=0 GOOS=linux GOARCH="$arch"
go build -trimpath -o bin/boxlink ./cmd/boxlink
src=${CRUSH_SRC:-src/crush}
[ -d "$src" ] || git clone -q --depth 1 https://github.com/charmbracelet/crush "$src"
out=$PWD/bin/crush
(cd "$src" && GOEXPERIMENT=greenteagc go build -trimpath -o "$out" .)
unset CGO_ENABLED GOOS GOARCH

python3 packs/demo/build.py
echo "Ready. Try: ./ctf-bench check -suite demo"
