"""m.py <row>...: takes the repair of each row out of app/internal/sync, for a run that shows that the stories find the old hole.
It fits the tree with trial.patch in it; without the patch row8 is the line with `h.K.Saw > 0` in judge."""
import sys
D = "app/internal/sync/"
def cut(f, a, b):
    s = open(D + f).read()
    if b in s and s.count(a) == 0: return  # another row did it
    assert s.count(a) == 1, (f, s.count(a), a)
    open(D + f, "w").write(s.replace(a, b))
older = ("signedrules.go", "	case hub.not:\n		return halfNot\n", "	case hub.not:\n		return \"\"\n")
M = {
 # the halves of a database are signed page by page
 "row1": [("signed_again.go", "if part == dbWal || it.Entry != nil && it.Entry.Kind == contract.EntryFile && it.Entry.Size%dbPageMin == 0 {", "if _ = part; len(held) > 1<<30 {"),
          ("signed_keep.go", "for p := c.Path; p != \"\" && !refused[p]; p = other[p] {", "for p := c.Path; p != \"\" && !refused[p]; p = \"\" {")],
 # what does not count at the -wal is as nothing there, and a missing half holds up nobody
 "row2": [older, ("signedrules.go", "			return halfMissing\n", "			return \"\"\n"),
          ("signed_in.go", "	case x.Wal && (s.wal == nil", "	case false && (s.wal == nil"),
          ("sqlite_land.go", "leaves := e.signs() && s.same && s.w == nil && filled(s.curW)", "leaves := false")],
 # the same without trial.patch, which has a second look at a missing half
 "row2b": [older, ("signedrules.go", "			return halfMissing\n", "			return \"\"\n"),
           ("sqlite_land.go", "leaves := e.signs() && s.same && s.w == nil && filled(s.curW)", "leaves := false")],
 # an old -wal is deleted at the hub by whoever sees it
 "row3": [older, ("sqlite_land.go", "		if e.signs() {\n			continue // its writer", "		if false {\n			continue // its writer")],
 # nobody looks at the last record again
 "row4": [("signed_last.go", "return recordOf(r) == l, true", "return true, true"), ("signed_last.go", "return false, !page.HasMore || page.NextSince >= l.Seq", "return true, !page.HasMore || page.NextSince >= l.Seq")],
 # the clock alone empties kept/files
 "row5": [("signed_kept.go", "if k.young[d.Name()] {", "if false && k.young[d.Name()] {")],
 # what comes and is older than what is known counts as seen
 "row8": [("signedrules.go", "	return c.Entry != nil && k.is() && k.Saw", "	return false && k.is() && k.Saw")],
}
for row in sys.argv[1:]:
    for f, a, b in M[row]: cut(f, a, b)
