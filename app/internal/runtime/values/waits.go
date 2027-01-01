package values

import (
	"maps"
	"path/filepath"
	"slices"
	"sync"

	"golang.org/x/text/unicode/norm"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
)

// looked is where the last look found environment files, for the goroutine of the status: the folders of the projects that hold one or
// can get one, and the files whose values stay on this computer.
type looked struct{ dirs, left map[string]bool }

// texts are the files as Waits read them last: the icon asks again and again, and a file that is as it was then costs no more than a
// look at its time.
type texts struct {
	sync.Mutex
	of map[string]textAt
}

type textAt struct {
	at  stamp
	sum string
}

// Waits are the files whose values the hub does not have yet. A file goes up only once it has stood still for a while (values.md
// §4.5), and later when the hub is away. Nobody who just changed one and shuts the computer may believe that all of it is on his other
// machines.
func (w *Watch) Waits() (wait []contract.ValuesFileRef) {
	spaces, came, at := w.Spaces(), w.Computer.cameHere(), w.around.Load()
	if at == nil {
		at = &looked{}
	}
	known := map[string]bool{} // by their place, true: it waits. A file of a project inside another one is known for both
	for _, s := range w.Computer.readSeen().Files {
		space, ok := placeIn(spaces, s.ValuesFileRef)
		if !ok {
			continue
		}
		p := onDisk(space, s.ValuesFileRef)
		sum := w.sumHere(spaces, s.ValuesFileRef, p)
		waits := sum != "" && !at.left[p] && sum != came.of(s.ValuesFileRef).Past && (sum != s.Text || s.Waits) && (s.Comes == nil || sum != s.Comes.Text)
		if waits && !known[p] {
			wait = append(wait, s.ValuesFileRef)
		}
		known[p] = known[p] || waits
	}
	for _, dir := range slices.Sorted(maps.Keys(at.dirs)) {
		for _, name := range w.Computer.list(dir).env {
			p := filepath.Join(dir, name)
			if _, is := known[p]; is || at.left[p] {
				continue
			}
			for _, space := range spaces {
				rel, err := filepath.Rel(space.Path, p)
				ref := contract.ValuesFileRef{ValuesProject: contract.ValuesProject{SpaceID: space.SpaceID}, Name: norm.NFC.String(filepath.ToSlash(rel))}
				if _, ok := placeIn(spaces, ref); err == nil && ok && w.sumHere(spaces, ref, p) != "" {
					wait = append(wait, ref)
				}
			}
		}
	}
	return wait
}

// sumHere is the SHA-256 of the text that a file has now, "" when it has no value that could go: it is gone, it lies in a kept folder,
// it holds no name, or this computer itself put it beside another one (beside.go).
func (w *Watch) sumHere(spaces []contract.LocalSpace, f contract.ValuesFileRef, p string) string {
	if _, beside := Beside(f.Name); beside || outside(spaces, f) {
		return ""
	}
	w.texts.Lock()
	defer w.texts.Unlock()
	at := stampOf(p)
	if last := w.texts.of[p]; last.at == at {
		return last.sum
	}
	sum := ""
	if text, _ := w.Computer.text(p, false); len(envfile.Parse(text).Names()) > 0 {
		sum = sumOf(text)
	}
	if !at.young() { // else something newer can have the same time
		if w.texts.of == nil {
			w.texts.of = map[string]textAt{}
		}
		w.texts.of[p] = textAt{at, sum}
	}
	return sum
}
