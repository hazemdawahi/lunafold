#!/bin/bash
# meets.sh directed | storm <first seed> <minutes> [MEETS] | old
go test -c -o /tmp/s.test ./internal/sync || exit 2
cd internal/sync
T="TRY_M1=1 TRY_M2=1 TRY_M4=1"
case $1 in
directed)
  echo "=== WITHOUT the repairs"; env A=1 /tmp/s.test -test.v -test.run '^TestMeetA|^TestMeetGit' > /tmp/d.log 2>&1; grep -v 'level=' /tmp/d.log | grep -E -v '^=== |^TRACE' | cut -c1-300 | head -220
  echo "=== WITH the repairs"; env $T /tmp/s.test -test.v -test.run '^TestMeetA|^TestMeetGit' > /tmp/d.log 2>&1; grep -v 'level=' /tmp/d.log | grep -E -v '^=== |^TRACE' | cut -c1-300 | head -220
  for t in "3201104 hold,restore,result,room,disk" "3002421 " "3000329 "; do set -- $t
    echo "=== SEED $1 $2"
    env OLD=1 TRACE=shop/notes/c.txt LUNAFOLD_TEST_SEED=$1 LUNAFOLD_TEST_SEEDS=1 MEETS=$2 /tmp/s.test -test.v -test.run '^TestMeets$' > /tmp/$1.log 2>&1
    grep -v 'level=' /tmp/$1.log | cut -c1-600 | head -1500; echo "=== END SEED $1"
  done;;
storm)
  env $T LUNAFOLD_TEST_SEED=$2 LUNAFOLD_TEST_STORM=$3m MEETS=$4 /tmp/s.test -test.v -test.timeout 25m -test.run '^TestMeets$' > /tmp/m.log 2>&1; r=$?
  grep -v 'level=' /tmp/m.log | cut -c1-400 | head -9000; exit $r;;
old)
  env $T /tmp/s.test -test.timeout 14m -test.run 'Signed|Sign|Left|Lost|Result|Ahead|Newcomer|Removed|Hold|Held|Command|Keep' > /tmp/o.log 2>&1; r=$?
  grep -E '^ *--- FAIL|^FAIL|^ok|^PASS|panic|_test.go' /tmp/o.log | cut -c1-300 | head -150; exit $r;;
esac
