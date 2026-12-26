package restore

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"
)

var now = time.Date(2026, 12, 23, 9, 30, 0, 0, time.FixedZone("home", 3600)) // a Wednesday

func at(days, hour, minute int) time.Time {
	return time.Date(2026, 12, 23+days, hour, minute, 0, 0, now.Location())
}

const mb = 1 << 20

// facts are the first part of a restore: the last project is here, its newest session is not.
func facts() Facts {
	return Facts{
		Listed: true, Now: now, Computer: "MacBook-Air",
		Last:     &Project{Name: "shop", Here: true, Branches: 4, Changes: 12},
		Session:  &Session{ID: "s1", Title: "Fix the cart total", Project: "shop", Active: at(-1, 18, 40)},
		Projects: Count{Here: 1, All: 6, Left: 600 * mb},
		Sessions: Count{Here: 0, All: 18, Left: 1200 * mb},
		Setup:    Count{Here: 40, All: 230, Left: 300 * mb},
		Agents:   []string{"Claude"},
		Tools:    Count{Here: 0, All: 3},
		Rest:     3000 * mb,
		Speed:    5 * mb,
	}
}

func with(change func(*Facts)) Facts {
	f := facts()
	change(&f)
	return f
}

func sessionHere(f *Facts) {
	s := *f.Session
	s.Here = true
	f.Session, f.Sessions.Here = &s, max(f.Sessions.Here, 1)
}

func workHere(f *Facts) {
	sessionHere(f)
	f.Projects, f.Sessions, f.Setup = Count{Here: 6, All: 6}, Count{Here: 18, All: 18}, Count{Here: 230, All: 230}
}

func allHere(f *Facts) {
	workHere(f)
	f.Tools, f.Rest = Count{Here: 3, All: 3}, 0
}

func TestOrder(t *testing.T) {
	s := func(id, project string, days int, change ...func(*Session)) Session {
		s := Session{ID: id, Project: project, Active: at(days, 12, 0), LeftRest: 1}
		for _, c := range change {
			c(&s)
		}
		return s
	}
	here := func(s *Session) { s.Here = true }
	away := func(s *Session) { s.Elsewhere = "gpu-box" }
	bare := func(s *Session) { s.LeftRest = 0 }
	for _, c := range []struct {
		name     string
		sessions []Session
		want     string
	}{
		{"none", nil, ""},
		{"the project of the newest first, then all, then the subagent files",
			[]Session{s("old", "shop", -9), s("api", "api", -1), s("new", "shop", 0), s("web", "web", -3)},
			"new old api web new+ old+ api+ web+"},
		{"what is here has only its subagent files left",
			[]Session{s("a", "shop", 0, here), s("b", "api", -1), s("c", "shop", -2, here, bare)}, "b a+ b+"},
		{"the newest runs elsewhere: it stays, its project still leads",
			[]Session{s("a", "shop", 0, away), s("b", "api", -1), s("c", "shop", -2)}, "c b c+ b+"},
		{"the same time: always the same order",
			[]Session{s("b", "x", 0, bare), s("c", "x", 0, bare), s("a", "x", 0, bare)}, "a b c"},
		{"no time known comes last",
			[]Session{{ID: "z", Project: "x"}, s("a", "y", -400, bare)}, "a z"},
	} {
		t.Run(c.name, func(t *testing.T) {
			before := slices.Clone(c.sessions)
			var got []string
			for _, p := range Order(c.sessions) {
				if p.Rest {
					p.Session += "+"
				}
				got = append(got, p.Session)
			}
			if g := strings.Join(got, " "); g != c.want {
				t.Errorf("order %q, want %q", g, c.want)
			}
			if !slices.Equal(before, c.sessions) {
				t.Error("the caller's list changed")
			}
		})
	}
}

