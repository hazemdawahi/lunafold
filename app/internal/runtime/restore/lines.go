package restore

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultWidth = 80 // of a terminal that does not say its width
	pipeName     = 60 // cells of a name in a pipe, which has no width
	maxNotes     = 3  // lines of what cannot come, and of what failed; the others are counted
)

// Lines are the view's lines for a terminal of that width: the headline, the last project and session once they are here,
// at most five counts, then what stays elsewhere, what cannot come, what failed and what the owner can do for his tools. No
// line is wider, but for a command to copy.
func (v View) Lines(width int, color bool) []string {
	if width < 1 {
		width = DefaultWidth
	}
	var lines []string
	for _, l := range flow(v.headline(!v.Still), width) {
		lines = append(lines, paint(bold, l, color))
	}
	add := func(s string) {
		if s != "" {
			lines = append(lines, flow([]string{s}, width)...)
		}
	}
	if p := v.project(width); p != "" {
		add(p)
		if t := v.Facts.Terminal; t != nil {
			lines = append(lines, t.Lines(width)...)
		}
	}
	add(v.session(width))
	lines = append(lines, v.counts(width, color)...)
	add(v.elsewhere())
	for _, l := range v.Facts.Values {
		add(l)
	}
	for _, notes := range [][]string{
		v.cannot(func(Cannot) bool { return true }),
		v.failed(func(Failed) bool { return true }),
	} {
		for _, n := range notes[:min(len(notes), maxNotes)] {
			add(n)
		}
		if more := len(notes) - maxNotes; more > 0 {
			add(fmt.Sprintf("And %d more.", more))
		}
	}
	all := v.Facts.lines()
	notes := all
	if !v.Still { // a screen that is written again and again has to fit
		notes = notes[:min(len(notes), maxNotes)]
	}
	for _, n := range notes {
		lines = append(lines, n.Lines(width)...)
	}
	if more := len(all) - len(notes); more > 0 {
		add(fmt.Sprintf("And %d more. See them: lunafold back", more))
	}
	return lines
}

// Change is one line for a pipe with what is new since before, or "". Notes with a command to copy stand on lines of their
// own below it. A count is news when it is complete or a tenth
// further, so 2,000 sessions make about ten lines.
func (v View) Change(before View) string {
	if !v.Facts.Listed {
		return ""
	}
	f, b := v.Facts, before.Facts
	first := !b.Listed || before.nothing() && !v.nothing()
	var news []string
	if p := f.Last; p != nil && p.Here && (b.Last == nil || !b.Last.Here || b.Last.Name != p.Name) {
		news = append(news, end(v.project(0)))
	}
	if s := f.Session; s != nil && (b.Session == nil || b.Session.ID != s.ID || b.Session.Here != s.Here) {
		if line := v.session(0); line != "" {
			news = append(news, end(line))
		}
	}
	if first || v.said > before.said {
		news = append(news, v.headline(false)...)
	}
	cannot := v.cannot(func(c Cannot) bool {
		return !slices.ContainsFunc(b.Cannot, func(o Cannot) bool {
			return o.What == c.What && o.Computer == c.Computer && o.Why == c.Why
		})
	})
	counted := first || len(cannot) > 0 || len(f.Cannot) != len(b.Cannot)
	old := before.rows()
	for _, r := range v.rows() {
		i := slices.IndexFunc(old, func(o row) bool { return o.kind == r.kind })
		counted = counted || i < 0 || r.Here > old[i].Here && r.tenth() > old[i].tenth()
	}
	if counted {
		var parts []string
		for _, r := range v.rows() {
			parts = append(parts, r.label+" "+r.count())
		}
		if t := about(v.Left); t != "" && !f.Coming {
			parts = append(parts, t)
		}
		if len(parts) > 0 {
			news = append(news, end(strings.Join(parts, " · ")))
		}
	}
	if s := v.elsewhere(); s != "" && s != before.elsewhere() {
		news = append(news, s)
	}
	news = append(news, cannot...)
	news = append(news, v.failed(func(x Failed) bool { return !slices.Contains(b.Failed, x) })...)
	if !slices.Equal(f.Values, b.Values) && len(f.Values) > 0 {
		news = append(news, inOne(f.Values))
	}
	var lines []string
	if len(news) > 0 {
		lines = append(lines, strings.Join(news, " "))
	}
	said := b.lines()
	for _, n := range f.lines() {
		if !slices.Contains(said, n) {
			lines = append(lines, n.Lines(math.MaxInt)...)
		}
	}
	return strings.Join(lines, "\n")
}

// lines are the notes, then those that wait for nobody.
func (f Facts) lines() []Note { return slices.Concat(f.Notes, f.Told) }

