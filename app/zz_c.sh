set +e
git apply app/zz_trace.patch || exit 9
cp app/zz_story/meet_git_story_test.go.txt app/internal/sync/meet_git_story_test.go; cp app/zz_story/meet_git_directed_test.go.txt app/internal/sync/meet_git_directed_test.go
cd app/internal/sync && go test -c -o /tmp/s.test . || exit 1
mkdir /tmp/q; export STORY_SEEDS=375-375 STORY_SAY=1
seq 48 | timeout 1100 xargs -P 4 -n 1 bash -c 'timeout 280 /tmp/s.test -test.run "^TestMeetGitStory\$" -test.v > /tmp/q/$0.txt 2>&1 || mv /tmp/q/$0.txt /tmp/q/$0.red'
echo "STORY 375: red $(ls /tmp/q | grep -c red) of $(ls /tmp/q | wc -l)"
for f in $(ls /tmp/q/*.red | head -3); do
  echo "== $f"; grep -a "DIFFER\|STATUS" $f | cut -c1-300 | head -6
  for n in $(grep -a DIFFER $f | grep -ao "lunafold-tmp-[0-9a-f]\{16\}" | sort -u | head -3); do echo "-- $n"; grep -a "$n" $f | cut -c1-330 | head -12; done
  echo "-- the story"; grep -a "^SAY\|^SAY" $f | cut -c1-200 | head -60
done
echo "whole story files with a temp name in a commit or stash:"; grep -al "lunafold-tmp" /tmp/q/* | wc -l
