# seeds.sh <times> <seed>...: named stories, each so many times
cd "$(dirname "$0")/../app/internal/sync"
go test -race -c -o /tmp/s.test . || exit 1
n=$1; shift; all=0
for s in "$@"; do r=0; : > /tmp/a.txt
  for i in $(seq "$n"); do LUNAFOLD_TEST_SEED=$s LUNAFOLD_TEST_SEEDS=1 /tmp/s.test -test.run '^TestStormSigned$' -test.timeout=5m > /tmp/o.txt 2>&1 || { r=$((r+1)); cat /tmp/o.txt >> /tmp/a.txt; }; done
  echo "SEED $s: red $r of $n $(grep -oE '^ *(LOST|KEPT|MIX|SIDES|ROWS|WAITS|MOVES|HANGS):' /tmp/a.txt | tr -d ' ' | sort | uniq -c | tr '\n' ' ')"
  if [ "$r" != 0 ]; then all=1; grep -v '^===' /tmp/a.txt | cut -c1-300 | head -${LINES_EACH:-40}; fi
done
exit $all
