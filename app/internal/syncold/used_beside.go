package sync

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sort"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What a job writes beside its project.

// stray is something on this disk outside the list, with what is in it and may sync.
type stray struct {
	path, name string
	st         localStat
	in         []*stray
	files      int  // the files in it, or itself
	git        bool // it is a repository
	repos      bool // there is one deeper in it
	unread     bool // nobody can look into it
}

// isStray takes an entry out of a scan that is no part of the projects here, with what is in it. fr are the rules of its folder.
func (e *engine) isStray(it *localItem, fr *frame, out *scanOut) bool {
	if e.outside.at(it.path, it.st.Kind == kindDir) != placeElsewhere {
		return false
	}
	out.strays = append(out.strays, e.lookInto(it.path, it.name, it.st, fr))
	return true
}

// lookInto lists what is in a stray. Unlike walk it changes nothing and warns of nothing: the folder may stay out.
func (e *engine) lookInto(p, name string, st localStat, parent *frame) *stray {
	s := &stray{path: p, name: name, st: st}
	if st.Kind != kindDir {
		s.files = 1
		return s
	}
	fd, err := e.fs.openDir(name, false)
	if err != nil {
		s.unread = !isNotExist(err)
		return s
	}
	defer closeDir(fd)
	names, err := readDirNames(fd)
	if err != nil {
		s.unread = true
		return s
	}
	sort.Strings(names)
	present := make(map[string]bool, len(names))
	for _, n := range names {
		present[n] = true
	}
	fr := e.upRules.childFrame(parent, p, present)
	if fr == nil {
		s.unread = true
		return s
	}
	for _, n := range names {
		q := joinPath(p, nfc(n))
		st, err := statEntry(fd, n)
		if err != nil || !st.Kind.syncs() || pathRule(q) != "" || e.upRules.decideIn(fr, q, st.Kind == kindDir).excluded {
			continue
		}
		c := e.lookInto(q, joinPath(name, n), st, fr)
		s.in, s.files, s.repos = append(s.in, c), s.files+c.files, s.repos || c.git || c.repos
		if n == ".git" {
			s.git = st.Kind == kindFile || slices.ContainsFunc(c.in, func(h *stray) bool { return baseOf(h.path) == "HEAD" })
		}
	}
	return s
}

// each calls fn for s and all that is in it.
func (s *stray) each(fn func(s *stray)) {
	fn(s)
	for _, c := range s.in {
		c.each(fn)
	}
}

// apart is a folder or file that stays out: why (staysTaken, staysNoRoom; "": it cannot be read), and what, with all that is in it.
type apart struct {
	reason string
	what   *stray
}

// besideHere is what the engine knows of what stands beside the projects: what stays out, by its path, and which of the names there the
// router has.
type besideHere struct {
	apart  map[string]*apart
	said   map[string]hubSaid
	wanted *useSet // the projects that a job asks for now
}

// hubSaid is the router's answer that it has a name.
type hubSaid struct {
	hubName
	until time.Time // the next look at the whole folder that is due by time
}

const (
	staysTaken  = "taken"
	staysNoRoom = "no_room"
)

// noRoomKey is the key of the one warning for all that has no room on the list. It is no valid path.
const noRoomKey = "\x00no_room"

// staysText says that p stays out; from is the folder of a project that it was made from, or "" (cameFrom).
func (e *engine) staysText(p, reason, from string) string {
	server := e.deviceName()
	if reason == staysNoRoom {
		return fmt.Sprintf("%s has no room for more files beside its projects, so new ones stay there. Put them into one folder, or into a project.", server)
	}
	text := fmt.Sprintf("%s has its own %s. That name is taken in your folder, so this one stays on %s. Give it another name there.", server, p, server)
	if from != "" {
		text += fmt.Sprintf(" Until then, %s stays as it is in your folder.", from)
	}
	return text
}

