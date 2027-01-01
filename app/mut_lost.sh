if [ "$RUNNER_OS" != Windows ]; then python3 mut_lost.py; exit 0; fi
go test -c -o mine.exe ./internal/sync
sed -i 's/slices.SortStableFunc(jobs, func(a, b \*dlJob) int { return again(a) - again(b) })//' internal/sync/apply.go
git diff --stat | tail -2
go test -c -o other.exe ./internal/sync
cd internal/sync
for b in mine other; do
  for i in 1 2 3 4; do ../../$b.exe -test.run 'TestLossTwoFoldersThatSwapTwice|TestLossTwoTextsThatSwapTwice' -test.count=6 > ../../$b.$i.txt 2>&1 & done
  wait
  echo "TWINS $b red: $(cat ../../$b.*.txt | grep -c -- '^    --- FAIL') ends: $(cat ../../$b.*.txt | grep -cE '^(PASS|FAIL)$')"
  cat ../../$b.*.txt | grep -E 'LOST|^    --- FAIL' | sort | uniq -c | head -20
done
exit 0
