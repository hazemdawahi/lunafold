#!/bin/sh
# Tests the agents of the list, each in containers of its own: no agent starts on the computer itself. The first
# container installs an agent and starts nothing. The second starts it, without a network. Both run as an ordinary user with
# an empty home, no key, and one volume that goes away. The tools are those of the server image (machine/Dockerfile).
# Only a machine of GitHub's that is not Linux tests them without a container, for its own system: it is thrown away.
#
#   sh tools/agents/box.sh --out <file> [--only <kind>,<kind>] [--jobs <n>] [--newer-than <list>]
#
# The list is contracts/agent-list.json. The lockfiles are in the program, so they always fit the list of this checkout.
set -eu
cd "$(dirname "$0")/../.."
prefix=${LUNAFOLD_TEST_PREFIX:-lunafold-test-}
image=${prefix}agents:$$
base=$(sed -n 's/^FROM \(node:.*\)$/\1/p' machine/Dockerfile)
tmp=$(mktemp -d)
trap 'docker image rm "$image" > /dev/null 2>&1 || true; rm -rf "$tmp"' EXIT
trap 'exit 1' INT TERM

list=contracts/agent-list.json
check=$tmp/agent-check$(${GO:-go} env GOEXE)
(cd app && ${GO:-go} build -o "$check" ./cmd/agent-check)
if [ "${GITHUB_ACTIONS:-}" = true ] && [ "$(uname)" != Linux ]; then
  "$check" --list "$list" "$@"
  exit 0
fi
(cd app && CGO_ENABLED=0 GOOS=linux ${GO:-go} build -o "$tmp/agent-check-linux" ./cmd/agent-check)
cp "$list" "$tmp/list.json"
cat > "$tmp/Dockerfile" << EOF
FROM $base
RUN apt-get update \\
 && apt-get install -y --no-install-recommends git ripgrep jq curl ca-certificates openssh-client zip unzip procps less python3 \\
 && rm -rf /var/lib/apt/lists/* && install -d -o node -g node /work
COPY agent-check-linux /agent-check
COPY list.json /list.json
USER node
ENV LANG=C.UTF-8
ENTRYPOINT ["/agent-check", "--list", "/list.json"]
EOF
docker build --quiet --tag "$image" "$tmp" > /dev/null
"$check" --box "$image" --list "$list" "$@"
