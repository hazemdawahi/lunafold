# takes the repairs out of app/internal/sync, so that the tests meet the code before them
set -e
cd "$(dirname "$0")/.."
patch -p1 -R -s < srpmut/prod.patch
python3 - <<'P'
f = "app/internal/sync/signed_storm_sync_test.go"
s = open(f).read()
a = "if at, there := w.c.entry(db); there && !at.Wal {"
assert s.count(a) == 1
open(f, "w").write(s.replace(a, "if _, there := w.c.entry(db); there && false {"))
P
