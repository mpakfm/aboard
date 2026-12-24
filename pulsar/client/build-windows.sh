#!/usr/bin/env bash
# Build the Windows x64 offline package in an empty output directory.
set -euo pipefail

if [[ $# -lt 1 || $# -gt 2 ]]; then
    printf 'Usage: %s OUTPUT_DIR [VERSION]\n' "$0" >&2
    exit 2
fi
version=${2-$(cat "$(dirname "$0")/VERSION")}
if [[ ! $version =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[a-zA-Z0-9-]+(\.[a-zA-Z0-9-]+)*)?(\+[a-zA-Z0-9-]+(\.[a-zA-Z0-9-]+)*)?$ ]]; then
    printf 'Use a semantic version such as 0.1.7+mpakfm.7.\n' >&2
    exit 2
fi
if [[ -z $1 || -L $1 ]]; then
    printf 'Use an empty output directory.\n' >&2
    exit 2
fi
mkdir -p -- "$1"
out=$(cd -- "$1" && pwd -P)
if [[ -n $(ls -A -- "$out") ]]; then
    printf 'Output directory is not empty.\n' >&2
    exit 2
fi
cd "$(dirname "$0")/../.."

tmp=$(mktemp -d "$out/.build.XXXXXXXX")
trap 'rm -rf -- "$tmp"' EXIT

checksum() {
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum "$@"
    else
        shasum -a 256 "$@"
    fi
}

CGO_ENABLED=0 GOOS=windows GOARCH=amd64 GOAMD64=v1 go build -mod=readonly -p 2 \
    -trimpath -buildvcs=false \
    -ldflags="-s -w -X github.com/leonidas1712/aboard/server/internal/cli.version=$version" \
    -o "$tmp/aboard.exe" ./server/cmd/aboard
hash=$(checksum < "$tmp/aboard.exe")
sed -e "s/@VERSION@/$version/g" -e "s/@SHA256@/${hash%% *}/g" \
    pulsar/client/install-windows.ps1.in > "$tmp/install-windows.ps1"
cp LICENSE "$tmp/"
cp pulsar/windows/install.md "$tmp/START-HERE.md"
printf 'Aboard %s, mpakfm/aboard %s\nWindows x64 offline team CLI. Based on leonidas1712/aboard v0.1.7.\n' \
    "$version" "$(git rev-parse HEAD)" > "$tmp/BUILD.txt"
(
    cd "$tmp"
    # Git Bash and Unix differ on the binary marker in sha256sum output.
    for name in aboard.exe install-windows.ps1 LICENSE BUILD.txt START-HERE.md; do
        digest=$(checksum < "$name")
        printf '%s  %s\n' "${digest%% *}" "$name"
    done > SHA256SUMS
)
mv -- "$tmp/"{aboard.exe,install-windows.ps1,LICENSE,BUILD.txt,START-HERE.md,SHA256SUMS} "$out/"
