#!/usr/bin/env bash
# What a .gitignore leaves out while a server gives its folder other capitals: as it is, then with names_d_repaired_apply.txt.
set -u
cd "$(dirname "$0")" || exit 1
for with in as-is repaired; do
  [ $with = repaired ] && cp names_d_repaired_apply.txt apply.go
  echo "##### $with"
  go test -count=1 -v -run '^TestNamesDWhatARuleLeavesOut$' . 2>&1 | grep -a -- 'LEAK\|LOST\|STATE\|---\|^ok\|^FAIL' | cut -c1-500
done
[ -z "${TEAM:-}" ] || go test -count=1 -run 'Rule|Ignored|TestFold|Capitals|TestCase' . 2>&1 | tail -40 | cut -c1-300
exit 0