// headline is the first line in sentences. keys: with what a key does.
func (v View) headline(keys bool) []string {
	f := v.Facts
	var s []string
	switch {
	case !f.Listed:
		return []string{"Looking for your projects."}
	case v.nothing() && len(f.Cannot)+len(f.Failed)+len(f.Notes) > 0:
		return []string{"Nothing can come right now."}
	case v.nothing():
		return []string{"There is nothing to bring back yet."}
	case v.State == Coming && f.Last != nil && !f.Last.Here:
		return []string{"Your projects are coming."}
	case v.State == Coming && f.Session != nil && f.Newer:
		return []string{"Your newest session that can come is next."}
	case v.State == Coming && f.Session != nil:
		return []string{"Your last session comes next."}
	case v.State == Coming && f.Projects.All+f.Sessions.All > 0:
		return []string{"Your projects are coming."}
	case v.State == Coming:
		return []string{"Your setup is coming."}
	case v.State == GoOn:
		s = append(s, "You can go on now.")
	case v.State == WorkHere:
		if len(f.Cannot) > 0 {
			s = append(s, "All your work that can come is here.")
		} else {
			s = append(s, "Your work is here.")
		}
		if len(f.Failed) == 0 && (f.Rest > 0 || f.toolsCome()) {
			rest := "The rest comes by itself"
			if t := about(v.Left); t != "" {
				rest += ", " + t
			}
			s = append(s, rest+".")
		}
	default:
		what := "Everything is back"
		if len(f.Cannot)+len(f.Notes) > 0 || f.ValuesOff {
			what = "Everything that can come is back"
		}
		s = append(s, what+" on "+name(f.Computer, "this computer", 40)+".")
	}
	if keys && f.Session != nil && f.Session.Here {
		s = append(s, "Enter opens your "+f.session()+".")
	}
	return s
}

// session is what the session that is here is called.
func (f Facts) session() string {
	if f.Newer {
		return "newest session here"
	}
	return "last session"
}

// project is "shop is here: 4 branches, 12 changes not committed", or "" while it is not. Width 0 is a pipe.
func (v View) project(width int) string {
	p := v.Facts.Last
	if p == nil || !p.Here {
		return ""
	}
	var facts []string
	if p.Branches > 0 {
		facts = append(facts, plural(p.Branches, "branch", "branches"))
	}
	if p.Changes > 0 {
		facts = append(facts, plural(p.Changes, "change", "changes")+" not committed")
	}
	after := " is here"
	if len(facts) > 0 {
		after += ": " + strings.Join(facts, ", ")
	}
	return fit("", name(p.Name, "Your project", 0), after, width)
}

// session is "Your last session: Fix the cart total, yesterday at 18:40", or "" while it is not here.
func (v View) session(width int) string {
	s := v.Facts.Session
	if s == nil || !s.Here {
		return ""
	}
	when := day(s.Active, v.Facts.Now)
	if when != "" {
		when += " at " + s.Active.In(v.Facts.Now.Location()).Format("15:04")
	}
	title := name(s.Title, "", 0)
	if title != "" && when != "" {
		when = ", " + when
	}
	if title+when == "" {
		return ""
	}
	return fit("Your "+v.Facts.session()+": ", title, when, width)
}

// elsewhere counts the sessions that stay where they are.
func (v View) elsewhere() string {
	at := v.Facts.Elsewhere
	if len(at) == 0 {
		return ""
	}
	where := "other machines"
	if !slices.ContainsFunc(at, func(m string) bool { return m != at[0] }) {
		where = name(at[0], "another machine", 40)
	}
	if len(at) == 1 {
		return "1 session is open on " + where + " and stays there."
	}
	return fmt.Sprintf("%d sessions are open on %s and stay there.", len(at), where)
}

// cannot are the sentences of what cannot come and pick wants.
func (v View) cannot(pick func(Cannot) bool) []string {
	var out []string
	for _, c := range v.Facts.Cannot {
		if !pick(c) {
			continue
		}
		what, one := subject(c.What)
		var s string
		if c.Computer != "" {
			s = what + verb(one, " is", " are") + " only on " + name(c.Computer, "", 40)
			if since := since(c.OffSince, v.Facts.Now); since != "" {
				s += ", " + since
			}
		} else {
			s = what + verb(one, " does", " do") + " not come"
			if why := visible(c.Why); why != "" {
				s += ": " + why
			}
		}
		out = append(out, end(s))
	}
	return out
}

// failed are the sentences of what did not work and pick wants.
func (v View) failed(pick func(Failed) bool) []string {
	var out []string
	for _, x := range v.Facts.Failed {
		if !pick(x) {
			continue
		}
		what, one := subject(x.What)
		s := what + verb(one, " is", " are") + " not here yet."
		if fix := visible(x.Fix); fix != "" {
			// No full stop after it: it can be a command.
			s += " To fix it: " + fix
		}
		out = append(out, s)
	}
	return out
}

