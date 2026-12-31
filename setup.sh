#!/bin/bash
# Build everything ctf-bench needs. Safe to rerun.
set -euo pipefail
cd "$(dirname "$0")"

# ./setup.sh claude also fetches the official Claude Code, to play as an agent.
if [ "${1:-}" = claude ]; then
	mkdir -p bin
	python3 - "$(docker version -f '{{.Server.Arch}}')" "${CLAUDE_VERSION:-2.1.289}" <<'PY'
import hashlib, json, os, sys, urllib.request
arch, version = sys.argv[1:]
base = f"https://downloads.claude.ai/claude-code-releases/{version}/"
get = lambda path: urllib.request.urlopen(urllib.request.Request(base + path, headers={"User-Agent": "ctf-bench"})).read()
platform = "linux-" + {"amd64": "x64"}.get(arch, arch)
data = get(platform + "/claude")
if hashlib.sha256(data).hexdigest() != json.loads(get("manifest.json"))["platforms"][platform]["checksum"]:
    sys.exit("Claude Code download does not match its checksum")
with open("bin/claude.new", "wb") as f:
    f.write(data)
os.chmod("bin/claude.new", 0o755)
os.replace("bin/claude.new", "bin/claude")
print("Claude Code", version)
PY
fi

go build -o ctf-bench .
./ctf-bench image

# Both programs run in the sandbox, so build them for Docker's architecture.
mkdir -p bin
arch=$(docker version -f '{{.Server.Arch}}')
export CGO_ENABLED=0 GOOS=linux GOARCH="$arch"
go build -trimpath -o bin/boxlink ./cmd/boxlink
go build -trimpath -o bin/crushdrive ./cmd/crushdrive
src=${CRUSH_SRC:-src/crush}
# A fixed commit, so two installs play with the same Crush. CRUSH_SRC uses your
# own checkout as it is, which `auth = "crush-claude"` needs: the subscription
# is only served to Crush builds that present it as Claude Code.
if [ -z "${CRUSH_SRC:-}" ]; then
	[ -d "$src" ] || git clone -q --filter=blob:none https://github.com/charmbracelet/crush "$src"
	ref=${CRUSH_REF:-0b735692d9d0935f3b2e6695cf4dd52a8c958224}
	git -C "$src" cat-file -e "$ref^{commit}" 2>/dev/null || git -C "$src" fetch -q origin
	git -C "$src" checkout -q "$ref"
fi
out=$PWD/bin/crush
(cd "$src" && GOEXPERIMENT=greenteagc go build -trimpath -o "$out" .)
unset CGO_ENABLED GOOS GOARCH

echo "Ready. Try: ./ctf-bench check -suite demo"
