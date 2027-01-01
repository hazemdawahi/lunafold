# From the root of the repository. 1: the play. 2: each repair taken away, and the tests that are for it. 3: help with the real program.
cd setup && npm ci --ignore-scripts > /dev/null 2>&1
echo "== play"; npx vitest run --disable-console-intercept test/e2e/fourth-older.test.ts > /tmp/play.txt 2>&1
grep -v "^ *at \|^$" /tmp/play.txt | cut -c1-900 | head -700
echo "== with the repairs"; npx vitest run test/e2e/again.test.ts test/e2e/older-hub.test.ts test/e2e/hub-care.test.ts test/e2e/uninstall-running.test.ts test/unit/hand-over.test.ts test/unit/scripts.test.ts 2>&1 | grep "Tests \|FAIL " | cut -c1-240 | sort -u
for m in test/e2e/m?-*.patch; do
  echo "== without $m"; (cd .. && patch -p1 -R -s < setup/$m) || echo "NOT TAKEN AWAY"
  npx vitest run test/e2e/again.test.ts test/e2e/older-hub.test.ts test/e2e/hub-care.test.ts test/e2e/uninstall-running.test.ts test/unit/hand-over.test.ts 2>&1 | grep "Tests \|FAIL " | cut -c1-240 | sort -u
  (cd .. && patch -p1 -s < setup/$m)
done
cd ..; git status --short | head
echo "== help"; H=$(mktemp -d); export HOME=$H; export GOPATH=/tmp/gopath GOCACHE=/tmp/gocache
say() { echo "-- $*"; "$@" > /tmp/o.txt 2> /tmp/e.txt < /dev/null; echo "exit $?, out $(wc -l < /tmp/o.txt) lines, first: $(grep -m1 . /tmp/o.txt | cut -c1-120); wrong: $(tr '\n' ' ' < /tmp/e.txt | cut -c1-260)"; }
L="node --experimental-strip-types $PWD/setup/src/cli.ts"
for a in "help" "help run" "help --all" "--help" "-h" "help help" "help --help"; do say $L $a; done
(cd app && go build -o $H/.lunafold/bin/lunafold ./cmd/lunafold) && echo "== the program is there"
for a in "help" "help run" "help --all" "--help" "-h" "help help" "help --help" "help nothing"; do say $L $a; say $H/.lunafold/bin/lunafold $a; done
echo "== pipes"; $L help --all | head -1; echo "${PIPESTATUS[*]}"; $H/.lunafold/bin/lunafold help --all | head -1; echo "${PIPESTATUS[*]}"
$L help | cat | md5sum; $H/.lunafold/bin/lunafold help | cat | md5sum
CLAUDECODE=1 $L help --all | md5sum; CLAUDECODE=1 $H/.lunafold/bin/lunafold help --all | md5sum
ls -la $H/.lunafold
