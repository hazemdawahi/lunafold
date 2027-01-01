cd app && go test -c -o /tmp/s.test ./internal/sync && cd internal/sync || exit 1
timeout 200 /tmp/s.test -test.run TestMeetAPackedBranchThatMoved -test.v 2>&1 | grep -v '^=== ' | cut -c1-300
for i in 1 2 3; do for s in 5661 3269; do STORY_SEEDS=$s-$s timeout 90 /tmp/s.test -test.run TestMeetGitStory -test.v 2>&1 | grep '^STORY \|^--- ' | cut -c1-250; done; done
