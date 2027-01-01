cd app && go test -c -o /tmp/s.test ./internal/sync && cd internal/sync || exit 1
timeout 200 /tmp/s.test -test.run TestMeetAPackedBranchThatMoved -test.v 2>&1 | grep -v '^=== ' | cut -c1-300
