#!/bin/sh
# The real job of contracts/agent-profiles.md §11.4 with the agents of app/internal/agents/realjob/agents_test.go: a project
# with a bug and a stand-in for the model. No agent starts on the computer itself, and each has containers of its own: the
# first installs it and starts nothing, the others start it, without a network. They run as an ordinary user with an empty
# home, no key, and one volume that goes away. In the last one root owns the settings that Lunafold gives, as on a server.
#
#   sh tools/agents/realjob.sh [--out <folder>] [--only <kind>,<kind>]
#
# <folder> gets <kind>.json for each agent of the list, with what the job saw, for the list.
set -eu
out='' only=''
while [ $# -gt 0 ]; do
  case $1 in
  --out) mkdir -p "$2"; out=$(cd "$2" && pwd) ;;
  --only) only=$2 ;;
  *) echo "realjob.sh: unknown: $1" >&2; exit 2 ;;
  esac
  shift 2
done
cd "$(dirname "$0")/../.."
[ -n "$only" ] || only=$(sed -n 's/^[[:space:]]*kind: *"\(.*\)",$/\1/p' app/internal/agents/realjob/agents_test.go)
name=${LUNAFOLD_TEST_PREFIX:-lunafold-test-}realjob-$$
base=$(sed -n 's/^FROM \(node:.*\)$/\1/p' machine/Dockerfile)
tmp=$(mktemp -d)
trap 'docker rm --force "$name" > /dev/null 2>&1 || true; docker volume rm --force "$name" > /dev/null 2>&1 || true
  docker image rm "$name:server" "$name:computer" > /dev/null 2>&1 || true; rm -rf "$tmp"' EXIT
trap 'exit 1' INT TERM

(cd app && CGO_ENABLED=0 GOOS=linux ${GO:-go} test -c -o "$tmp/realjob.test" ./internal/agents/realjob)
mkdir "$tmp/lockfiles"
for lock in machine/*/package-lock.json; do cp -R "${lock%/*}" "$tmp/lockfiles/"; done
cat > "$tmp/Dockerfile" << EOF
FROM $base AS computer
RUN apt-get update \\
 && apt-get install -y --no-install-recommends git ripgrep curl ca-certificates procps \\
 && rm -rf /var/lib/apt/lists/* && install -d -o node -g node /work
COPY realjob.test /realjob.test
COPY lockfiles /lockfiles
USER node
ENV LANG=C.UTF-8 LUNAFOLD_REAL_AGENTS=/work/agents LUNAFOLD_REAL_AGENTS_LOCKFILES=/lockfiles LUNAFOLD_REAL_AGENTS_OUT=/work/results.json
ENTRYPOINT ["/realjob.test", "-test.v", "-test.timeout", "30m", "-test.run"]

FROM computer AS server
ENV LUNAFOLD_REAL_AGENTS_ROLE=machine
USER root
RUN ["/realjob.test", "-test.run", "^TestRootSettings$"]
USER node
EOF
for on in computer server; do docker build --quiet --target "$on" --tag "$name:$on" "$tmp" > /dev/null; done

box() { # where it runs and the part, then the options of Docker
  on=$1 part=$2; shift 2
  docker run --rm --init --name "$name" --cap-drop ALL --security-opt no-new-privileges --pids-limit 1000 --memory 4g \
    --volume "$name:/work" "$@" "$name:$on" "^$part\$/^$kind\$"
}
code=0
for kind in $(echo "$only" | tr , ' '); do
  docker volume create "$name" > /dev/null
  if box computer TestInstall && box computer TestRealJob --network none && box server TestRealJob --network none; then
    docker run --rm --network none --volume "$name:/work:ro" --entrypoint sh "$name:computer" -c 'cat /work/*.json 2> /dev/null || true' > "$tmp/saw"
    [ -z "$out" ] || [ ! -s "$tmp/saw" ] || cp "$tmp/saw" "$out/$kind.json" # an agent with a profile is not in the list
  else
    code=1
  fi
  docker volume rm "$name" > /dev/null
done
exit $code
