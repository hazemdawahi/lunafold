# one seed, $2 tries, $3 at a time, with a trace, until it was red once
cd "$(dirname "$0")/.." && python3 srpmut/trace.py && cd app/internal/sync || exit 1
go test -race -c -o /tmp/s.test . || exit 1
s=$1; mkdir -p /tmp/red
one() { i=$1; s=$2; [ -e /tmp/red/stop ] && exit 0
  LUNAFOLD_SYNC_TEST_LOG=1 LUNAFOLD_TEST_SEED=$s LUNAFOLD_TEST_SEEDS=1 /tmp/s.test -test.run '^TestStormSigned$' -test.timeout=5m > /tmp/red/$i 2>&1 && { rm /tmp/red/$i; echo ok; exit 0; }
  touch /tmp/red/stop; mv /tmp/red/$i /tmp/red/r$i; }
export -f one
seq "$2" | xargs -P "$3" -I{} bash -c "one {} $s" | sort | uniq -c
for f in /tmp/red/r*; do [ -e "$f" ] || continue; echo "SEED $s red: $f"
  grep -E 'XX|^ *(LOST|KEPT|MIX|SIDES|ROWS|WAITS|MOVES|HANGS):' "$f" | sed -e 's/time=[^ ]* level=WARN msg=//' | cut -c1-420; break; done
