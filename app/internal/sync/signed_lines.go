package sync

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What a person reads about signed changes (state.md §18.13): one line for each reason, made from counts and names alone.

// reason is why a change was not used, or what else a line of `lunafold status` is about.
type reason string

const (
	reasonFormat        reason = "format"
	reasonUnsigned      reason = "unsigned"
	reasonContent       reason = "content"
	reasonSignature     reason = "signature"
	reasonUnknownWriter reason = "unknown_writer"
	reasonNotAllowed    reason = "not_allowed"
	reasonList          reason = "list"
	reasonOlder         reason = "older"
	reasonReplaced      reason = "replaced"
	reasonBehind        reason = "behind"
	reasonNotCompared   reason = "not_compared"
	reasonDeletes       reason = "deletes"
	reasonOpened        reason = "opened"
)

const (
	linePaths   = 3  // that a line names
	reportPaths = 20 // that a warning names
)

// signedCount is what one line says. Paths are at most reportPaths of the Count.
type signedCount struct {
	Reason reason
	Count  int64
	Paths  []string
	// Machine is the name of the other machine: who wrote, whom this computer removed, who has the newer files, or with replaced the lost one
	// that deleted them.
	Machine string
	// Gone: with older, files that were deleted here. Removed: with unknown_writer, Machine was removed, and nobody had taken these.
	// Server: with deletes, they wait on this server.
	// With Removed, Gone are files that it deleted. Seen: with replaced, the days until they go have begun.
	Gone, Removed, Server, Seen bool
	// Place is where kept/files is, or the folder that all the held deletes are in; "": the whole folder. With Removed it says that
	// they were put there.
	Place string
}

func (c signedCount) line() string {
	n := func(one, many string) string { return count(c.Count, one, many) }
	is := func(one, many string) string {
		if c.Count == 1 {
			return one
		}
		return many
	}
	var s string
	switch c.Reason {
	case reasonFormat:
		s = fmt.Sprintf("Update Lunafold: %s changed by a newer version. Nothing here was changed. If this is the newest one, somebody may be in your Cloudflare account.",
			n("file was", "files were"))
	case reasonUnsigned, reasonContent, reasonSignature:
		s = fmt.Sprintf("Your hub sent %s that no machine of yours signed. %s not used, and your files are as they were.",
			n("change", "changes"), is("It was", "They were"))
	case reasonUnknownWriter:
		if c.Removed && c.Gone {
			s = fmt.Sprintf("%s deleted %s before you removed it. %s in %s.", c.Machine, n("file", "files"), is("It is", "They are"), c.Place)
			break
		}
		if c.Removed {
			s = fmt.Sprintf("%s wrote %s before it was removed, and no machine took %s. ", c.Machine, n("file", "files"), is("it", "them"))
			if c.Place != "" {
				s += is("It is", "They are") + " in " + c.Place + "."
			} else {
				s += "To see one: lunafold restore <path>"
			}
			break
		}
		s = fmt.Sprintf("%s from a machine that is not on your list. %s not used.", n("change is", "changes are"), is("It was", "They were"))
	case reasonNotAllowed:
		s = fmt.Sprintf("%s changed %s that it may not change. %s not used.", c.Machine, n("file", "files"), is("It was", "They were"))
	case reasonList:
		s = fmt.Sprintf("Your hub holds back the list of your machines, so %s.", n("change waits", "changes wait"))
	case reasonOlder:
		if c.Gone {
			s = fmt.Sprintf("Your hub showed %s deleted here. %s not used.", n("file that was", "files that were"), is("It was", "They were"))
			break
		}
		s = fmt.Sprintf("Your hub showed an older state of %s. Your newer %s up again.", n("file", "files"), is("one stays and goes", "ones stay and go"))
	case reasonReplaced:
		if c.Machine != "" { // the person lost it, or whoever has it now emptied it
			s = fmt.Sprintf("%s deleted %s before you removed it. %s in %s and %s %d days. To bring one back: lunafold restore <path>", c.Machine, n("file", "files"),
				is("It is", "They are"), c.Place, is("stays", "stay"), contract.SetupKeptDays)
			break
		}
		s = fmt.Sprintf("%s here %s put into %s before %s.", n("file", "files"), is("was", "were"), c.Place,
			is("a newer one took its place", "newer ones took their place"))
		if c.Seen {
			s += fmt.Sprintf(" %s %d days.", is("It stays", "They stay"), contract.SetupKeptDays)
		}
	case reasonBehind:
		s = fmt.Sprintf("%s has %s of %s than your hub gave to this computer.", c.Machine, is("a newer version", "newer versions"), n("file", "files"))
	case reasonNotCompared:
		return "No other computer was on, so nobody could check that these files are the newest."
	case reasonDeletes:
		return c.deletes()
	case reasonOpened: // keep-here.md §10
		return fmt.Sprintf("Your hub says that %s syncs again, but no computer of yours signed that. Its files here stay here.", c.Place)
	default:
		return ""
	}
	return s + c.names()
}

