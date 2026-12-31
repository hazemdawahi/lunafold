#!/bin/bash
# run.sh <kind> <break>...: one break at a time, the tests of that kind, and what they said.
kind=$1; shift
export GOTOOLCHAIN=local
one() {
  case $kind in
    cli) (cd app && go test -count=1 -timeout 12m -run '^(TestStatusNamesEveryFileThatDoesNotSync|TestAFileThatNeverStopsChangingGoesUp|TestTheGuideNamesEveryRuleThatLeavesAFileOut)$' ./internal/runtime/cli) ;;
    old) (cd app && go test -count=1 -timeout 12m -skip '^(TestStatusNamesEveryFileThatDoesNotSync|TestAFileThatNeverStopsChangingGoesUp|TestTheGuideNamesEveryRuleThatLeavesAFileOut|TestProbe.*)$' ./internal/runtime/cli ./internal/runtime/statustext ./internal/runtime/tray ./internal/contract) ;;
    sync) (cd app && go test -count=1 -timeout 25m -run 'Skipped|Restart|Builtin|DiskFull|Ignore|NotHere' ./internal/sync) ;;
    sub) make e2e-part E2E_TESTS='test/submodule.test.ts -t commits.at.once' ;;
    why) make e2e-part E2E_TESTS=test/reasons.test.ts ;;
    server) LUNAFOLD_TEST_OWN_SERVER=untouched make machine-server-test ;;
    clean) node setup/test/clean/run.mjs ${ONLY:+--only $ONLY} $HERE ;;
  esac
}
for m in "$@"; do
  began=$(date +%s)
  [ "$m" = none ] || python3 mut/muts.py "$m" || { echo "@@ $m NOT APPLIED"; continue; }
  one > "$RUNNER_TEMP/$m.txt" 2>&1; code=$?
  echo "@@ $kind $m: $([ $code = 0 ] && echo GREEN || echo RED) in $(( $(date +%s) - began )) s"
  if [ $kind = server ] || [ $kind = clean ]; then grep -vE '^=== |^(#|Step)' "$RUNNER_TEMP/$m.txt" | grep -E -A75 'not as it was|^ *--- (PASS|FAIL|SKIP)|"failed"|cannot use|error:|installed":|====' | cut -c1-1500 | tail -n 420
  else grep -aE 'REFS|✓' "$RUNNER_TEMP/$m.txt" | cut -c1-900; grep -E '^ *--- (FAIL|SKIP)|in the status:|not in sync|panic|cannot use|undefined:|^FAIL|^ok|✗|×|AssertionError|Tests |goes up|syncs|too long' "$RUNNER_TEMP/$m.txt" | cut -c1-330 | sort -u | head -60; fi
  [ $code = 0 ] || [ "$m" != none ] || tail -n 30 "$RUNNER_TEMP/$m.txt" | cut -c1-300
  git checkout -q -- app deploy setup/src; cp "$RUNNER_TEMP/$m.txt" "$RUNNER_TEMP/last.txt"
done
exit 0
