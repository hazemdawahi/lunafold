#!/bin/bash
# run.sh <what>: runs one part of the attack and prints only what matters. Ends with 1 when something was red.
set +e
cd "$(dirname "$0")/../app" || exit 9
go test -c -vet=off -o /tmp/s.test ./internal/sync || exit 8
cd internal/sync; mkdir -p /dev/shm/t; export TMPDIR=/dev/shm/t
bad=0
one() { # name, regexp, minutes ; env before
  /tmp/s.test -test.v -test.run "$2" -test.timeout "$3" > /tmp/$1.log 2>&1; x=$?; [ $x = 0 ] || bad=1
  echo "### $1 exit $x: $(grep -cE -- '--- PASS' /tmp/$1.log) passed, $(grep -cE -- '--- FAIL' /tmp/$1.log) failed"
  grep -E 'waited for room|^(ok|PASS|FAIL|panic)' /tmp/$1.log | cut -c1-300 | head
  grep -E -- '^ *--- FAIL' /tmp/$1.log | cut -c1-200 | head -60
}
case "$1" in
git)
  LUNAFOLD_GIT_TEST_SEEDS=$2 one g '^TestAttackGitStoriesWithoutRoom$' 25m
  grep -E 'attack_gitroom_sync_test.go|git_keep_sync_test.go' /tmp/g.log | cut -c1-500 | head -60
  for f in $(grep -oE -- '--- FAIL: [^ ]+/[0-9]+' /tmp/g.log | head -5 | awk '{print $3}'); do echo "== $f"; awk -v f="$f" '$0 ~ "=== RUN +"f"$"{p=1} p{print} $0 ~ "--- FAIL: "f" "{exit}' /tmp/g.log | cut -c1-300 | head -170; done ;;
waits)
  one w '^TestAttackWaitingAndItsPerson$' 15m
  grep -E 'attack_waits_sync_test.go' /tmp/w.log | cut -c1-500 | sort | uniq -c | head -70
  LUNAFOLD_DB_TEST_SEEDS=1-600 one d '^TestAttackDatabasesWithoutRoom$' 15m
  for f in $(grep -oE -- '--- FAIL: [^ ]+/[0-9]+' /tmp/d.log | head -4 | awk '{print $3}'); do echo "== $f"; grep -A70 -E -- "=== (NAME|CONT) +$f\$" /tmp/d.log | cut -c1-500 | head -90; done ;;
gittrace)
  export ATTACK_TRACE=1; rm -f /tmp/red-*
  ATTACK_ROOMY=$3 LUNAFOLD_GIT_TEST_SEEDS=$2 one g '^TestAttackGitStoriesWithoutRoom$' 25m
  grep -E 'attack_gitroom_sync_test.go:1[67]' /tmp/g.log | cut -c1-420 | sed 's/files with its name: "[^"]*TestAttack[^"]*HEAD.n"/IN THE LOG OF HEAD/' | head -60
  for f in $(ls /tmp/red-*.txt | head -7); do echo "##### $f"; grep -v 'says map' $f | cut -c1-260; done ;;
gitred)
  export ATTACK_TRACE=1
  for seed in 576 583 603 938; do for room in "" 1; do
    LUNAFOLD_GIT_TEST_SEEDS=$seed-$seed ATTACK_ROOMY=$room /tmp/s.test -test.v -test.run '^TestAttackGitStoriesWithoutRoom$' -test.count=4 -test.timeout 5m > /tmp/r.log 2>&1
    echo "##### seed $seed roomy '$room': $(grep -c -- '--- PASS: .*/' /tmp/r.log) of 4 passed"
    [ -z "$room" ] && grep -vE '=== (RUN|PAUSE)|says map' /tmp/r.log | cut -c1-420 | awk '/--- (PASS|FAIL): .*\/[0-9]/{n++} n<1' | head -210
  done; done
  unset ATTACK_TRACE; ATTACK_ROOMY=1 LUNAFOLD_GIT_TEST_SEEDS=$2 one c '^TestAttackGitStoriesWithoutRoom$' 25m
  grep -E 'attack_gitroom_sync_test.go' /tmp/c.log | cut -c1-300 | head -30 ;;
db)
  rm -f /tmp/reddb-*
  ATTACK_ROOMY=$3 LUNAFOLD_DB_TEST_SEEDS=$2 one d '^TestAttackDatabasesWithoutRoom$' 10m
  for f in $(ls /tmp/reddb-*.txt | head -4); do echo "##### $f"; cut -c1-1700 $f; done ;;
wal)
  one x '^TestAttackTheWalGoes$' 10m
  grep -A8 'attack_wal_sync_test.go' /tmp/x.log | cut -c1-600 | head -60
  [ -n "$2" ] && { LUNAFOLD_DB_TEST_SEEDS=$2 one d1 '^TestAttackDatabasesWithoutRoom$' 9m; ATTACK_ROOMY=1 LUNAFOLD_DB_TEST_SEEDS=$2 one d2 '^TestAttackDatabasesWithoutRoom$' 9m; one n '^Test.*(DB|Database|Sqlite|SQLite|Wal|Alone|First|Room|Waits)' 9m; for f in $(ls /tmp/reddb-*.txt | head -2); do echo "##### $f"; cut -c1-900 $f; done; } ;;
place)
  one p '^TestAttack(RenamedAndGrownWithoutRoom|AnotherAtTheOldPlace)$' 15m
  grep -E 'attack_place_sync_test.go' /tmp/p.log | cut -c1-700 | head -80 ;;
storm)
  B=$2; rm -f /tmp/sum
  for r in 1 2 3; do F=$((B + r*1000))
    (LUNAFOLD_SYNC_STORM_FROM=$F LUNAFOLD_SYNC_STORM_SEEDS=250 /tmp/s.test -test.run '^TestStormLimits$' -test.timeout 14m > /tmp/l.$r.log 2>&1; echo "limits from $F exit $?" >> /tmp/sum) &
    (LUNAFOLD_TEST_SEED=$((B*100003 + r*100000)) LUNAFOLD_TEST_STORIES=250 /tmp/s.test -test.run '^TestHandStoriesAsleep$' -test.timeout 14m > /tmp/h.$r.log 2>&1; echo "stories round $r exit $?" >> /tmp/sum) &
    (LUNAFOLD_TEST_SEED=$((B*100019 + r*100000)) LUNAFOLD_TEST_STORIES=400 /tmp/s.test -test.run '^TestHandOrdersAsleep$' -test.timeout 14m > /tmp/o.$r.log 2>&1; echo "orders round $r exit $?" >> /tmp/sum) &
    (LUNAFOLD_SYNC_STORM_FROM=$F LUNAFOLD_SYNC_STORM_SEEDS=60 /tmp/s.test -test.run '^TestOrdinaryStorm$' -test.timeout 14m > /tmp/s.$r.log 2>&1; echo "ordinary storm from $F exit $?" >> /tmp/sum) &
    wait; date
  done
  cat /tmp/sum; grep -qv 'exit 0' /tmp/sum && bad=1
  for f in /tmp/[lhos].[123].log; do tail -1 $f | grep -qE '^(PASS|ok)' || { echo "== $f"; grep -vE '=== |--- PASS' $f | cut -c1-260 | head -60; }; done ;;
sleeps)
  LUNAFOLD_TEST_STORIES=2500 one a '^TestAttackAStoryFallsAsleep$' 20m
  grep -A60 'attack_sleeps_sync_test.go' /tmp/a.log | grep -v '=== \|--- PASS' | cut -c1-240 | head -150 ;;
esac
exit $bad
