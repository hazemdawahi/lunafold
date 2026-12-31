package tray

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
)

func titles(p *Projects) (out []string) {
	for _, r := range p.Rows() {
		if r.Title != "" {
			out = append(out, r.Title)
		}
	}
	return out
}

func TestProjectRows(t *testing.T) {
	ctx := context.Background()
	f := &fakeDaemon{projects: []contract.LocalProject{
		{SpaceID: "s", Path: "backend", Name: "backend", Place: contract.PlaceAll, Servers: []string{"gpu-box"}},
		{SpaceID: "s", Path: "shop/site", Name: "site", Place: contract.PlaceHere, HubCopy: true},
		{SpaceID: "s", Path: "blog/site", Name: "site", Place: contract.PlaceElsewhere, DeviceName: "MacBook Air", HubCopy: true},
	}}
	p := NewProjects(f)
	p.Look(ctx)
	rows := p.Rows()
	if got := titles(p); !slices.Equal(got, []string{"backend", "shop/site · This computer only", "blog/site · Only on MacBook Air"}) {
		t.Fatalf("rows %q", got)
	}
	if r := rows[0]; r.Line != "All computers + gpu-box" || !r.Keep || r.Ask != "" {
		t.Errorf("a project that syncs: %+v", r)
	}
	if r := rows[1]; r.Line != "This computer only" || r.Keep || r.Ask != "site goes to your hub and to all your computers. Sync again?" ||
		!slices.Equal(r.Notes, []string{statustext.HubCopy}) {
		t.Errorf("a kept project: %+v", r)
	}
	if r := rows[2]; r.Line != "Only on MacBook Air" || r.Ask != "site goes to your hub and to all your computers but MacBook Air. Sync again?" {
		t.Errorf("another computer's: %+v", r)
	}

	f.answer = contract.KeepAnswer{State: contract.KeepRefused, Reason: contract.KeepReasonSession, DeviceName: "gpu-box"}
	p.Click(ctx, rows[0])
	if r := p.Rows()[0]; !slices.Equal(r.Notes, []string{"A session is working in backend on gpu-box. Stop it first."}) {
		t.Errorf("a no: %+v", r)
	}
	f.fails = contract.NewError(contract.CodeUnavailable, "no")
	p.Click(ctx, rows[1])
	if r := p.Rows()[1]; r.Notes[0] != statustext.HubSilent {
		t.Errorf("a silent hub: %+v", r)
	}
	f.fails = contract.NewError(contract.CodeNotFound, statustext.StaysOn("MacBook Air"))
	p.Click(ctx, rows[0])
	if r := p.Rows()[0]; !slices.Equal(r.Notes, []string{"This project stays on MacBook Air only."}) {
		t.Errorf("another computer was faster: %+v", r)
	}
	f.fails, f.answer = nil, contract.KeepAnswer{State: contract.KeepKept}
	p.Click(ctx, rows[0])
	if r := p.Rows()[0]; len(r.Notes) != 0 {
		t.Errorf("after a yes: %+v", r)
	}
	p.Click(ctx, Row{})
	if want := []string{"keep backend", "sync shop/site", "keep backend", "keep backend"}; !slices.Equal(f.clicks, want) {
		t.Errorf("clicks %q", f.clicks)
	}
}

// A click is no yes: with a list of machines "Sync it" opens the page that asks for one (trust.md §5.1).
func TestSyncItAsksForTheYes(t *testing.T) {
	f := &fakeDaemon{projects: []contract.LocalProject{{SpaceID: "s", Path: "own", Name: "own", Place: contract.PlaceHere}},
		fails: contract.NewError(contract.CodeForbidden, "no").WithDetails(map[string]any{"rule": contract.RuleNeedsYes})}
	p, opened := NewProjects(f), 0
	p.OpenYes = func() { opened++ }
	p.Look(t.Context())
	p.Click(t.Context(), p.Rows()[0])
	if want := []string{"sync own", "ask sync-again own"}; !slices.Equal(f.clicks, want) || opened != 1 || len(p.Rows()[0].Notes) != 0 {
		t.Errorf("clicks %q, opened %d, notes %q", f.clicks, opened, p.Rows()[0].Notes)
	}
}