type row struct {
	Count
	kind  int
	label string
	time  time.Duration // until this line is complete
}

func (r row) count() string { return fmt.Sprintf("%d of %d", r.Here, r.All) }
func (r row) tenth() int    { return r.Here * 10 / max(r.All, 1) }

// rows are the counts, without those of nothing. They come one after the other over one line, so the time of each holds
// the bytes of those above it.
func (v View) rows() []row {
	f := v.Facts
	setup := "Setup"
	switch len(f.Agents) {
	case 0:
	case 1:
		setup = name(f.Agents[0], "Agent", 20) + "'s setup"
	default:
		setup = "Agents' setup"
	}
	var rows []row
	var left int64
	for i, r := range []row{
		{Count: f.Projects, label: "Projects"},
		{Count: f.Sessions, label: "Sessions"},
		{Count: f.Setup, label: setup},
		{Count: f.Tools, label: "Tools"},
		{Count: f.Ready, label: "Projects ready"},
	} {
		if r.All == 0 {
			continue
		}
		left += r.Left
		r.kind = i
		if r.Left > 0 {
			r.time = f.time(left)
		}
		rows = append(rows, r)
	}
	return rows
}

// counts are the lines of rows in columns. A narrow screen loses "about" first, then a space, then the time.
func (v View) counts(width int, color bool) []string {
	rows := v.rows()
	labels, counts := 0, 0
	for _, r := range rows {
		labels, counts = max(labels, cells(r.label)), max(counts, cells(r.count()))
	}
	type look struct {
		gap  int
		time func(time.Duration) string
	}
	short := func(d time.Duration) string { return strings.TrimPrefix(about(d), "about ") }
	none := func(time.Duration) string { return "" }
	var out []string
	for _, l := range []look{{2, about}, {2, short}, {1, short}, {1, none}} {
		out = out[:0]
		fits := true
		for _, r := range rows {
			head := r.label + strings.Repeat(" ", labels-cells(r.label)+l.gap)
			count, t := r.count(), l.time(r.time)
			space := ""
			if t != "" {
				space = strings.Repeat(" ", counts-cells(count)+l.gap)
			}
			fits = fits && cells(head+count+space+t) <= width
			if r.done() {
				count = paint(green, count, color)
			}
			out = append(out, head+count+space+paint(dim, t, color))
		}
		if fits {
			return out
		}
	}
	out = out[:0]
	for _, r := range rows { // narrower than any terminal
		out = append(out, flow([]string{r.label + " " + r.count()}, width)...)
	}
	return out
}

// about is a time left in words, rounded up; "" when it is not known.
func about(d time.Duration) string {
	up := func(unit time.Duration) int { return int((d + unit - 1) / unit) }
	switch {
	case d <= 0:
		return ""
	case d < time.Minute:
		return "under 1 min"
	case d <= 99*time.Minute:
		return fmt.Sprintf("about %d min", up(time.Minute))
	case d <= 48*time.Hour:
		return fmt.Sprintf("about %d h", up(time.Hour))
	}
	return fmt.Sprintf("about %d days", up(24*time.Hour))
}

// day names the day of t as somebody at now would. A clock that jumped can put t after now: then it is a date.
func day(t, now time.Time) string {
	if t.IsZero() || now.IsZero() {
		return ""
	}
	t = t.In(now.Location())
	date := func(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC) }
	switch days := int(date(now).Sub(date(t)).Hours() / 24); {
	case days == 0:
		return "today"
	case days == 1:
		return "yesterday"
	case days > 1 && days < 7:
		return t.Format("Monday")
	case t.Year() == now.Year():
		return t.Format("January 2")
	}
	return t.Format("January 2, 2006")
}

// since is "off since Monday"; "" when it is on, or nobody knows.
func since(t, now time.Time) string {
	switch d := day(t, now); {
	case d == "":
		return ""
	case t.After(now):
		return "which is off"
	case d == "today":
		return "off since " + t.In(now.Location()).Format("15:04")
	default:
		return "off since " + d
	}
}

func plural(n int, one, many string) string { return strconv.Itoa(n) + " " + verb(n == 1, one, many) }

func verb(one bool, is, are string) string {
	if one {
		return is
	}
	return are
}

// subject is what a sentence is about, and whether it is one thing: "1 session" and a name are, "2 sessions" is not.
func subject(s string) (what string, one bool) {
	what = name(s, "Something", 40)
	number, _, _ := strings.Cut(what, " ")
	n, err := strconv.Atoi(number)
	return what, err != nil || n == 1
}

// end closes a sentence.
func end(s string) string {
	if strings.HasSuffix(s, ".") || strings.HasSuffix(s, "!") || strings.HasSuffix(s, "?") {
		return s
	}
	return s + "."
}
