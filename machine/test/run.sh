#!/bin/sh
# Builds the machine image with the real lunafold binary (app/cmd/lunafold, static linux builds for both
# architectures) for this host's architecture, the test tools (machine/test/probe and app/cmd/fake-acp-agent, linux,
# this architecture; mounted into the test containers, never in the image), and runs the image tests
# (machine/test/imagetest). The runner tests start the real router under wrangler dev (machine/test/router), so this
# needs Go, Docker with buildx, node >= 22.18, openssl, and npm ci done in router/ and e2e/.
#
#   sh machine/test/run.sh              test linux/<host arch>, tagged $LUNAFOLD_TEST_IMAGE (default lunafold-c1-machine:test)
#   sh machine/test/run.sh --all-arch   also build linux/amd64 and linux/arm64 together (build check, nothing loaded)
set -eu

here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../.." && pwd)
image=${LUNAFOLD_TEST_IMAGE:-lunafold-c1-machine:test}
# The image's version label and the binary's `lunafold version`, as a release stamps both (machine.md §1.1).
version=0.0.0-test
case $(uname -m) in
  x86_64 | amd64) arch=amd64 ;;
  arm64 | aarch64) arch=arm64 ;;
  *) echo "run.sh: unsupported host architecture $(uname -m)" >&2; exit 1 ;;
esac
for need in router/node_modules/.bin/wrangler e2e/node_modules/.bin/tsc; do
  [ -e "$root/$need" ] || { echo "run.sh: $need is missing: run npm ci in router/ and e2e/" >&2; exit 1; }
done

cd "$here"
gofmt -l . | sed 's/^/run.sh: not gofmt-ed: /' | grep . >&2 && exit 1
go vet ./...
GOOS=linux go vet ./...
"$root/e2e/node_modules/.bin/tsc" -p router

# The daemon and runner are wired with the build tag lunafold_wire only while a file in cmd/lunafold carries it (as
# the Makefile and the Dockerfile's source build).
cd "$root/app"
tags=
if grep -q '^//go:build lunafold_wire$' cmd/lunafold/*.go; then tags=lunafold_wire; fi
for a in amd64 arm64; do
  CGO_ENABLED=0 GOOS=linux GOARCH=$a go build -trimpath -tags="$tags" -ldflags="-s -w -X main.version=$version" \
    -o "$here/.out/linux-$a/lunafold" ./cmd/lunafold
done
CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -o "$here/.tools/linux-$arch/fake-acp-agent" ./cmd/fake-acp-agent
cd "$here"
CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -o "$here/.tools/linux-$arch/probe" ./probe

cd "$root"
docker buildx build -f machine/Dockerfile --platform "linux/$arch" \
  --build-arg LUNAFOLD_BINARY_DIR=machine/test/.out --build-arg LUNAFOLD_VERSION=$version \
  --load -t "$image" .
if [ "${1:-}" = "--all-arch" ]; then
  docker buildx build -f machine/Dockerfile --platform linux/amd64,linux/arm64 \
    --build-arg LUNAFOLD_BINARY_DIR=machine/test/.out --build-arg LUNAFOLD_VERSION=$version \
    --output type=cacheonly .
fi

cd "$here"
LUNAFOLD_TEST_IMAGE=$image LUNAFOLD_TEST_TOOLS="$here/.tools/linux-$arch" go test -race -count=1 -timeout 30m -v ./imagetest/
