#!/bin/bash
# stories.sh <minutes> <which> <first seed>: random stories one after the other until the time is over; the log of each red one is printed.
end=$((SECONDS + $1 * 60)); which=$2; s=$3; n=0; red=0
go test $RACE -c -o /tmp/sync.test ./internal/sync || exit 2
cd internal/sync
one() { # <name> <test> [NAME=value ...]
  name=$1; t=$2; shift 2; n=$((n + 1)); [ $SECONDS -ge $end ] && return
  if env A=1 "$@" /tmp/sync.test -test.v -test.run "$t" -test.timeout 15m > /tmp/$name.$n.log 2>&1; then
    grep -q -- '--- PASS' /tmp/$name.$n.log || echo "NOTHING RAN: $name $t"
    rm -f /tmp/$name.$n.log
  else
    red=$((red + 1)); echo "RED $name $t $* after ${SECONDS}s"; grep -h -E -- '--- FAIL' /tmp/$name.$n.log | head -8
    [ $red -le 12 ] && { echo "::: LOG $name $n"; grep -v -E '^(=== |--- PASS|    --- PASS)' /tmp/$name.$n.log | cut -c1-400 | head -${LINES_MAX:-900}; echo "::: END $name $n"; }
  fi
  return 0
}
while [ $SECONDS -lt $end ]; do
  case $which in
    storm)
      one storm '^TestStorm$' LUNAFOLD_SYNC_STORM_FROM=$s LUNAFOLD_SYNC_STORM_SEEDS=30
      one holds '^TestStormHolds$' LUNAFOLD_SYNC_STORM_FROM=$s LUNAFOLD_SYNC_STORM_SEEDS=30
      one ordinary '^TestOrdinaryStorm$' LUNAFOLD_SYNC_STORM_FROM=$s LUNAFOLD_SYNC_STORM_SEEDS=20
      one limits '^TestStormLimits$' LUNAFOLD_SYNC_STORM_FROM=$s LUNAFOLD_SYNC_STORM_SEEDS=20
      one long '^TestStorm$' LUNAFOLD_SYNC_STORM_FROM=$((s + 500000)) LUNAFOLD_SYNC_STORM_SEEDS=8 LUNAFOLD_SYNC_STORM_STEPS=300;;
    mixed)
      one results '^TestResultsStorm$' LUNAFOLD_TEST_SEED=$s
      one projects '^TestServerProjectsStorm$' LUNAFOLD_TEST_SEED=$s LUNAFOLD_TEST_STORM=3m
      one keep '^(TestKeepAndLiftInAnyOrder|TestAPrivateProjectAndASecondComputer)$' LUNAFOLD_TEST_SEED=$s
      one moved '^TestMovedRandom$'
      one rules '^TestSignedRulesRandom' LUNAFOLD_TEST_SEED=$s LUNAFOLD_TEST_SEEDS=3000;;
    git)
      one anyorder '^TestGitAnyOrderLosesNoCommit$' LUNAFOLD_GIT_TEST_SEEDS=$s-$((s + 7))
      one anew '^TestGitBegunAnewInAnyOrder$' LUNAFOLD_GIT_TEST_SEEDS=$s-$((s + 7))
      one branches '^(TestGitBranchWaitsForItsHistory|TestTreeBothOnOneBranch|TestBothCommitInASubmoduleAtOnce|TestAFolderThatACommandMoves)$' LUNAFOLD_TEST_SEED=$s;;
  esac
  s=$((s + 1000))
done
echo "SUM $which: $n runs, $red red, last seed $s, ${SECONDS}s"
[ $red = 0 ]
