#!/bin/bash
# the private project: with the repair as it is, with one line more, without the repair
run() { echo "##### $1"; (cd app && go test -count=1 -timeout 6m -v -run '^TestAttackPrivate' ./internal/sync 2>&1 | grep -v '^=== \|downloading' | cut -c1-500); }
run "the repair as it is"
sed -i 's/if !r.remote() || !r.observed() || r.Alone || !holdsObjects(p) {$/if !r.remote() || !r.observed() || r.Alone || !holdsObjects(p) || e.keptPath(p) {/' app/internal/sync/gitreach.go; git diff --stat | tail -1
run "one condition more"
git checkout -q app/internal/sync/gitreach.go; git apply -R zz_fix.patch; rm app/internal/sync/zz_cost_test.go
run "without the repair"
