set +e
cd app/internal/sync && git apply ../../zz_trace.patch 2>/dev/null || (cd ../../.. && git apply app/zz_trace.patch) || exit 9
run() { go test -race -count=$1 -v -run '^(TestAPairComesBetweenTwoTries|TestScanRemoves.*)$' . > /tmp/$2.txt 2>&1; echo "$2 exit $?"; grep -a "^ *--- \(PASS\|FAIL\)" /tmp/$2.txt | sed 's/ (.*//' | sort | uniq -c; }
run 3 base
grep -a "STUCK\|LOST\|still there\|did not come\|: db \|hub: \|TR dev_alpha" /tmp/base.txt | cut -c1-420 | head -40
