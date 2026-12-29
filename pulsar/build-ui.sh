#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
node --test ../server/internal/api/notify-sw.test.cjs
source_js=${1:-../web/out/_next/static/chunks/2ff2q-jvi0ukm.js}
printf '%s  %s\n' 4789f8b8cfcb77f5340c91182d697669d214172221480b9dda7a3c8633896547 "$source_js" | sha256sum -c -
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
cp -r ru sound passkeys.js "$tmp/"
cp "$source_js" "$tmp/ru/source.js"
(
 cd "$tmp/ru"
 npm ci --no-audit --no-fund --ignore-scripts
 node extract.cjs
 node build.cjs
 python3 dynamic.py
 mkdir -p pre-mobile
 cp ru.js en.js pre-mobile/
 python3 phone.py
 for lang in ru en; do
   cat "mobile-$lang.js" <(echo) ../passkeys.js > "../$lang.js"
 done
 cd ..
 python3 sound/build.py
 node --test sound/build-test.cjs
 node --test ru/header-build-test.cjs
)
mkdir -p dist
cp "$tmp"/sound/{ru,en}.js manifest.webmanifest dist/
node client/join.cjs dist
