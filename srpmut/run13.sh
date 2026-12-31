# rows 2 and 3 of the first list taken out: which direct tests see it?
cd "$(dirname "$0")/.."; r=0
(cd app && go test -race -count=1 -run '^(TestKeptFilesThatCannotBeListed|TestTheLineOfWhatWasKeptWithTheClockAhead)$' -v ./internal/sync 2>&1 | grep -E '^(---|ok|FAIL)') || r=1
cp -R app/internal/sync /tmp/as-it-is
for row in row2 row3; do
  echo "=== WITHOUT $row"; python3 srpmut/m.py $row || r=1
  (cd app && go test -count=1 -timeout 10m -run '^(TestSignedPairs|TestTheHubHidesAWalForAWhile|TestANewComputerWithoutTheWal|TestTheHubShowsTheOldWal|TestAWalThatGoesIsKept|TestAWaitingDatabaseGoesOn|TestAForgedWalStopsNobody|TestOnlyTheDatabaseChanged)$' ./internal/sync 2>&1 | grep -E '^ *--- FAIL|^ok|^FAIL|got |want |^\S+\.go:' | cut -c1-200 | head -50)
  rm -rf app/internal/sync; cp -R /tmp/as-it-is app/internal/sync
done
exit $r
