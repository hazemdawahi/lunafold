#!/usr/bin/env bash
# Plays names_c_sync_test.go. OLD=1: with apply.go and signed_in.go from before D-1766. ONLY: a pattern of tests. Also names_a's and the team's stories with STORIES=1.
set -u
cd "$(dirname "$0")" || exit 1
[ -n "${OLD:-}" ] && { cp names_c_old_apply.txt apply.go; cp names_c_old_signed_in.txt signed_in.go; }
W=${RUNNER_TEMP:-/tmp}/names-c; mkdir -p "$W"
go test -c -o "$W/sync.test.exe" . || exit 1
play() { # name, limit, env...
  name=$1; limit=$2; shift 2
  env "$@" "$W/sync.test.exe" -test.v=true -test.run "$name" -test.parallel 12 -test.timeout "$limit" > "$W/log" 2>&1; code=$?
  echo "== $name $*: exit $code; pass $(grep -a -c -- '^ *--- PASS' "$W/log"), fail $(grep -a -c -- '^ *--- FAIL' "$W/log"), skip $(grep -a -c -- '^ *--- SKIP' "$W/log")"
  for k in STUCK: WAITS: SIDES: WARN: LOST: LEAK: ASKS: 'HOLDS UP:'; do echo "   $k $(grep -a -c -- "$k" "$W/log")"; done
  [ $code = 0 ] && [ -z "${SHOW:-}" ] || { grep -a -- '--- FAIL\|^panic\|^FAIL' "$W/log" | head -100; grep -a -- 'FAIL\|LOST\|LEAK\|STUCK\|SIDES\|WARN\|WAITS\|ASKS\|HOLDS\|STATE\|panic\|_test.go' "$W/log" | cut -c1-600 | head -${LINES_SHOWN:-700}; }
}
if [ -n "${STORIES:-}" ]; then
  play '^TestNamesADirect$' 6m
  play '^TestNamesA$' 12m NAMES_A_FROM=${NAMES_A_FROM:-50001} NAMES_A_SEEDS=${NAMES_A_SEEDS:-250}
  play '^TestCapitalsInAnyOrder$' 12m LUNAFOLD_TEST_SEED=${OLD_FROM:-9900001} LUNAFOLD_TEST_SEEDS=${OLD_SEEDS:-250}
  play '^TestStormCapitals$' 10m LUNAFOLD_SYNC_STORM_FROM=9900001 LUNAFOLD_SYNC_STORM_SEEDS=${STORM_SEEDS:-30}
  exit 0
fi
if [ -n "${D:-}" ]; then
  SHOW=1
  for n in TestNamesDWhatARuleLeavesOut TestNamesDAServerThatLeft TestNamesDQuestionsAtRest; do play "^$n\$" 9m; done
  SHOW=
  cp names_c_old_apply.txt apply.go; cp names_c_old_signed_in.txt signed_in.go; go test -c -o "$W/sync.test.exe" . || exit 1
  echo "##### without D-1766"; LINES_SHOWN=60
  play '^(TestANewSpellingComesAndTheDeleteOfTheOldOneDoesNot|TestANewSpellingOfAWholeProjectBeforeTheOldOneGoes|TestAFirstCopyWhileSomebodyGivesOtherCapitals|TestADatabaseComesUnderAnotherSpellingAndTheDeleteOfTheOldOneDoesNot|TestADeletedNameComesBackWhereAnotherOneLies|TestAProgramHoldsAFileThatGetsOtherCapitals)$' 6m
  SHOW=1 play '^TestNamesD(WhatARuleLeavesOut|QuestionsAtRest)$' 6m
  exit 0
fi
for n in TestNamesCAServerThatLeft TestNamesCAServerRenamesWhatWaitsForAYes TestNamesCAProgramInTheOldFolder TestNamesCSomeDeletesAreHidden TestNamesCEachPageOfTheList; do
  [[ "$n" =~ ${ONLY:-.} ]] && play "^$n\$" 9m
done
exit 0
