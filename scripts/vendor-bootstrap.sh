#!/usr/bin/env sh
set -eu
version="5.3.3"
base="https://cdn.jsdelivr.net/npm/bootstrap@${version}/dist"
mkdir -p web/static/vendor/bootstrap/css web/static/vendor/bootstrap/js
curl -fsSL "$base/css/bootstrap.min.css" -o web/static/vendor/bootstrap/css/bootstrap.min.css
curl -fsSL "$base/js/bootstrap.bundle.min.js" -o web/static/vendor/bootstrap/js/bootstrap.bundle.min.js
printf '%s\n' "$version" > web/static/vendor/bootstrap/VERSION
