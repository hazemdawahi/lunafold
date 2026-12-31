# takes the small repairs out again. $1: walk (the walk goes through private folders), opened (nothing comes back for them)
cd "$(dirname "$0")/.." && python3 - "$1" <<'P'
import sys
def ed(f, a, b):
    s = open(f).read(); assert s.count(a) == 1, (f, a); open(f, "w").write(s.replace(a, b))
D = "app/internal/sync/"
if sys.argv[1] == "walk":
    ed(D+"signed_again.go", "out := !hub.syncs(it.Path)", "out := false && !hub.syncs(it.Path)")
    ed(D+"signed_again.go", "now >= w.Until && d.Ran-w.Ran >= contract.JobReportMs", "now >= w.Until && d.Ran-w.Ran >= 0*contract.JobReportMs")
    ed(D+"signed_in.go", "|| c.Why == reasonNotAllowed && c.By.Kind", "|| false && c.Why == reasonNotAllowed && c.By.Kind")
    ed(D+"signed_kept.go", "if r.At > now { // the clock", "if false && r.At > now { // the clock")
else:
    ed(D+"keep.go", "	if e.signs() && e.laptop() {\n		if err := e.stamps.folderOpened", "	if false && e.signs() && e.laptop() {\n		if err := e.stamps.folderOpened")
P
