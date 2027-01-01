#!/bin/bash
# The part of a release that no dry run plays, as image.yml runs it at GitHub on both processors: what it installs, the image's
# tests with the Docker that the machine starts with, the release image from source with the version of the tag, and its smoke test.
# Only the push by digest, the index and the attestation are left out.
root=$(git rev-parse --show-toplevel); cd "$root" || exit 1
ARCH=$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/'); VERSION=0.4.0-rc.1
if [ "$ARCH" = amd64 ]; then bash setup/test/e2e/secondlook-testers.sh; git status --short | head -5; fi
set -e
docker info --format 'PLAY docker {{.ServerVersion}} {{json .DriverStatus}}'; node --version
(cd router && npm ci --no-audit --no-fund) > /dev/null
(cd e2e && npm ci --no-audit --no-fund) > /dev/null
(cd setup && npm ci --ignore-scripts --no-audit --no-fund) > /dev/null
began=$(date +%s)
LUNAFOLD_TEST_IMAGE=lunafold-secn-machine:$ARCH sh machine/test/run.sh > image.log 2>&1 || { code=$?; echo "PLAY image tests RED $code"; grep -E '^(---|\s+---) FAIL|panic|run.sh:|ERROR|error:' image.log | head -40; tail -60 image.log; exit 1; }
echo "PLAY image tests green after $(( $(date +%s) - began )) s: $(grep -c '^--- PASS' image.log) passed, $(grep -c '^--- SKIP' image.log) skipped"; grep '^--- SKIP' image.log | cut -c1-120
docker buildx build -f machine/Dockerfile --platform "linux/$ARCH" --build-arg LUNAFOLD_BINARY=source --build-arg "LUNAFOLD_GO_LDFLAGS=-s -w -X main.version=$VERSION" \
  --build-arg LUNAFOLD_VERSION=$VERSION --build-arg LUNAFOLD_REVISION=$(git rev-parse HEAD) --provenance=false --sbom=false --load -t lunafold-secn-release:$ARCH . > release.log 2>&1 || { tail -40 release.log; exit 1; }
ref=lunafold-secn-release:$ARCH
test "$(docker image inspect --format '{{.Architecture}}' "$ref")" = "$ARCH"
test "$(docker image inspect --format '{{index .Config.Labels "org.opencontainers.image.version"}}' "$ref")" = "$VERSION"
got=$(docker run --rm --entrypoint lunafold "$ref" version); echo "PLAY release image says: $got"; test "$got" = "lunafold $VERSION"
set +e; docker run --rm --entrypoint lunafold "$ref" runner health; code=$?; echo "PLAY runner health $code after $(( $(date +%s) - began )) s"; [ $code -ne 0 ] && [ $code -lt 126 ]