func TestOrderOfManySessions(t *testing.T) {
	var all []Session
	for i := range 2000 {
		all = append(all, Session{
			ID: fmt.Sprint(i), Project: fmt.Sprint("p", i%300), Active: now.Add(-time.Duration(i*7919%2000) * time.Hour), LeftRest: 1,
		})
	}
	pieces := Order(all)
	if len(pieces) != 4000 {
		t.Fatalf("%d pieces, want 4000", len(pieces))
	}
	seen := map[Piece]bool{}
	for i, p := range pieces {
		if seen[p] || p.Rest != (i >= 2000) {
			t.Fatalf("piece %d is %+v: twice, or in the wrong half", i, p)
		}
		seen[p] = true
	}
}

func TestState(t *testing.T) {
	for _, c := range []struct {
		name string
		f    Facts
		want State
	}{
		{"nothing was read yet", Facts{}, Coming},
		{"all counts are there, but the lists were not read", with(func(f *Facts) { allHere(f); f.Listed = false }), Coming},
		{"the last project comes", with(func(f *Facts) { sessionHere(f); f.Last.Here = false }), Coming},
		{"its session comes", facts(), Coming},
		{"both are here", with(sessionHere), GoOn},
		{"the last session is open elsewhere, the newest one that can come is on its way", with(func(f *Facts) { f.Newer, f.Elsewhere = true, []string{"gpu-box"} }), Coming},
		{"all sessions are open elsewhere", with(func(f *Facts) { f.Session, f.Sessions, f.Elsewhere = nil, Count{}, []string{"gpu-box"} }), GoOn},
		{"a project without a session", with(func(f *Facts) { f.Session = nil; f.Sessions = Count{} }), GoOn},
		{"one project is missing", with(func(f *Facts) { allHere(f); f.Projects.Here = 5 }), GoOn},
		{"one session is missing", with(func(f *Facts) { allHere(f); f.Sessions.Here = 17 }), GoOn},
		{"one file of the setup is missing", with(func(f *Facts) { allHere(f); f.Setup.Here = 229 }), GoOn},
		{"the counts are full, but bytes are missing", with(func(f *Facts) { allHere(f); f.Sessions.Left = 1 }), GoOn},
		{"all work", with(workHere), WorkHere},
		{"one tool is missing", with(func(f *Facts) { allHere(f); f.Tools.Here = 2 }), WorkHere},
		{"subagent files are missing", with(func(f *Facts) { allHere(f); f.Rest = 1 }), WorkHere},
		{"something failed", with(func(f *Facts) { allHere(f); f.Failed = []Failed{{What: "eslint"}} }), WorkHere},
		{"all", with(allHere), Everything},
		{"what cannot come is no part of it", with(func(f *Facts) { allHere(f); f.Cannot = []Cannot{{What: "1 session"}} }), Everything},
		{"nobody knows the last project", Facts{Listed: true, Projects: Count{Here: 1, All: 2}}, Coming},
		{"nobody knows the last session", Facts{Listed: true, Sessions: Count{Here: 1, All: 2}}, Coming},
		{"a setup alone is no work", Facts{Listed: true, Setup: Count{Here: 1, All: 2}}, Coming},
		{"a project gets ready", with(func(f *Facts) { allHere(f); f.Ready, f.Coming = Count{Here: 1, All: 2}, true }), WorkHere},
		{"a project is not ready, and nobody said why", with(func(f *Facts) { allHere(f); f.Ready = Count{Here: 1, All: 2} }), WorkHere},
		{"what does not come by itself has a line", with(func(f *Facts) {
			allHere(f)
			f.Tools, f.Ready, f.Notes = Count{Here: 2, All: 3}, Count{Here: 1, All: 2}, []Note{{Text: "x"}}
		}), Everything},
		{"one has a line, another one still comes", with(func(f *Facts) { allHere(f); f.Notes, f.Coming = []Note{{Text: "x"}}, true }), WorkHere},
		{"tools alone are no work", Facts{Listed: true, Tools: Count{Here: 1, All: 2}}, Coming},
	} {
		if got := Look(c.f, View{}).State; got != c.want {
			t.Errorf("%s: state %d, want %d", c.name, got, c.want)
		}
	}
}

