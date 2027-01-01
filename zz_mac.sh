# temporary: which test of the third part hangs on a Mac
cd app/internal/sync || exit 1
go test -c -o ./t.test . || exit 1
bad=0
watch() { # name limit pattern
  ./t.test -test.count=1 -test.timeout=10m -test.run "$3" -test.v > "$RUNNER_TEMP/$1.txt" 2>&1 < /dev/null &
  p=$!; i=0
  while ps -p $p -o stat= | grep -qv Z && [ $i -lt $2 ]; do sleep 1; i=$((i+1)); done
  if ps -p $p -o stat= | grep -qv Z; then
    bad=1; echo "STUCK $1 after $i s"; ps -o pid,ppid,stat,wchan,command -A | grep -E "t\.test|^ *[0-9]+ +$p " | grep -v grep | cut -c1-200
    grep -E '^ *(=== RUN|--- )' "$RUNNER_TEMP/$1.txt" | tail -4; tail -5 "$RUNNER_TEMP/$1.txt" | cut -c1-300
    kill -QUIT $p; sleep 3; grep -A14 -E '^goroutine .*(syscall|minutes|running)' "$RUNNER_TEMP/$1.txt" | head -120 | cut -c1-200
    ps -p $p -o stat= && { sample $p 2 2>/dev/null | head -60 | cut -c1-160; kill -9 $p; }
  else
    wait $p; s=$?; [ $s = 0 ] || { bad=1; grep -vE '^=== ' "$RUNNER_TEMP/$1.txt" | tail -20; }; echo "ended $s in $i s: $1 ($(grep -c '^--- PASS' "$RUNNER_TEMP/$1.txt") passed)"
  fi
}
for n in TestWhatTheHubDoesNotHaveIsKeptBeside TestGitKeptNames TestNothingTakesAKeptFolderBack TestACopyOfAKeptFolder TestTheFeedEndsWhileAFolderIsKept TestAFileLeavesAKeptFolder TestAWalkForBigFilesLeavesKeptFoldersOut TestSyncAKeptSessionDoesNotWaitForItsAgent TestIgnoredFilesStayInAFolderThatIsKept TestWhatWasSeenWithTheClockAhead TestAListThatCameWithTheClockAhead TestSignedGitWhatWasHiddenIsKept TestKeptFilesAreACopyAndTheFileStays TestAFileThatChangesWhileItIsKept TestKeptFilesFollowNoLink TestTheLineOfWhatWasKeptGoesWhenItWasRead TestADeleteWithAWrongClock TestAWalThatGoesIsKept TestTheStatusKnowsThatNobodyHasCounted ; do watch $n 90 "^$n\$"; done
watch all 400 '^(TestWhatTheHubDoesNotHaveIsKeptBeside|TestGitKeptNames|TestNothingTakesAKeptFolderBack|TestACopyOfAKeptFolder|TestTheFeedEndsWhileAFolderIsKept|TestAFileLeavesAKeptFolder|TestAWalkForBigFilesLeavesKeptFoldersOut|TestSyncAKeptSessionDoesNotWaitForItsAgent|TestIgnoredFilesStayInAFolderThatIsKept|TestWhatWasSeenWithTheClockAhead|TestAListThatCameWithTheClockAhead|TestSignedGitWhatWasHiddenIsKept|TestKeptFilesAreACopyAndTheFileStays|TestAFileThatChangesWhileItIsKept|TestKeptFilesFollowNoLink|TestTheLineOfWhatWasKeptGoesWhenItWasRead|TestADeleteWithAWrongClock|TestAWalThatGoesIsKept|TestTheStatusKnowsThatNobodyHasCounted)$'
rm -f t.test; exit $bad
