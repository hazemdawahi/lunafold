// Package restore says what of the owner's work is back on a computer that joined: in which order it comes, and in which
// words the screen counts it (contracts/state.md §13.8, D-873). It has no clock and no disk: the caller gives it Facts.
//
//	v := Look(facts, View{})
//	for each new facts { next := Look(facts, v); show next.Lines(width, color), or next.Change(v) in a pipe; v = next }
package restore

import (
	"cmp"
	"math"
	"slices"
	"time"
)

// Session is one session of the owner.
type Session struct {
	ID      string
	Title   string
	Project string
	Active  time.Time // its newest activity
	Here    bool      // what it needs to go on is on this computer
	// Elsewhere is the machine where it runs or is open; "" for none. Such a session stays there.
	Elsewhere string
	Left      int64 // bytes that it still needs to go on
	LeftRest  int64 // bytes of its subagent files that are still to come
	// Agent and Folder, its folder on this computer, are for who opens the session.
	Agent, Folder string
}

// Piece is one download: what a session needs to go on, or its subagent files (Rest).
type Piece struct {
	Session string
	Rest    bool
}

// Order is the order in which sessions come: the newest one, the others of its project, then all, newest first; the
// subagent files of all of them last. What is here, or runs elsewhere, has no piece. The newest one leads with its
// project also when it is here already or runs elsewhere.
func Order(sessions []Session) []Piece {
	all := slices.Clone(sessions)
	slices.SortFunc(all, func(a, b Session) int {
		return cmp.Or(b.Active.Compare(a.Active), cmp.Compare(a.ID, b.ID))
	})
	if len(all) > 0 {
		first := all[0].Project
		slices.SortStableFunc(all, func(a, b Session) int {
			switch {
			case (a.Project == first) == (b.Project == first):
				return 0
			case a.Project == first:
				return -1
			}
			return 1
		})
	}
	var pieces, rest []Piece
	for _, s := range all {
		if s.Elsewhere != "" {
			continue
		}
		if !s.Here {
			pieces = append(pieces, Piece{Session: s.ID})
		}
		if s.LeftRest > 0 {
			rest = append(rest, Piece{Session: s.ID, Rest: true})
		}
	}
	return append(pieces, rest...)
}

// Count is what is here of what comes here. All can grow while it runs. What failed stays in All, without its bytes; what
// cannot come does not.
type Count struct {
	Here int
	All  int
	Left int64 // bytes still to come
}

func (c Count) done() bool { return c.Here >= c.All && c.Left <= 0 }

// after is c with a count of what is here that is not lower than before's: what was here once stays counted. When a new file
// of it is on its way, the state and the time left say so.
func (c Count) after(before Count) Count {
	c.Here = max(c.Here, before.Here, 0)
	c.All, c.Left = max(c.All, c.Here), max(c.Left, 0)
	return c
}

// Project is the project used last.
type Project struct {
	Name     string
	Here     bool // all its stored files are on this disk
	Branches int  // -1: not known
	Changes  int  // changes not committed; -1: not known
}

// Cannot is something that will not come, with its reason: "2 sessions are only on MacBook-Pro, off since Monday."
type Cannot struct {
	What     string    // "2 sessions": the number in digits, or one name
	Computer string    // the only computer that has it, or ""
	OffSince time.Time // zero: it is on, or not known
	Why      string    // in place of a computer
}

// Failed is something that did not work, with its one fix.
type Failed struct {
	What string // as in Cannot
	Fix  string
}

// Facts is all that the view is made of. Names come as they are: the view makes them safe for a terminal.
type Facts struct {
	// Listed says that the hub's lists of projects, sessions, setup and tools were read. Until then the counts mean
	// nothing, and the view says neither "nothing to bring back" nor "ready".
	Listed    bool
	Now       time.Time // in the owner's time zone; zero: no day is named
	Computer  string
	Last      *Project // the project used last, of those that can come; nil: none
	Session   *Session // its newest session, of those that can come: not one that runs elsewhere; nil: none
	Newer     bool     // newer work than these two runs elsewhere or cannot come, so no word calls them the last ones
	Projects  Count
	Sessions  Count    // without those that run elsewhere
	Elsewhere []string // the machine of each session that runs elsewhere
	Setup     Count
	Agents    []string // whose setup it is, by the names the app shows: "Claude"
	Tools     Count
	// Ready are the projects in use whose tools and packages are here (contracts/environment.md §11.6). Its bytes are not
	// asked for: nobody knows how long an install takes.
	Ready Count
	// Coming says that tools or projects still get ready by themselves. With Notes it alone says so: a count that stays
	// below its end then has its reason in a line.
	Coming bool
	Notes  []Note
	// Told are lines that wait for nobody. They come after Notes, count nowhere and change no state.
	Told     []Note
	Terminal *Terminal // for a project, once Lunafold brought its tools
	Rest     int64     // bytes of subagent files still to come
	Speed    int64     // bytes a second, measured by the caller; 0: not steady, so no time is shown
	Cannot   []Cannot  // also a part of the setup that stays on another computer, such as an MCP server with a key of its own
	Failed   []Failed
	// Values is what ValuesLines says. ValuesOff: values of a project are still to come, so not everything is back.
	Values    []string
	ValuesOff bool
}