// text is a view as a person reads it.
func text(v View, width int) string { return "\n" + strings.Join(v.Lines(width, false), "\n") + "\n" }

func TestLines(t *testing.T) {
	old := Cannot{What: "2 sessions", Computer: "MacBook-Pro", OffSince: at(-2, 8, 0)}
	for _, c := range []struct {
		name  string
		f     Facts
		width int
		want  string
	}{
		{"before the lists", Facts{Now: now}, 80, `
Looking for your projects.
`},
		{"an empty hub", Facts{Listed: true, Now: now}, 80, `
There is nothing to bring back yet.
`},
		{"nothing can come", Facts{Listed: true, Now: now, Cannot: []Cannot{old}}, 80, `
Nothing can come right now.
2 sessions are only on MacBook-Pro, off since Monday.
`},
		{"the last project comes", with(func(f *Facts) { f.Last.Here = false; f.Projects.Here = 0 }), 80, `
Your projects are coming.
Projects        0 of 6     about 2 min
Sessions        0 of 18    about 6 min
Claude's setup  40 of 230  about 7 min
Tools           0 of 3
`},
		{"its session comes", with(func(f *Facts) { f.Speed = 0 }), 80, `
Your last session comes next.
shop is here: 4 branches, 12 changes not committed
Projects        1 of 6
Sessions        0 of 18
Claude's setup  40 of 230
Tools           0 of 3
`},
		{"a newer project cannot come", with(func(f *Facts) {
			*f = Facts{Listed: true, Now: now, Last: &Project{Name: "api"}, Newer: true, Projects: Count{Here: 2, All: 6}}
			f.Cannot = []Cannot{{What: "shop", Computer: "MacBook-Pro", OffSince: at(-2, 8, 0)}}
		}), 80, `
Your projects are coming.
Projects  2 of 6
shop is only on MacBook-Pro, off since Monday.
`},
		{"a newer session cannot come", Facts{
			Listed: true, Now: now, Session: &Session{ID: "s0"}, Newer: true, Sessions: Count{Here: 0, All: 17}, Cannot: []Cannot{old},
		}, 80, `
Your newest session that can come is next.
Sessions  0 of 17
2 sessions are only on MacBook-Pro, off since Monday.
`},
		{"go on", with(func(f *Facts) { sessionHere(f); f.Cannot = []Cannot{old} }), 80, `
You can go on now. Enter opens your last session.
shop is here: 4 branches, 12 changes not committed
Your last session: Fix the cart total, yesterday at 18:40
Projects        1 of 6     about 2 min
Sessions        1 of 18    about 6 min
Claude's setup  40 of 230  about 7 min
Tools           0 of 3
2 sessions are only on MacBook-Pro, off since Monday.
`},
		{"go on, 50", with(func(f *Facts) { sessionHere(f); f.Cannot = []Cannot{old} }), 50, `
You can go on now. Enter opens your last session.
shop is here: 4 branches, 12 changes not committed
Your last session: Fix the cart total, yesterday
at 18:40
Projects        1 of 6     about 2 min
Sessions        1 of 18    about 6 min
Claude's setup  40 of 230  about 7 min
Tools           0 of 3
2 sessions are only on MacBook-Pro, off since
Monday.
`},
		{"go on, 35", with(func(f *Facts) { sessionHere(f); f.Cannot = []Cannot{old} }), 35, `
You can go on now.
Enter opens your last session.
shop is here: 4 branches, 12
changes not committed
Your last session: Fix the cart
total, yesterday at 18:40
Projects        1 of 6     2 min
Sessions        1 of 18    6 min
Claude's setup  40 of 230  7 min
Tools           0 of 3
2 sessions are only on MacBook-Pro,
off since Monday.
`},
		{"the work is here", with(workHere), 80, `
Your work is here. The rest comes by itself, about 10 min.
Enter opens your last session.
shop is here: 4 branches, 12 changes not committed
Your last session: Fix the cart total, yesterday at 18:40
Projects        6 of 6
Sessions        18 of 18
Claude's setup  230 of 230
Tools           0 of 3
`},
		{"all is here", with(allHere), 80, `
Everything is back on MacBook-Air. Enter opens your last session.
shop is here: 4 branches, 12 changes not committed
Your last session: Fix the cart total, yesterday at 18:40
Projects        6 of 6
Sessions        18 of 18
Claude's setup  230 of 230
Tools           3 of 3
`},
		{"all that can come", with(func(f *Facts) {
			allHere(f)
			f.Session = nil
			f.Cannot = []Cannot{old, {What: "big.zip", Why: "the disk is full"}}
		}), 80, `
Everything that can come is back on MacBook-Air.
shop is here: 4 branches, 12 changes not committed
Projects        6 of 6
Sessions        18 of 18
Claude's setup  230 of 230
Tools           3 of 3
2 sessions are only on MacBook-Pro, off since Monday.
big.zip does not come: the disk is full.
`},
		{"one project without a session", Facts{
			Listed: true, Now: now, Computer: "MacBook-Air", Projects: Count{Here: 1, All: 1},
			Last: &Project{Name: "shop", Here: true, Branches: -1, Changes: -1},
		}, 80, `
Everything is back on MacBook-Air.
shop is here
Projects  1 of 1
`},
		{"sessions elsewhere, something failed", with(func(f *Facts) {
			workHere(f)
			f.Agents, f.Tools = []string{"Claude", "Codex"}, Count{Here: 2, All: 3}
			f.Last.Branches, f.Last.Changes = 1, 1
			f.Newer, f.Elsewhere = true, []string{"gpu-box", "gpu-box"}
			f.Failed = []Failed{{What: "eslint", Fix: "npm login"}}
		}), 80, `
Your work is here. Enter opens your newest session here.
shop is here: 1 branch, 1 change not committed
Your newest session here: Fix the cart total, yesterday at 18:40
Projects       6 of 6
Sessions       18 of 18
Agents' setup  230 of 230
Tools          2 of 3
2 sessions are open on gpu-box and stay there.
eslint is not here yet. To fix it: npm login
`},
		{"projects get ready", with(func(f *Facts) {
			allHere(f)
			f.Tools, f.Ready, f.Coming = Count{Here: 31, All: 43}, Count{Here: 4, All: 6}, true
			f.Terminal = &Terminal{Project: "shop", Tool: "Node 22", Line: `export PATH='/Users/me/.lunafold/tools/path/shop-1/node/bin':"$PATH"`}
		}), 80, `
Your work is here. The rest comes by itself. Enter opens your last session.
shop is here: 4 branches, 12 changes not committed
For Node 22 of shop in this window, paste:
export PATH='/Users/me/.lunafold/tools/path/shop-1/node/bin':"$PATH"
Your last session: Fix the cart total, yesterday at 18:40
Projects        6 of 6
Sessions        18 of 18
Claude's setup  230 of 230
Tools           31 of 43
Projects ready  4 of 6
`},
		{"no Homebrew, 35", with(func(f *Facts) {
			allHere(f)
			f.Session = nil
			f.Ready, f.Notes = Count{Here: 6, All: 6}, Notes(nil, Homebrew{Missing: 38})
			f.Terminal = &Terminal{Project: "api", Tool: "Go 1.27", Line: "export PATH=x"} // of the project that the command was started in
		}), 35, `
Everything that can come is back on
MacBook-Air.
shop is here: 4 branches, 12
changes not committed
For Go 1.27 of api in this window,
paste:
export PATH=x
Projects        6 of 6
Sessions        18 of 18
Claude's setup  230 of 230
Tools           3 of 3
Projects ready  6 of 6
38 of your tools come from
Homebrew, which is not here.
To fix it: /bin/bash -c "$(curl -fsSL https://raw.githubusercontent.com/Homebrew/install/HEAD/install.sh)"
`},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := text(Look(c.f, View{}), c.width); got != c.want {
				t.Errorf("got%swant%s", got, c.want)
			}
		})
	}
}

