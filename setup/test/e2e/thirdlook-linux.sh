# Third look at D-1768, the whole play on one Linux machine: from the root of the repository.
R=$(pwd); X=$R/setup/test/e2e; export LF_PLAY=$(mktemp -d); V=0.4.0-rc.1
bash $X/thirdlook-version.sh 2>&1 | sed 's/^/VERSION /'
(cd setup && npm ci --ignore-scripts > /dev/null 2>&1; npm run build > /dev/null 2>&1)
(cd app && go build -ldflags "-X main.version=$V" -o $LF_PLAY/real-lunafold ./cmd/lunafold) || exit 1
cp -R setup/dist setup/package.json $LF_PLAY/ && mkdir -p $LF_PLAY/pack && mv $LF_PLAY/dist $LF_PLAY/package.json $LF_PLAY/pack/
(cd $LF_PLAY/pack && npm version --no-git-tag-version $V > /dev/null && mkdir -p assets && echo x > assets/x && npm pack > /dev/null 2>&1 && ls *.tgz && NPM_CONFIG_PREFIX=$LF_PLAY/global npm install -g ./lunafold-$V.tgz 2>&1 | tail -1)
export NPM_CONFIG_PREFIX=$LF_PLAY/global
node --version; npm --version; cat "$LF_PLAY/global/bin/lunafold" | head -1
python3 $X/thirdlook-play.py 2>&1 | sed 's/^/PLAY /'
cd $R/setup
npx vitest run test/e2e/thirdlook-older.test.ts --reporter=verbose 2>&1 | grep -v "^$" | grep "PLAY\|✗\|×\|FAIL\|Tests\|Error\|->" | cut -c1-500 | sort | uniq | head -420
echo "=== without the repair"
cp src/main.ts /tmp/main.bak; cp src/steps/router-host.ts /tmp/rh.bak; cp src/steps/start.ts /tmp/st.bak
sed -i '/return handOver(argv, deps)/d' src/main.ts
sed -i 's/^  state.done.trust === undefined && settings.vars.LUNAFOLD_ORIGIN !== undefined && isOlder({ settings });/  false \&\& isOlder({ settings });/' src/steps/router-host.ts
git diff --stat | cat
npx vitest run test/unit/hand-over.test.ts test/e2e/older-hub.test.ts test/e2e/thirdlook-older.test.ts 2>&1 | grep "Tests\|Test Files\|FAIL" | cut -c1-200 | sort | uniq | tail -60
cp /tmp/main.bak src/main.ts; cp /tmp/rh.bak src/steps/router-host.ts