// A list in another order moves no row under the pointer: only a menu that opens, and long after, gets a new order.
func TestProjectRowsStayInPlace(t *testing.T) {
	ctx, now := context.Background(), time.Unix(1_800_000_000, 0)
	one := func(name string) contract.LocalProject {
		return contract.LocalProject{SpaceID: "s", Path: name, Name: name, Place: contract.PlaceAll}
	}
	f := &fakeDaemon{projects: []contract.LocalProject{one("a"), one("b"), one("c")}}
	p := NewProjects(f)
	p.now = func() time.Time { return now }
	p.after = passes(&now)
	look := func(after time.Duration, names ...string) {
		f.projects = nil
		for _, n := range names {
			f.projects = append(f.projects, one(n))
		}
		now = now.Add(after)
		p.Look(ctx)
	}
	p.Look(ctx)
	look(time.Second, "c", "b", "a")
	if got := titles(p); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Errorf("asked again at once: %q", got)
	}
	look(projectsEvery, "c", "d", "a")
	if got := titles(p); !slices.Equal(got, []string{"a", "d", "c"}) {
		t.Errorf("under the pointer: %q", got)
	}
	p.Opened()
	if got := titles(p); !slices.Equal(got, []string{"c", "d", "a"}) {
		t.Errorf("opened: %q", got)
	}
	look(projectsOrder, "a", "c", "d")
	if got := titles(p); !slices.Equal(got, []string{"a", "c", "d"}) {
		t.Errorf("long after: %q", got)
	}
	var many []string
	for i := range contract.TrayProjectsMax + 5 {
		many = append(many, fmt.Sprint("p", i))
	}
	look(projectsOrder, many...)
	if got := titles(p); !slices.Equal(got, many[:contract.TrayProjectsMax]) || p.More() != "5 more: lunafold projects" {
		t.Errorf("too many: %q %q", got, p.More())
	}
}

// passes is a clock on which a wait takes no time.
func passes(now *time.Time) func(time.Duration) <-chan time.Time {
	return func(d time.Duration) <-chan time.Time {
		*now = now.Add(d)
		c := make(chan time.Time, 1)
		c <- *now
		return c
	}
}

// A kept project is not used, so by its last use nobody would find it again.
func TestKeptProjectsAreAlwaysInTheMenu(t *testing.T) {
	ctx := context.Background()
	f := &fakeDaemon{}
	var want []string
	for i := range 60 {
		l := contract.LocalProject{SpaceID: "s", Path: fmt.Sprint("p", i), Name: fmt.Sprint("p", i), Place: contract.PlaceAll}
		title := l.Name
		switch i {
		case 2, 30: // a click that waits says so in its notes alone
			l.Place, l.Stopping = contract.PlaceHere, i == 30
			if i == 2 {
				title += " · This computer only"
			}
		case 59:
			l.Place, l.DeviceName = contract.PlaceElsewhere, "MacBook Air"
			title += " · Only on MacBook Air"
		}
		f.projects = append(f.projects, l)
		if i < contract.TrayProjectsMax-2 || i == 30 || i == 59 {
			want = append(want, title)
		}
	}
	p := NewProjects(f)
	p.Look(ctx)
	if got := titles(p); !slices.Equal(got, want) || p.More() != "45 more: lunafold projects" {
		t.Errorf("%q\n%q", got, p.More())
	}
	if r := p.Rows()[13]; r.Line != "" || !slices.Equal(r.Notes, []string{"Nothing of p30 goes up any more. The rest follows by itself."}) || r.Ask == "" {
		t.Errorf("a click that waits: %+v", r)
	}
	for i := range f.projects {
		f.projects[i].Place = contract.PlaceHere
	}
	p.look(ctx)
	if got := titles(p); len(got) != contract.TrayProjectsMax || p.More() != "45 more: lunafold projects" {
		t.Errorf("more kept ones than rows: %q\n%q", got, p.More())
	}
	f.projects = f.projects[:3]
	p.look(ctx)
	if got := titles(p); len(got) != 3 || p.More() != "" {
		t.Errorf("room for all: %q %q", got, p.More())
	}
}

