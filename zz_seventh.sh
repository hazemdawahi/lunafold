cd app
rows() { go test -v -count=1 -timeout 9m -parallel 16 -run "$1" ./internal/sync 2>&1 | tr -d '\000' | grep -a '^ *--- FAIL\|^ok\|^FAIL\|says "' | sed 's/ ([0-9.]*s)//' | cut -c1-200 | sort | uniq -c | sort -rn | head -${2:-50}; }
story() { rm -f story.log; WAITS_AGAIN=$2 WAITS_MINUTES=$3 WAITS_SEEDS=$1 go test -v -count=1 -timeout 12m -parallel 24 -run '^TestWaitsStory$' ./internal/sync > story.log 2>&1; grep -a 'STORY\|TOTAL.*RED\|TOTAL.*stories\|^ok\|^FAIL\|panic' story.log | cut -c1-330 | sort | uniq -c | head -14; }
echo "=== as the tree is, and 63: both tests"; (cd .. && git apply -R zz_asked.patch && git apply -R zz_again.patch) || exit 9; rows '^TestTheLineBreaks' 70
echo "=== with both: both tests"; (cd .. && git apply zz_again.patch && git apply zz_asked.patch) || exit 9; rows '^TestTheLineBreaks'
echo "=== 33909, with both"; story 33909-33909 40 4
echo "=== the near tests"; go test -count=1 -timeout 9m -parallel 24 -run '^(TestTheSteps|TestWhatCameAfter|TestWhatAServerMade|TestAHiddenStep|TestStormHolds|TestStormSigned|TestAListThatIsCut|TestGitListed|TestAWait|TestMeetGitStory|TestOnePathChanges|TestSigned|TestHidden|TestDB|TestOpenDB|TestPair|TestStorm$|TestStand|TestFull|TestRoom|TestDefer|TestRetry|TestWaits)' ./internal/sync 2>&1 | grep -a '^ok\|^FAIL\|--- FAIL' | cut -c1-300 | tail -40
echo "=== stories"; story 34001-38000 1 4
exit 0
