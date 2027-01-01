#!/bin/bash
# zz_play.sh <seed or from-to> ...: plays stories and prints what was red
cd app && go test -c -o /tmp/s.test ./internal/sync && cd internal/sync || exit 1
: > /tmp/all.txt
for s in "$@"; do
  case $s in *-*) r=$s;; *) r=$s-$s;; esac
  STORY_SEEDS=$r timeout 1500 /tmp/s.test -test.run 'TestMeetGitStory' -test.v -test.parallel 14 -test.timeout 24m > /tmp/one.txt 2>&1
  echo "=== SEED $s: green $(grep -c '^    --- PASS' /tmp/one.txt) red $(grep -c '^    --- FAIL' /tmp/one.txt)" | tee -a /tmp/all.txt
  grep '^STORY ' /tmp/one.txt | cut -c1-420
  grep -q '^    --- FAIL' /tmp/one.txt && cut -c1-900 /tmp/one.txt >> /tmp/all.txt
done
echo; echo "=== ALL RED LOGS"; cat /tmp/all.txt
! grep -q '^    --- FAIL' /tmp/all.txt
