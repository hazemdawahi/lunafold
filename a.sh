# as the tree is: the causes, and the disk that folds
bash ./fold.sh || exit 3
cd app && go test -c -o /tmp/t.test ./internal/sync || exit 1
cd internal/sync
echo "== hand, folding disk"; TMPDIR=/mnt/fold/f /tmp/t.test -test.run '^TestTaleHand' -test.v -test.timeout 5m 2>&1 | grep -v "^=== \|^{" | cut -c1-900
echo "== hand, plain disk"; /tmp/t.test -test.run '^TestTaleHand' -test.v -test.timeout 5m 2>&1 | grep -v "^=== \|^{" | cut -c1-700
echo "== replays, folding disk"
one() { TALE_SEED=$1 TALE_SEEDS=1 TALE_SKIP=$2 TALE_SHORT=0 /tmp/t.test -test.run '^TestTaleOfFiles$' -test.v -test.timeout 3m 2>&1 | grep -v "^=== \|^{" | cut -c1-900; }
export TALE_FOLD=/mnt/fold/f
one 10070 0,1,2,3,4,5,6,7,8,9,10,12,13,14,15,16,17,18,19; one 10016; one 10040
unset TALE_FOLD
echo "== replays, plain disk"
one 20596 1,3,4,14,16,17,18,19,20,21,22,23,24; one 20580 1,5,7,9,10,15,16,17,18,20,21,22,24,26; one 1285 0,1,4,6,7,8,9,11,12,13,14,16,17,18,20,21,22,23,25,28,29,31
echo "== tales, plain disk"; TALE_SEED=30001 TALE_TIME=5m TALE_RED=90 TALE_SHORT=3 /tmp/t.test -test.run '^TestTaleOfFiles$' -test.v -test.timeout 15m 2>&1 | grep -v "^=== \|^{"
exit 0