// State is how far it is (state.md §13.8).
type State int

const (
	Coming     State = iota
	GoOn             // you can go on now
	WorkHere         // your work is here
	Everything       // everything is back
)

// View is what a screen shows. Its counts of what is here are never lower than those of the view before it.
type View struct {
	State State
	Facts Facts
	Left  time.Duration // until all files are here; 0: not known, or only installs may be left
	Still bool          // no key does anything, so the lines name none

	said State // the furthest state so far, so that a pipe says each one once
}

// nothing says that the hub has nothing for this computer.
func (v View) nothing() bool {
	f := v.Facts
	return f.Last == nil && f.Session == nil && len(f.Elsewhere) == 0 && len(v.rows()) == 0
}

// Look makes the view of f that follows before (the zero View at first).
//
// Work that comes in later takes back "your work is here" and "everything is back", also when no count goes down. "You can
// go on now" stays once it was true, with the project and the session it was said of, until a newer one is here.
func Look(f Facts, before View) View {
	if !f.Listed {
		if !before.Facts.Listed {
			return View{Facts: Facts{Now: f.Now, Computer: f.Computer}}
		}
		// The hub does not answer: what was true stays on the screen, without a time.
		now := f.Now
		f = before.Facts
		f.Now, f.Speed = now, 0
		return View{State: before.State, Facts: f, said: before.said}
	}
	v := View{State: f.state()}
	f.Projects = f.Projects.after(before.Facts.Projects)
	f.Sessions = f.Sessions.after(before.Facts.Sessions)
	f.Setup = f.Setup.after(before.Facts.Setup)
	f.Tools = f.Tools.after(before.Facts.Tools)
	f.Ready = f.Ready.after(before.Facts.Ready)
	f.Rest = max(f.Rest, 0)
	if last := before.Facts; v.State == Coming && before.State >= GoOn && (last.Last != nil || last.Session != nil) {
		v.State = GoOn
		f.Newer = f.Newer || f.Session == nil || last.Session == nil || f.Session.ID != last.Session.ID
		f.Last, f.Session = last.Last, last.Session
	}
	v.Facts, v.said = f, before.said
	if !v.nothing() {
		v.said = max(v.said, v.State)
	}
	if v.State < WorkHere || !f.Coming { // then only installs may be left, and nobody knows how long they take
		v.Left = f.time(f.Projects.Left, f.Sessions.Left, f.Setup.Left, f.Tools.Left, f.Rest)
	}
	return v
}

// state is how far f is, by itself. Each state holds the one below it. A setup and tools alone are not "your work".
func (f Facts) state() State {
	work := f.Last != nil || f.Session != nil || f.Projects.All+f.Sessions.All+len(f.Elsewhere) > 0
	rest := !f.Setup.done() || f.toolsCome() || f.Rest > 0 || len(f.Failed) > 0
	switch {
	case f.Last != nil && !f.Last.Here,
		f.Session != nil && !f.Session.Here,
		f.Last == nil && f.Session == nil && !(f.Projects.done() && f.Sessions.done()),
		!work && rest:
		return Coming
	case !f.Projects.done() || !f.Sessions.done() || !f.Setup.done():
		return GoOn
	case rest:
		return WorkHere
	}
	return Everything
}

// toolsCome says that tools or projects still get ready by themselves.
func (f Facts) toolsCome() bool {
	return f.Coming || len(f.Notes) == 0 && !(f.Tools.done() && f.Ready.done())
}

// time is how long that many bytes take, or 0 when nobody can say.
func (f Facts) time(left ...int64) time.Duration {
	if f.Speed <= 0 {
		return 0
	}
	bytes := 0.0
	for _, n := range left {
		bytes += float64(n)
	}
	seconds := math.Ceil(bytes / float64(f.Speed))
	if seconds > (99 * 24 * time.Hour).Seconds() { // a speed near zero
		return 0
	}
	return time.Duration(seconds) * time.Second
}
