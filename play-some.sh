cd app && go test -c -o /tmp/s.test ./internal/sync && cd internal/sync || exit 1
for s in "$@"; do
  echo "=== SEED $s"
  STORY_HEAL=1 STORY_SEEDS=$s-$s timeout 260 /tmp/s.test -test.run TestMeetGitStory -test.v > /tmp/$s.txt 2>&1 &
  [ $(jobs -r | wc -l) -ge 4 ] && wait -n
done
wait
for s in "$@"; do echo "=== SEED $s"; cut -c1-700 /tmp/$s.txt | grep -v '^=== ' | sed "s/^/S$s| /" | head -500; done
