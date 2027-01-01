package sync

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	bolt "go.etcd.io/bbolt"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// record is what this device knows about one path of a space: the remote entry it last saw and the
// local state that corresponds to it. Local.Kind == kindNone means the remote entry is not
// materialized here (ignored, held, deferred). Deletes are inferred only for paths whose Local is set:
// paths observed on disk under the current tree identity (state.md §9).
type record struct {
	Kind      contract.EntryKind `json:"k,omitempty"`
	Version   int64              `json:"v,omitempty"`
	ContentID string             `json:"c,omitempty"`
	Size      int64              `json:"s,omitempty"`
	Exec      bool               `json:"x,omitempty"`
	Target    string             `json:"t,omitempty"`
	Writer    string             `json:"w,omitempty"`
	BytesFrom string             `json:"b,omitempty"`
	NSO       bool               `json:"o,omitempty"`
	// Result: the version is a command's result that was asked for by its name. Got is what this device last had of it (results.go).
	Result bool       `json:"rs,omitempty"`
	Got    *gotResult `json:"gt,omitempty"`
	// Named: this device has a result for the path at which the router has a file that it never had, so that one lands here first too.
	Named bool      `json:"nm,omitempty"`
	Local localStat `json:"l"`
	// LocalName is the local spelling when it differs from the NFC path (state.md §5.2).
	LocalName string `json:"n,omitempty"`
	// Mark is a file that lay in the folder when this device sent it (markFolders); nil for all others.
	Mark *folderMark `json:"m,omitempty"`
	// since counts up with every record for another inode than the one before at its path (setRec); 0 is from before
	// this start. sought: the folder is gone from its path, and a scan looked for it everywhere (findMoved).
	since  int
	sought bool
	// From is set for a folder that took the place of another one (setRec): what is recorded in it with an older
	// version than this can be from that one (older).
	From int64 `json:"f,omitempty"`
	// Refs are the refs this version of a packed-refs file names, remote-tracking branches left out
	// (gitkeep.go). nil: a record from before it, or not known.
	Refs map[string]string `json:"r,omitzero"`
	// Data: the file is the data layer's (datahand.go). The version stays the last one that this device had, and Local follows the
	// file. Line: only since a pack that is here has it; the router marks no entry for those. Edited: the file has other bytes than
	// that version. Never: this device never had it. Was is Local of a file that a rule took out of the sync. Behind: a rule kept a
	// newer version of the entry out, while the file here is this one's, or the person did not want what is here (dropChanges).
	Data   bool       `json:"d,omitempty"`
	Line   bool       `json:"i,omitempty"`
	Edited bool       `json:"e,omitempty"`
	Never  bool       `json:"nv,omitempty"`
	Behind bool       `json:"bh,omitempty"`
	Was    *localStat `json:"z,omitempty"`
	// GitOwn is what the stored version of a repository's config says of git's three keys of one disk (D-868), kept by a
	// Windows PC. nil: that version is not known, or not understood.
	GitOwn *gitOwn `json:"g,omitempty"`
	// Out: on a server with a list, what was here lies in something that stays out now (used_kept.go).
	Out *outPlace `json:"u,omitempty"`
	// K is in the note of a landing alone: what this device knows of the path once the file is here (noteLanding).
	K known `json:"y,omitzero"`
	// OfServer: a server wrote what is here. A server that signs a text again did not write it (state.md §18.5).
	OfServer bool `json:"os,omitempty"`
	// Other: a result that another machine made and that has not landed here yet, also once this computer signed it again (state.md §18.8).
	Other bool `json:"ot,omitempty"`
	// Alone: a file of git's objects that a server deleted, so the hub has it no more. This computer keeps it (state.md §18.11).
	Alone bool `json:"al,omitempty"`
	// signed is the signature of the entry that setRemote took. setRec takes the K of it.
	signed *contract.ChangeSigned
}

// outPlace is where something of a project went that stays out: its path, and its number on the disk.
type outPlace struct {
	Path string `json:"p"`
	Ino  uint64 `json:"i"`
}

// folderMark is one file of a folder: its name, and what was seen there.
type folderMark struct {
	Name  string    `json:"n"`
	Local localStat `json:"l"`
}

func (r *record) observed() bool { return r != nil && r.Local.Kind != kindNone }

func (r *record) remote() bool { return r != nil && r.Version > 0 }

// left is a folder that another device deleted and that stays on this disk for what is in it (applyDelete), or a file that the data layer
// let go of, until what takes its place is here (stillHeld).
func (r *record) left() bool { return r.observed() && !r.remote() }

