set +e
git apply app/zz_fix.patch || exit 9
cd app/internal/sync && go test -race -count=20 -v -run '^(TestAPairComesBetweenTwoTries|TestScanRemoves.*)$' . > /tmp/fix.txt 2>&1; a=$?; echo "fix exit $a"; grep -a "^ *--- \(PASS\|FAIL\)" /tmp/fix.txt | sed 's/ (.*//' | sort | uniq -c
grep -a "STUCK\|LOST\|still there\|did not come\|: db \|hub: " /tmp/fix.txt | cut -c1-420 | sort | uniq -c | sort -rn | head -12
exit $a
