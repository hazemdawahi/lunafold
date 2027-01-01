#!/usr/bin/env bash
set -u
cd "$(dirname "$0")/../.." || exit 1     # app/
W=${RUNNER_TEMP:-/tmp}/names-b; W=${W//\\//}; mkdir -p "$W"
go test -c -o "$W/sync.test.exe" ./internal/sync || exit 1
cd internal/sync || exit 1
play() { # label, limit, parallel, modes, first seed, seeds
  env NAMES_B_MODES=$4 LUNAFOLD_TEST_SEED=$5 LUNAFOLD_TEST_SEEDS=$6 "$W/sync.test.exe" -test.v -test.run "^TestNamesBLyingHub\$" -test.parallel "$3" -test.timeout "$2" > "$W/$1.log" 2>&1; code=$?
  { echo "== $1 ($4, $5 and $6 on): exit $code; $(grep -c '^ *--- PASS: [^/]*/' "$W/$1.log") green, $(grep -c '^ *--- FAIL: [^/]*/' "$W/$1.log") red; $(for k in STUCK WAITS SIDES LOST; do echo -n "$k $(grep -c "$k" "$W/$1.log"); "; done) $(grep -ho 's[0-9]*e ([0-9.]*s)' "$W/$1.log" | sed 's/.*(//;s/s)//' | awk '{s+=$1} END{if(NR) printf "%.1f s each", s/NR}')"
    [ $code = 0 ] || { grep '^ *--- FAIL' "$W/$1.log" | head -60; grep -v '^=== \|^ *--- PASS\|^ok\|^PASS\|Beta asked' "$W/$1.log" | cut -c1-700 | head -260; }; } > "$W/$1.said" 2>&1
}
( play lies 9m 4 l 21001 60; play back 8m 4 lb 22001 40; play leaves 8m 4 lm 23001 40 ) &
( play held 11m 4 lh 25001 60; play heldhonest 8m 4 h 26001 40 ) &
( play killed 11m 1 lk 24001 40; play heldkilled 11m 1 lhk 27001 30 ) &
wait
cat "$W"/*.said
exit 0
