cd app
story() { rm -f story.log; WAITS_AGAIN=$2 WAITS_MINUTES=6 WAITS_SEEDS=$1 go test -v -count=1 -timeout 12m -parallel ${3:-24} -run '^TestWaitsStory$' ./internal/sync > story.log 2>&1; grep -a 'STORY\|TOTAL.*RED\|TOTAL.*stories\|^ok\|^FAIL\|panic\|no time' story.log | cut -c1-330 | sort | uniq -c | head -12; }
first() { awk '/^ *(meet_git|waits_story|harness|signed|standstill)[a-z_]*_test.go:[0-9]+: /{n++} n>=1 && n<=3' story.log | tr -d '\000' | cut -c1-900 | head -${1:-90}; }
if [ "$(uname -s)" = Linux ]; then
  echo "=== 33909, with 63 and again"; story 33909-33909 40; first 80
  (cd .. && git apply zz_unread.patch) && { echo "=== 33909, with unread too"; story 33909-33909 40; first 40; }
  (cd .. && git apply -R zz_unread.patch && git apply -R zz_again.patch) || exit 9
  echo "=== 33909, with 63 alone"; story 33909-33909 40; first 20
  echo "=== the cut, with 63 alone"; go test -v -count=1 -timeout 9m -parallel 16 -run '^TestTheLineBreaksWhileAStepWaits$' ./internal/sync 2>&1 | grep -a '^ *--- FAIL\|^ok\|^FAIL\|says "' | tr -d '\000' | cut -c1-230 | head -60
  echo "=== the middle"; (cd .. && git apply zz_again.patch); go test -count=1 -timeout 9m -parallel 24 -run '^TestWaitsInTheMiddleOfAPull$' ./internal/sync 2>&1 | grep -a '^ *--- FAIL\|^ok\|^FAIL\|says "' | tr -d '\000' | cut -c1-230 | head -20
else
  for s in 3953 3902 3923; do echo "=== $s"; story $s-$s 2 3; first 70; done
fi
exit 0
