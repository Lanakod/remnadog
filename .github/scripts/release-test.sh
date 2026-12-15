#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
sha=42646debb5899fc62e3fec3984fc21a08898b787
check() {
  local actual
  actual=$(bash release.sh "$1" "$2" "${4:-$sha}")
  if [[ $actual != "$3" ]]; then
    printf 'unexpected release outputs for %q %q: %q\n' "$1" "$2" "$actual" >&2
    exit 1
  fi
}
for tag in v0.0.0 v1.2.3 v12.34.567; do
  check push "refs/tags/$tag" "$(printf 'kind=stable\nversion=%s\nalias=latest' "$tag")"
done
for tag in v2.0.0-rc.1 v1.2.3-rc.0 v12.34.567-rc.123; do
  check push "refs/tags/$tag" "$(printf 'kind=rc\nversion=%s\nalias=sha-%s' "$tag" "$sha")"
done
for tag in v01.2.3 v1.02.3 v1.2.03 v1.2 v1.2.3-rc v1.2.3-rc.01 v1.2.3-rc.-1 \
  v1.2.3-RC.1 v1.2.3-rc.1+build v1.2.3-rc.1/other v2.0.0-beta.1 latest 2.0.0 \
  'v2.0.0-rc.1,latest' $'v2.0.0\nalias=latest'; do
  check push "refs/tags/$tag" ''
done
check pull_request refs/tags/v2.0.0 ''
check pull_request_target refs/tags/v2.0.0-rc.1 ''
check push refs/heads/v2.0.0-rc.1 ''
check push refs/tags/v2.0.0-rc.1 '' deadbeef
