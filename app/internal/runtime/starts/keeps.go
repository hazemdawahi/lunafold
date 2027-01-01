package starts

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
)

// This file has the part of the starts in the files that a command keeps (jobs.md §13.11, state.md §8.4). The notes are the one
// truth: the file sync asks Held, and no end of a command needs a call.

// errNews: something of the project still comes here, so the command cannot begin on whole files yet, and everything is looked at
// once more.
var errNews = errors.New("other files of the project come here now")

const (
	noteChanges    = "changes"
	anotherCommand = "another command"
)

// Held is contract.SyncDeps.Held. It takes only the lock of the notes, so nobody who holds that one may call the Syncer.
func (s *Starts) Held(ns string) (folders []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.sorted() {
		if j.SpaceID == ns && j.keepsNow() {
			folders = append(folders, j.Cwd)
		}
	}
	return folders
}

// keepsNow reports whether the project of a start stands still for it. The caller holds Starts.mu.
func (j *one) keepsNow() bool {
	return j.Keeps && (j.State == launching || j.State == started && j.EndedAt == 0 || j.State == waits && j.holds)
}

// hold has the project stand still for the command, which is about to begin, and says in its first line what it does not see.
func (s *Starts) hold(ctx context.Context, j *one, b *begin) error {
	s.mu.Lock()
	id, space, cwd, keeps, upTo := j.JobID, j.SpaceID, j.Cwd, j.Keeps, j.upTo
	s.mu.Unlock()
	before := s.behind(id, space, cwd)
	sync, can := s.o.Sync.(contract.SyncerHold)
	if keeps && can {
		text := s.Comes(space, cwd, "waiting for other files that come to "+s.Name()+" now")
		s.mu.Lock()
		if j.asks != text { // say would begin the clock of the start anew each time
			j.asks = text
			s.changed()
		}
		s.mu.Unlock()
		s.at(id, "hold")
		over := false // Hold answered: a begin that comes later puts nothing on the list
		read, err := sync.Hold(ctx, space, cwd, upTo, func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if !over && ctx.Err() == nil && j.State == waits {
				j.holds = true
			}
		})
		s.mu.Lock()
		over, j.upTo = true, read
		held := err == nil && ctx.Err() == nil && j.holds
		if j.whole = j.whole || !held; held {
			j.asks = ""
		} else {
			j.holds = false
		}
		s.mu.Unlock()
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		if !held {
			s.o.Logger.Debug("a command does not begin yet: files of its project still come", "job", id)
			return errNews
		}
		s.at(id, "held")
	}
	name := s.behind(id, space, cwd)
	switch {
	case name == "" && !keeps:
		name = s.keeper(id, space, cwd) // it sees no change before that one ended, also when none waits yet
	case name == "" && before == anotherCommand && s.waitsIn(space, cwd) != "": // for one in a worktree of this repository
		name = before
	}
	if err := s.older(j, name); err != nil {
		return err
	}
	var notes []string
	if name != "" {
		b.first = strings.TrimSuffix("[Lunafold: this runs without the changes that wait here until "+name+" ends.]\n"+b.first, "\n")
		if keeps {
			notes = []string{noteChanges}
		}
	}
	s.mu.Lock()
	j.setBegin(notes)
	s.mu.Unlock()
	return nil
}

// letGo: the start waits again, and one that waits keeps nothing. The caller holds Starts.mu.
func (j *one) letGo() {
	j.holds, j.upTo = false, 0
	j.setBegin(nil)
}

// setBegin gives the notes that the command has for good since it began. The caller holds Starts.mu.
func (j *one) setBegin(notes []string) {
	if len(notes) > 0 || len(j.Notes["begin"]) > 0 {
		j.setNotes("begin", notes)
	}
}

// behind is the command for which something waits in the project around a folder: "" when nothing does, or only for the start id.
func (s *Starts) behind(id, space, cwd string) string {
	if s.waitsIn(space, cwd) == "" {
		return ""
	}
	name := s.keeper(id, space, cwd)
	s.mu.Lock()
	defer s.mu.Unlock()
	if j := s.all[id]; name == "" && (j == nil || !j.keepsNow()) {
		return anotherCommand
	}
	return name
}

// keeper is the name of the oldest command besides the start id that keeps the files of the project around a folder; "": none.
func (s *Starts) keeper(id, space, cwd string) string {
	if name, job := s.Keeper(id, space, cwd); job != "" {
		return cmp.Or(name, anotherCommand)
	}
	return ""
}

// Keeper is the oldest command that keeps the files of the project around a path, but for the start id: its name, which can be empty, and
// its job, "" with none.
func (s *Starts) Keeper(id, space, path string) (name, job string) {
	type command struct{ cwd, name, job string }
	var all []command
	s.mu.Lock()
	for _, j := range s.sorted() {
		if j.JobID != id && j.SpaceID == space && j.keepsNow() {
			all = append(all, command{j.Cwd, j.Name, j.JobID})
		}
	}
	s.mu.Unlock()
	if len(all) == 0 {
		return "", ""
	}
	root := s.around(space, path)
	for _, c := range all {
		if r := s.around(space, c.cwd); r == root || r == "" || root == "" {
			return c.name, c.job
		}
	}
	return "", ""
}

