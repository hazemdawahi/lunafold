#!/usr/bin/env bash
# Plays the stories of names_a_sync_test.go on a disk that takes two spellings for one name, with a second disk that keeps them apart.
# A Mac: its own disk, and an image for the other one. Linux: a small ext4 disk with casefold, and its own disk for the other one.
set -u
cd "$(dirname "$0")/../.." || exit 1     # app/
W=${RUNNER_TEMP:-/tmp}/names-a; mkdir -p "$W"
go test -c -o "$W/sync.test" ./internal/sync || exit 1
case "$(uname)" in
Darwin)
  hdiutil create -quiet -size 900m -type SPARSE -fs "Case-sensitive APFS" -volname LFAPART "$W/apart" && mkdir -p "$W/on" &&
    hdiutil attach -quiet -nobrowse -noautoopen -mountpoint "$W/on" "$W/apart.sparseimage" && export NAMES_A_APART="$W/on" ;;
Linux)
  truncate -s 3G "$W/fold.img" && mkfs.ext4 -q -O casefold -E encoding=utf8 "$W/fold.img" && sudo mkdir -p /mnt/fold && sudo mount -o loop "$W/fold.img" /mnt/fold &&
    sudo mkdir /mnt/fold/t && sudo chattr +F /mnt/fold/t && sudo chown "$(id -u)" /mnt/fold/t || exit 1
  export TMPDIR=/mnt/fold/t GOTMPDIR=/mnt/fold/t; mkdir -p "$W/on"; export NAMES_A_APART="$W/on"
  touch /mnt/fold/t/a; [ -e /mnt/fold/t/A ] || exit 1; rm /mnt/fold/t/a ;;
esac
echo "apart: ${NAMES_A_APART:-none}"; df -k "${TMPDIR:-/tmp}" "${NAMES_A_APART:-/tmp}" | tail -2
cd internal/sync || exit 1
play() { # name, limit, env..., -- test
  name=$1; limit=$2; shift 2
  env "$@" "$W/sync.test" -test.v=$([ "$name" = TestNamesADirect ] && echo true || echo false) -test.run "^$name\$" -test.parallel 12 -test.timeout "$limit" > "$W/$name.log" 2>&1; code=$?
  echo "== $name $*: exit $code; $(grep -c '^    --- PASS\|^    --- FAIL' "$W/$name.log") stories shown, $(grep -c -- '^    --- FAIL' "$W/$name.log") red"
  for k in STUCK WAITS ENDLESS SIDES GIT WARN LOST; do echo "   $k: $(grep -c "$k" "$W/$name.log")"; done
  [ $code = 0 ] || { grep -- '--- FAIL' "$W/$name.log" | head -80; grep -v '^ok\|^PASS' "$W/$name.log" | cut -c1-900 | head -${LINES_SHOWN:-1500}; }
}
play TestNamesADirect 6m
grep "SAYS\|--- " "$W/TestNamesADirect.log" | cut -c1-700
play TestNamesA 14m NAMES_A_FROM=${NAMES_A_FROM:-1} NAMES_A_SEEDS=${NAMES_A_SEEDS:-300}
[ -n "${ONLY_A:-}" ] || { play TestCapitalsInAnyOrder 12m LUNAFOLD_TEST_SEED=${OLD_FROM:-7700001} LUNAFOLD_TEST_SEEDS=${OLD_SEEDS:-300}
LINES_SHOWN=300 play TestStormCapitals 12m LUNAFOLD_SYNC_STORM_FROM=${OLD_FROM:-7700001} LUNAFOLD_SYNC_STORM_SEEDS=${STORM_SEEDS:-40}; }
exit 0
