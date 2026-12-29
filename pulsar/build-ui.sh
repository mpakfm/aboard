#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
node --test ../server/internal/api/notify-sw.test.cjs
source_js=${1:-../web/out/_next/static/chunks/2w4v1eqcmn5r7.js}
printf '%s  %s\n' 8499675b3aeb8550f6f00dee1a5c0a16803e3db3d84a3e128d555c1df314d21c "$source_js" | sha256sum -c -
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
