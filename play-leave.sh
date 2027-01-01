cd app && go test -count=1 -v -run 'TestMeetNpmrcInANewWorktree|TestMeetTheLastCommitBesideAnother' ./internal/sync 2>&1 | grep -v '^=== ' | cut -c1-900
cd .. ; STORY_ONLY=l bash play-story.sh . 1 1400 100 420