// maker is the device whose bytes r has: its writer, or the one that the writer had them from (state.md §4.1).
func (r *record) maker() string { return cmp.Or(r.BytesFrom, r.Writer) }

// setRemote copies an entry into the remote side of the record.
func (r *record) setRemote(e *contract.Entry) {
	r.Kind, r.Version, r.ContentID, r.Size, r.Exec, r.Target = e.Kind, e.Version, e.ContentID, e.Size, e.Exec, e.Target
	r.Writer, r.NSO, r.Result, r.BytesFrom, r.Behind, r.signed = e.DeviceID, e.NeverSyncOverride, e.Result, e.BytesFrom, false, e.Signed
	r.Alone = false
}

// heldGuard is a commit the router holds for confirmation (state.md §9).
type heldGuard struct {
	ConfirmationID string   `json:"confirmationId"`
	Reason         string   `json:"reason"`
	DeleteCount    int64    `json:"deleteCount"`
	ChangeCount    *int64   `json:"changeCount,omitempty"`
	Paths          []string `json:"paths"`
	CreatedAt      int64    `json:"createdAt"`
}

// deleteMark is one committed batch of deletes inside the client guard window.
type deleteMark struct {
	At    int64 `json:"at"`
	Count int64 `json:"count"`
}

// reviewItem is a remote change held on a laptop until `lunafold review` (state.md §10.1, §10.4).
type reviewItem struct {
	Path string `json:"path"`
	// Kind is "protected" (not materialized) or "rules" (materialized; upload rules wait).
	Kind   string          `json:"kind"`
	Entry  *contract.Entry `json:"entry"`
	Writer string          `json:"writer"`
	Seq    int64           `json:"seq"`
	// Signed is the signature of a delete (an entry has its own), and K what this device knows of the path when the change is here.
	Signed *contract.ChangeSigned `json:"signed,omitempty"`
	K      known                  `json:"y,omitzero"`
	// Restore is the version a reject still puts back after it deleted the held version (Entry is
	// then nil) and the restore failed.
	Restore *record `json:"restore,omitempty"`
	// Whole is the submodule or the linked worktree with which this delete waits, as one question (goesWith).
	Whole string `json:"whole,omitempty"`
}

// ownRule is a laptop's own copy of a rule file another principal changed: uploads keep using it
// until `lunafold review` accepts the change (state.md §10.1).
type ownRule struct {
	Absent bool   `json:"absent,omitempty"`
	Data   string `json:"data,omitempty"`
	// Next is the content id of the other principal's version that was written last, or is about to be. Here is the one before
	// it, which was on the disk when Next came.
	Next string `json:"next,omitempty"`
	Here string `json:"here,omitempty"`
	// Lost: the owner wrote Data here, and it gave way to another version before it was in the space (ownRuleLeaves). So it counts
	// beside that of another of the owner's laptops too, until the review (D-1174).
	Lost bool `json:"lost,omitempty"`
	// More counts beside Data: what it excludes stays here as well. It is what was known of the file before a lost run changed it
	// (undoneRule), or the version of another laptop to which Data gave way.
	More string `json:"more,omitempty"`
	// Copy is the conflict copy that the owner's version became at At, in Unix ms, and Ino its inode: a program that was saving the
	// file goes on writing there (ownCopy).
	Copy string `json:"copy,omitempty"`
	Ino  uint64 `json:"ino,omitempty"`
	At   int64  `json:"at,omitempty"`
}

