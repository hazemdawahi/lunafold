#!/bin/bash
run() { echo "##### $1"; (cd app && go test -count=1 -timeout 8m -v -run '^TestAttackBetween' ./internal/sync 2>&1 | grep -v '^=== \|downloading' | cut -c1-500); }
run "with the repair"; git apply -R zz_fix.patch; rm app/internal/sync/zz_cost_test.go; run "without the repair"
