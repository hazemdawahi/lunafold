#!/bin/bash
# the small tests with the repair, and then without it
cd app && go test -count=1 -timeout 12m -v -run "${1:-^TestAttack}" ./internal/sync > /tmp/with.txt 2>&1
cd .. && git apply -R zz_fix.patch && rm app/internal/sync/zz_cost_test.go && git diff --stat | tail -1
cd app && go test -count=1 -timeout 12m -v -run "${1:-^TestAttack}" ./internal/sync > /tmp/without.txt 2>&1
for f in with without; do echo "##### $f"; grep -v '^=== ' /tmp/$f.txt | cut -c1-700 | head -${2:-220}; done
! grep -q '^--- FAIL\|^FAIL' /tmp/with.txt
