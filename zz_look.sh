# the stories that block, with the log lines that say why
[ "$1" = fold ] && { bash ./zz_fold.sh || exit 3; export TALE_FOLD=/mnt/fold/f; }
cd app && go test -c -o /tmp/t.test ./internal/sync || exit 1
cd internal/sync
one() { echo "== $1"; LUNAFOLD_SYNC_TEST_LOG=1 TALE_SEED=$1 TALE_SEEDS=1 TALE_SKIP=$2 TALE_SHORT=0 /tmp/t.test -test.run '^TestTaleOfFiles$' -test.v -test.timeout 3m > /tmp/o 2>&1
  grep -a "kept failing\|same conflict\|case conflict copy\|meets the same" /tmp/o | grep -v "FAILS\|healed" | cut -c1-700 | sed 's/"time":"[^"]*"//' | sort | uniq -c | sort -rn | head -12; grep -a "level=WARN\|level=ERROR" /tmp/o | sed 's/^time=[^ ]* //; s/20[0-9-]* [0-9]*)/T)/g' | cut -c1-400 | sort | uniq -c | sort -rn | head -14; grep -a -v "^=== \|^{\|^time=" /tmp/o | cut -c1-600 | head -${3:-90}; }
[ "$1" = fold ] && LUNAFOLD_SYNC_TEST_LOG=1 TMPDIR=/mnt/fold/f /tmp/t.test -test.run '^TestOneNameInOtherCapitals$' -test.v -test.timeout 4m > /tmp/h 2>&1
[ "$1" = fold ] && { grep -a "level=WARN\|level=ERROR\|^ .*_test.go\|--- " /tmp/h | sed 's/^time=[^ ]* //' | cut -c1-420 | uniq -c | grep -v 'sync round failed' | head -60; }
if [ "$1" = fold ]; then one 10070 0,1,2,3,4,5,6,7,8,9,10,12,13,14,15,16,17,18,19; one 10016; one 10040
else one 20596 1,3,4,14,16,17,18,19,20,21,22,23,24; one 20580 1,5,7,9,10,15,16,17,18,20,21,22,24,26; one 1285 0,1,4,6,7,8,9,11,12,13,14,16,17,18,20,21,22,23,25,28,29,31; fi
exit 0