// spaceMeta is the per-space sync state besides the records.
type spaceMeta struct {
	Device       string                         `json:"device,omitempty"` // whose records these are (newDevice)
	Applied      int64                          `json:"applied"`
	Last         lastRecord                     `json:"last,omitzero"`     // of the feed; with a Book only
	LostRead     listTip                        `json:"lostRead,omitzero"` // the list at which nothing of a lost machine was left to look at (signed_lost.go)
	Anew         bool                           `json:"anew,omitempty"`    // the index has to be listed again, also after a restart
	Head         int64                          `json:"head"`
	LastCommit   int64                          `json:"lastCommit"`
	Known        int64                          `json:"known,omitempty"` // engine.known: a restart asks for none of this device's own commits
	Tree         *treeID                        `json:"tree,omitempty"`
	FoldsCase    *bool                          `json:"foldsCase,omitempty"` // the hub's first answer whether the space folds names; with a Book only (keepCase)
	Materialized bool                           `json:"materialized"`
	HadFiles     bool                           `json:"hadFiles"`
	Guards       []heldGuard                    `json:"guards,omitempty"`
	DeleteMarks  []deleteMark                   `json:"deleteMarks,omitempty"`
	Reviews      map[string]reviewItem          `json:"reviews,omitempty"`
	OwnRules     map[string]ownRule             `json:"ownRules,omitempty"`
	ConflictOf   map[string]contract.ConflictOf `json:"conflictOf,omitempty"`
	// Commands is when this device had commands started on other ones, by "<device> <project folder>" (commandOn).
	Commands map[string]commandSpan `json:"commands,omitempty"`
	// HalfDBs are the databases at whose names a version is only in part, since a program came in the middle of its landing (place).
	HalfDBs map[string]bool `json:"halfDBs,omitempty"`
	// BesideDBs are the names that another device's versions of databases get beside the ones here (placeBeside).
	BesideDBs map[string]string `json:"besideDBs,omitempty"`
	Retry     map[string]int64  `json:"retry,omitempty"`
	// ResultCopies are the conflict copies that results made (noteResultCopy).
	ResultCopies map[string]bool `json:"resultCopies,omitempty"`
	// Skipped are the remote changes not written here that full rescans try again (skippedChange).
	Skipped map[string]skippedChange `json:"skipped,omitempty"`
	// Unseen are the news that the person has not seen yet, by the key of their warning (noteUnseen).
	Unseen map[string]contract.Warning `json:"unseen,omitempty"`
	// Losses are the session folders that stay as they are after a lost lease (loss).
	Losses []loss `json:"losses,omitempty"`
	// Refetch are the paths of engine.refetch, and those that wait (deferred) and that the feed brings no more: a restart in
	// between would leave them without a file here.
	Refetch map[string]bool `json:"refetch,omitempty"`
	// Ended are the files of engine.frees: after a restart in between, the data layer lets go of them before anything looks at them.
	Ended map[string]int64 `json:"ended,omitempty"`
	// First are the projects whose first copy is not whole in the router (state.md §2.5); true: it has begun. nil: a
	// version from before D-806 wrote this. Fresh: no full scan was sent since the index came, so what this disk has beside
	// it belongs to first copies, whatever the router has of those projects.
	First map[string]bool `json:"first,omitzero"`
	Fresh bool            `json:"fresh,omitempty"`
	// Inside are the projects that the router has in the folder of one of First: they moved there or went up before it, and
	// nothing of them waits (D-994).
	Inside map[string]bool `json:"inside,omitempty"`
	// Twins are the kept folders of whose name others have a project at the router, by contract.WideKey (noteTwins).
	Twins map[string]bool `json:"twins,omitempty"`
	// Stays are the .git folders that stay here although another device deleted them (staysWhole), each with the seq of
	// that delete: no delete of what the router had in one by then counts.
	Stays map[string]int64 `json:"stays,omitempty"`
	// Marks: the records know which entries are big files (dataRound). An older program drops it.
	Marks bool `json:"marks,omitempty"`
	// Used is a server's list of projects (used.go), sorted; empty: it has none. nil: this device has the whole linked folder.
	// Coming are the folders of it whose files are not all here yet.
	// Beside are those that joined by themselves, as a job wrote them beside its project.
	Used   []string `json:"used,omitzero"`
	Coming []string `json:"coming,omitempty"`
	Beside []string `json:"beside,omitempty"`
	// LeftRules is the text of each rule file that went with its folder, while that folder is still on this disk for what git
	// ignores in it.
	LeftRules map[string]string `json:"leftRules,omitempty"`
	// LeftOut are the paths that such rules left out here when their folder was one of the space again (leftout.go). They stay back, each with
	// all that is in it. The number is when nothing was there first, 0 while something is.
	LeftOut map[string]int64 `json:"leftOut,omitempty"`
	// Pause is the owner's pause of this folder, nil without one, and LastSync the lastSyncAt of the status when this was saved.
	Pause    *ownerPause `json:"pause,omitempty"`
	LastSync int64       `json:"lastSync,omitempty"`
	// Landing are the versions that a page is about to write, each with its remote side only (landing.go), and Shut the paths whose
	// versions wait for a folder that nobody may look into here (waitsShut).
	Landing map[string]record `json:"landing,omitempty"`
	Shut    map[string]bool   `json:"shut,omitempty"`
	// Passed are the files inside a .git of which another device's version came and was not written, since they had changed here, each with
	// the seq of that version (unwritten). The answer to this device's own change decides between the two (gitConflict).
	Passed map[string]int64 `json:"passed,omitempty"`
}

// store is the local sync database: one bbolt file in the state directory (config.md §1
// `state/`, 0700) holding a bucket per space with its records and meta.
type store struct{ db *bolt.DB }