func TestManyNotesAreCounted(t *testing.T) {
	f := with(allHere)
	for i := range 300 {
		f.Cannot = append(f.Cannot, Cannot{What: fmt.Sprint("p", i), Why: "it is on another disk"})
		f.Failed = append(f.Failed, Failed{What: fmt.Sprint("tool", i)})
	}
	lines := Look(f, View{}).Lines(80, false)
	if len(lines) > 20 || strings.Count(strings.Join(lines, "\n"), "And 297 more.") != 2 {
		t.Errorf("%d lines:\n%s", len(lines), strings.Join(lines, "\n"))
	}
}

func TestColorOnlyStresses(t *testing.T) {
	for _, f := range []Facts{facts(), with(sessionHere), with(workHere), with(allHere)} {
		for _, width := range []int{80, 50, 35} {
			v := Look(f, View{})
			colored := strings.Join(v.Lines(width, true), "\n")
			if !strings.Contains(colored, bold) {
				t.Error("no colour")
			}
			if got := strings.NewReplacer(bold, "", dim, "", green, "", plain, "").Replace(colored); got != strings.Join(v.Lines(width, false), "\n") {
				t.Errorf("width %d: colour changes the text:\n%s", width, got)
			}
		}
	}
}

// check fails for a line that a terminal must not get.
func check(t *testing.T, lines []string, width int) {
	t.Helper()
	for _, l := range lines {
		if cells(l) > width {
			t.Errorf("%d cells at width %d: %q", cells(l), width, l)
		}
		for _, r := range l {
			if unicode.IsControl(r) || unicode.In(r, unicode.Bidi_Control, unicode.Cf, unicode.Zl, unicode.Zp) {
				t.Errorf("a raw %U in %q", r, l)
			}
		}
	}
}

