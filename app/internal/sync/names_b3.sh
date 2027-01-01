#!/usr/bin/env bash
# The second play on a PC: names_b_two and the stories, with the tree as it is, or with names_b_repair.patch (REPAIR=1).
set -u
cd "$(dirname "$0")/../.." || exit 1     # app/
W=${RUNNER_TEMP:-/tmp}/names-b; W=${W//\\//}; mkdir -p "$W"
[ -z "${REPAIR:-}" ] || (cd .. && git apply --ignore-whitespace app/internal/sync/names_b_repair.patch) || exit 1
git diff --stat | tail -2
go test -c -o "$W/sync.test.exe" ./internal/sync || exit 1
cd internal/sync || exit 1
play() { # label, test, limit, parallel, env...
  label=$1; name=$2; limit=$3; par=$4; shift 4
  env "$@" "$W/sync.test.exe" -test.v -test.run "^($name)\$" -test.parallel "$par" -test.timeout "$limit" > "$W/$label.log" 2>&1; code=$?
  { echo "== $label: exit $code; $(grep -c '^ *--- PASS: [^/]*/' "$W/$label.log") green, $(grep -c '^ *--- FAIL: [^/]*/' "$W/$label.log") red, $(grep -c '^ *--- SKIP' "$W/$label.log") skipped; $(for k in STUCK WAITS SIDES LOST; do echo -n "$k $(grep -c "$k" "$W/$label.log"); "; done)"
    [ $code = 0 ] || { grep '^ *--- FAIL' "$W/$label.log" | head -60; grep -v '^=== \|^ *--- PASS\|^ok\|^PASS\|Beta asked' "$W/$label.log" | cut -c1-700 | head -${LINES_SHOWN:-260}; }; } > "$W/$label.said" 2>&1
}
run() { # label, filter with slashes, parallel
  "$W/sync.test.exe" -test.v -test.run "$2" -test.parallel "$3" -test.timeout 6m > "$W/$1.log" 2>&1; code=$?
  echo "== $1: exit $code; $(grep -c '^ *--- PASS: [^/]*/' "$W/$1.log") green, $(grep -c '^ *--- FAIL: [^/]*/' "$W/$1.log") red; $(for k in STUCK SIDES LOST; do echo -n "$k $(grep -c "$k" "$W/$1.log"); "; done)"
  [ $code = 0 ] || { grep '^ *--- FAIL' "$W/$1.log" | head -60; grep -v '^=== \|^ *--- PASS\|^ok\|^PASS' "$W/$1.log" | cut -c1-500 | head -150; }
}
run first '^TestNamesBFirstCopyWhileSomebodyRenames$' 1
run a-server '^TestNamesBCases$/^a_server$/././index=false/restart=true' 12
exit 0
