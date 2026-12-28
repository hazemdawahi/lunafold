package restore

import (
	"fmt"
	"math"
	"slices"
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
	// How stands before Fix; "" for the usual words: ToSee, LookFirst or ToChange.
	How string `json:"how,omitempty"`
	// Extra: nothing is broken, and the command brings one more tool.
	Extra bool `json:"extra,omitempty"`
}

// What stands before the command of a database.
const (
	ToSee     = "To see it: "
	LookFirst = "Look at it first, then: "
	ToChange  = "To change over: "
)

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

	// A project's databases (environment.md §11.7), in the order of §11.6. Name has their kinds: "Postgres and Redis" when two
	// have the same line. ready.json has these numbers, so a new one goes to the end.
	DockerWaits  // they start once Docker runs here
	DockerRight  // once this person may use it
	ComposeWaits // once Docker Compose is here
	EnvWaits     // once the .env of the project is here
	AsksMore     // File asks for more than a database: What
	IsHere       // one is here already and does not run
	NotRead      // Docker cannot read File
	NoPassword   // no file here says its password
	Yours        // of a kind that Lunafold does not start; Closed: and Docker does not run
	PortHis      // it wants Port, where a database of his own is
	PortTaken    // it wants Port, where another program is
	NotFetched   // its image did not come: Said; Again: it is tried again by itself
	NotStarted   // it began and ended
	NoAnswer     // it runs and does not answer
	StartRefused // Docker did not start it: Said
	NothingThere // no computer noted it, and nothing answers at Port
	NameTaken    // another project here uses the name of its container or its volume
	kinds
)

// What a Compose file asks for beside a database, as the line says it.
type What string

const (
	Mounts      What = "also mounts something from this computer"
	Builds      What = "builds its own image"
	OddImage    What = "uses an image that Lunafold does not know"
	MoreRights  What = "gives it more rights"
	OwnCommand  What = "runs it with its own command"
	AnotherFile What = "takes in another file"
	FromServer  What = "was changed on a server"
	OddSetting  What = "has a setting that Lunafold does not know"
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
	Fix     string // the command to sign in, or that of a database (Compose.Command, Supabase); "" for none

	// Of a database.
	File   string // its Compose file by its name
	What   What
	Port   int
	Again  bool // it is tried again by itself
	Closed bool // Docker does not run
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
	case DockerWaits, DockerRight, ComposeWaits, EnvWaits, AsksMore, IsHere, NotRead, NoPassword, Yours, PortHis, PortTaken, NotFetched, NotStarted,
		NoAnswer, StartRefused, NothingThere, NameTaken:
		return t.database()
	case Also:
		return "it also needs " + what + ", which Lunafold does not bring to a computer."
	default:
		return "a package needs Apple's command line tools."
	}
}

// database is Why of a project's databases.
func (t Trouble) database() string {
	what, file := name(t.Name, "a database", 60), name(t.File, "its Compose file", 60)
	one := !strings.Contains(t.Name, " and ")
	its, wait := "its "+what, verb(one, " waits for you", " wait for you")
	comes := its + verb(one, " starts by itself once ", " start by themselves once ")
	const see = ". See it: lunafold back"
	switch t.Kind {
	case DockerWaits:
		return comes + "Docker runs here" + see
	case DockerRight:
		return comes + "you may use Docker here" + see
	case ComposeWaits:
		return comes + "Docker Compose is here" + see
	case EnvWaits:
		return comes + "its .env is here" + see
	case AsksMore:
		return its + wait + ", since " + file + " " + string(t.What) + "."
	case IsHere:
		return its + wait + ", since one is here already and does not run."
	case NameTaken:
		return its + wait + ", since another project uses its name here."
	case NotRead:
		return its + wait + ", since Docker cannot read " + file + "."
	case NoPassword:
		return its + wait + ", since its password is not here."
	case Yours:
		if t.Closed {
			return its + wait + ". Start Docker first."
		}
		return its + wait + "."
	case PortHis:
		return fmt.Sprintf("%s %s port %d, which your own %s has here.", its, verb(one, "wants", "want"), t.Port, what)
	case PortTaken:
		return fmt.Sprintf("%s %s port %d, which another program has here.", its, verb(one, "wants", "want"), t.Port)
	case NotFetched:
		line := its + " did not come" + saidBy("Docker", t.Said) + "."
		if t.Again {
			line += " It is tried again by itself."
		}
		return line
	case NotStarted:
		return its + " did not start."
	case NoAnswer:
		return its + verb(one, " does not answer.", " do not answer.")
	case StartRefused:
		return its + " did not start" + saidBy("Docker", t.Said) + "."
	default:
		return fmt.Sprintf("it needs %s on port %d, and nothing answers there.", what, t.Port)
	}
}

// saidBy is the reason in brackets: who said the words of machine.Why.
func saidBy(who, said string) string {
	if said = shorten(visible(said), contract.ProjectWordsMax+20); said == "" {
		return ""
	}
	if quoted, ok := strings.CutPrefix(said, "it said "); ok {
		said = who + " said " + quoted
	}
	return " (" + said + ")"
}

// how stands before the command of a database.
func (t Trouble) how() string {
	switch t.Kind {
	case AsksMore:
		return LookFirst
	case NotRead, NotFetched, NotStarted, NoAnswer, StartRefused:
		return ToSee
	}
	return ""
}

