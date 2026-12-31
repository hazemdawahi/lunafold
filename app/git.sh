#!/bin/bash
go test -c -o /tmp/s.test ./internal/sync || exit 2
cd internal/sync
for s in 3008000 3030002; do
  for count in "" 1; do
    red=0
    for i in $(seq 15); do COUNT_AMEND=$count LUNAFOLD_GIT_TEST_SEEDS=$s-$s /tmp/s.test -test.run '^TestGitAnyOrderLosesNoCommit$' > /tmp/g.log 2>&1 || { red=$((red+1)); [ $red = 1 ] && grep -v '^ *---' /tmp/g.log | cut -c1-220 | head -40; }; done
    echo "SEED $s COUNT_AMEND='$count': $red of 15 red"
  done
done
end=$((SECONDS + 300)); s=3100000; n=0
while [ $SECONDS -lt $end ]; do
  n=$((n+1)); COUNT_AMEND=1 LUNAFOLD_GIT_TEST_SEEDS=$s-$((s+7)) /tmp/s.test -test.run '^TestGitAnyOrderLosesNoCommit$' > /tmp/g.log 2>&1 || grep -E ' lost |not whole|differ|does not catch' /tmp/g.log | cut -c1-200 | sed "s/^/$s /"
  s=$((s+8))
done
echo "SUM $n times 8 seeds from 3100000"
exit 1
