#!/bin/bash
# The whole way of a test version onto a server, on one Linux machine of GitHub's (it changes the machine's Docker).
#   bash machine/test/imagetest/release-on-a-server.sh
set -eu -o pipefail
cd "$(dirname "$0")/../../.."
V=0.2.0-rc.1
W=$(mktemp -d)
say() { echo "==== $(date +%T) $*"; }
gofmt -l machine/test/imagetest
(cd machine/test && go vet ./imagetest)
say "Docker with the containerd image store"
conf=/etc/docker/daemon.json
current='{}'
if sudo test -s "$conf"; then current="$(sudo cat "$conf")"; fi
printf '%s\n' "$current" | jq '.features."containerd-snapshotter" = true' | sudo tee "$conf" > /dev/null
sudo systemctl restart docker
docker info --format '{{json .DriverStatus}}' | grep -F io.containerd.snapshotter

say "packages, the image as image.yml builds it, and ghcr.io itself"
(
  docker buildx build -f machine/Dockerfile --platform linux/amd64 --build-arg LUNAFOLD_BINARY=source \
    --build-arg "LUNAFOLD_GO_LDFLAGS=-s -w -X main.version=$V" --build-arg LUNAFOLD_VERSION=$V --build-arg LUNAFOLD_REVISION=test \
    --provenance=false --sbom=false --load -t lunafold-release:$V . > "$W/image.log" 2>&1
  docker run --rm --entrypoint lunafold lunafold-release:$V version
) &
image=$!
for dir in router/web router e2e setup; do
  (cd $dir && npm ci --no-audit --no-fund $([ $dir = setup ] && echo --ignore-scripts) > "$W/npm-$(basename $dir).log" 2>&1 || { tail -20 "$W/npm-$(basename $dir).log"; exit 1; }) &
  pids="${pids:-} $!"
done
for p in $pids; do wait "$p"; done
say "the release as build.mjs makes it"
node --input-type=module -e 'import { build } from "./tools/release/build.mjs"; build({ version: process.argv[1], out: process.argv[2], only: "linux-amd64", installed: true });' $V "$W/dist"
ls -l "$W/dist"
mkdir "$W/tools"
tar -xzf "$W/dist/lunafold-$V-linux-amd64.tar.gz" -C "$W/tools"
mv "$W/tools/lunafold" "$W/tools/lunafold-computer"
cp "$W/tools/lunafold-computer" "$W/tools/lunafold-next"
(cd app && CGO_ENABLED=0 go build -trimpath -o "$W/tools/fake-acp-agent" ./cmd/fake-acp-agent)
(cd machine/test && CGO_ENABLED=0 go build -trimpath -o "$W/tools/probe" ./probe)
cp machine/test/projects/agent.sh "$W/tools/project.sh"
say "waiting for the image"
wait $image || { tail -40 "$W/image.log"; exit 1; }
docker image ls lunafold-release
say "the test"
bad=0
LUNAFOLD_TEST_OWN_SERVER=add LUNAFOLD_TEST_RELEASE="$W/dist" LUNAFOLD_TEST_IMAGE=lunafold-release:$V LUNAFOLD_TEST_TOOLS="$W/tools" \
  bash -c 'cd machine/test && go test -count=1 -timeout 25m -v -run "^TestReleaseOnAServer$" ./imagetest/' || bad=1
say "ghcr.io without a sign-in: the public 0.1.3 by the digest of its index"
old=ghcr.io/hazemdawahi/lunafold-machine:0.1.3@sha256:aeb1c2162316d447dd352e466715d7697d83678ea61f5f4c9f1c67a42f0020ac
curl -sS -o /dev/null -D - https://ghcr.io/v2/ | head -5
time DOCKER_CONFIG=$(mktemp -d) docker pull "$old" | grep -vE 'Waiting|Pulling fs' | tail -5
docker image inspect --format '{{.Architecture}} {{.RepoTags}} {{.RepoDigests}}' "$old"
docker run --rm --pull never --entrypoint lunafold "$old" version
say "done, $bad"
exit $bad
