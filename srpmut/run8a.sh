cd "$(dirname "$0")/.."; r=0
T='TestSignedPairs|TestAServerLeavesAndAProjectIsPrivate|TestAProjectSyncsAgainAndTheOtherHearsItLate|TestKept.*|TestTheLine.*|TestAComputerSignsAgain.*|TestNobodyTook.*|TestWhatNobody.*|TestWho.*|TestTheDays.*|TestDays.*|TestWhatWasSeen.*|TestAWrongClock.*|TestAFileIsSentToAHubThatWentBack|TestAFileThatWaited.*|TestAFolderSyncsAgain.*|TestSignedAgain.*|TestTakenOver.*'
(cd app && go test -race -count=1 -timeout 15m -run "^($T)\$" ./internal/sync) || r=1
cp -R app/internal/sync /tmp/sync-as-it-is
for what in "without4.sh walk" "without4.sh opened" "without3.sh"; do
  echo "=== WITHOUT: $what"; bash srpmut/$what
  (cd app && go test -count=1 -timeout 10m -run "^($T)\$" ./internal/sync 2>&1 | cut -c1-400 | grep -vE '^(time=|=== )' | head -60)
  rm -rf app/internal/sync; cp -R /tmp/sync-as-it-is app/internal/sync
done
exit $r
