# the last look: $1 = seeds (1,500 new ones from $2), twice (the seeds only red with mine), base (the red stories on the tree as it was)
cd app/internal/sync
run() { /tmp/t.test -test.run "$1" -test.v -test.timeout 20m 2>&1 | grep -v "^=== \|^{\|--- PASS" | cut -c1-400; }
[ "$1" = base ] && { git apply -R ../../../zz_f3.patch || exit 1; }
go test -c -o /tmp/t.test . || exit 1
case $1 in
seeds) LUNAFOLD_TALE_FROM=$2 LUNAFOLD_TALE_SEEDS=750 LUNAFOLD_TALE_RED=90 LUNAFOLD_TALE_SHORT=0 run '^TestTaleOfFiles$';;
held) run '^TestIgnoredFilesStayWhenTheirRulesGoLater$'; sed -i 's,return it.tries > 0 ||,return,' used.go; go test -c -o /tmp/t.test . ; echo '== without tries'; run '^TestIgnoredFilesStayWhenTheirRulesGoLater$';;
base) echo "== without the repair of an edit beside other capitals"; for i in 1 2 3; do run '^TestTalesThatWereRed$' | grep "seed \|^FAIL\|^PASS"; done
  git apply ../../../zz_f3.patch; go test -c -o /tmp/t.test .; echo "== with it"; for i in 1 2 3 4 5; do run '^TestTalesThatWereRed$' | grep "seed \|^FAIL\|^PASS"; done
  for s in 50455 51300; do for i in 1 2 3 4; do echo "== $s"; LUNAFOLD_TALE_FROM=$s LUNAFOLD_TALE_SEEDS=1 LUNAFOLD_TALE_SHORT=0 run '^TestTaleOfFiles$' | grep "WAITS\|SIDES\|DIRS"; done; done;;
esac
exit 0