// deletes is the line of the deletes that wait here. It names their folder and no file.
func (c signedCount) deletes() string {
	files := count(c.Count, "file", "files")
	if c.Place != "" {
		files += " in " + c.Place
	}
	them := "them"
	if c.Count == 1 {
		them = "it"
	}
	if c.Server {
		return fmt.Sprintf("A big delete waits on %s: it deleted %s. Your other machines still have %s. Delete %s there too: delete %s on a computer. To bring %s back, type on %[1]s: lunafold sync reject",
			c.Machine, files, them, them, them, them)
	}
	return fmt.Sprintf(`A big delete waits on this computer: you deleted %s. Your other machines still have %s. Delete %s there too: "lunafold sync confirm". Bring %s back: "lunafold sync reject"`,
		files, them, them, them)
}

// names are up to linePaths of the paths, behind the line.
func (c signedCount) names() string {
	some := c.Paths[:min(len(c.Paths), linePaths)]
	if len(some) == 0 {
		return ""
	}
	s := " (" + strings.Join(some, ", ")
	if more := c.Count - int64(len(some)); more > 0 {
		s += " and " + count(more, "more", "more")
	}
	return s + ")"
}

// count is a number with its word: 1 file, 1,240 files.
func count(n int64, one, many string) string {
	digits := strconv.FormatInt(n, 10)
	for i := len(digits) - 3; i > 0; i -= 3 {
		digits = digits[:i] + "," + digits[i:]
	}
	if n == 1 {
		return digits + " " + one
	}
	return digits + " " + many
}

// countNotes sums up what was not used, in the order of the table of state.md §18.13. name gives the name of a machine on the
// list, "" for another one, and here says whether something is at a path. more are those that have no note of their own. A path that is
// not here is named only when a machine signed it: an agent reads these lines, and a name that the hub made up could be an order to it.
func countNotes(notes map[string]notUsed, more []notUsedMore, name func(id string) string, here func(p string) bool) []signedCount {
	type line struct {
		reason  reason
		machine string
		gone    bool
	}
	order := []reason{reasonFormat, reasonUnsigned, reasonUnknownWriter, reasonNotAllowed, reasonList, reasonOlder}
	all := map[line]*signedCount{}
	of := func(n notUsed) *signedCount {
		l := line{reason: n.Reason}
		switch n.Reason {
		case reasonContent, reasonSignature:
			l.reason = reasonUnsigned // one line: nobody of the list stands for them
		case reasonNotAllowed:
			l.machine = cmp.Or(name(n.By), "A machine")
		case reasonOlder:
			l.gone = n.Gone && !n.Delete
		}
		c := all[l]
		if c == nil {
			c = &signedCount{Reason: l.reason, Machine: l.machine, Gone: l.gone}
			all[l] = c
		}
		return c
	}
	for _, p := range slices.Sorted(maps.Keys(notes)) {
		n := notes[p]
		if n.Delete && !here(p) {
			continue // nothing is here, and nothing went
		}
		c := of(n)
		if c.Count++; len(c.Paths) < reportPaths && (n.Named || here(p)) {
			c.Paths = append(c.Paths, p)
		}
	}
	for _, m := range more {
		if m.Delete {
			continue
		}
		of(m.notUsed).Count += m.Count
	}
	var out []signedCount
	for _, c := range all {
		out = append(out, *c)
	}
	slices.SortFunc(out, func(a, b signedCount) int {
		return cmp.Or(slices.Index(order, a.Reason)-slices.Index(order, b.Reason), cmp.Compare(a.Machine, b.Machine),
			cmp.Compare(strconv.FormatBool(a.Gone), strconv.FormatBool(b.Gone)))
	})
	return out
}
