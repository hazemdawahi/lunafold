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
sleeps)
  LUNAFOLD_TEST_STORIES=2500 one a '^TestAttackAStoryFallsAsleep$' 20m
  grep -A60 'attack_sleeps_sync_test.go' /tmp/a.log | grep -v '=== \|--- PASS' | cut -c1-240 | head -150 ;;
esac
exit $bad