var (
	bucketRecords = []byte("records")
	bucketFormer  = []byte("former") // the records keepFormer keeps
	bucketMeta    = []byte("meta")
	keyMeta       = []byte("meta")
)

// dbLockTimeout bounds the wait for the database file lock; another process holding it is a second
// daemon on the same state directory.
const dbLockTimeout = time.Second

func openStore(stateDir string) (*store, error) {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, err
	}
	db, err := bolt.Open(filepath.Join(stateDir, "sync.db"), 0o600, &bolt.Options{Timeout: dbLockTimeout})
	if err != nil {
		if errors.Is(err, bolt.ErrTimeout) {
			return nil, contract.NewError(contract.CodeInvalidState, "the sync database is in use by another process")
		}
		return nil, err
	}
	return &store{db: db}, nil
}

func (s *store) close() error { return s.db.Close() }

// load returns a space's records, those kept of what was at a path before (keepFormer), and the meta.
func (s *store) load(space string) (recs, former map[string]*record, meta spaceMeta, err error) {
	recs, former = map[string]*record{}, map[string]*record{}
	err = s.db.View(func(tx *bolt.Tx) error {
		sb := tx.Bucket([]byte(space))
		if sb == nil {
			return nil
		}
		for _, in := range []struct {
			bucket []byte
			recs   map[string]*record
		}{{bucketRecords, recs}, {bucketFormer, former}} {
			b := sb.Bucket(in.bucket)
			if b == nil {
				continue
			}
			if err := b.ForEach(func(k, v []byte) error {
				r := &record{}
				if err := json.Unmarshal(v, r); err != nil {
					return fmt.Errorf("record %q: %w", k, err)
				}
				in.recs[string(k)] = r
				return nil
			}); err != nil {
				return err
			}
		}
		if mb := sb.Bucket(bucketMeta); mb != nil {
			if v := mb.Get(keyMeta); v != nil {
				return json.Unmarshal(v, &meta)
			}
		}
		return nil
	})
	return recs, former, meta, err
}

// putRecords writes changed records (nil = deleted) into a bucket of a space.
func putRecords(sb *bolt.Bucket, bucket []byte, recs map[string]*record) error {
	rb, err := sb.CreateBucketIfNotExists(bucket)
	if err != nil {
		return err
	}
	for p, r := range recs {
		if r == nil {
			if err := rb.Delete([]byte(p)); err != nil {
				return err
			}
			continue
		}
		b, err := json.Marshal(r)
		if err != nil {
			return err
		}
		if err := rb.Put([]byte(p), b); err != nil {
			return err
		}
	}
	return nil
}

// saveGate, when set, is asked before each save: false loses it without a word, as a kill right before it does (tests).
var saveGate func(space string) bool

// save writes changed records (nil = deleted), both kinds, the meta and what is new in stamps, if there are any, in one transaction.
func (s *store) save(space string, recs, former map[string]*record, meta *spaceMeta, stamps ...*stampBook) error {
	if fsTrace != nil {
		for p := range recs {
			fsTrace("save", p)
		}
	}
	if saveGate != nil && !saveGate(space) {
		return nil
	}
	stamps = slices.DeleteFunc(stamps, func(k *stampBook) bool { return k == nil })
	err := s.db.Update(func(tx *bolt.Tx) error {
		sb, err := tx.CreateBucketIfNotExists([]byte(space))
		if err != nil {
			return err
		}
		for _, k := range stamps {
			if err := k.saveTo(sb); err != nil {
				return err
			}
		}
		if err := putRecords(sb, bucketRecords, recs); err != nil {
			return err
		}
		if err := putRecords(sb, bucketFormer, former); err != nil {
			return err
		}
		if meta == nil {
			return nil
		}
		mb, err := sb.CreateBucketIfNotExists(bucketMeta)
		if err != nil {
			return err
		}
		b, err := json.Marshal(meta)
		if err != nil {
			return err
		}
		return mb.Put(keyMeta, b)
	})
	if err != nil {
		return err
	}
	for _, k := range stamps {
		k.saved()
	}
	return nil
}

// reset drops a space's records (tree identity changed) and keeps nothing but meta.
func (s *store) resetRecords(space string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		sb := tx.Bucket([]byte(space))
		for _, b := range [][]byte{bucketRecords, bucketFormer} {
			if sb == nil || sb.Bucket(b) == nil {
				continue
			}
			if err := sb.DeleteBucket(b); err != nil {
				return err
			}
		}
		return nil
	})
}
