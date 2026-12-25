// Package localtools gives a computer the npm tools that its owner's other computers have (contracts/agents.md §5.1,
// D-872): by itself, after checks, without install scripts, and never by a question. The daemon calls it.
//
//	npm, err := Find(ctx, env)
//	mem.See(npm)
//	for _, s := range Plan(npm.List, others, mem, now) {
//		if s.Kind == Install { s = npm.Check(ctx, s) }
//		if s.Kind == Install { r := npm.Run(ctx, s, log); s = r.Step }
//		mem.Note(s, now)
//	}
package localtools

import (
	"cmp"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"golang.org/x/mod/semver"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Registry is npm's public registry, the only one that tools come from.
const Registry = "https://registry.npmjs.org/"

// Tool is one global npm package.
type Tool struct {
	Name    string
	Version string
	Source  string // SourcePublic, SourceOther, or "" when the list does not say
}

const (
	SourcePublic = string(contract.ToolPublic)
	SourceOther  = string(contract.ToolOther)
)

// List is the tools of one computer.
type List struct {
	Computer string
	Tools    []Tool
}

// Kind is what happens with a tool that is missing here.
type Kind string

const (
	Install Kind = "install" // goes on by itself
	Wait    Kind = "wait"    // tried again at Step.At
	Held    Kind = "held"    // would add a command that must not be hidden: never installed by Lunafold
	Cannot  Kind = "cannot"  // will not come here
	Done    Kind = "done"    // installed
)

// Step is one tool that is missing here.
type Step struct {
	Tool
	From string // a computer that has it
	Kind Kind
	Why  string    // one plain reason, "" for Install and Done
	At   time.Time // when it is looked at again; zero when Plan alone decided, and for a failure, whose time Note knows
}

// Removed is the reason of a tool that the owner removed on this computer.
const Removed = "you removed it here"

// Memory is what this computer remembers of its tools, for one npm folder. The caller keeps it as JSON.
type Memory struct {
	Folder string           `json:"folder"`
	Had    map[string]bool  `json:"had"`   // names that were here: one that is gone was removed by the owner
	Tries  map[string]Tries `json:"tries"` // by name
}

// Tries is what became of one version that is not here: it is not looked at again before Next.
type Tries struct {
	Version string    `json:"version"`
	Kind    Kind      `json:"kind"`   // Wait, Held or Cannot
	Failed  int       `json:"failed"` // failures one after the other
	Next    time.Time `json:"next"`
	Why     string    `json:"why"`
}

// See notes the tools that are here. Another npm folder starts the memory anew.
func (m *Memory) See(n *Npm) {
	if m.Folder != n.Folder {
		*m = Memory{Folder: n.Folder}
	}
	m.fill()
	for _, t := range n.List.Tools {
		m.Had[t.Name] = true
		delete(m.Tries, t.Name)
	}
}

func (m *Memory) fill() {
	if m.Had == nil {
		m.Had = map[string]bool{}
	}
	if m.Tries == nil {
		m.Tries = map[string]Tries{}
	}
}

// Note notes what became of a step.
func (m *Memory) Note(s Step, now time.Time) {
	m.fill()
	old := m.Tries[s.Name]
	if old.Version != s.Version {
		old = Tries{}
	}
	next := Tries{Version: s.Version, Kind: s.Kind, Next: s.At, Why: s.Why}
	switch {
	case s.Kind == Done:
		m.Had[s.Name] = true
		delete(m.Tries, s.Name)
		return
	case s.Kind == Install: // it was stopped: the next pass goes on
		return
	case s.At.IsZero() && s.Kind != Wait: // Plan says it again
		return
	case !s.At.IsZero() && s.At.Equal(old.Next): // Plan said it from this memory
		return
	case s.At.IsZero():
		next.Failed = old.Failed + 1
		next.Next = now.Add(hours(old.Failed))
	}
	m.Tries[s.Name] = next
}

// hours is how long a tool waits after it failed times before.
func hours(times int) time.Duration {
	all := contract.NpmRetryHours
	return time.Duration(all[min(times, len(all)-1)]) * time.Hour
}

// aDay is when a tool that waits, or that was held or refused after a look, is looked at again.
func aDay() time.Duration { return hours(len(contract.NpmRetryHours)) }

// Plan is one step for each tool of others that is missing here, by name: the highest release of each. One that memory
// has an answer for gets it until its time is over, and one that the owner removed here is Cannot. It reads nothing but
// its arguments.
func Plan(mine List, others []List, mem Memory, now time.Time) []Step {
	here := map[string]bool{}
	for _, t := range mine.Tools {
		here[t.Name] = true
	}
	never := neverTools()
	best := map[string]Step{}
	for _, l := range others {
		for _, t := range l.Tools {
			if here[t.Name] || never[t.Name] {
				continue
			}
			if old, ok := best[t.Name]; !ok || better(t, old.Tool) {
				best[t.Name] = Step{Tool: t, From: l.Computer, Kind: Install}
			}
		}
	}
	steps := make([]Step, 0, len(best))
	for _, name := range slices.Sorted(maps.Keys(best)) {
		s := best[name]
		tried := mem.Tries[name]
		if why := refuse(s.Tool); why != "" {
			s.Kind, s.Why = Cannot, why
			s.Name, s.Version = clean(s.Name), clean(s.Version)
		} else if mem.Had[name] {
			s.Kind, s.Why = Cannot, Removed
		} else if tried.Version == s.Version && tried.Next.After(now) {
			s.Kind, s.Why, s.At = tried.Kind, tried.Why, tried.Next
		}
		steps = append(steps, s)
	}
	return steps
}

// neverTools are the packages that are no tools: npm's own, Lunafold, and the agents, which come from their makers.
func neverTools() map[string]bool {
	never := map[string]bool{"npm": true, "corepack": true, "lunafold": true}
	for _, p := range contract.AgentProfiles() {
		if npm := p.Install.Machine.Npm; npm != nil {
			never[npm.Package] = true
		}
	}
	return never
}

// better reports whether a is taken and not b: a form that npm knows, then a release, then the higher one, then the one
// that is known to be public.
func better(a, b Tool) bool {
	rank := func(t Tool) int {
		switch v := "v" + t.Version; {
		case !versionRe.MatchString(t.Version) || !semver.IsValid(v):
			return 0
		case semver.Prerelease(v) != "":
			return 1
		}
		return 2
	}
	public := func(t Tool) int {
		if t.Source == SourcePublic {
			return 1
		}
		return 0
	}
	return cmp.Or(cmp.Compare(rank(a), rank(b)), semver.Compare("v"+a.Version, "v"+b.Version), cmp.Compare(public(a), public(b))) > 0
}

// The forms of §5's manifest.
var (
	nameRe    = regexp.MustCompile(`^(@[a-z0-9][a-z0-9._~-]*/)?[a-z0-9][a-z0-9._~-]*$`)
	versionRe = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+[0-9A-Za-z.+-]*$`)
)

// refuse says why a tool cannot come here whatever the registry says, or "".
func refuse(t Tool) string {
	switch {
	case !nameRe.MatchString(t.Name) || !versionRe.MatchString(t.Version):
		return "its name or version is not one that npm knows"
	case t.Source != SourcePublic:
		return "it is not known to come from npm's public registry"
	}
	return ""
}

// clean is text of others for a line of a list: no control or right-to-left mark, and not long.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == unicode.ReplacementChar || !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, s)
	if r := []rune(s); len(r) > 80 {
		s = string(r[:80])
	}
	return s
}
