#!/usr/bin/env bash
# Run from a clean checkout. Output goes outside the Git tree.
set -euo pipefail
cd "$(dirname "$0")/../.."
version=$(cat pulsar/client/VERSION)
[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+\+mpakfm\.[0-9]+(\.[0-9]+)?$ ]]
out=${1:?pass an empty absolute output directory}
[[ $out == /* && ! -e "$out/install" && ! -e "$out/client/$version" ]]
release=$out/client/$version
mkdir -p "$release"
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
for os in linux darwin; do
    for arch in amd64 arm64; do
        name=aboard-$os-$arch.gz
        CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -mod=readonly -p 2 -trimpath -buildvcs=false \
            -ldflags="-s -w -X github.com/leonidas1712/aboard/server/internal/cli.version=$version" \
            -o "$tmp/aboard" ./server/cmd/aboard
        gzip -n -c "$tmp/aboard" > "$release/$name"
        hash=$(sha256sum < "$release/$name")
        printf '        %s-%s) expected=%s ;;\n' "$os" "$arch" "${hash%% *}" >> "$tmp/cases"
    done
done
cp LICENSE "$release/"
printf 'Aboard %s, mpakfm/aboard %s\nTeam CLI with per-board agent renaming, delivery recovery and private ask attachment checks. Based on leonidas1712/aboard v0.1.7.\n' \
    "$version" "$(git rev-parse HEAD)" > "$release/BUILD.txt"
(cd "$release" && sha256sum aboard-*.gz LICENSE BUILD.txt > SHA256SUMS)
sed -e "s/@VERSION@/$version/g" -e "/^@CHECKSUMS@/r $tmp/cases" -e '/^@CHECKSUMS@/d' pulsar/client/install.sh.in > "$out/install"
sh -n "$out/install"
