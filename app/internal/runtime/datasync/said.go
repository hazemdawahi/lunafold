package datasync

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// asker is a call of Said.
type asker struct {
	spaceID, root string
	hello         int                  // the connection on which it asks
	looking       bool                 // a look that began after the call runs
	touched       bool                 // something else changed at its paths while that look ran, so the look may not have seen it
	refused       []contract.FreshFile // what the router refused while that look ran
	found         bool                 // a look came to its end
	again         int                  // the looks that came again
	waits         bool                 // the next one comes when nothing is put to its place any more
	fresh         map[string]contract.FreshFile
	open          map[string]contract.DataChange // what the router has not answered yet, by path
	err           error
}

func (a *asker) concerns(path string) bool {
	return concerns(contract.DataSet{Path: path}, a.root) || isUnder(a.root, path)
}

// unanswered is an error of Said. reason is what the answer of a flush says of it (config.md §3): "" when the router is away.
func unanswered(reason, why string) error {
	err := contract.NewError(contract.CodeUnavailable, "nobody can say which big files the router knows: "+why)
	if reason != "" {
		err = err.WithDetails(map[string]any{"reason": reason})
	}
	return err
}

// Said is contract.FreshData for the project at root. A look that began before the call says nothing of a file that was written
// just before it.
func (l *Loop) Said(ctx context.Context, spaceID, root string) (files []contract.FreshFile, err error) {
	runs := func() bool { return l.o.Runs != nil && l.o.Runs(spaceID, root) }
	if !runs() {
		files, err = l.fresh(ctx, spaceID, root)
	}
	if err == nil && runs() {
		return nil, unanswered("changed", "a command runs in the project")
	}
	return files, err
}

func (l *Loop) fresh(ctx context.Context, spaceID, root string) ([]contract.FreshFile, error) {
	a := &asker{spaceID: spaceID, root: root}
	if !slices.Contains(l.o.Spaces(), spaceID) {
		return nil, unanswered("big_files", "the workspace is not here")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	a.hello = l.hello
	l.askers[a] = true
	defer delete(l.askers, a)
	l.quiet = time.Time{}
	l.lookBy(spaceID, 0)
	l.tell()
	for {
		switch {
		case a.err != nil:
			return nil, a.err
		case l.ctx == nil || l.asleep || !l.connected || l.hello != a.hello:
			return nil, unanswered("", "no connection")
		case a.found && len(a.open) == 0 && l.greeted == l.hello && !l.owes[spaceID]:
			return a.files(), nil
		}
		news := l.news
		l.mu.Unlock()
		err := l.wait(ctx, news, time.Time{})
		l.mu.Lock()
		if err != nil {
			return nil, err
		}
	}
}

// files are those that the router does not know, with what is an input first and then the newest first.
func (a *asker) files() []contract.FreshFile {
	out := slices.Collect(maps.Values(a.fresh))
	for i := range out {
		out[i].Input = !isResults(a.root, out[i].Path) && !out[i].Database && !strings.HasSuffix(out[i].Path, "/") // what is in a folder that nobody can read is often one too
	}
	slices.SortFunc(out, func(a, b contract.FreshFile) int {
		if a.Input != b.Input {
			if a.Input {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(b.ChangedAt, a.ChangedAt), cmp.Compare(a.Path, b.Path))
	})
	return out
}

// The rest is what the loop tells the askers. l.mu is held in all of it.

// lookBegins is before each look at all of a space, and lookEnds after each look. fresh and said are what it found, and ran the
// projects in which a command ran meanwhile (Look.Ran). One that goes only to some paths says nothing to an asker.
func (l *Loop) lookBegins(spaceID string) {
	for a := range l.askers {
		if a.spaceID == spaceID {
			a.looking, a.touched, a.refused = true, false, nil
		}
	}
}

func (l *Loop) lookEnds(spaceID string, fresh []contract.FreshFile, said []contract.DataChange, ran []string, err error) {
	for a := range l.askers {
		if !a.looking || a.spaceID != spaceID {
			continue
		}
		a.looking = false
		if err != nil {
			a.err = unanswered("big_files", "a look at them failed")
			continue
		}
		if slices.ContainsFunc(ran, a.concerns) { // it was refused files there, and says so of none that it only walked past
			a.err = unanswered("changed", "a command ran in the project")
			continue
		}
		if a.waits = l.puts(a); a.waits {
			continue
		}
		if a.found = !a.touched; a.touched {
			l.lookAgain(a)
			continue
		}
		a.fresh, a.open = map[string]contract.FreshFile{}, map[string]contract.DataChange{}
		for _, c := range said {
			if a.concerns(c.Path) || c.From != "" && a.concerns(c.From) {
				a.open[c.Path] = c
			}
		}
		for _, f := range a.refused {
			if _, again := a.open[f.Path]; !again && a.concerns(f.Path) { // else the router answers it once more
				a.fresh[f.Path] = f
			}
		}
		for _, f := range fresh {
			if a.concerns(f.Path) {
				a.fresh[f.Path] = f
			}
		}
	}
}

// touch says that something at a path changed in another way than by a program. A look that ran meanwhile, or whose words of
// it were not said yet, has to come again.
func (l *Loop) touch(spaceID, path string) {
	for a := range l.askers {
		if a.spaceID != spaceID || path == "" || !a.concerns(path) {
			continue
		}
		a.touched = true
		if _, open := a.open[path]; open && a.found {
			a.found = false
			l.lookAgain(a)
		}
	}
}

// puts reports whether something is put to a place of a now. A look says nothing of it, however often it comes.
func (l *Loop) puts(a *asker) bool {
	for k := range l.putting {
		if k.spaceID == a.spaceID && a.concerns(k.path) {
			return true
		}
	}
	return false
}

// putOver says that something is in its place, or did not get there.
func (l *Loop) putOver() {
	for a := range l.askers {
		if a.waits && !l.puts(a) {
			a.waits = false
			l.lookAgain(a)
		}
	}
}

// lookAgain waits a little longer each time and ends after some looks: while others change these files all the time, nobody
// can say how they are.
func (l *Loop) lookAgain(a *asker) {
	l.lookBy(a.spaceID, time.Duration(a.again)*time.Second)
	if a.again++; a.again > 10 {
		a.err = unanswered("changed", "they change all the time")
	}
}

// answered says that the router answered a change. known: it has now what is on this disk.
func (l *Loop) answered(c contract.DataChange, known bool) {
	for a := range l.askers {
		if a.spaceID != c.SpaceID || !a.concerns(c.Path) {
			continue
		}
		f := freshOf(c)
		if known {
			a.touched = true
		} else { // it is refused after each look, so this one does not count for less
			a.refused = append(a.refused, f)
		}
		open, ok := a.open[c.Path]
		if !ok || open.Op != c.Op || open.ManifestID != c.ManifestID {
			continue
		}
		if delete(a.open, c.Path); !known { // else the file can still be fresh: it changed again after this version
			a.fresh[c.Path] = f
		}
	}
}

// freshOf is a change that the router does not know.
func freshOf(c contract.DataChange) contract.FreshFile {
	f := contract.FreshFile{Path: c.Path}
	if c.Size != nil {
		f.Size = *c.Size
	}
	return f
}

// deaf says that the router did not answer.
func (l *Loop) deaf() {
	for a := range l.askers {
		a.err = unanswered("", "it did not answer")
	}
	l.tell()
}
