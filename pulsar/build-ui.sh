#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
source_js=${1:-../web/out/_next/static/chunks/0bmgc27-l2rif.js}
printf '%s  %s\n' 684c3f532f1706dd26455644650fbe5af2be01b2754569524da8d312a9e4a96e "$source_js" | sha256sum -c -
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