func (t Trouble) fix() string {
	switch {
	case t.Kind >= DockerWaits:
		return t.Fix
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
	DockerWaits:  "projects have a database that starts by itself once Docker runs here. See it: lunafold back",
	DockerRight:  "projects have a database that starts by itself once you may use Docker here. See it: lunafold back",
	ComposeWaits: "projects have a database that starts by itself once Docker Compose is here. See it: lunafold back",
	EnvWaits:     "projects have a database that starts by itself once their .env is here. See it: lunafold back",
	AsksMore:     "projects have a database that waits for you, since their Compose files ask for more than a database.",
	IsHere:       "projects have a database that waits for you, since one is here already and does not run.",
	NotRead:      "projects have a database that waits for you, since Docker cannot read their Compose files.",
	NoPassword:   "projects have a database that waits for you, since its password is not here.",
	Yours:        "projects have a database that waits for you.",
	PortHis:      "projects have a database that wants the port of your own.",
	PortTaken:    "projects have a database that wants the port of another program.",
	NotFetched:   "projects have a database that did not come.",
	NotStarted:   "projects have a database that did not start.",
	NoAnswer:     "projects have a database that does not answer.",
	StartRefused: "projects have a database that did not start.",
	NothingThere: "projects need a database, and nothing answers where they look for it.",
	NameTaken:    "projects have a database that waits for you, since another project uses its name here.",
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
	// Unstarted are formulae of databases that did not start as a service.
	Unstarted []Unstarted
}

// Unstarted is a formula, and why it did not start in the words of machine.Why.
type Unstarted struct{ Name, Said string }

// steps are what stops a database, in the order in which a start meets it (environment.md §11.7).
var steps = []Kind{EnvWaits, DockerRight, DockerWaits, ComposeWaits, Yours, IsHere, NameTaken, AsksMore, NotRead, NoPassword, PortHis, PortTaken, NotFetched, StartRefused,
	NotStarted, NoAnswer, NothingThere}

// firstOfEach leaves a project one line on its databases: that of the first step. Those of one project follow each other.
func firstOfEach(all []Trouble) (out []Trouble) {
	step := func(t Trouble) int { return slices.Index(steps, t.Kind) }
	for _, t := range all {
		if last := len(out) - 1; last < 0 || step(t) < 0 || step(out[last]) < 0 || out[last].Project != t.Project {
			out = append(out, t)
		} else if step(t) < step(out[last]) {
			out[last] = t
		}
	}
	return out
}

// Notes are the lines: those of the projects in the order of troubles, then Homebrew's.
func Notes(troubles []Trouble, brew Homebrew) []Note {
	var out []Note
	troubles = firstOfEach(troubles)
	if slices.Contains(slices.Concat(brew.Password, brew.Unbuilt, brew.Failed, brew.Room), dockerCask) { // Homebrew's own line has it
		for i, t := range troubles {
			if t.Kind == DockerWaits && t.Fix == Docker(false, true) {
				troubles[i].Fix = ""
			}
		}
	}
	of, counted := map[Kind][]Trouble{}, map[Kind]bool{}
	for _, t := range troubles {
		of[t.Kind] = append(of[t.Kind], t)
	}
	for _, t := range troubles {
		same := of[t.Kind]
		if len(same) <= 2 {
			out = append(out, Note{Text: name(t.Project, "A project", 40) + ": " + t.Why(), Fix: t.fix(), How: t.how()})
			continue
		}
		if counted[t.Kind] {
			continue
		}
		counted[t.Kind] = true
		fix, how := t.fix(), t.how()
		for _, s := range same {
			if fix != s.fix() {
				fix, how = lookFix, ""
			}
		}
		out = append(out, Note{Text: fmt.Sprintf("%d %s", len(same), many[t.Kind]), Fix: fix, How: how})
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
	if all := brew.Unstarted; len(all) == 1 {
		out = append(out, Note{Text: all[0].Name + " did not start" + saidBy("Homebrew", all[0].Said) + ".", Fix: "brew services start " + all[0].Name})
	} else if len(all) > 1 {
		var fix []string
		for _, f := range all {
			fix = append(fix, "brew services start "+f.Name)
		}
		out = append(out, Note{Text: fmt.Sprintf("%d of Homebrew's databases did not start.", len(all)), Fix: strings.Join(fix, " && ")})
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
	foreign := slices.DeleteFunc(slices.Clone(brew.Foreign), func(id string) bool { // the command of a project has it already
		return slices.ContainsFunc(out, func(n Note) bool { return strings.HasPrefix(n.Fix, "brew install "+id+" && ") })
	})
	add(foreign, " comes from its maker, not from Homebrew.", "tools come from their makers, not from Homebrew.", "brew install ")
	return out
}

// SamePort are two projects whose databases want one port. Change stops the first one's and starts the second's.
type SamePort struct{ First, Second, Change string }

// Told are the lines that wait for nobody: two projects with one port, and the databases that started empty here, by their
// projects and by Homebrew's names.
func Told(same []SamePort, empty, formulae []string) (out []Note) {
	for _, s := range same {
		out = append(out, Note{Text: name(s.Second, "A project", 40) + " and " + name(s.First, "another project", 40) +
			" use the same port. One of them can run at a time.", Fix: s.Change, How: ToChange})
	}
	const bring = "or bring the data from your other computer."
	switch n := len(empty); {
	case n == 1:
		out = append(out, Note{Text: "The database of " + name(empty[0], "a project", 40) + " started empty. Run its migrations, " + bring})
	case n == 2:
		out = append(out, Note{Text: "The databases of " + name(empty[0], "a project", 40) + " and " + name(empty[1], "another project", 40) +
			" started empty. Run their migrations, " + bring})
	case n > 2:
		out = append(out, Note{Text: fmt.Sprintf("The databases of %d projects started empty. Run their migrations, %s", n, bring)})
	}
	for _, f := range formulae {
		out = append(out, Note{Text: name(f, "A database", 60) + " started empty. Bring its data from your other computer if you need it."})
	}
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
		case n.How != "":
			how = n.How
		case n.Fix == lookFix:
			how = ToSee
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
