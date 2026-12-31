# traced.sh <seed>...: named stories, each once, with what the engine decided at each path
cd "$(dirname "$0")/.." && python3 srpmut/trace.py && cd app/internal/sync || exit 1
go test -race -c -o /tmp/s.test . || exit 1
for s in "$@"; do
  LUNAFOLD_SYNC_TEST_LOG=1 LUNAFOLD_TEST_SEED=$s LUNAFOLD_TEST_SEEDS=1 /tmp/s.test -test.run '^TestStormSigned$' -test.timeout=5m > /tmp/o.txt 2>&1; echo "SEED $s: $?"
  grep -E 'XX|^ *(LOST|KEPT|MIX|SIDES|ROWS|WAITS|MOVES|HANGS):' /tmp/o.txt | sed -e 's/time=[^ ]* level=WARN msg=//' | cut -c1-420
done
