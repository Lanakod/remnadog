#!/bin/sh
# Run from any directory. Requires a local Go toolchain and Docker daemon.
set -eu
cd "$(dirname "$0")/.."
image=powerdns/dnsdist-20:2.0.12
arch=$(docker image inspect --format '{{.Architecture}}' "$image")
tmp=$(mktemp -d)
trap 'rm -f "$tmp/remnadog.test"; rmdir "$tmp"' EXIT
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go test -c -tags dnsdistintegration -o "$tmp/remnadog.test" .
chmod 755 "$tmp/remnadog.test"
docker run --rm --network none --read-only --cap-drop ALL \
  --security-opt no-new-privileges --tmpfs /tmp:rw,noexec,nosuid,nodev,size=16m \
  -v "$tmp/remnadog.test:/remnadog.test:ro" \
  -v "$PWD/dnsdist.conf.example:/dnsdist.conf.example:ro" \
  --entrypoint /remnadog.test "$image" -test.v -test.timeout=90s -test.run '^TestRealDNSDist$'
