# seeds of an edit beside other capitals, without and with the repair
cd app/internal/sync
one() { echo "== $1 $3"; LUNAFOLD_SYNC_TEST_LOG=1 TALE_SEED=$1 TALE_SEEDS=1 TALE_SKIP=$2 TALE_SHORT=0 $3 -test.run '^TestTaleOfFiles$' -test.v -test.timeout 3m > /tmp/o 2>&1
  grep -a -v "^=== \|^{\|^time=\|--- PASS" /tmp/o | cut -c1-500 | head -12; grep -a "$4" /tmp/o | grep "^time" | sed 's/^time=[^ ]* //; s/namespace=[^ ]* //' | cut -c1-260 | head -${5:-40}; }
all() { one 30164 0,2,4,5,6,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22 $1 'src/[bB].txt'; one 20580 1,5,7,9,10,15,16,17,18,20,21,22,24,26 $1 'lib/[xX].log'; }
go test -c -o /tmp/with.test . || exit 1; git apply -R ../../../zz_f3.patch || exit 1; go test -c -o /tmp/without.test . || exit 1
all /tmp/without.test; all /tmp/with.test
/tmp/without.test -test.run '^TestAnEditOfAFileThatGets' 2>&1 | grep -v "^{\|^time" | head -40
exit 0
