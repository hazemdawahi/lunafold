#!/bin/bash
# The line for testers, as a person types it, with the npm of Node 22 and of Node 24 and with npm 12. First with the package of
# the last release at GitHub, then with this tree's own, packed as v0.4.0-rc.1.
set -u
root=$(git rev-parse --show-toplevel); cd "$root" || exit 1
say() { echo "PLAY $*"; }
(cd setup && npm ci --ignore-scripts --no-audit --no-fund > /dev/null 2>&1; echo "PLAY npm ci $?")
play() { (cd setup && npx vitest run test/e2e/secondlook-older.test.ts --reporter=verbose 2>&1 | grep -vE '^\s*$' | cut -c1-1200 | sed "s|^|$1 |"); }
play AS-IT-IS
git apply setup/test/e2e/secondlook-repair.patch && echo "PLAY repaired"
play REPAIRED
(cd setup && npx tsc -p tsconfig.json --noEmit 2>&1 | grep -v secondlook | head -5; npx vitest run test/e2e/cloudflare.test.ts test/e2e/again.test.ts test/join/run.test.ts test/join/transcripts.test.ts test/e2e/failures.test.ts 2>&1 | tail -40 | sed 's|^|NEIGHBOURS |')
git apply -R setup/test/e2e/secondlook-repair.patch
W=$(mktemp -d); cp setup/package.json "$W/was.json"
(cd setup && npm pkg set version=0.4.0-rc.1 && npm run build 2>&1 | tail -2 && npm pack --pack-destination "$W" 2>&1 | tail -1); cp "$W/was.json" setup/package.json
ls -la "$W"/*.tgz
(cd "$W" && python3 -m http.server 18999 --bind 127.0.0.1 > /dev/null 2>&1 &) ; sleep 1
OLD=https://github.com/hazemdawahi/lunafold/releases/download/v0.1.3/lunafold-0.1.3.tgz
NEW=http://127.0.0.1:18999/lunafold-0.4.0-rc.1.tgz
for image in node:22.19.0 node:22 node:24.24.0 node:24 npm12; do
  docker pull -q "${image/npm12/node:24}" > /dev/null 2>&1
  for from in "$OLD" "$NEW"; do
    before=:; base=$image
    if [ "$image" = npm12 ]; then base=node:24; before='npm install -g npm@12 > /dev/null 2>&1'; fi
    docker run --rm --network host "$base" bash -c "$before
      echo \"node \$(node --version) npm \$(npm --version)\"
      npm install -g --allow-remote=all $from && npx lunafold --version; echo \"line ended with \$?\"
      npx lunafold --version; (mkdir -p /tmp/x && cd /tmp/x && npx lunafold --help | head -4); npx lunafold; echo \"without a terminal: \$?\"
      command -v lunafold
      echo '--- without the flag'; npm uninstall -g lunafold > /dev/null 2>&1; npm install -g $from 2>&1 | tail -4; command -v lunafold" 2>&1 | sed "s|^|PLAY [$image ${from##*/}] |" | cut -c1-260
  done
done
# As somebody who is not root, where the folder of npm is root's.
docker run --rm --network host node:22 bash -c "su node -c 'npm install -g --allow-remote=all $NEW && npx lunafold --version'; echo ended with \$?" 2>&1 | sed 's|^|PLAY [not root] |' | cut -c1-220 | head -20
docker run --rm --network host node:22 bash -c "su node -c 'export HOME=/home/node; npm config set prefix ~/.npm-global; npm install -g --allow-remote=all $NEW && npx lunafold --version; PATH=~/.npm-global/bin:\$PATH; npx lunafold --version'; echo ended with \$?" 2>&1 | sed 's|^|PLAY [own prefix] |' | cut -c1-220 | head -20
