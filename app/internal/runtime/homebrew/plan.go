// Package homebrew lists the Homebrew tools that a Mac's owner asked for, and brings those of his other Macs here
// (contracts/environment.md §11.1, §11.5). It installs one tool at a time, as the person: never with sudo, and nothing that
// is here is upgraded or removed. The daemon calls it:
//
//	prefix, ok := Find()
//	here := Read(ctx, prefix, false) // nil without Homebrew
//	mem.See(here)
//	todo := Plan(others, here, first)
//	mem.Apply(&todo, now)
//	for _, i := range todo.Install {
//		if m.Room(i.Room(), prefix) == nil {
//			mem.Note(i, Install(ctx, m, i.Name, i.Cask), now)
//		}
//	}
package homebrew

import (
	"cmp"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
)

// Item is one tool of another computer's list.
type Item struct {
	Name  string
	Cask  bool
	Tap   string // "" for Homebrew's own
	Bytes int64  // what it takes on that computer; 0: not known
	First bool   // it is one of those that Plan was asked for first
	Is    string // of Todo.Left: Password, Unbuilt or Foreign
	// Started: on another computer Homebrew starts it as a service, and Database has its kind.
	Started bool
}

// ID names it in a command and in what is remembered: "hashicorp/tap/terraform".
func (i Item) ID() string {
	if i.Tap != "" {
		return i.Tap + "/" + i.Name
	}
	return i.Name
}

// Room is what its install needs beside the disk's reserve.
func (i Item) Room() int64 {
	if i.Bytes <= 0 {
		return contract.ProjectPackagesRoomBytes
	}
	return i.Bytes / 100 * contract.ComputerInstallRoomPercent
}

func (i Item) key() string {
	if i.Cask {
		return "cask/" + i.Name
	}
	return i.Name
}

// Todo is what becomes of the tools in the lists. The owner sees Here of Here+len(Install), and one line for each of the
// others (restore.Homebrew).
type Todo struct {
	Here    int    // are here
	Install []Item // come by themselves, in this order
	Failed  []Item // did not install, and are tried again later
	Said    string // why, when all of Failed have the same reason
	Left    []Item // do not come by themselves: Is says why
}

// Plan is what of all, the lists of the other computers, is here and what comes. here is this Mac's own list, nil while it
// has no Homebrew: then Install has what waits for it, and nothing else is said. The formulae that first names come first
// and in its order, each also with an "@version", then the other formulae, then the casks.
func Plan(all []contract.HomebrewList, here *contract.HomebrewList, first []string) Todo {
	best, started := map[string]Item{}, map[string]bool{}
	for _, list := range all {
		for _, i := range items(list) {
			started[i.key()] = started[i.key()] || i.Started
			old, seen := best[i.key()]
			if own, was := i.Tap == "", old.Tap == ""; !seen || own && !was || own == was && i.Bytes > old.Bytes {
				best[i.key()] = i
			}
		}
	}
	mine, versions := map[string]bool{}, map[string][]string{}
	if here != nil {
		for _, i := range items(*here) {
			mine[i.key()] = true
			if base, _, of := strings.Cut(i.Name, "@"); of && !i.Cask {
				versions[base] = append(versions[base], i.key())
			}
		}
	}
	// Homebrew puts node in the place of a node@22 that is linked, without a word: who has the one here keeps it.
	other := func(i Item) bool {
		base, _, of := strings.Cut(i.Name, "@")
		return !i.Cask && slices.ContainsFunc(versions[base], func(key string) bool { _, asked := best[key]; return !of || !asked })
	}
	rank := func(i Item) int {
		if i.Cask {
			return len(first) + 1
		}
		base, _, _ := strings.Cut(i.Name, "@")
		if at := slices.IndexFunc(first, func(name string) bool { return name == i.Name || name == base }); at >= 0 {
			return at
		}
		return len(first)
	}
	var todo Todo
	for _, key := range slices.Sorted(maps.Keys(best)) {
		i := best[key]
		i.Started = started[key]
		switch {
		case mine[key], other(i):
			todo.Here++
		case i.Tap == "":
			i.First = rank(i) < len(first)
			todo.Install = append(todo.Install, i)
		case here != nil:
			i.Is = Foreign
			todo.Left = append(todo.Left, i)
		}
	}
	slices.SortStableFunc(todo.Install, func(a, b Item) int { return cmp.Compare(rank(a), rank(b)) })
	return todo
}

