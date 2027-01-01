set -e
V=0.0.0-clean.0; O="$RUNNER_TEMP/old"; N="$RUNNER_TEMP/new"; mkdir -p "$O"
B=https://github.com/hazemdawahi/lunafold/releases/download/v0.1.3
if [ "$(uname)" = Linux ]; then
  make router/node_modules/.package-lock.json setup/node_modules/.package-lock.json router/web/node_modules/.package-lock.json > "$RUNNER_TEMP/install.log" 2>&1 || { tail -20 "$RUNNER_TEMP/install.log"; exit 1; }
  (cd setup && npx tsc --noEmit -p tsconfig.json 2>&1 | grep beside || true)
  curl -fsSL -o "$O/lunafold-0.1.3.tgz" $B/lunafold-0.1.3.tgz
  node --input-type=module -e 'import { build } from "'"$PWD"'/tools/release/build.mjs"; build({ version: "'$V'", out: "'"$N"'", only: "linux-amd64", installed: true })'
  docker build -q --target plain --build-context "setup=$PWD/setup" -t lunafold-otnn-beside setup/test/clean
  docker run -d --rm --init --name lunafold-otnn-beside -v "$PWD:/repo:ro" -v "$N:/release:ro" -v "$O:/old:ro" lunafold-otnn-beside
  docker exec lunafold-otnn-beside node --experimental-transform-types --no-warnings /repo/setup/test/clean/beside.ts /old /release no; E=$?
  docker rm -f lunafold-otnn-beside > /dev/null; exit $E
fi
