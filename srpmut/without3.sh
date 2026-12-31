# takes three repairs out again: the versions of a -wal by their stamps, what waits here, and the look at the last record
cd "$(dirname "$0")/.." && python3 - <<'P'
def ed(f, a, b):
    s = open(f).read(); assert s.count(a) == 1, (f, a); open(f, "w").write(s.replace(a, b))
D = "app/internal/sync/"
ed(D+"sqlite.go", "	if e.signs() && rw.remote() { // a hub that went back", "	if false && e.signs() && rw.remote() { // a hub that went back")
ed(D+"signed_in.go", "paths[p] = paths[p] || !it.trusted && it.op != contract.OpDelete", "_, _ = p, it")
ed(D+"apply.go", "	if e.askThen[p] {", "	if false && e.askThen[p] {")
ed(D+"signed_last.go", "res.Seq <= e.meta.Last.Seq || e.meta.Last.Seq > 0 && e.newWelcome()", "res.Seq <= e.meta.Last.Seq")
P
