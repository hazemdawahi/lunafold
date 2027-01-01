cd app
say() { grep 'STORY\|TOTAL\|COST\|^ok\|^FAIL\|panic\|put away\|^ *--- FAIL\|KEPT\|CLAIMS\|LINE'; }
story() { WAITS_AGAIN=$3 WAITS_MINUTES=$1 WAITS_SEEDS=$2 go test -v -count=1 -timeout 15m -parallel 24 -run '^TestWaitsStory$' ./internal/sync > story.log 2>&1; grep 'STORY\|TOTAL\|^ok\|^FAIL\|panic' story.log | cut -c1-420 | tail -90; grep -A45 '^ *--- FAIL: TestWaitsStory/' story.log | cut -c1-500 | head -${4:-400}; }
near='^(TestTheSteps|TestWhatCameAfter|TestWhatAServerMade|TestAHiddenStep|TestStormHolds|TestStormSigned|TestAListThatIsCut|TestGitListed|TestAWait|TestMeetGitStory|TestOnePathChanges|TestWaitsInTheMiddle|TestTheLineBreaks)'
if [ "$(uname -s)" = Linux ]; then
  (cd .. && git apply -R zz_again.patch) || exit 9
  echo "=== without the repair: the cut"; go test -v -count=1 -timeout 9m -parallel 16 -run '^TestTheLineBreaksWhileAStepWaits$' ./internal/sync 2>&1 | say | cut -c1-260 | head -70
  echo "=== without the repair: 3563"; story 3 3563-3563 20 60
  (cd .. && git apply zz_again.patch) || exit 9
  echo "=== with it: the cut"; go test -v -count=1 -timeout 9m -parallel 16 -run '^TestTheLineBreaksWhileAStepWaits$' ./internal/sync 2>&1 | say | cut -c1-260 | head -40
  echo "=== with it: 3563"; story 3 3563-3563 20 60
  echo "=== the cost, now"; WAITS_COST=20000 go test -v -count=1 -timeout 12m -run '^TestWaitsCost$' ./internal/sync 2>&1 | say
  echo "=== the stories"; story 5 20001-29000 1 900
else
  echo "=== the stories on Windows"; story 6 401-4000 1 900
  echo "=== near tests"; go test -count=1 -timeout 9m -parallel 12 -run "$near" ./internal/sync 2>&1 | grep '^ok\|^FAIL\|--- FAIL\|_test.go' | cut -c1-300 | tail -60
fi
exit 0
