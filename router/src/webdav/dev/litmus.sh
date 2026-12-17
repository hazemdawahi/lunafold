#!/bin/sh
# Runs litmus 0.17 (Debian package) in Docker against a WebDAV URL, e.g. the harness started with
#   wrangler dev -c src/webdav/dev/wrangler.json (https://127.0.0.1:18600, self-signed certificate)
# Usage: litmus.sh [URL] [PASSWORD] [TESTS]
# Defaults: the harness's litmus space, its fake app password, "basic copymove props locks".
set -eu
URL="${1:-https://host.docker.internal:18600/dav/litmus/}"
PASSWORD="${2:-lfp-fake-test-0000-0000-0000-0000-0000}"
TESTS="${3:-basic copymove props locks}"
# Image and container names carry the runner's prefix (lunafold-<id>-); override with LITMUS_IMAGE.
IMAGE="${LITMUS_IMAGE:-lunafold-b3-litmus}"

if ! docker image inspect "$IMAGE" >/dev/null 2>&1; then
  printf 'FROM debian:sid-slim\nRUN apt-get update && apt-get install -y --no-install-recommends litmus ca-certificates && rm -rf /var/lib/apt/lists/*\nENTRYPOINT ["litmus"]\n' |
    docker build -t "$IMAGE" -
fi
# -i: accept the harness's self-signed certificate.
docker run --rm --name "$IMAGE-run" -e TESTS="$TESTS" "$IMAGE" -i "$URL" lunafold "$PASSWORD"
