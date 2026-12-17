package agentstate

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The syncer's own state survives restarts in <StateDir>/agentstate/: state.json and one logical
// (tokenized) transcript mirror per session under mirror/.

// fileRec is the last synced state of one logical path on this device.
type fileRec struct {
	DevicePath string `json:"dp"`
	Version    int64  `json:"v"`   // remote version uploaded or materialized
	ContentID  string `json:"cid"` // logical content id of that version
	LocalSize  int64  `json:"ls"`
	LocalMtime int64  `json:"lm"` // ns
}

// transcriptRec is the state.md §15.4 checkpoint of a session transcript.
type transcriptRec struct {
	LocalPath     string           `json:"lp"`
	LocalSize     int64            `json:"ls"`
	LocalTailHash string           `json:"lh"`
	LogicalSize   int64            `json:"gs"`
	Chunks        []contract.Chunk `json:"ch"`
	CRC           uint32           `json:"crc"`
	// RemoteVersion and RemoteCID are the stored entry this mirror equals (0: never committed).
	RemoteVersion int64  `json:"rv"`
	RemoteCID     string `json:"rc"`
}

// sessRec is the per-session state.
type sessRec struct {
	Cwd        string                  `json:"cwd"` // device cwd
	Transcript transcriptRec           `json:"t"`
	Tail       contract.TailCheckpoint `json:"tail"`
	// TailEpoch is the epoch whose router keys Tail was reconciled with (0: reconcile first).
	TailEpoch int64              `json:"te"`
	StateSync contract.StateSync `json:"ss"`
	// Branched is the mirror content id last sent to a conflict branch or materialized from the
	// store: that content is not checked or branched again.
	Branched string `json:"br,omitempty"`
	// Fenced marks a stale_epoch refusal at FencedEpoch: no uploads under that epoch again.
	Fenced      bool  `json:"f,omitempty"`
	FencedEpoch int64 `json:"fe,omitempty"`
	// NeverTools are tool call ids whose input names a never-synced path (event redaction).
	NeverTools []string `json:"nt,omitempty"`
	// PreparedEpoch is the latest epoch under which this device's copy became the stored
	// transcript's basis: PrepareSession for it (handoff.md §2.2 A2–A3), or a pass that uploaded it.
	PreparedEpoch int64 `json:"pe,omitempty"`
}

type persisted struct {
	Applied  int64               `json:"applied"`
	LastSeq  int64               `json:"lastSeq"` // seq of this device's last commit in the namespace
	Files    map[string]*fileRec `json:"files"`
	Sessions map[string]*sessRec `json:"sessions"`
	// Redact are the sanitizer's redactions per config file; RedactionsHash is the hash of the
	// items last committed to config/redactions.json.
	Redact         map[string][]contract.Redaction `json:"redact"`
	RedactionsHash string                          `json:"redactionsHash,omitempty"`
}

func newPersisted() *persisted {
	return &persisted{Files: map[string]*fileRec{}, Sessions: map[string]*sessRec{},
		Redact: map[string][]contract.Redaction{}}
}

func (s *Sync) statePath() string { return filepath.Join(s.dir, "state.json") }
func (s *Sync) mirrorDir() string { return filepath.Join(s.dir, "mirror") }

// displacedDir holds extra transcript copies moved aside (state.md §13.3: ~/.lunafold/state/displaced/).
func (s *Sync) displacedDir() string { return filepath.Join(s.deps.StateDir, "displaced") }

func (s *Sync) mirrorPath(sessionID string) string {
	return filepath.Join(s.mirrorDir(), sessionID+".jsonl")
}

func (s *Sync) load() error {
	data, err := os.ReadFile(s.statePath())
	if errors.Is(err, fs.ErrNotExist) {
		s.st = newPersisted()
		return nil
	}
	if err != nil {
		return contract.Errorf(contract.CodeInternal, "agent state: %v", err)
	}
	st := newPersisted()
	if err := json.Unmarshal(data, st); err != nil {
		// a corrupt state file only costs a full re-sync
		st = newPersisted()
	}
	if st.Files == nil {
		st.Files = map[string]*fileRec{}
	}
	if st.Sessions == nil {
		st.Sessions = map[string]*sessRec{}
	}
	if st.Redact == nil {
		st.Redact = map[string][]contract.Redaction{}
	}
	s.st = st
	return nil
}

func (s *Sync) save() error {
	data, err := json.Marshal(s.st)
	if err != nil {
		return contract.Errorf(contract.CodeInternal, "agent state: %v", err)
	}
	if err := writeAtomic(s.statePath(), data, 0o600); err != nil {
		return contract.Errorf(contract.CodeInternal, "agent state: %v", err)
	}
	return nil
}

func (s *Sync) session(sessionID string) *sessRec {
	r := s.st.Sessions[sessionID]
	if r == nil {
		r = &sessRec{StateSync: contract.StateSyncMetadata}
		s.st.Sessions[sessionID] = r
	}
	return r
}

// writeAtomic writes a temp file in the target directory (dirs 0700), fsyncs and renames it.
func writeAtomic(path string, data []byte, mode fs.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".lf-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err = f.Write(data); err == nil {
		if err = f.Chmod(mode); err == nil {
			err = f.Sync()
		}
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}
