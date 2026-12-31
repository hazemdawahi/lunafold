# takes out: the record of a commit that signs again (last), and both halves that go together (wal)
cd "$(dirname "$0")/.." && python3 - "$1" <<'P'
import sys
def ed(f, a, b):
    s = open(f).read(); assert s.count(a) == 1, (f, a); open(f, "w").write(s.replace(a, b))
D = "app/internal/sync/"
if sys.argv[1] == "last":
    ed(D+"signed_keep.go", "		if err == nil {\n			h.e.noteOwnRecord", "		if false && err == nil {\n			h.e.noteOwnRecord")
else:
    ed(D+"sqlite_land.go", "	return w, err == nil && filled(w)\n", "	return w, false && err == nil && filled(w)\n")
P