func TestNamesOfOthersAreSafe(t *testing.T) {
	names := []string{
		strings.Repeat("a\x1b[2J\u202e\u2066b\r\n\x00\u009b", 30)[:200],
		strings.Repeat("x", 200), strings.Repeat("the cart ", 25), strings.Repeat("日本語", 70), strings.Repeat("👩‍💻", 60),
		"e" + strings.Repeat("\u0301", 200), "\xff\xfe\xfd", "\u2028\u2029\u200f", "", "\u200b", "שלום", "\u1112\u1161\u11ab",
	}
	for _, n := range names {
		f := with(func(f *Facts) {
			sessionHere(f)
			f.Computer, f.Last.Name, f.Session.Title, f.Agents = n, n, n, []string{n}
			f.Elsewhere = []string{n}
			f.Cannot = []Cannot{{What: n, Computer: n, OffSince: now}, {What: n, Why: n}, {What: n}}
			f.Failed = []Failed{{What: n, Fix: n}}
			// Two without a command, which is never cut: TestACommandIsShownAsItIsOrNotAtAll.
			f.Notes = Notes([]Trouble{{Project: n, Kind: NoTool, Name: n, Said: n}, {Project: n, Kind: NoRoom, Said: n}}, Homebrew{})
			f.Ready = Count{Here: 1, All: 2}
		})
		for _, change := range []func(*Facts){func(*Facts) {}, allHere, func(f *Facts) { f.Failed = nil; allHere(f) }, func(f *Facts) { f.Last = &Project{Name: n} }, func(f *Facts) { f.Session, f.Newer = &Session{Title: n}, true }} {
			g := f
			change(&g)
			v := Look(g, View{})
			for _, width := range []int{200, 80, 50, 35, 20, 7, 2, 1} {
				check(t, v.Lines(width, false), width)
			}
			check(t, v.Lines(0, false), 80)
			line := v.Change(View{})
			news := strings.Split(line, "\n") // each note stands on a line of its own, and no name breaks one
			if len(news) != 3 {
				t.Errorf("%d lines: %q", len(news), line)
			}
			check(t, news, 2000)
		}
	}
	if got := visible("a\x1b[31m\u202eb\tc\u200d\n"); got != "a�[31m�b c" {
		t.Errorf("visible: %q", got)
	}
}

