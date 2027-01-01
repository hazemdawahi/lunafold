set +e
cp app/zz_story/meet_git_story_test.go.txt app/internal/sync/meet_git_story_test.go; cp app/zz_story/meet_git_directed_test.go.txt app/internal/sync/meet_git_directed_test.go
cd app/internal/sync && go test -c -o /tmp/s.test . || exit 1
mkdir /tmp/q; export STORY_SEEDS=375-375 STORY_SAY=1
seq 60 | timeout 1000 xargs -P 4 -n 1 bash -c 'timeout 200 /tmp/s.test -test.run "^TestMeetGitStory\$" -test.v > /tmp/q/$0.txt 2>&1; rc=$?; echo "rc $rc" >> /tmp/q/$0.txt; [ $rc = 0 ] || mv /tmp/q/$0.txt /tmp/q/$0.red'
echo "STORY 375: red $(ls /tmp/q | grep -c red) of $(ls /tmp/q | wc -l), with a temp file at the end $(grep -al 'DIFFER.*lunafold-tmp' /tmp/q/*.red | wc -l)"
for f in $(grep -aL 'DIFFER.*lunafold-tmp' /tmp/q/*.red | head -3); do echo "== $f"; grep -a -v "^===" $f | cut -c1-500 | tail -45; done
