#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
node --test ../server/internal/api/notify-sw.test.cjs
source_js=${1:-../web/out/_next/static/chunks/2loz4evfw_68y.js}
printf '%s  %s\n' 7720dd28a4be2f3b8509463959698bd3f9d4299435eaf0f7f1b0166c468d64dc "$source_js" | sha256sum -c -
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
