package disk

import (
	"context"
	"errors"
	"hash/maphash"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// apart refuses a version that this disk cannot hold for the spelling of its names, before a byte of it comes (data.md §5.4):
// two names that are one to the disk, and a name that the disk has under another spelling. Placing looks again, since programs
// go on.
func (k *sink) apart(ctx context.Context, here *contract.DataSet) error {
	if !k.sp.f.folds {
		return nil
	}
	// A version can have a million names, so only a number of each is kept. Names that share one are looked at a second time.
	seed := maphash.MakeSeed()
	seen, twice := map[uint64]struct{}{}, map[uint64]struct{}{}
	number := func(name string) uint64 { return maphash.String(seed, contract.WideKey(name)) }
	if err := k.names(ctx, here, func(_, name string) error {
		n := number(name)
		if _, ok := seen[n]; ok {
			twice[n] = struct{}{}
		}
		seen[n] = struct{}{}
		return nil
	}); err != nil {
		return err
	}
	if len(twice) > 0 {
		// The disk itself says whether two of them are one to it: its rule is narrower than ours.
		top := k.sp.f.temp()
		defer os.RemoveAll(top)
		if err := k.names(ctx, here, func(file, name string) error {
			if _, ok := twice[number(name)]; !ok {
				return nil
			}
			in := filepath.Join(top, contract.SHA256Hex([]byte(dirOf(name))))
			if err := os.MkdirAll(in, 0o700); err != nil {
				return err
			}
			err := os.Mkdir(filepath.Join(in, path.Base(name)), 0o700)
			if errors.Is(err, os.ErrExist) {
				err = caseConflict(file)
			}
			return err
		}); err != nil {
			return err
		}
	}
	other := map[string]string{} // files that the disk has under another spelling: this one, for that of the version
	for c, err := range k.s.changes(here, &k.set) {
		if err != nil {
			return err
		}
		if c.new == nil || c.kept() {
			continue
		}
		top, err := k.sp.dir.Missing(c.path)
		if err != nil {
			continue // something is in the way of the folder: that is for placing
		}
		have := c.path
		if top != "" {
			have = dirOf(top)
		}
		name, err := k.sp.dir.Spelling(have)
		if err != nil {
			return err
		}
		if dirOf(name) != dirOf(have) || top != "" && name != have {
			return caseConflict(c.path)
		}
		if name != have {
			other[name] = c.path
		}
	}
	if len(other) == 0 {
		return nil
	}
	for c, err := range k.s.changes(here, &k.set) {
		if err != nil {
			return err
		}
		if c.new == nil {
			delete(other, c.path) // it goes with this version: the name only changes its case
		}
	}
	for _, p := range other {
		return caseConflict(p)
	}
	return nil
}

// linked refuses a file behind a link that stands where a folder has to be: nothing is written through one, so all of it would
// come for nothing (data.md §5.4). Something else in the way is for placing: a version of another kind takes it away first.
func (sp *space) linked(p string) error {
	_, err := sp.dir.Missing(p)
	var e *contract.Error
	if errors.As(err, &e) && e.Details["blockingPath"] != nil {
		return err
	}
	return nil
}

// names calls fn once with each name of the version: a folder with the first file in it, and each file.
func (k *sink) names(ctx context.Context, here *contract.DataSet, fn func(file, name string) error) error {
	last := ""
	for c, err := range k.s.changes(here, &k.set) {
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			return err
		}
		if c.new == nil {
			continue
		}
		for i := range c.path {
			// All that is in a folder comes one after another.
			if c.path[i] == '/' && !strings.HasPrefix(last, c.path[:i+1]) {
				if err := fn(c.path, c.path[:i]); err != nil {
					return err
				}
			}
		}
		if err := fn(c.path, c.path); err != nil {
			return err
		}
		last = c.path
	}
	return nil
}
