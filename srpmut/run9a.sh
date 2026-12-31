cd "$(dirname "$0")/.."; r=0
T='TestSignedPairs|TestA.*Wal.*|TestAPair.*|TestTwoComputersSign.*|TestTheHub.*|TestOnlyTheDatabase.*|TestKilledBetween.*|TestA409.*|TestADatabase.*|TestAWaiting.*|TestAServerLeavesAndAProjectIsPrivate|TestAComputerSignsAgain.*|TestAFileIsSentToAHubThatWentBack|TestAFileThatWaited.*|TestARowBeside.*|TestSignedAgain.*|TestTakenOver.*|TestTheLastRecord.*|TestTheFirst.*|TestAPermission.*|TestANewComputer.*|TestAForged.*|TestAPair.*|TestAHub.*|TestTwo.*|TestAStop.*|TestNoRoom.*|TestALate.*|TestAHalf.*|TestABroken.*|TestAClock.*|TestAClosed.*|TestADeleted.*|TestAServer.*'
(cd app && go vet ./internal/sync && go test -race -count=1 -timeout 20m -run "^($T)\$" ./internal/sync 2>&1 | grep -vE '^(time=|=== )' | cut -c1-500 | tail -80; exit ${PIPESTATUS[0]}) || r=1
cp -R app/internal/sync /tmp/sync-as-it-is
for what in last wal; do
  echo "=== WITHOUT: $what"; bash srpmut/without5.sh $what
  (cd app && go test -count=1 -timeout 10m -run '^(TestSignedPairs|TestTheHubForgot.*)$' ./internal/sync 2>&1 | cut -c1-400 | grep -vE '^(time=|=== )' | head -40)
  rm -rf app/internal/sync; cp -R /tmp/sync-as-it-is app/internal/sync
done
exit $r