func TestTimeLeft(t *testing.T) {
	left := func(speed int64) string { return about(Look(with(func(f *Facts) { f.Speed = speed }), View{}).Left) }
	for speed, want := range map[int64]string{
		5 * mb: "about 17 min", 500 * mb: "under 1 min", mb: "about 85 min", mb / 2: "about 3 h", mb / 50: "about 3 days",
		0: "", 1: "", -5: "", 1 << 62: "under 1 min",
	} {
		if got := left(speed); got != want {
			t.Errorf("speed %d: %q, want %q", speed, got, want)
		}
	}
	v := Look(facts(), View{})
	for _, f := range []Facts{with(func(f *Facts) { f.Speed = 0 }), {Now: now, Speed: 5 * mb}} { // the line is slow, or the hub is away
		v = Look(f, v)
		if s := text(v, 80); strings.Contains(s, "min") || !strings.Contains(s, "0 of 18") {
			t.Errorf("a time without a steady speed, or no counts:%s", s)
		}
	}
}

func TestDays(t *testing.T) {
	for _, c := range []struct {
		t    time.Time
		want string
	}{
		{at(0, 0, 0), "today"}, {at(-1, 23, 59), "yesterday"}, {at(-2, 0, 0), "Monday"}, {at(-6, 0, 0), "Thursday"}, {at(-7, 0, 0), "December 16"},
		{at(0, 23, 0), "today"}, {at(3, 0, 0), "December 26"}, // the clock jumped back
		{at(-400, 0, 0), "November 18, 2025"}, {time.Time{}, ""},
		{time.Date(2026, 12, 22, 23, 30, 0, 0, time.UTC), "today"}, // it is 0:30 at home
	} {
		if got := day(c.t, now); got != c.want {
			t.Errorf("%s: %q, want %q", c.t, got, c.want)
		}
	}
	if day(now, time.Time{}) != "" {
		t.Error("a day without a clock")
	}
	for off, want := range map[time.Time]string{
		at(0, 8, 5): "off since 08:05", at(-1, 8, 0): "off since yesterday", at(1, 8, 0): "which is off", {}: "",
	} {
		if got := since(off, now); got != want {
			t.Errorf("%s: %q, want %q", off, got, want)
		}
	}
}

