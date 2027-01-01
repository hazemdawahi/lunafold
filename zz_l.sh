# $1: patch to take out (or none), $2: plays, $3: short
set -e
[ "$1" = none ] || git apply -R "$1"
cd app; go test -c -o "$RUNNER_TEMP/t" ./internal/sync; cd internal/sync
for s in 110283 111049 116156 116732; do
  for i in $(seq 1 "$2"); do
    ( LUNAFOLD_TALE_FROM=$s LUNAFOLD_TALE_SEEDS=1 LUNAFOLD_TALE_SHORT=$3 timeout 500 "$RUNNER_TEMP/t" -test.run '^TestTaleOfFiles$' -test.timeout 8m > "$RUNNER_TEMP/$s.$i" 2>&1 || true ) &
    [ $((i % 4)) = 0 ] && wait
  done; wait
  echo "RESULT $1 $s: LEAK in $(grep -l 'LEAK:' "$RUNNER_TEMP/$s".* | wc -l) of $2, red $(grep -l ENDTALE "$RUNNER_TEMP/$s".* | wc -l)"
  f=$(grep -l 'LEAK:' "$RUNNER_TEMP/$s".* | head -1 || true); [ -z "$f" ] || { echo "STORY $1 $s"; head -c 9000 "$f"; echo; echo ENDSTORY; }
done
