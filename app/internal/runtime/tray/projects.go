package tray

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
)

// The submenu "Projects" (contracts/keep-here.md §8): a row for each project, whose own menu has its line and the one click.

const (
	projectsEvery = contract.TrayProjectsLookMs * time.Millisecond  // the daemon says its status far more often than its projects change
	projectsOrder = contract.TrayProjectsOrderMs * time.Millisecond // a system that does not say when the menu opens gets a new order this often
	// MaxRowNotes is how many sentences stand under a project's line.
	MaxRowNotes = 3
)

// Row is a project in the submenu; the zero Row is an empty place.
type Row struct {
	Project contract.LocalProject
	Title   string   // its name, or its path when two have one name; with its line when one computer keeps it
	Line    string   // where it goes
	Notes   []string // at most MaxRowNotes
	Keep    bool     // it offers "Keep on this computer only", which asks nothing
	Ask     string   // it offers "Sync again": the question before it
}

func (r Row) key() string { return r.Project.SpaceID + "/" + r.Project.Path }

// Projects are the rows. A project keeps its place while the menu may be open, so that no click meets another one.
type Projects struct {
	d     Daemon
	now   func() time.Time
	after func(time.Duration) <-chan time.Time
	// OpenYes opens the page of what waits for the person; nil: nothing does.
	OpenYes func()

	mu      sync.Mutex
	asked   time.Time
	waits   bool // somebody asks the daemon as soon as it is time
	ordered time.Time
	list    []contract.LocalProject
	rows    [contract.TrayProjectsMax]Row
	more    int // projects without a row
	said    map[string]*said
}

// said is what the last click on a project came to, when that is not its line. It is told while the project is as it was then, until
// the menu opens a second time.
type said struct {
	text   string
	of     []string // the project's line and notes then
	at     time.Time
	opened bool
}

// NewProjects are those of d.
func NewProjects(d Daemon) *Projects {
	return &Projects{d: d, now: time.Now, after: time.After, said: map[string]*said{}}
}

// Rows are the places of the submenu now.
func (p *Projects) Rows() []Row {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.rows[:])
}

// More is the line under the rows, "" when every project has one.
func (p *Projects) More() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.more == 0 {
		return ""
	}
	return statustext.MoreProjects(p.more)
}

// Look asks the daemon for the projects, at most once in projectsEvery. A call that comes sooner waits until then, so that the last
// change of many is seen too, and the calls after it leave it to that one.
func (p *Projects) Look(ctx context.Context) {
	p.mu.Lock()
	if p.waits {
		p.mu.Unlock()
		return
	}
	wait := p.asked.Add(projectsEvery).Sub(p.now())
	p.waits = wait > 0
	p.mu.Unlock()
	if wait > 0 {
		select {
		case <-ctx.Done():
			return
		case <-p.after(wait):
		}
	}
	p.look(ctx)
}

func (p *Projects) look(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, projectsEvery)
	defer cancel()
	list, err := p.d.Projects(ctx)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asked, p.waits = p.now(), false
	if err == nil {
		p.list = list
		p.place(p.now().Sub(p.ordered) >= projectsOrder)
	}
}

// Opened puts the project that was used last first again: the menu has just opened, and the pointer is in no row yet.
func (p *Projects) Opened() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for key, s := range p.said {
		if s.opened {
			delete(p.said, key)
		}
		s.opened = true
	}
	p.place(true)
}

// chosen are the projects that get a row: all that one computer keeps, which nobody finds again by their last use, and of the others
// those that were used last.
func (p *Projects) chosen() []contract.LocalProject {
	apart := func(l contract.LocalProject) bool {
		return l.Place == contract.PlaceHere || l.Place == contract.PlaceElsewhere
	}
	room := len(p.rows)
	for _, l := range p.list {
		if apart(l) {
			room--
		}
	}
	var list []contract.LocalProject
	for _, l := range p.list {
		if !apart(l) {
			room--
		}
		if apart(l) || room >= 0 {
			list = append(list, l)
		}
	}
	return list[:min(len(list), len(p.rows))]
}

