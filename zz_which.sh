#!/bin/bash
# which of the repairs makes 20961 red
case $1 in
index) git apply -R --include='app/internal/sync/git.go' zz_fix.patch ;;
objects) git apply -R --include='app/internal/sync/gitreach.go' --include='app/internal/sync/diff.go' --include='app/internal/sync/signed_out.go' zz_fix.patch; rm app/internal/sync/zz_cost_test.go ;;
hub) git apply -R --include='app/internal/sync/signed_in.go' zz_fix.patch ;;
esac
git diff --stat | cat
cd app && go test -c -o /tmp/s.test ./internal/sync && cd internal/sync || exit 1
for i in 1 2 3; do STORY_LOG=1 STORY_SEEDS=20961-20961 /tmp/s.test -test.run TestMeetGitStory -test.v -test.timeout 5m > /tmp/one.txt 2>&1 && echo "PLAY without $1: green" || echo "PLAY without $1: red: $(grep -m1 '^STORY ' /tmp/one.txt | cut -c1-230)"; done