// What a click came to is told where its project stands, and is no news for ever.
func TestTheMenuForgetsWhatAClickCameTo(t *testing.T) {
	const no = "A session is working in ml on gpu-box. Stop it first."
	ctx := context.Background()
	for name, then := range map[string]func(p *Projects, f *fakeDaemon, now *time.Time){
		"the menu opens a second time": func(p *Projects, _ *fakeDaemon, _ *time.Time) { p.Opened() },
		"it is kept now": func(p *Projects, f *fakeDaemon, now *time.Time) {
			f.projects = []contract.LocalProject{{SpaceID: "s", Path: "ml", Name: "ml", Place: contract.PlaceHere, HubCopy: true}}
			*now = now.Add(projectsEvery)
			p.Look(ctx)
		},
		"another server": func(p *Projects, f *fakeDaemon, now *time.Time) {
			f.projects = []contract.LocalProject{{SpaceID: "s", Path: "ml", Name: "ml", Place: contract.PlaceAll}}
			*now = now.Add(projectsEvery)
			p.Look(ctx)
		},
		"long ago, and the menu opens for the first time": func(p *Projects, _ *fakeDaemon, now *time.Time) {
			*now = now.Add(projectsOrder)
			p.Opened()
		},
		"long ago, on a system that says nothing of its menu": func(p *Projects, _ *fakeDaemon, now *time.Time) {
			*now = now.Add(projectsOrder)
			p.Look(ctx)
		},
	} {
		t.Run(name, func(t *testing.T) {
			now := time.Unix(1_800_000_000, 0)
			f := &fakeDaemon{projects: []contract.LocalProject{{SpaceID: "s", Path: "ml", Name: "ml", Place: contract.PlaceAll, Servers: []string{"gpu-box"}}},
				answer: contract.KeepAnswer{State: contract.KeepRefused, Reason: contract.KeepReasonSession, DeviceName: "gpu-box"}}
			p := NewProjects(f)
			p.now, p.after = func() time.Time { return now }, passes(&now)
			p.Look(ctx)
			p.Click(ctx, p.Rows()[0])
			says := func() bool { return slices.Contains(p.Rows()[0].Notes, no) }
			if !says() {
				t.Fatalf("right after the click: %+v", p.Rows()[0])
			}
			now = now.Add(projectsEvery)
			if p.Look(ctx); !says() {
				t.Errorf("nothing changed: %+v", p.Rows()[0])
			}
			if name == "the menu opens a second time" { // the click closed the menu, so its first opening is the one that tells it
				if p.Opened(); !says() {
					t.Errorf("the first opening: %+v", p.Rows()[0])
				}
			}
			if then(p, f, &now); says() {
				t.Errorf("it still stands there: %+v", p.Rows()[0])
			}
		})
	}
}

// The end of a first copy, two seconds after its beginning: no status comes after it for hours.
func TestTheMenuSeesTheLastChangeOfMany(t *testing.T) {
	ctx, now := context.Background(), time.Unix(1_800_000_000, 0)
	one := contract.LocalProject{SpaceID: "s", Path: "new", Name: "new", Place: contract.PlaceComing}
	f := &fakeDaemon{projects: []contract.LocalProject{one}}
	p := NewProjects(f)
	p.now, p.after = func() time.Time { return now }, passes(&now)
	p.Look(ctx)
	now = now.Add(2 * time.Second)
	one.Place = contract.PlaceAll
	f.projects = []contract.LocalProject{one}
	p.Look(ctx)
	if r := p.Rows()[0]; r.Line != "All computers" {
		t.Errorf("%+v", r)
	}
	if want := time.Unix(1_800_000_000, 0).Add(projectsEvery); !now.Equal(want) {
		t.Errorf("asked at %s, not at %s", now, want)
	}
}
