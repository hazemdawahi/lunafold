package restore

import (
	"fmt"
	"math"
	"strings"

	"golang.org/x/text/unicode/norm"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The lines on projects that a new computer gets ready and on Homebrew's tools (contracts/environment.md §11.6). The daemon
// says what is the matter, and every word stands here.

const (
	lookFix     = "lunafold back --look"
	appleFix    = "xcode-select --install"
	homebrewFix = `/bin/bash -c "$(curl -fsSL https://raw.githubusercontent.com/Homebrew/install/HEAD/install.sh)"`
	packagesLog = "~/.lunafold/logs/project/packages.log"
	homebrewLog = "~/.lunafold/logs/project/homebrew.log"
)

// Note is one line with its one fix, a command to copy; "" for none.
type Note struct {
	Text string `json:"text"`
	Fix  string `json:"fix,omitempty"`
	// Extra: nothing is broken, and the command brings one more tool.
	Extra bool `json:"extra,omitempty"`
}

// Terminal is the line that gives the person's own terminal the tool of a project.
type Terminal struct {
	Project string `json:"project"`
	Tool    string `json:"tool"` // "Node 22"
	Line    string `json:"line"`
	Dir     string `json:"dir"` // the project's folder
}

// Work is an install that runs now.
type Work struct {
	What  string `json:"what"` // "npm installs shop"
	Since int64  `json:"since"`
}

// Lines say it for a terminal of that width. now and Since are in ms.
func (w Work) Lines(now int64, width int) []string {
	took := ""
	if m := (now - w.Since) / 60_000; m > 0 {
		took = ", " + plural(int(m), "minute", "minutes")
	}
	return flow([]string{"Now: " + visible(w.What) + took + "."}, width)
}

// Kind is what keeps a project from being ready.
type Kind int

const (
	NoProof      Kind = iota // no computer proved its lock file
	Changed                  // a server changed Name, a file that decides what an install does; "": a package that is a folder of the project
	Loose                    // the lock file Name has a package without a checksum
	OwnWaits                 // the packages are here, the project's own part of the install waits
	Gone                     // its packages were here once
	Stale                    // its packages are older than its lock file
	Half                     // an install of its packages did not end
	NotInstalled             // the manager Name failed: Said
	OwnFailed                // the packages are here, and its own install scripts failed: Said
	SignIn                   // the registry wants a sign-in, by Fix
	NoTool                   // the tool Name did not come: Said
	NoRoom                   // Said is what lacks
	NoCompiler               // a package has to be built, without Apple's tools
	Also                     // it needs Name too, which Lunafold brings to no computer
	kinds
)

// Look reports whether the owner's yes in `lunafold back --look` runs the project's install.
func (k Kind) Look() bool {
	switch k {
	case NoProof, Changed, Loose, OwnWaits, Gone, Stale, Half, NotInstalled, OwnFailed:
		return true
	}
	return false
}

// Trouble is one project that is not ready and does not get ready by itself now.
type Trouble struct {
	Project string
	Kind    Kind
	Name    string // see Kind
	Said    string // why, in the words of machine.Why
	Fix     string // the command to sign in; "" when nobody knows where
}

// Why is the line without the project's name.
func (t Trouble) Why() string {
	what, said := name(t.Name, "it", 60), shorten(visible(t.Said), contract.ProjectWordsMax+20)
	if said != "" {
		said = " (" + said + ")"
	}
	const waits = "its packages wait for your look. "
	switch t.Kind {
	case NoProof:
		return waits + "None of your computers is known to have installed exactly these."
	case Changed:
		if t.Name == "" {
			return waits + "One of them is a folder of the project, and a server changed the project."
		}
		return waits + what + " decides what an install does, and a server changed it."
	case Loose:
		return waits + what + " has one without a checksum, so nobody can say that it is still the same."
	case OwnWaits:
		return "almost ready. The last step of its install runs code that an agent may have changed on a server, so it waits for your Enter."
	case Gone:
		return "its packages were here and are gone. They come back when you say so."
	case Stale:
		return "its packages are older than its files."
	case Half:
		return "an install of its packages did not end."
	case NotInstalled:
		return what + " could not install its packages" + said + ". The log: " + packagesLog
	case OwnFailed:
		return "its packages are here, but its own install scripts failed" + said + ". The log: " + packagesLog
	case SignIn:
		return "some of its packages are private. Sign in where they come from."
	case NoTool:
		return what + " did not come" + said + ". It is tried again by itself."
	case NoRoom:
		return "not enough room" + strings.Replace(said, "not enough room: ", "", 1) + ". It goes on when there is room." // as machine.NoRoom begins
	case Also:
		return "it also needs " + what + ", which Lunafold does not bring to a computer."
	default:
		return "a package needs Apple's command line tools."
	}
}

func (t Trouble) fix() string {
	switch {
	case t.Kind.Look():
		return lookFix
	case t.Kind == SignIn:
		return t.Fix
	case t.Kind == NoCompiler:
		return appleFix
	}
	return ""
}

// many is the line for more than two projects of one kind, after their number.
var many = [kinds]string{
	NoProof:      "projects wait for your look. None of your computers is known to have installed exactly their packages.",
	Changed:      "projects wait for your look: a server changed files that decide what their install does.",
	Loose:        "projects wait for your look: some of their packages have no checksum.",
	OwnWaits:     "projects are almost ready. The last step of their install runs code that an agent may have changed, so it waits for your Enter.",
	Gone:         "projects have no packages any more. They come back when you say so.",
	Stale:        "projects have packages that are older than their files.",
	Half:         "projects have an install that did not end.",
	NotInstalled: "projects could not get their packages. The log: " + packagesLog,
	OwnFailed:    "projects have their packages, but their own install scripts failed. The log: " + packagesLog,
	SignIn:       "projects have private packages. Sign in where they come from.",
	NoTool:       "projects miss a tool that did not come. It is tried again by itself.",
	NoRoom:       "projects wait for room. They go on when there is some.",
	NoCompiler:   "projects have a package that needs Apple's command line tools.",
	Also:         "projects need more than Lunafold brings to a computer, such as another language or a database.",
}

// Homebrew is what of its tools does not come by itself. The names are those of the list (contract.HomebrewPackage.Valid).
type Homebrew struct {
	Missing  int      // Homebrew is not here, and that many tools of the lists come from it
	NoApple  int      // it is here without Apple's command line tools, and that many wait
	Failed   []string // did not install
	Said     string   // why, when all of Failed have the same reason
	Room     []string // wait for room: RoomNeed bytes more
	RoomNeed int64
	Unbuilt  []string // Homebrew would have to build them here
	Password []string // apps that want the Mac's password
	Foreign  []string // from another tap, with it: "hashicorp/tap/terraform"
}

// Notes are the lines: those of the projects in the order of troubles, then Homebrew's.
func Notes(troubles []Trouble, brew Homebrew) []Note {
	var out []Note
	of, counted := map[Kind][]Trouble{}, map[Kind]bool{}
	for _, t := range troubles {
		of[t.Kind] = append(of[t.Kind], t)
	}
	for _, t := range troubles {
		same := of[t.Kind]
		if len(same) <= 2 {
			out = append(out, Note{Text: name(t.Project, "A project", 40) + ": " + t.Why(), Fix: t.fix()})
			continue
		}
		if counted[t.Kind] {
			continue
		}
		counted[t.Kind] = true
		fix := t.fix()
		for _, s := range same {
			if fix != s.fix() {
				fix = lookFix
			}
		}
		out = append(out, Note{Text: fmt.Sprintf("%d %s", len(same), many[t.Kind]), Fix: fix})
	}
	if n := brew.Missing; n > 0 {
		out = append(out, Note{Text: fmt.Sprintf("%d of your tools %s from Homebrew, which is not here.", n, verb(n == 1, "comes", "come")), Fix: homebrewFix})
	}
	if n := brew.NoApple; n > 0 {
		out = append(out, Note{Text: fmt.Sprintf("Homebrew needs Apple's command line tools. %s for them.", plural(n, "of your tools waits", "of your tools wait")), Fix: appleFix})
	}
	if n := len(brew.Room); n > 0 {
		out = append(out, Note{Text: fmt.Sprintf("%s for room, %.1f GB more. %s.", plural(n, "tool waits", "tools wait"),
			math.Ceil(max(float64(brew.RoomNeed), 1e8)/1e8)/10, verb(n == 1, "It comes by itself", "They come by themselves"))})
	}
	add := func(names []string, one, more, install string) {
		if len(names) == 1 {
			out = append(out, Note{Text: names[0][strings.LastIndex(names[0], "/")+1:] + one, Fix: install + names[0], Extra: true})
		} else if len(names) > 1 {
			out = append(out, Note{Text: fmt.Sprintf("%d %s", len(names), more), Fix: install + strings.Join(names, " "), Extra: true})
		}
	}
	said := ""
	if s := shorten(visible(brew.Said), contract.ProjectWordsMax+20); s != "" {
		said = " (" + s + ")"
	}
	add(brew.Failed, " did not install"+said+". The log: "+homebrewLog, "tools did not install"+said+". The log: "+homebrewLog, "brew install ")
	add(brew.Unbuilt, " is not built for this Mac. Homebrew would build it here, which can take hours.",
		"tools are not built for this Mac. Homebrew would build them here, which can take hours.", "brew install ")
	add(brew.Password, " wants your Mac's password.", "apps want your Mac's password.", "brew install --cask ")
	add(brew.Foreign, " comes from its maker, not from Homebrew.", "tools come from their makers, not from Homebrew.", "brew install ")
	return out
}

// copyable is a command as one safe line, or "" when it cannot be shown as it is: another one would do something else.
func copyable(command string) string {
	if s := visible(command); s == norm.NFC.String(command) {
		return s
	}
	return ""
}

// Lines are the note's for a terminal of that width. The command has a line of its own and is never cut, so that it can be
// copied: the terminal breaks it.
func (n Note) Lines(width int) []string {
	lines := flow([]string{visible(n.Text)}, width)
	if fix := copyable(n.Fix); fix != "" {
		how := "To fix it: "
		switch {
		case n.Fix == lookFix:
			how = "To see it: "
		case n.Extra:
			how = "To have it here too: "
		}
		lines = append(lines, how+fix)
	}
	return lines
}

// Lines are empty when the line for the terminal cannot be shown.
func (t Terminal) Lines(width int) []string {
	line := copyable(t.Line)
	if line == "" {
		return nil
	}
	return append(flow([]string{"For " + name(t.Tool, "the tools", 40) + " of " + name(t.Project, "your project", 40) + " in this window, paste:"}, width), line)
}
