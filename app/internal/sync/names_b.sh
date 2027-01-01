#!/usr/bin/env bash
# Plays names_b_*_test.go on a disk that takes two spellings for one name: a PC's own, or on Linux a small ext4 disk with casefold.
set -u
cd "$(dirname "$0")/../.." || exit 1     # app/
W=${RUNNER_TEMP:-/tmp}/names-b; W=${W//\\//}; mkdir -p "$W"
go test -c -o "$W/sync.test.exe" ./internal/sync || exit 1
if [ "$(uname)" = Linux ]; then
  truncate -s 4G "$W/fold.img" && mkfs.ext4 -q -O casefold -E encoding=utf8 "$W/fold.img" && sudo mkdir -p /mnt/fold && sudo mount -o loop "$W/fold.img" /mnt/fold &&
    sudo mkdir /mnt/fold/t && sudo chattr +F /mnt/fold/t && sudo chown "$(id -u)" /mnt/fold/t || exit 1
  export TMPDIR=/mnt/fold/t GOTMPDIR=/mnt/fold/t
fi
cd internal/sync || exit 1
play() { # label, test, limit, parallel, env...
  label=$1; name=$2; limit=$3; par=$4; shift 4
  env "$@" "$W/sync.test.exe" -test.v -test.run "^($name)\$" -test.parallel "$par" -test.timeout "$limit" > "$W/$label.log" 2>&1; code=$?
  { echo "== $label: exit $code; $(grep -c '^ *--- PASS: [^/]*/' "$W/$label.log") green, $(grep -c '^ *--- FAIL: [^/]*/' "$W/$label.log") red, $(grep -c '^ *--- SKIP' "$W/$label.log") skipped; $(for k in STUCK WAITS SIDES LOST; do echo -n "$k $(grep -c "$k" "$W/$label.log"); "; done)"
    grep 'STATUS' "$W/$label.log" | grep -v "Beta asked" | cut -c1-400
    [ $code = 0 ] || { grep '^ *--- FAIL' "$W/$label.log" | head -60; grep -v '^=== \|^ *--- PASS\|^ok\|^PASS' "$W/$label.log" | cut -c1-600 | head -${LINES_SHOWN:-450}; }; } > "$W/$label.said" 2>&1
}
if [ "$(uname)" = Linux ]; then
  ( play cases "TestNamesBCases|TestNamesBStaysAndThenNewer" 12m 6; play back TestNamesBLyingHub 8m 4 NAMES_B_MODES=lb LUNAFOLD_TEST_SEED=2001 LUNAFOLD_TEST_SEEDS=${SEEDS:-80} ) &
  ( play honest TestNamesBLyingHub 8m 4 NAMES_B_MODES=- LUNAFOLD_TEST_SEED=4001 LUNAFOLD_TEST_SEEDS=${SEEDS:-80}
    play lies TestNamesBLyingHub 10m 4 NAMES_B_MODES=l LUNAFOLD_TEST_SEED=1 LUNAFOLD_TEST_SEEDS=${MORE:-160}
    play leaves TestNamesBLyingHub 8m 4 NAMES_B_MODES=lm LUNAFOLD_TEST_SEED=3001 LUNAFOLD_TEST_SEEDS=${SEEDS:-80} ) &
  ( play killed TestNamesBLyingHub 15m 1 NAMES_B_MODES=lk LUNAFOLD_TEST_SEED=1001 LUNAFOLD_TEST_SEEDS=${SEEDS:-80} ) &
  wait
else
  play pc "TestNamesBLooksAtWhatIsReplaced|TestNamesBNoDeleteOfWhatIsThere" 8m 1
  ( play stays TestNamesBStaysAndThenNewer 5m 4; play held TestNamesBLyingHub 10m 4 NAMES_B_MODES=lh LUNAFOLD_TEST_SEED=5001 LUNAFOLD_TEST_SEEDS=${SEEDS:-80} ) &
  ( play heldhonest TestNamesBLyingHub 8m 3 NAMES_B_MODES=h LUNAFOLD_TEST_SEED=6001 LUNAFOLD_TEST_SEEDS=${SEEDS:-80}
    play heldkilled TestNamesBLyingHub 10m 1 NAMES_B_MODES=lhk LUNAFOLD_TEST_SEED=7001 LUNAFOLD_TEST_SEEDS=40 ) &
  wait
fi
for f in "$W"/*.said; do cat "$f"; done
exit 0
