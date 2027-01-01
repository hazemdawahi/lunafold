cd app && go test -c -o /tmp/s.test ./internal/sync && cd internal/sync || exit 1
for s in 4664 5661 3269 309; do
  STORY_LOG=1 STORY_REFS=1 STORY_SEEDS=$s-$s timeout 170 /tmp/s.test -test.run TestMeetGitStory -test.v > /tmp/$s.txt 2>&1 &
done
wait
for s in 4664 309; do echo "=== $s"; wc -l /tmp/$s.txt; grep -v '^=== ' /tmp/$s.txt | grep -i 'STORY \|went back\|older state\|went away\|cl/\|cl:\|alone\|clone\|syncs\|no rest' | grep -v 'write' | cut -c1-330 | sed "s/^/S$s| /" | head -260; done
for s in 5661 3269; do echo "=== $s"; wc -l /tmp/$s.txt; grep -v '^=== ' /tmp/$s.txt | grep -v ': write' | cut -c1-330 | sed "s/^/S$s| /" | head -900; done
