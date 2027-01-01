# 50455 and 51300, twelve times each: on my tree, without all of it, without the net, without the edit's repair, without the rule files'
build() { [ "$1" = none ] || git apply -R zz_$1.patch || exit 1; (cd app/internal/sync && go test -c -o /tmp/$1.test .) || exit 1; [ "$1" = none ] || git apply zz_$1.patch; }
for w in $*; do build $w; done
cd app/internal/sync
for w in $*; do for s in 50455 51300 50080 50390; do n=0; r=0
  while [ $n -lt 12 ]; do n=$((n+1)); LUNAFOLD_TALE_FROM=$s LUNAFOLD_TALE_SEEDS=1 LUNAFOLD_TALE_SHORT=0 /tmp/$w.test -test.run '^TestTaleOfFiles$' -test.v -test.timeout 3m > /tmp/o 2>&1
    if grep -q "has no .*\", which the hub has\|has \".*which the hub has not" /tmp/o; then r=$((r+1)); [ $r = 1 ] && grep "SIDES" /tmp/o | cut -c1-140 | sed "s/^/   $w $s /"; fi; done
  echo "RESULT without $w: $s red $r of $n"; done; done
exit 0
