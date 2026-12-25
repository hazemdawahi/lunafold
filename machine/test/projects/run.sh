#!/bin/sh
# The bench of a project's environment: eight small real projects, each in a container of its own on empty volumes, from
# the server image (machine/Dockerfile) without its runner. It makes the project ready, runs the project's own migration and server as its README says, and does it again: a second
# time, after a hard stop, and without a network. It prints every step, the seconds and the megabytes.
#
#   sh machine/test/projects/run.sh              all of them, and the size of what the image gets
#   sh machine/test/projects/run.sh next go      only these
#
# It needs Go and Docker with buildx, and it fetches some hundred megabytes from npm, PyPI, nodejs.org, go.dev, GitHub
# (uv's Pythons) and Debian. So it is no part of `make test`. A nightly run on GitHub needs one job for each of
# ubuntu-24.04 and ubuntu-24.04-arm: actions/checkout, actions/setup-go with app/go.mod, then this script with a limit of
# 30 minutes. No secret and no write permission; a registry that is down makes it red, so it must not guard a merge.
#
# Names come from LUNAFOLD_TEST_IMAGE and LUNAFOLD_TEST_PREFIX, like those of machine/test/run.sh. The image, the
# containers and the volumes are gone at the end; LUNAFOLD_TEST_KEEP_IMAGE=1 keeps the image for the next run.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../../.." && pwd)
app=$root/app
prefix=${LUNAFOLD_TEST_PREFIX:-lunafold-c1-}
image=${LUNAFOLD_TEST_IMAGE:-lunafold-c1-machine:test}
image=${image%:*}-projects:test
for name in "$@"; do
  [ -f "$here/$name/README.md" ] || { echo "run.sh: there is no project $name" >&2; exit 1; }
done
case $(uname -m) in
  x86_64 | amd64) arch=amd64 ;;
  arm64 | aarch64) arch=arm64 ;;
  *) echo "run.sh: unsupported host architecture $(uname -m)" >&2; exit 1 ;;
esac

tools=$(mktemp -d "${TMPDIR:-/tmp}/lunafold-projects.XXXXXX")
clean() {
  docker ps -aq --filter "name=^/?${prefix}projects-" | xargs docker rm -f >/dev/null 2>&1 || true
  docker volume ls -q --filter "name=^${prefix}projects-" | xargs docker volume rm -f >/dev/null 2>&1 || true
  [ -n "${LUNAFOLD_TEST_KEEP_IMAGE:-}" ] || docker rmi "$image" >/dev/null 2>&1 || true
  rm -rf "$tools"
}
trap clean EXIT
trap 'exit 130' INT TERM

# projectenv is internal to app/, so the caller is compiled as if it lay there (cmd/ has no Go file of its own).
printf '{"Replace":{"%s":"%s"}}\n' "$app/cmd/main.go" "$here/_caller/main.go" > "$tools/overlay.json"
cd "$app"
GOOS=linux GOARCH=$arch go vet -overlay "$tools/overlay.json" ./cmd
CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -overlay "$tools/overlay.json" -o "$tools/caller" ./cmd
cp "$here/agent.sh" "$tools/agent.sh"
chmod 0755 "$tools"

CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -ldflags="-s -w" -o "$here/../.out/linux-$arch/lunafold" ./cmd/lunafold
docker buildx build -f "$root/machine/Dockerfile" --platform "linux/$arch" --build-arg LUNAFOLD_BINARY_DIR=machine/test/.out \
  --load -t "$image" "$root"
cd "$here"
tests=.
[ $# -eq 0 ] || tests='^TestProjects$'
LUNAFOLD_TEST_IMAGE=$image LUNAFOLD_TEST_PREFIX=$prefix LUNAFOLD_TEST_TOOLS=$tools LUNAFOLD_TEST_PROJECTS="$*" \
  go test -count=1 -timeout 60m -v -run "$tests" .
