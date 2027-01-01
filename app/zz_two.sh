set +e
S=app/internal/sync
git apply -R --whitespace=nowarn app/zz_back.patch || exit 3
(cd $S && go test -c -o ../../../old.exe .) || exit 4
for n in 1 2 3; do
  (cd $S && ../../../old.exe -test.v -test.timeout 5m -test.run '^TestTwoNewFilesInOnePlace$') > old.log 2>&1
  echo "######## old $n exit $?: failed $(grep -a -c -- '    --- FAIL' old.log) passed $(grep -a -c -- '    --- PASS' old.log)"
  grep -a -E '_test.go:[0-9]+: |LOST' old.log | cut -c1-200 | sort | uniq -c | head -8
done
exit 0
