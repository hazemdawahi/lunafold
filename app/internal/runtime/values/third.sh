# What third_test.go shows. Ends with 0: the answers are in its words.
cd "$(dirname "$0")" || exit 1
win=; case "$(uname -s)" in MINGW*|MSYS*) win=1;; esac
echo "== the named ones"
THIRD_COST=1 go test -count=1 -timeout 15m -v -run 'TestThird(AHub|Twins|Private|Without|Syncs|Cost)' . 2>&1 | grep -v '^time=\|^=== ' | cut -c1-900 | head -150
echo "== stories"
THIRD_SEEDS=${win:+80} ; THIRD_SEEDS=${THIRD_SEEDS:-400}; export THIRD_SEEDS
go test -count=1 -timeout 14m -run 'TestThirdStories' . > stories.txt 2>&1; echo "exit $?"
grep -v '^ *time=' stories.txt | grep -c -- '--- FAIL'; grep -v 'level=' stories.txt | cut -c1-600 | head -220
if [ -z "$win" ]; then
  echo "== race"
  THIRD_SEEDS=60 go test -race -count=1 -timeout 14m -run 'TestThirdStories|TestALookBesideEverythingElse' . > race.txt 2>&1; echo "exit $?"
  grep -c 'DATA RACE' race.txt; grep -v 'level=' race.txt | cut -c1-300 | tail -5
  echo "== without the repair"
  for f in watch computer here others; do cp $f.go $f.go.new; cp $f.go.old $f.go; done
  sed -i 's/d.w.searched = time.Time{}//; s/l == faultLine/false/' third_test.go
  mv missed_test.go missed.keep
  sed -n '1,/^const searchTicks/p' missed.keep > help_test.go
  sed -i 's/contract.ValuesSearchIntervalMs/1800000/; s#^.*contract/fakes"##; s#^.*internal/envfile"##; s#^\t"context"##; s#^\t"fmt"##; s#^\t"strings"##' help_test.go
  THIRD_SEEDS=150 go test -count=1 -timeout 10m -run 'TestThirdStories' . > old.txt 2>&1; echo "exit $?"
  grep -c -- '--- FAIL' old.txt; grep -v 'level=' old.txt | cut -c1-300 | head -30
fi
exit 0
