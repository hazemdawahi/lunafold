#!/usr/bin/env bash
# The second play on a PC: names_b_two and the stories, with the tree as it is, or with names_b_repair.patch (REPAIR=1).
set -u
cd "$(dirname "$0")/../.." || exit 1     # app/
W=${RUNNER_TEMP:-/tmp}/names-b; W=${W//\\//}; mkdir -p "$W"
[ -z "${REPAIR:-}" ] || (cd .. && git apply --ignore-whitespace app/internal/sync/names_b_repair.patch) || exit 1
git diff --stat | tail -2
go test -c -o "$W/sync.test.exe" ./internal/sync || exit 1
cd internal/sync || exit 1
play() { # label, test, limit, parallel, env...
  label=$1; name=$2; limit=$3; par=$4; shift 4
  env "$@" "$W/sync.test.exe" -test.v -test.run "^($name)\$" -test.parallel "$par" -test.timeout "$limit" > "$W/$label.log" 2>&1; code=$?
  { echo "== $label: exit $code; $(grep -c '^ *--- PASS: [^/]*/' "$W/$label.log") green, $(grep -c '^ *--- FAIL: [^/]*/' "$W/$label.log") red, $(grep -c '^ *--- SKIP' "$W/$label.log") skipped; $(for k in STUCK WAITS SIDES LOST; do echo -n "$k $(grep -c "$k" "$W/$label.log"); "; done)"
    [ $code = 0 ] || { grep '^ *--- FAIL' "$W/$label.log" | head -60; grep -v '^=== \|^ *--- PASS\|^ok\|^PASS\|Beta asked' "$W/$label.log" | cut -c1-700 | head -${LINES_SHOWN:-260}; }; } > "$W/$label.said" 2>&1
}
play two TestNamesBBothNamesAtOnce 4m 1
( play lost TestNamesBLyingHub 4m 2 NAMES_B_MODES=lh LUNAFOLD_TEST_SEED=5028 LUNAFOLD_TEST_SEEDS=2
  play held TestNamesBLyingHub 6m 4 NAMES_B_MODES=lh LUNAFOLD_TEST_SEED=5001 LUNAFOLD_TEST_SEEDS=80
  play leaves TestNamesBLyingHub 4m 4 NAMES_B_MODES=lm LUNAFOLD_TEST_SEED=3001 LUNAFOLD_TEST_SEEDS=40 ) &
( play lies TestNamesBLyingHub 7m 4 NAMES_B_MODES=l LUNAFOLD_TEST_SEED=1 LUNAFOLD_TEST_SEEDS=120
  play back TestNamesBLyingHub 4m 4 NAMES_B_MODES=lb LUNAFOLD_TEST_SEED=2001 LUNAFOLD_TEST_SEEDS=40 ) &
( LINES_SHOWN=200 play cases TestNamesBCases 8m 8
  [ -z "${REPAIR:-}" ] || play olds "TestBothNamesOfAFileComeAtOnce|TestTheHubHasANameThatIsAnotherOneHere|TestCapitalsInAnyOrder|TestSignedOldTextAfterADeleteThatDidNotCount" 6m 4 ) &
wait
for f in two lost held lies leaves back cases olds; do [ ! -f "$W/$f.said" ] || cat "$W/$f.said"; done
exit 0
