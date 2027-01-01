# with the two small repairs
patch -p1 < repair.patch || exit 2
bash ./fold.sh || exit 3
cd app && go test -c -o /tmp/t.test ./internal/sync || exit 1
cd internal/sync
echo "== hand, folding disk"; TMPDIR=/mnt/fold/f /tmp/t.test -test.run '^TestTaleHand' -test.v -test.timeout 5m 2>&1 | grep -v "^=== \|^{" | cut -c1-900
echo "== hand, plain disk"; /tmp/t.test -test.run '^TestTaleHand' -test.v -test.timeout 5m 2>&1 | grep -v "^=== \|^{" | grep "^ *---\|BLOCKED\|went up" | cut -c1-300
echo "== the tests that stand"; /tmp/t.test -test.run 'Left|Ignored|Fold|TwoNames|TwoBranches|Capital|Case|Rule|Conflict|Retr|Renam|Moved' -test.timeout 8m 2>&1 | grep "^ *--- FAIL\|^ok\|^FAIL\|^PASS\|panic" | head -40
echo "== replay"; TALE_SEED=1285 TALE_SEEDS=1 TALE_SKIP=0,1,4,6,7,8,9,11,12,13,14,16,17,18,20,21,22,23,25,28,29,31 TALE_SHORT=0 /tmp/t.test -test.run '^TestTaleOfFiles$' -test.v 2>&1 | grep "TALES" | cut -c1-500
echo "== tales, folding disk"; TALE_FOLD=/mnt/fold/f TALE_SEED=10001 TALE_TIME=4m TALE_RED=90 TALE_SHORT=3 /tmp/t.test -test.run '^TestTaleOfFiles$' -test.v -test.timeout 15m 2>&1 | grep -v "^=== \|^{"
echo "== tales, plain disk"; TALE_SEED=40001 TALE_TIME=3m TALE_RED=90 TALE_SHORT=3 /tmp/t.test -test.run '^TestTaleOfFiles$' -test.v -test.timeout 15m 2>&1 | grep -v "^=== \|^{"
exit 0
