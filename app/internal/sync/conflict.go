package sync

import (
	"encoding/json"
	"errors"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func (e *engine) deviceName() string {
	_, name := e.s.id.id()
	return name
}

func (e *engine) deviceID() string {
	id, _ := e.s.id.id()
	return id
}

// noteConflictCopy remembers that copy is a conflict copy of orig: its put carries conflictOf
// (state.md §8).
func (e *engine) noteConflictCopy(copyPath, orig string) {
	if e.meta.ConflictOf == nil {
		e.meta.ConflictOf = map[string]contract.ConflictOf{}
	}
	e.meta.ConflictOf[copyPath] = contract.ConflictOf{Path: orig, DeviceName: e.deviceName(), At: e.s.id.now().UnixMilli()}
	e.metaDirty = true
	e.markDirty(copyPath)
}

// conflictCopyLocal renames local path p to its conflict-copy name, so the remote version can take
// p; the next scan commits the copy with base absent and conflictOf (state.md §8, §8.1).
func (e *engine) conflictCopyLocal(p string) (string, error) {
	at := e.s.id.now()
	taken := func(q string) bool {
		if e.recs[q] != nil {
			return true
		}
		st, _ := e.lstatPath(q)
		return st.Kind != kindNone
	}
	cp := conflictPath(p, e.deviceName(), at, taken)
	if err := e.fs.rename(e.localPath(p), e.localPath(cp)); err != nil {
		return "", err
	}
	e.noteConflictCopy(cp, p)
	if r := e.recs[p]; r != nil && r.observed() {
		c := *r
		c.Local, c.LocalName = localStat{}, ""
		e.setRec(p, &c)
	}
	return cp, nil
}

// errDetails returns an error's details (nil when none).
func errDetails(err error) map[string]any {
	var ce *contract.Error
	if errors.As(err, &ce) {
		return ce.Details
	}
	return nil
}

func detailString(d map[string]any, key string) string {
	s, _ := d[key].(string)
	return s
}

// decodeDetail converts a detail value (decoded JSON, or a Go value from an in-process store) into
// out through JSON.
func decodeDetail(v any, out any) bool {
	if v == nil {
		return false
	}
	b, err := contract.Marshal(v)
	if err != nil || string(b) == "null" {
		return false
	}
	return json.Unmarshal(b, out) == nil
}

// conflictItem is one entry of `details.conflicts` (state.md §4.2 step 6).
type conflictItem struct {
	Path    string          `json:"path"`
	Current *contract.Entry `json:"current"`
}

func conflictItems(err error) []conflictItem {
	var items []conflictItem
	decodeDetail(errDetails(err)["conflicts"], &items)
	return items
}