// around is the folder that stands still for a command in cwd (state.md §8.4): the outermost one with a .git around it, the linked
// folder only when no other has one, and without any the folder directly below the linked one.
func (s *Starts) around(spaceID, cwd string) string {
	space, ok := s.space(spaceID)
	if !ok || cwd == "" {
		return cwd
	}
	git := func(folder string) bool {
		is, _ := exists(filepath.Join(space, filepath.FromSlash(folder), ".git"))
		return is
	}
	for i := range len(cwd) + 1 {
		if (i == len(cwd) || cwd[i] == '/') && git(cwd[:i]) {
			return cwd[:i]
		}
	}
	if git("") {
		return ""
	}
	first, _, _ := strings.Cut(cwd, "/")
	return first
}

func (s *Starts) waitsIn(space, folder string) string {
	if sync, ok := s.o.Sync.(contract.SyncerHold); ok {
		return sync.WaitsIn(space, folder)
	}
	return ""
}

// older ends a start for which newer files of its project wait here for another command, or are gone here alone, unless its caller takes
// what is here. name is that command, "" when nobody looked yet. That one can have ended a moment ago, so a look at the jobs comes first.
func (s *Starts) older(j *one, name string) error {
	s.mu.Lock()
	id, space, cwd, takes, told := j.JobID, j.SpaceID, j.Cwd, j.TakesOlder, j.told
	s.mu.Unlock()
	if takes {
		return nil
	}
	if gone := s.deleted(s.start(j)); gone != "" {
		return &Ended{Why: files, Older: true, Text: gone}
	}
	if name == "" {
		name = s.keeper(id, space, cwd)
	}
	if name == "" || s.waitsIn(space, cwd) == "" {
		return nil
	}
	if !told {
		s.mu.Lock()
		j.told = true
		j.letGo()
		s.mu.Unlock()
		s.look()
		return errNews
	}
	if name == anotherCommand {
		name = "Another command"
	}
	return &Ended{Why: files, Older: true, Text: fmt.Sprintf("%s runs on %s and keeps the files that it started with, so your newest %s.",
		name, s.Name(), s.edits(s.start(j)))}
}

// edits says what waits for a command in the project of a start.
func (s *Starts) edits(st Start) string {
	all := []string{s.waitsIn(st.SpaceID, st.Cwd)}
	if sync, ok := s.o.Sync.(contract.SyncerWaiting); ok {
		all = sync.WaitingIn(st.SpaceID, st.Cwd)
	}
	var names []string
	for _, p := range all {
		if !strings.Contains("/"+p+"/", "/.git/") {
			names = append(names, inProject(p, st.Project))
		}
	}
	if len(names) == 0 { // a commit alone
		return "commits wait there"
	}
	return "edits wait there: " + statustext.List(names)
}

// NoFolder is why a start ends whose folder is not here. What is missing can wait for a command, or have a name that this system cannot
// hold. T is this device's name.
func (s *Starts) NoFolder(st Start, T string) string {
	for _, n := range s.neverHere(st) {
		if n.Path == st.Cwd || isBelow(st.Cwd, n.Path) {
			return statustext.NotHere([]string{n.Path}, "on "+T, n.Rule, n.Link)
		}
	}
	text := "The folder " + path.Base(st.Cwd) + " is not on " + T + "."
	if name := s.behind(st.JobID, st.SpaceID, st.Cwd); name != "" {
		text += " Changes wait there until " + name + " ends."
	}
	return text
}

// AppliedPast is how far a start has to wait: AppliedIn without what waits for a command.
func AppliedPast(sync Syncer, ns, folder string) (seq int64, holds string) {
	if h, ok := sync.(contract.SyncerHold); ok {
		return h.AppliedPast(ns, folder)
	}
	return sync.AppliedIn(ns, folder)
}

// onWhole reports whether a start waits until nothing of its project waits any more: Hold said no once.
func (s *Starts) onWhole(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.all[id]
	return j != nil && j.whole
}

// seeChanges notes for each command that runs whether something waits for it now.
func (s *Starts) seeChanges() {
	var all []*one
	s.mu.Lock()
	for _, j := range s.all {
		if j.State == started && j.keepsNow() {
			all = append(all, j)
		}
	}
	s.mu.Unlock()
	for _, j := range all {
		waits := s.waitsIn(j.SpaceID, j.Cwd) != "" // both stay as they are for good
		s.mu.Lock()
		if waits != j.waiting {
			j.waiting = waits
			s.changed()
		}
		s.mu.Unlock()
	}
}
