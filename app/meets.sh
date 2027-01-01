#!/bin/bash
go test -c -o /tmp/s.test ./internal/sync || exit 2
cd internal/sync
T="TRY_M1=1 TRY_M2=1 TRY_M4=1"
case $1 in
directed)
  for w in A=1 "$T"; do
    echo "=== WITH $w"
    for i in 1 2 3; do env $w /tmp/s.test -test.v -test.run '^TestMeet(AResultAnd|ACommandAndTheLast|AnOldLaptop|AFullDisk)' > /tmp/d.log 2>&1; grep -a -E -- '--- FAIL' /tmp/d.log; [ $i = 1 ] && grep -a -v 'level=' /tmp/d.log | grep -a -E 'LastCommit|OldLaptop|FullDisk|AResult|_test.go' | cut -c1-420 | grep -a -v '^=== RUN' | head -260; done
  done;;
loop)
  shift; end=$((SECONDS + 260)); s=$1; n=0
  while [ $SECONDS -lt $end ]; do
    n=$((n+1))
    if ! env $T OLD=$4 TRACE="$2" LUNAFOLD_TEST_SEED=$s LUNAFOLD_TEST_SEEDS=1 MEETS=$3 /tmp/s.test -test.v -test.run '^TestMeets$' > /tmp/l.log 2>&1; then
      echo "=== RED $s after $n"; grep -a -v 'level=' /tmp/l.log | cut -c1-700 | head -500; echo "=== END RED"; exit 0
    fi
  done
  echo "=== $s: $n times green"; grep -a -v 'level=' /tmp/l.log | cut -c1-500 | head -80;;
esac