// place fills the rows. Without anew each stays where it is, and one that comes takes the place of one that went.
func (p *Projects) place(anew bool) {
	names := map[string]int{}
	for _, l := range p.list {
		names[l.Name]++
	}
	var rows []Row
	list := p.chosen()
	p.more = len(p.list) - len(list)
	for _, l := range list {
		r := Row{Project: l, Title: statustext.Safe(l.Name), Line: statustext.Place(l), Notes: statustext.PlaceNotes(l)}
		if names[l.Name] > 1 {
			r.Title = statustext.Safe(l.Path)
		}
		switch l.Place {
		case contract.PlaceHere, contract.PlaceElsewhere:
			r.Ask = statustext.AskAgain(l.Name, l.DeviceName)
			if r.Line != "" {
				r.Title += " · " + r.Line
			}
		default:
			r.Keep = true
		}
		if s := p.said[r.key()]; s != nil {
			is := append([]string{r.Line}, r.Notes...)
			if s.of == nil {
				s.of = is
			}
			switch {
			case !slices.Equal(is, s.of), p.now().Sub(s.at) >= projectsOrder:
				delete(p.said, r.key())
			case !slices.Contains(r.Notes, s.text):
				r.Notes = append([]string{s.text}, r.Notes...)
			}
		}
		r.Notes = r.Notes[:min(len(r.Notes), MaxRowNotes)]
		rows = append(rows, r)
	}
	if anew {
		clear(p.rows[:])
		copy(p.rows[:], rows)
		p.ordered = p.now()
		return
	}
	var fresh []Row
	stays := map[int]bool{}
	for _, r := range rows {
		if i := slices.IndexFunc(p.rows[:], func(o Row) bool { return o.Title != "" && o.key() == r.key() }); i >= 0 {
			p.rows[i], stays[i] = r, true
		} else {
			fresh = append(fresh, r)
		}
	}
	for i := range p.rows {
		if stays[i] {
			continue
		}
		p.rows[i] = Row{}
		if len(fresh) > 0 {
			p.rows[i], fresh = fresh[0], fresh[1:]
		}
	}
}

// Click is a click on the item of a row as it was shown: "Keep on this computer only", or "Sync it" behind the question of
// "Sync again". What it came to stands under the project's line.
func (p *Projects) Click(ctx context.Context, r Row) {
	req := contract.LocalProjectRequest{SpaceID: r.Project.SpaceID, Path: r.Project.Path}
	text := ""
	switch {
	case r.Keep:
		a, err := p.d.KeepProject(ctx, req)
		if text = statustext.Kept(r.Project.Name, a); err != nil {
			text = failed(err)
		} else if a.State != contract.KeepRefused {
			text = "" // its line says it
		}
	case r.Ask != "":
		err := p.d.SyncAgain(ctx, req)
		var said *contract.Error
		if errors.As(err, &said) && said.Details["rule"] == contract.RuleNeedsYes { // a click is no yes: the page asks for it
			if _, err = p.d.AskHere(ctx, contract.HereAsk{Kind: contract.HereSyncAgain, SpaceID: req.SpaceID, Path: req.Path}); err == nil && p.OpenYes != nil {
				p.OpenYes()
			}
		}
		if err != nil {
			text = failed(err)
		}
	default:
		return
	}
	p.look(ctx)
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.said, r.key())
	if text != "" {
		p.said[r.key()] = &said{text: text, at: p.now()}
	}
	p.place(false)
}

func failed(err error) string {
	var said *contract.Error
	switch {
	case !errors.As(err, &said):
		return statustext.Safe(err.Error())
	case said.Code == contract.CodeUnavailable:
		return statustext.HubSilent
	}
	return statustext.Safe(said.Message) // a sentence for a person, without its code
}
