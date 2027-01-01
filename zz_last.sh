#!/bin/bash
[ "$1" = without ] && { git apply -R zz_fix.patch; rm app/internal/sync/zz_cost_test.go; }
cd app && go test -c -o /tmp/s.test ./internal/sync && cd internal/sync || exit 1
echo "##### $1"; /tmp/s.test -test.run '^TestAttackTheRemoverPrunes' -test.v -test.timeout 5m 2>&1 | grep -v '^=== ' | cut -c1-420
for s in 21636 20252 20351 20389 20872 20961 21681; do
  for i in 1 2 3; do STORY_SEEDS=$s-$s /tmp/s.test -test.run TestMeetGitStory -test.v -test.timeout 5m > /tmp/one.txt 2>&1 && echo "PLAY $s green" || echo "PLAY $s red: $(grep -m1 '^STORY ' /tmp/one.txt | cut -c1-230)"; done
done
