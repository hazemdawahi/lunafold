# the log of an edit beside other capitals (Linux), then new stories on each system
cd app/internal/sync
go test -c -o /tmp/with.test . || exit 1
from=50001; [ "$RUNNER_OS" = macOS ] && from=60001; [ "$RUNNER_OS" = Windows ] && from=70001
if [ "$RUNNER_OS" = Linux ]; then
  git apply -R ../../../zz_f3.patch && go test -c -o /tmp/without.test . && git apply ../../../zz_f3.patch
  LUNAFOLD_SYNC_TEST_LOG=1 TALE_SEED=30164 TALE_SEEDS=1 TALE_SKIP=0,2,4,5,6,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22 TALE_SHORT=0 /tmp/without.test -test.run '^TestTaleOfFiles$' -test.v -test.timeout 3m > /tmp/o 2>&1
  echo "== log of Bob"; grep -a "^time" /tmp/o | grep "device=Bob" | sed 's/^time=[^ ]* //; s/namespace=[^ ]* //; s/device=Bob //' | cut -c1-240 | head -70
fi
echo "== tales $RUNNER_OS from $from"
TALE_SEED=$from TALE_TIME=6m TALE_RED=90 TALE_SHORT=3 /tmp/with.test -test.run '^TestTaleOfFiles$' -test.v -test.timeout 15m 2>&1 | grep -v "^=== \|^{\|--- PASS" | cut -c1-700
exit 0