// items are the tools of a list whose names may go into a command, without the agents, which come from their makers.
func items(list contract.HomebrewList) (out []Item) {
	add := func(all []contract.HomebrewPackage, cask bool) {
		for _, p := range all {
			if !p.Valid() || isAgent(p.Name, cask) {
				continue
			}
			i := Item{Name: p.Name, Cask: cask, Tap: p.Tap, Started: p.Started && !cask && p.Tap == "" && Database(p.Name) != ""}
			if p.Bytes != nil {
				i.Bytes = *p.Bytes
			}
			out = append(out, i)
		}
	}
	add(list.Formulae, false)
	add(list.Casks, true)
	return out
}

// Memory is what this Mac remembers of the tools. The caller keeps it as JSON.
type Memory struct {
	Tools map[string]Fate `json:"tools,omitempty"`
}

// Fate is what became of one tool.
type Fate struct {
	Is     string    `json:"is"`
	Said   string    `json:"said,omitempty"`   // why it failed, in the words of machine.Why
	Failed int       `json:"failed,omitempty"` // times, one after the other
	Next   time.Time `json:"next,omitzero"`    // it is not tried again before
}

const (
	wasListed = "listed"   // Homebrew had it here: when it is gone, the owner removed it
	isThere   = "there"    // it is here, and Homebrew's list does not say so: an app from its maker, or a list read too early
	didFail   = "failed"   // it is tried again
	unwanted  = "unwanted" // the owner said that it is not for this Mac

	// The owner installs these himself.
	Password = "password" // it wants the Mac's password
	Unbuilt  = "unbuilt"  // Homebrew would build it here
	Foreign  = "foreign"  // it comes from another tap
)

func (m *Memory) set(i Item, f Fate) {
	if m.Tools == nil {
		m.Tools = map[string]Fate{}
	}
	m.Tools[i.key()] = f
}

// See notes the tools that are here.
func (m *Memory) See(here *contract.HomebrewList) {
	if here == nil {
		return
	}
	for _, i := range items(*here) {
		m.set(i, Fate{Is: wasListed})
	}
}

// Apply takes out of todo.Install what does not come now. A tool that the owner removed, or does not want here, is in no
// part of todo.
func (m *Memory) Apply(todo *Todo, now time.Time) {
	var install []Item
	for _, i := range todo.Install {
		switch f := m.Tools[i.key()]; {
		case f.Is == wasListed, f.Is == unwanted:
		case f.Is == isThere:
			todo.Here++
		case f.Is == Password, f.Is == Unbuilt:
			i.Is = f.Is
			todo.Left = append(todo.Left, i)
		case f.Is == didFail && now.Before(f.Next):
			if len(todo.Failed) == 0 {
				todo.Said = f.Said
			} else if todo.Said != f.Said {
				todo.Said = ""
			}
			todo.Failed = append(todo.Failed, i)
		default:
			install = append(install, i)
		}
	}
	todo.Install = install
	todo.Left = slices.DeleteFunc(todo.Left, func(i Item) bool { return m.Tools[i.key()].Is == unwanted })
}

// Refuse notes that the owner does not want i on this Mac.
func (m *Memory) Refuse(i Item) { m.set(i, Fate{Is: unwanted}) }

// Note notes how an Install of i ended. One that was stopped, found no room or found Homebrew busy is as if it never began.
func (m *Memory) Note(i Item, err error, now time.Time) {
	switch {
	case err == nil:
		m.set(i, Fate{Is: isThere})
	case errors.Is(err, ErrPassword):
		m.set(i, Fate{Is: Password})
	case errors.Is(err, ErrUnbuilt):
		m.set(i, Fate{Is: Unbuilt})
	case errors.Is(err, ErrFailed):
		times, wait := m.Tools[i.key()].Failed, contract.NpmRetryHours
		hours := wait[min(times, len(wait)-1)]
		m.set(i, Fate{Is: didFail, Said: machine.Why(err), Failed: times + 1, Next: now.Add(time.Duration(hours) * time.Hour)})
	}
}
