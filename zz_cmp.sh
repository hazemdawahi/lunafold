# $1: the patch to take out (none, net, f3, all)
[ "$1" = none ] || git apply -R zz_$1.patch || exit 1
cd app/internal/sync && go test -c -o /tmp/t.test . || exit 1
echo "== tales, without: $1"
TALE_SEED=50001 TALE_TIME=6m TALE_RED=90 TALE_SHORT=0 /tmp/t.test -test.run '^TestTaleOfFiles$' -test.v -test.timeout 15m 2>&1 | grep -v "^=== \|^{\|--- PASS" | cut -c1-500
log() { LUNAFOLD_SYNC_TEST_LOG=1 TALE_SEED=$1 TALE_SEEDS=1 TALE_SKIP=$2 TALE_SHORT=0 /tmp/t.test -test.run '^TestTaleOfFiles$' -test.v -test.timeout 3m > /tmp/o 2>&1
  echo "== log of $3 in $1, without: $4"; grep -a "WAITS\|SIDES" /tmp/o | head -4; grep -a "^time" /tmp/o | grep "device=$3" | sed 's/^time=[^ ]* //; s/namespace=[^ ]* //; s/device=[^ ]* //' | cut -c1-260 | tail -${5:-60}; }
log 30164 0,2,4,5,6,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22 Bob $1
log 50066 0,2,3,4,5,6,7,8,9,10,11,12,14,15,18,19 Ada $1
exit 0
