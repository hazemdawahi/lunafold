package agentstate

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
)

// The syncer's own state survives restarts in <StateDir>/agentstate/: state.json and one logical
// (tokenized) transcript mirror per session under mirror/.

// fileRec is the last synced state of one logical path on this device.
type fileRec struct {
	DevicePath string `json:"dp"`
	Version    int64  `json:"v"`   // remote version uploaded or materialized
	ContentID  string `json:"cid"` // logical content id of that version
	LocalSize  int64  `json:"ls"`  // below 0: config_joined.go
	LocalMtime int64  `json:"lm"`  // ns
	// LocalCtime is when the disk last changed the file, where that is known (lost).
	LocalCtime int64 `json:"lc,omitempty"` // ns
	// Checked: on the laptop, the config filters (state.md §13.5) passed for LocalSize and LocalMtime,
	// so an unchanged file is not read again for them.
	Checked bool `json:"fc,omitempty"`
	// Own is set on a laptop for a config file that stays there (state.md §13.7): the content id of the
	// laptop's own file, while Version and ContentID are those of the entry stored in its way (none: 0).
	Own string `json:"own,omitempty"`
	// Met: on a laptop, the merge of state.md §13.7 has met this file, so the base that is kept for it counts. A record from
	// before D-874 has none: its base is what the disk holds and the version above.
	Met bool `json:"met,omitempty"`
	// Exec: a file of the setup had the right to run when both sides last agreed on it.
	Exec bool `json:"x,omitempty"`
}

// skipRec is a config file the filters skipped (state.md §13.5): on the laptop with the size and
// modification time the decision holds for, on the machine (mac_binary) with the content id.
type skipRec struct {
	Reason    contract.SkipReason `json:"r"`
	Size      int64               `json:"s,omitempty"`
	Mtime     int64               `json:"m,omitempty"` // ns
	ContentID string              `json:"cid,omitempty"`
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
	// RemoteSize is how long that entry was: the lines before it are of the stored conversation, not of this copy (compareText).
	RemoteSize int64 `json:"rs,omitempty"`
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
	// Aside is the mirror content id last put at the one place for the words of an open copy (openRoot).
	Aside string `json:"as,omitempty"`
	// Astray: a window that began before the stored conversation was put in place here went on with it, without having read it
	// (GoesOwnWay). What is said behind it belongs to another session.
	Astray bool `json:"ay,omitempty"`
	// LookSize and LookTime (ns) are of the transcript as it was at the last look; looked is the welcome after which a pass
	// was done with it, nil: none was since this process runs (Registrations, stream.md §7.5).
	LookSize int64 `json:"lks,omitempty"`
	LookTime int64 `json:"lkt,omitempty"`
	looked   *int64
	// refusedAt is when the router last refused this copy, which goes on from refusedOn, since a reply runs elsewhere.
	refusedAt time.Time
	refusedOn int64
	// compared names the mirror content and the stored one that likeness is about (compare).
	compared string
	likeness likeness
	// whole is the stored content that this process saw here to its last line (mayGoUp).
	whole string
	// Fenced marks a stale_epoch refusal at FencedEpoch: no uploads under that epoch again.
	Fenced      bool  `json:"f,omitempty"`
	FencedEpoch int64 `json:"fe,omitempty"`
	// NeverTools are tool call ids whose input names a never-synced path (event redaction).
	NeverTools []string `json:"nt,omitempty"`
	// PreparedEpoch is the latest epoch under which this device's copy became the stored
	// transcript's basis: PrepareSession for it (handoff.md §2.2 A2–A3), or a pass that uploaded it.
	PreparedEpoch int64 `json:"pe,omitempty"`
	// Registered: this device uploaded the session before any lease, as the device whose
	// registration created it (epoch 0). Its copy is then the basis under the first lease too.
	Registered bool `json:"reg,omitempty"`
	// Owes: events went out while the router had no room for contents that they name (emitEvents).
	Owes bool `json:"ow,omitempty"`
	// Behind: the last upload of its state did not go through, so the router lacks a part of it (stream.md §7.5).
	Behind bool `json:"bh,omitempty"`
	// Filtered: it goes up without what looks like a key, also what it gets later (state.md §13.3, D-878). Cut: from here
	// on its transcript has no thinking blocks, since a value before them was replaced.
	Filtered bool `json:"fl,omitempty"`
	Cut      bool `json:"cut,omitempty"`
}