// beside settles what a scan found outside the list, before anything is compared: it joins the list, or it stays out. again: the
// list is another one now, or something no longer stays out, and only a scan of the whole folder tells what that means.
func (e *engine) beside(ctx context.Context, out *scanOut) (again bool, err error) {
	u := e.mine()
	switch {
	case u == nil:
		return false, nil
	case e.goneFirst(out):
		return true, nil
	case len(out.strays)+len(e.apart) == 0:
		return false, nil
	}
	e.noteStrays(out)
	if len(out.strays) > 0 && !e.s.id.known() {
		e.welcomeScan = true
		return false, errNoWelcome
	}
	s := sorting{e: e, now: e.clock().Now(), said: map[string]hubSaid{}, stay: map[string]*stray{}, why: map[string]string{}}
	if len(out.strays) > 0 {
		s.chars = contract.WithinChars(slices.DeleteFunc(slices.Clone(e.meta.Beside), func(p string) bool {
			st, err := e.lstatPath(p)
			return err == nil && st.Kind == kindNone && !slices.Contains(e.meta.Coming, p)
		}))
		s.others = contract.WithinChars(u.folders) - s.chars
	}
	for _, top := range out.strays {
		if err := s.sort(ctx, top, false); err != nil {
			return false, err
		}
	}
	now := make(map[string]*apart, len(s.stay))
	for p, a := range e.apart {
		if !out.covers(p) {
			now[p] = a
		} else if s.stay[p] == nil {
			again = !out.full
		}
	}
	for p, t := range s.stay {
		if s.why[p] == "" {
			e.warnUnreadable(p)
			out.stays(p, t.st)
		}
		t.each(func(c *stray) {
			if c.st.Kind != kindDir {
				out.stays(c.path, c.st)
			}
		})
		now[p] = &apart{s.why[p], t}
	}
	for p, h := range e.said {
		if !out.covers(p) {
			s.said[p] = h
		}
	}
	e.apart, e.said = now, s.said
	e.warnApart()
	if len(s.join) == 0 {
		return again, nil
	}
	coming := slices.Clone(e.meta.Coming)
	for _, p := range s.join {
		// The rule files of the folders above it say what of it may go up, and they are not here yet.
		for d := parentOf(p); d != ""; d = parentOf(d) {
			if !e.recs[d].remote() {
				coming = append(coming, p)
				break
			}
		}
	}
	was := e.meta.Beside
	e.meta.Beside = slices.Concat(was, s.join)
	if err := e.setUsed(slices.Concat(u.folders, s.join), coming); err != nil {
		e.meta.Beside = was
		return false, err
	}
	return true, e.bring(ctx)
}

// noteStrays has the files of strays count as unsent from the first look on: the router may be away.
func (e *engine) noteStrays(out *scanOut) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, s := range out.strays {
		s.each(func(c *stray) {
			if _, known := e.unsent[c.path]; !known && c.st.Kind != kindDir {
				e.unsent[c.path] = contract.UnsentFile{Path: c.path, Bytes: c.st.Size}
			}
		})
	}
}

// warnApart keeps the warnings in step with what stays out.
func (e *engine) warnApart() {
	warned := map[string]bool{}
	for _, p := range slices.Sorted(maps.Keys(e.apart)) {
		key, reason := p, e.apart[p].reason
		if reason == staysNoRoom {
			key = noRoomKey
		}
		if reason != "" && !warned[key] {
			warned[key] = true
			from, details := e.cameFrom(p), map[string]any{"spaceId": e.ns, "path": p, "reason": reason}
			if from != "" {
				details["from"] = from
			}
			e.warn(contract.WarnStaysOnServer, key, e.staysText(p, reason, from), details)
		}
	}
	for _, key := range e.warnedKeys(contract.WarnStaysOnServer) {
		if !warned[key] {
			e.dropWarn(contract.WarnStaysOnServer, key)
		}
	}
}

// staysOut reports whether p is in something that stays out.
func (e *engine) staysOut(p string) bool {
	for ; len(e.apart) > 0 && p != ""; p = parentOf(p) {
		if e.apart[p] != nil {
			return true
		}
	}
	return false
}

