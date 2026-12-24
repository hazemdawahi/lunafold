package agentstate

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The base of a config file that the machine joins with its own entries (state.md §14.6, D-906, D-907): the stored
// text that the device's copy was last joined with, one file for each in <StateDir>/agentstate/base/. An entry that
// the base has and the stored file has no more was taken back on a laptop. A stop between the writes leaves no base
// that counts, never a wrong one, because materializeConfig removes it first and writes the new one last.

type configBase struct {
	Version   int64  `json:"version"`
	ContentID string `json:"contentId"`
	Text      string `json:"text"` // detokenized: its paths are this machine's
}

func (s *Sync) configBasePath(lp string) string { return filepath.Join(s.dir, "base", path.Base(lp)) }

// joins: the adapter joins lp with this device's own copy, so a base is kept for it.
func (s *Sync) joins(lp string) bool {
	m, ok := s.adapter.(ConfigMerger)
	return ok && m.JoinsConfig(lp)
}

// configBase is the text this device's copy of lp was last joined with; nil when there is none, when it cannot be
// read, or when it is not of the version that the device's record names. The text alone proves nothing: a runner that
// keeps no base may have joined another one in between, and what that one brought looks like the machine's own.
func (s *Sync) configBase(lp string) []byte {
	rec := s.st.Files[lp]
	data, err := os.ReadFile(s.configBasePath(lp))
	var b configBase
	if rec == nil || err != nil || json.Unmarshal(data, &b) != nil || b.Text == "" || b.Version != rec.Version ||
		b.ContentID != rec.ContentID {
		return nil
	}
	return []byte(b.Text)
}

// dropConfigBase removes the base of lp, on disk when it returns.
func (s *Sync) dropConfigBase(lp string) error {
	p := s.configBasePath(lp)
	trace("dropbase", p)
	err := os.Remove(p)
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		var dir *os.File
		if dir, err = os.Open(filepath.Dir(p)); err == nil {
			err = dir.Sync() // also when it was gone: an earlier removal may not be on disk yet
			dir.Close()
		}
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return contract.Errorf(contract.CodeInternal, "base of %s: %v", lp, err)
	}
	trace("dropped", p)
	return nil
}

// keepConfigBase makes text, the detokenized text of the stored e, the base of its path.
func (s *Sync) keepConfigBase(e contract.Entry, text []byte) error {
	trace("keepbase", s.configBasePath(e.Path))
	data, err := json.Marshal(configBase{Version: e.Version, ContentID: e.ContentID, Text: string(text)})
	if err == nil {
		err = writeAtomic(s.configBasePath(e.Path), data, 0o600)
	}
	if err != nil {
		return contract.Errorf(contract.CodeInternal, "base of %s: %v", e.Path, err)
	}
	return nil
}
