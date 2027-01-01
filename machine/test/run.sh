#!/bin/sh
# Builds the machine image with the real lunafold binary (app/cmd/lunafold, static linux builds for both
# architectures) for this host's architecture, the test tools (machine/test/probe and app/cmd/fake-acp-agent, linux,
# this architecture; mounted into the test containers, never in the image; project.sh, which does what the README of a
# project of machine/test/projects says; and lunafold-next, the same lunafold stamped
# with the next version, for the own-server test's update, and lunafold-computer, the same lunafold for this computer,
# with which that test's setup signs in to Claude on the server), and runs the image tests
# (machine/test/imagetest). The runner tests start the real router under wrangler dev (machine/test/router), so this
# needs Go, Docker with buildx, node >= 22.18, openssl, and npm ci done in router/ and e2e/.
#
#   sh machine/test/run.sh              test linux/<host arch>, tagged $LUNAFOLD_TEST_IMAGE (default lunafold-c1-machine:test)
#   sh machine/test/run.sh --all-arch   also build linux/amd64 and linux/arm64 together (build check, nothing loaded)
#   sh machine/test/run.sh --own-server build the same, then run only the own-server tests (TestAddServer,
#                                       TestOwnServerLatePaths and TestOwnServer): setup's own code installs the
#                                       machine over SSH on a local Linux server in Docker (machine/test/serverbox),
#                                       and this computer's lunafold asks the owner for his yes.
#                                       The other two forms skip them unless LUNAFOLD_TEST_OWN_SERVER=1 is set; then
#                                       they run with the rest.
#                                       They need ssh, ssh-keygen and either Docker Desktop or the Docker engine of
#                                       this Linux computer with the containerd image store; with another Docker
#                                       they skip themselves and say why. LUNAFOLD_TEST_OWN_SERVER=late-paths runs
#                                       TestOwnServerLatePaths alone, and =add TestAddServer: `npx lunafold add` and
#                                       the line from the phone. Each has a hub of its own at LUNAFOLD_TEST_ROUTER_PORT + 2.
#                                       =untouched runs TestServerStaysAsItWas, which this form leaves out else: a picture of
#                                       the whole server before the add and after all that a person does with it.
#   sh machine/test/run.sh --projects   build the same, then run only TestProjectsAreReady, which the other forms skip: a
#                                       server makes four real projects ready; and TestAComputerStartsACommandOnAServer
#                                       with its packages, which the other forms run without. Both fetch from the public
#                                       registries, so this must not guard a merge or a release.
#   sh machine/test/run.sh --gpu        build the same, then run only TestGPUServer: the same add to a server that plays an
#                                       NVIDIA card, with NVIDIA's own packages (Docker Desktop only). It runs with the rest
#                                       too when LUNAFOLD_TEST_OWN_SERVER=1 is set.
#
# All of it is Lunafold as people get it. LUNAFOLD_TEST_SESSIONS=on runs the same tests with sessions that Lunafold starts
# itself (contracts/config.md §3), and those that are only about them: an agent's software, sign-in and added agents. --projects
# and --gpu are always about these. LUNAFOLD_TEST_BIG_FILES=on wakes the separate way for very large files, which is asleep in
# what people get, and runs the test about it, TestOwnServerBigFiles.
set -eu
case ${1:-} in
  '' | --all-arch | --own-server | --projects | --gpu) ;;
  *) echo "run.sh: unknown option $1" >&2; exit 1 ;;
esac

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
for need in router/node_modules/.bin/wrangler e2e/node_modules/.bin/tsc setup/node_modules/uqr/package.json; do
  [ -e "$root/$need" ] || { echo "run.sh: $need is missing: run npm ci in router/, e2e/ and setup/" >&2; exit 1; }
done

cd "$here"
gofmt -l . | sed 's/^/run.sh: not gofmt-ed: /' | grep . >&2 && exit 1
go vet ./...
GOOS=linux go vet ./...
"$root/e2e/node_modules/.bin/tsc" -p router
"$root/e2e/node_modules/.bin/tsc" -p serverbox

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
# The runner of the own-server test's second release: the same code stamped with the next version (nextVersion in
# imagetest/serverbox_test.go), so that its update brings a binary the router can tell from the first.
CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -tags="$tags" -ldflags="-s -w -X main.version=0.0.1-test" \
  -o "$here/.tools/linux-$arch/lunafold-next" ./cmd/lunafold
go build -trimpath -tags="$tags" -ldflags="-s -w -X main.version=$version" -o "$here/.tools/linux-$arch/lunafold-computer" ./cmd/lunafold
cd "$here"
CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -o "$here/.tools/linux-$arch/probe" ./probe
cp projects/agent.sh "$here/.tools/linux-$arch/project.sh"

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
if [ "${1:-}" = "--own-server" ]; then
  own=1 tests='^Test(Own|Add)Server'
  case ${LUNAFOLD_TEST_OWN_SERVER:-} in
    late-paths) own=late-paths tests='^TestOwnServerLatePaths$' ;;
    add) own=add tests='^TestAddServer$' ;;
    untouched) own=untouched tests='^(TestServerStaysAsItWas|TestReachesServer)$' ;;
  esac
  LUNAFOLD_TEST_OWN_SERVER=$own LUNAFOLD_TEST_IMAGE=$image LUNAFOLD_TEST_TOOLS="$here/.tools/linux-$arch" \
    go test -race -count=1 -timeout 30m -v -run "$tests" ./imagetest/
elif [ "${1:-}" = "--projects" ]; then
  LUNAFOLD_TEST_SESSIONS=on LUNAFOLD_TEST_READY_PROJECTS=1 LUNAFOLD_TEST_IMAGE=$image LUNAFOLD_TEST_TOOLS="$here/.tools/linux-$arch" \
    go test -race -count=1 -timeout 40m -v -run '^TestProjectsAreReady$|^TestAComputerStartsACommandOnAServer$' ./imagetest/
elif [ "${1:-}" = "--gpu" ]; then
  LUNAFOLD_TEST_SESSIONS=on LUNAFOLD_TEST_OWN_SERVER=gpu LUNAFOLD_TEST_IMAGE=$image LUNAFOLD_TEST_TOOLS="$here/.tools/linux-$arch" \
    go test -race -count=1 -timeout 30m -v -run '^TestGPUServer$' ./imagetest/
else
  LUNAFOLD_TEST_IMAGE=$image LUNAFOLD_TEST_TOOLS="$here/.tools/linux-$arch" go test -race -count=1 -timeout 30m -v ./imagetest/
fi