// sorting decides for each stray whether it joins the list.
type sorting struct {
	e      *engine
	now    time.Time
	said   map[string]hubSaid // the names that the router has, for the next look
	chars  int                // of what joined by itself, without what is gone here: it leaves the list, and may be in the stray now
	others int                // of the rest of the list
	join   []string
	stay   map[string]*stray
	why    map[string]string
}

// room is the length of what joined by itself with p, and whether that is too much.
func (s *sorting) room(p string) (chars int, full bool) {
	chars = s.chars + contract.WithinChars([]string{p, ""}) - contract.WithinChars([]string{""})
	return chars, chars > contract.ServerProjectsMaxChars/2 || chars+s.others > contract.ServerProjectsMaxChars
}

// known is what the router said of a name before, while that counts.
func (s *sorting) known(p string) (h hubSaid, ok bool) {
	h, ok = s.e.said[p]
	return h, ok && s.now.Before(h.until)
}

// ask is what the router has under the name of n. That it has it is asked once, whatever a job goes on writing there, and again before
// a new name in it: n can be another folder there by now.
func (s *sorting) ask(ctx context.Context, n *stray) (hubName, error) {
	h, ok := s.known(n.path)
	if !ok || s.news(n, h.hubName) {
		name, err := s.e.inHub(ctx, n.path)
		if err != nil {
			return name, err
		}
		h = hubSaid{name, s.e.rescanAt}
	}
	if h.entry != nil {
		s.said[n.path] = h
	}
	return h.hubName, nil
}

// news reports whether the router has to be asked for a name in n, for which it has h.
func (s *sorting) news(n *stray, h hubName) bool {
	return n.sharedWith(h) && slices.ContainsFunc(n.in, func(c *stray) bool {
		if c.files == 0 || c.unread || isRuleFile(c.path) {
			return false
		}
		in, ok := s.known(c.path)
		if !ok {
			_, full := s.room(c.path)
			return !full
		}
		return s.news(c, in.hubName)
	})
}

// sharedWith reports whether each thing in n goes by its own name: here and in the router it is a plain folder.
func (n *stray) sharedWith(h hubName) bool {
	dir, _, _ := gitDirOf(n.path)
	return n.st.Kind == kindDir && !n.git && dir != n.path && h.entry != nil && h.entry.Kind == contract.EntryDir && h.entry.Path == n.path && h.git == nil
}

// sort settles n. fresh: the router does not have the folder that it is in.
func (s *sorting) sort(ctx context.Context, n *stray, fresh bool) (err error) {
	out := func(reason string) error {
		s.stay[n.path], s.why[n.path] = n, reason
		return nil
	}
	if n.unread {
		return out("")
	}
	if n.files == 0 {
		return nil // an empty folder waits until something is in it
	}
	var h hubName
	chars, full := s.room(n.path)
	w := s.e.wanted
	if !fresh {
		if _, known := s.known(n.path); full && !known && (w == nil || !w.has(n.path, true)) {
			return out(staysNoRoom) // and the router is not asked: a folder can have thousands of files
		}
		if h, err = s.ask(ctx, n); err != nil {
			return err
		}
	}
	_, _, git := gitDirOf(n.path)
	fresh = h.entry == nil
	switch {
	case fresh && n.repos && !n.git, n.sharedWith(h):
		for _, c := range n.in {
			if isRuleFile(c.path) {
				if s.e.cameOut(c) {
					s.stay[c.path], s.why[c.path] = c, staysTaken
				}
				continue // the others come with the folder, for whatever joins in it
			}
			if err := s.sort(ctx, c, fresh); err != nil {
				return err
			}
		}
	case fresh, n.st.Kind != kindDir && h.entry.Kind != contract.EntryDir && !git: // of two files both are kept, side by side
		switch {
		case w != nil && w.covers(n.path): // it comes along with that project
		case full:
			return out(staysNoRoom)
		default:
			s.join, s.chars = append(s.join, n.path), chars
		}
	default:
		return out(staysTaken)
	}
	return nil
}