type persisted struct {
	Device   string              `json:"device,omitempty"` // whose state this is (anothers)
	Applied  int64               `json:"applied"`
	LastSeq  int64               `json:"lastSeq"` // seq of this device's last commit in the namespace
	Files    map[string]*fileRec `json:"files"`
	Sessions map[string]*sessRec `json:"sessions"`
	// Redact are the sanitizer's redactions per config file; RedactionsHash is the hash of the
	// items last committed to config/redactions.json.
	Redact         map[string][]contract.Redaction `json:"redact"`
	RedactionsHash string                          `json:"redactionsHash,omitempty"`
	// Skipped are the config files the filters skipped, by logical path; SkippedHash is the hash of
	// the items last committed to config/skipped.json.
	Skipped     map[string]*skipRec `json:"skipped,omitempty"`
	SkippedHash string              `json:"skippedHash,omitempty"`
	// ManifestHash is the hash of the tool list last committed to tooling/manifest.json, without its
	// generatedAt; ConfigDir and ConfigVolume are the two words of the identity of the config dir the
	// laptop's config records were made in (a version from before D-710 knows the first one); Since is
	// the seq this state began at: an entry up to it may be another laptop's under this device's id.
	ManifestHash string `json:"manifestHash,omitempty"`
	ConfigDir    string `json:"configDir,omitempty"`
	ConfigVolume string `json:"configVolume,omitempty"`
	Since        int64  `json:"since,omitempty"`
	// Homes are the folders that the records of the shared files were made in, by path, with their identities (forgetReplaced).
	Homes map[string]string `json:"homes,omitempty"`
	// LostTo is the laptop from before D-390 that last deleted a setup file this one has, NextResend when
	// such files are sent again (ms).
	LostTo     string `json:"lostTo,omitempty"`
	NextResend int64  `json:"nextResend,omitempty"`
	// OldPuts are the versions that a laptop from before D-390 put over setup files that this one has, by path (meetOld).
	OldPuts map[string]int64 `json:"oldPuts,omitempty"`
	// FirstSetup: the first copy of this laptop's setup is not whole in the router yet (hold.go).
	FirstSetup bool `json:"firstSetup,omitempty"`
	// Spent is what the older sessions took of the day (backfill.go). UnionHash is the hash of the list last committed to
	// tooling/manifest.json for older devices (state.md §13.7).
	Spent     spentDay `json:"spent,omitzero"`
	UnionHash string   `json:"unionHash,omitempty"`
}

func newPersisted() *persisted {
	return &persisted{Files: map[string]*fileRec{}, Sessions: map[string]*sessRec{},
		Redact: map[string][]contract.Redaction{}, Skipped: map[string]*skipRec{}}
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
	if st.Skipped == nil {
		st.Skipped = map[string]*skipRec{}
	}
	s.st = st
	return nil
}

// diskTrace, when a test sets it, sees in order the device folders save flushes ("syncdir") and the
// state file it then writes ("save"), and the steps with the base of a joined file ("dropbase",
// "dropped", "keepbase", config_base.go).
var diskTrace func(op, path string)

func trace(op, path string) {
	if diskTrace != nil {
		diskTrace(op, path)
	}
}

func (s *Sync) save() error {
	strays := s.newStrays()
	for _, sid := range strays {
		s.session(sid).Astray = true
	}
	s.noteSyncs()
	data, err := json.Marshal(s.st)
	if err != nil {
		return contract.Errorf(contract.CodeInternal, "agent state: %v", err)
	}
	s.flushChanged() // what the state is about to say was written must be on disk first
	trace("save", s.statePath())
	if err := writeAtomic(s.statePath(), data, 0o600); err != nil {
		return contract.Errorf(contract.CodeInternal, "agent state: %v", err)
	}
	s.mu.Lock()
	for _, sid := range strays {
		delete(s.strays, sid)
	}
	s.mu.Unlock()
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
		err = ownfile.Replace(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}