// A run from the first look to the end, with an old laptop that is off, comes back and goes on working.
func TestPipe(t *testing.T) {
	old := []Cannot{{What: "2 sessions", Computer: "MacBook-Pro", OffSince: at(-2, 8, 0)}}
	var v View
	for i, c := range []struct {
		f    Facts
		want string
	}{
		{Facts{Now: now}, ""},
		{with(func(f *Facts) { f.Last.Here = false; f.Projects.Here, f.Setup.Here, f.Cannot = 0, 0, old }),
			"Your projects are coming. Projects 0 of 6 · Sessions 0 of 18 · Claude's setup 0 of 230 · Tools 0 of 3 · about 17 min. 2 sessions are only on MacBook-Pro, off since Monday."},
		{with(func(f *Facts) { f.Last.Here = false; f.Projects.Here, f.Setup.Here, f.Cannot = 0, 1, old }), ""},
		{with(func(f *Facts) { f.Setup.Here, f.Cannot = 1, old }),
			"shop is here: 4 branches, 12 changes not committed. Projects 1 of 6 · Sessions 0 of 18 · Claude's setup 1 of 230 · Tools 0 of 3 · about 17 min."},
		{with(func(f *Facts) { sessionHere(f); f.Setup.Here, f.Cannot = 1, old }),
			"Your last session: Fix the cart total, yesterday at 18:40. You can go on now."},
		// The old laptop is back: its two sessions come too.
		{with(func(f *Facts) { sessionHere(f); f.Setup.Here = 1; f.Sessions.All = 20 }),
			"Projects 1 of 6 · Sessions 1 of 20 · Claude's setup 1 of 230 · Tools 0 of 3 · about 17 min."},
		{with(func(f *Facts) { workHere(f); f.Sessions = Count{Here: 20, All: 20} }),
			"Your work is here. The rest comes by itself, about 10 min. Projects 6 of 6 · Sessions 20 of 20 · Claude's setup 230 of 230 · Tools 0 of 3 · about 10 min."},
		// New work there: one session more, and then it is here.
		{with(func(f *Facts) { workHere(f); f.Sessions = Count{Here: 20, All: 21, Left: mb} }), ""},
		{with(func(f *Facts) { allHere(f); f.Sessions = Count{Here: 21, All: 21} }),
			"Everything is back on MacBook-Air. Projects 6 of 6 · Sessions 21 of 21 · Claude's setup 230 of 230 · Tools 3 of 3."},
		{with(func(f *Facts) { allHere(f); f.Sessions = Count{Here: 21, All: 21} }), ""},
		{Facts{Now: now}, ""}, // the hub is away
	} {
		next := Look(c.f, v)
		if got := next.Change(v); got != c.want {
			t.Errorf("step %d:\n got %q\nwant %q", i, got, c.want)
		}
		v = next
	}
}

func TestPipeAfterAnEmptyHub(t *testing.T) {
	v := Look(Facts{Listed: true, Now: now}, View{})
	if got := v.Change(View{}); got != "There is nothing to bring back yet." {
		t.Errorf("%q", got)
	}
	next := Look(facts(), v)
	if next.State != Coming || !strings.Contains(next.Change(v), "Your last session comes next.") {
		t.Errorf("state %d, %q", next.State, next.Change(v))
	}
	done := Look(with(allHere), next)
	if !strings.Contains(done.Change(next), "Everything is back on MacBook-Air.") {
		t.Errorf("%q", done.Change(next))
	}
}

func TestPipeOfManySessionsIsShort(t *testing.T) {
	var v View
	lines := 0
	for i := range 2001 {
		next := Look(with(func(f *Facts) {
			sessionHere(f)
			f.Projects = Count{Here: 300, All: 300}
			f.Sessions = Count{Here: i, All: 2000}
		}), v)
		if next.Change(v) != "" {
			lines++
		}
		v = next
	}
	if lines < 10 || lines > 13 {
		t.Errorf("%d lines", lines)
	}
}

// The offer to go on stays when newer work appears elsewhere, until that is here.
func TestGoOnStays(t *testing.T) {
	v := Look(with(sessionHere), View{})
	newer := with(func(f *Facts) {
		f.Last = &Project{Name: "api"}
		f.Session = &Session{ID: "s2", Title: "Add the login", Active: at(0, 9, 0)}
		f.Sessions = Count{Here: 1, All: 19}
	})
	v = Look(newer, v)
	if v.State != GoOn || v.Facts.Last.Name != "shop" || v.Facts.Session.ID != "s1" {
		t.Fatalf("state %d, %+v, %+v", v.State, v.Facts.Last, v.Facts.Session)
	}
	if got := text(v, 80); !strings.Contains(got, "Enter opens your newest session here.") || !strings.Contains(got, "\nYour newest session here: Fix the cart total") {
		t.Errorf("it is not his last one any more:%s", got)
	}
	newer.Last = &Project{Name: "api", Here: true}
	newer.Session = &Session{ID: "s2", Title: "Add the login", Active: at(0, 9, 0), Here: true}
	next := Look(newer, v)
	if got := next.Change(v); got != "api is here. Your last session: Add the login, today at 09:00." {
		t.Errorf("%q", got)
	}
}

