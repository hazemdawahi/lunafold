#!/usr/bin/env bash
# good | forgets | unread : builds the sync tests, as they are or with a part of the repair taken out
set -e
cd "$(dirname "$0")/../app"
build() { # name, --race?
  case $1 in
    forgets) sed -i 's/if out.excludedAt(p) \&\& underAny(p, unknown) {/if false \&\& out.excludedAt(p) \&\& underAny(p, unknown) {/' internal/sync/diff.go; grep -c 'if false && out.excludedAt' internal/sync/diff.go;;
    before) sed -i 's/if out.excludedAt(p) \&\& underAny(p, unknown) {/if false \&\& out.excludedAt(p) \&\& underAny(p, unknown) {/' internal/sync/diff.go; sed -i 's/if l.unread || string(l.was)/if string(l.was)/' internal/sync/used_kept.go; grep -c 'if false && out.excludedAt' internal/sync/diff.go; ! grep -n 'l.unread ||' internal/sync/used_kept.go;;
    unread) sed -i 's/if l.unread || string(l.was)/if string(l.was)/' internal/sync/used_kept.go; ! grep -n 'l.unread ||' internal/sync/used_kept.go;;
  esac
  go test $2 -c -o /tmp/$1.test ./internal/sync
  cp /tmp/keep/diff.go internal/sync/diff.go; cp /tmp/keep/used_kept.go internal/sync/used_kept.go
}
mkdir -p /tmp/keep; cp internal/sync/diff.go internal/sync/used_kept.go /tmp/keep/
for x in "$@"; do build "$x"; done
# LOG=1: another build that notes every commit, for the kept stories
if [ -n "$LOG" ]; then
  sed -i 's/^func (s \*testStorage) Commit(/func (s *testStorage) zzCommit(/' internal/sync/harness_test.go
  sed -i 's/^\t\tw.steps = append(w.steps, a)$/\t\tw.steps = append(w.steps, a); zzStepNote(w, a)/' internal/sync/used_storm_sync_test.go
  go test -tags zzlog -c -o /tmp/log.test ./internal/sync
fi
