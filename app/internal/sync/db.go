package sync

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
	NSO       bool               `json:"o,omitempty"`
	Local     localStat          `json:"l"`
	// LocalName is the local spelling when it differs from the NFC path (state.md §5.2).
	LocalName string `json:"n,omitempty"`
}

func (r *record) observed() bool { return r != nil && r.Local.Kind != kindNone }

func (r *record) remote() bool { return r != nil && r.Version > 0 }

// setRemote copies an entry into the remote side of the record.
func (r *record) setRemote(e *contract.Entry) {
	r.Kind, r.Version, r.ContentID, r.Size, r.Exec, r.Target = e.Kind, e.Version, e.ContentID, e.Size, e.Exec, e.Target
	r.Writer, r.NSO = e.DeviceID, e.NeverSyncOverride
}

// heldGuard is a commit the router holds for confirmation (state.md §9).
type heldGuard struct {
	ConfirmationID string   `json:"confirmationId"`
	Reason         string   `json:"reason"`
	DeleteCount    int64    `json:"deleteCount"`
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
	// Restore is the version a reject still puts back after it deleted the held version (Entry is
	// then nil) and the restore failed.
	Restore *record `json:"restore,omitempty"`
}

// ownRule is a laptop's own copy of a rule file another principal changed: uploads keep using it
// until `lunafold review` accepts the change (state.md §10.1).
type ownRule struct {
	Absent bool   `json:"absent,omitempty"`
	Data   string `json:"data,omitempty"`
}

// spaceMeta is the per-space sync state besides the records.
type spaceMeta struct {
	Applied      int64                          `json:"applied"`
	Head         int64                          `json:"head"`
	LastCommit   int64                          `json:"lastCommit"`
	Tree         *treeID                        `json:"tree,omitempty"`
	Materialized bool                           `json:"materialized"`
	HadFiles     bool                           `json:"hadFiles"`
	Guards       []heldGuard                    `json:"guards,omitempty"`
	DeleteMarks  []deleteMark                   `json:"deleteMarks,omitempty"`
	Reviews      map[string]reviewItem          `json:"reviews,omitempty"`
	OwnRules     map[string]ownRule             `json:"ownRules,omitempty"`
	ConflictOf   map[string]contract.ConflictOf `json:"conflictOf,omitempty"`
	Retry        map[string]int64               `json:"retry,omitempty"`
	// Skipped are the remote changes not written here that full rescans try again (skippedChange).
	Skipped map[string]skippedChange `json:"skipped,omitempty"`
}

// store is the local sync database: one bbolt file in the state directory (config.md §1
// `state/`, 0700) holding a bucket per space with its records and meta.
type store struct{ db *bolt.DB }

var (
	bucketRecords = []byte("records")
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

// load returns a space's records and meta.
func (s *store) load(space string) (map[string]*record, spaceMeta, error) {
	recs := map[string]*record{}
	var meta spaceMeta
	err := s.db.View(func(tx *bolt.Tx) error {
		sb := tx.Bucket([]byte(space))
		if sb == nil {
			return nil
		}
		if rb := sb.Bucket(bucketRecords); rb != nil {
			if err := rb.ForEach(func(k, v []byte) error {
				r := &record{}
				if err := json.Unmarshal(v, r); err != nil {
					return fmt.Errorf("record %q: %w", k, err)
				}
				recs[string(k)] = r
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
	return recs, meta, err
}

// save writes changed records (nil = deleted) and the meta in one transaction.
func (s *store) save(space string, recs map[string]*record, meta *spaceMeta) error {
	if fsTrace != nil {
		for p := range recs {
			fsTrace("save", p)
		}
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		sb, err := tx.CreateBucketIfNotExists([]byte(space))
		if err != nil {
			return err
		}
		rb, err := sb.CreateBucketIfNotExists(bucketRecords)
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
}

// reset drops a space's records (tree identity changed) and keeps nothing but meta.
func (s *store) resetRecords(space string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		sb := tx.Bucket([]byte(space))
		if sb == nil || sb.Bucket(bucketRecords) == nil {
			return nil
		}
		return sb.DeleteBucket(bucketRecords)
	})
}