// What was here once stays counted, and the total stays true. A new file of it takes back what is not true any more.
func TestNewFileOfWhatIsHere(t *testing.T) {
	v := Look(with(allHere), View{})
	next := Look(with(func(f *Facts) { allHere(f); f.Last.Here, f.Projects = false, Count{Here: 5, All: 6, Left: 5 * mb} }), v)
	got := text(next, 80)
	if next.State != GoOn || !strings.Contains(got, "Projects        6 of 6      under 1 min\n") || !strings.Contains(got, "Your last session: ") {
		t.Errorf("state %d:%s", next.State, got)
	}
	if line := next.Change(v); line != "" {
		t.Errorf("%q", line)
	}
	next = Look(with(func(f *Facts) { allHere(f); f.Projects = Count{Here: 5, All: 7, Left: 5 * mb} }), next)
	if got := text(next, 80); !strings.Contains(got, "Projects        6 of 7      under 1 min\n") {
		t.Errorf("one project more:%s", got)
	}
}

// Whatever comes in: no count goes down, the total is true, and no state is early.
func TestAnyFacts(t *testing.T) {
	seed := rand.Uint64()
	t.Logf("seed %d", seed)
	r := rand.New(rand.NewPCG(seed, 0))
	count := func() Count {
		all := r.IntN(5)
		return Count{Here: r.IntN(all+3) - 1, All: all, Left: int64(r.IntN(3)-1) * mb}
	}
	var v View
	for range 20000 {
		f := Facts{
			Listed: r.IntN(5) > 0, Now: now.Add(time.Duration(r.IntN(400)-200) * time.Hour), Projects: count(), Sessions: count(), Setup: count(), Tools: count(),
			Ready: count(), Coming: r.IntN(4) == 0,
			Rest: int64(r.IntN(2)), Speed: int64(r.IntN(4)-1) * mb,
		}
		if r.IntN(2) == 0 {
			f.Last = &Project{Name: fmt.Sprint(r.IntN(3)), Here: r.IntN(2) == 0}
		}
		if r.IntN(2) == 0 {
			f.Session = &Session{ID: fmt.Sprint(r.IntN(3)), Title: "t", Active: now, Here: r.IntN(2) == 0}
		}
		next := Look(f, v)
		full := true
		for _, c := range []struct{ was, is, given Count }{
			{v.Facts.Projects, next.Facts.Projects, f.Projects}, {v.Facts.Sessions, next.Facts.Sessions, f.Sessions},
			{v.Facts.Setup, next.Facts.Setup, f.Setup}, {v.Facts.Tools, next.Facts.Tools, f.Tools}, {v.Facts.Ready, next.Facts.Ready, f.Ready},
		} {
			if c.is.Here < c.was.Here || c.is.Here > c.is.All {
				t.Fatalf("%+v after %+v", c.is, c.was)
			}
			if f.Listed && c.is.All != max(c.given.All, c.is.Here) {
				t.Fatalf("%+v is shown as %+v", c.given, c.is)
			}
			full = full && c.given.done()
		}
		if f.Listed && next.State == WorkHere && !(f.Projects.done() && f.Sessions.done() && f.Setup.done()) {
			t.Fatalf("your work is here, with %+v", f)
		}
		if f.Listed && next.State == Everything && !(full && f.Rest == 0 && !f.Coming) {
			t.Fatalf("everything is back, with %+v", f)
		}
		if next.State >= GoOn && v.State == Coming && (f.Last != nil && !f.Last.Here || f.Session != nil && !f.Session.Here) {
			t.Fatalf("go on, with %+v", f)
		}
		if f.Speed <= 0 && next.Left != 0 {
			t.Fatal("a time without a speed")
		}
		for _, width := range []int{80, 50, 35} {
			check(t, next.Lines(width, false), width)
		}
		check(t, []string{next.Change(v)}, 1000)
		if r.IntN(50) == 0 {
			next = View{}
		}
		v = next
	}
}
