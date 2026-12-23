// Package owner keeps what this device knows of its owner by itself: the passkeys it trusts since its first contact with
// the router, and his yes to Auto mode and Bypass permissions, checked here with those keys (auth.md §4.5, D-372). A
// router that someone took over can neither give that yes nor put a key of its own in the place of the owner's.
package owner

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/logsafe"
)

// file is the record's name in the state folder (config.md §1, machine.md §1.2).
const file = "owner.json"

// euid is the user this process runs as; a test stands in another one.
var euid = os.Geteuid

// record is owner.json.
type record struct {
	Version      int    `json:"version"` // 1
	DeploymentID string `json:"deploymentId"`
	// Passkeys are those of the first contact that the router still lists: one it listed no more is gone for good.
	Passkeys []contract.OwnerPasskey `json:"passkeys"`
	Yes      *contract.OwnerYes      `json:"yes"`
	// EndedAt is the latest time this device knows up to which every yes ended: the `at` of the last one that ended here,
	// or what the router said. None that was given by then ever counts again.
	EndedAt int64 `json:"endedAt"`
	// Credential is what Open was given at the start that made the record.
	Credential string `json:"credential,omitempty"`
}

// Record is the owner as this device knows him.
type Record struct {
	path, host, credential string
	log                    *slog.Logger
	now                    func() time.Time

	mu sync.Mutex
	// covers are the modes of the yes that counts, by agent; nil: none does.
	covers  map[string][]string
	unknown bool
	// unwritten is what owner.json should say since a write failed: a full disk brings no yes back that ended.
	unwritten *record
}

// Open returns the record in the state folder dir of a device whose router is at routerURL: the owner's passkeys belong
// to that host. credential stands for what a machine's environment gave it to sign in with (machine.md §1.4), "" when it
// gave nothing, and on a laptop: a start with another one than the record's trusts the passkeys afresh.
func Open(dir, routerURL, credential string, log *slog.Logger) *Record {
	r := &Record{path: filepath.Join(dir, file), credential: credential, log: log, now: time.Now}
	if u, err := url.Parse(routerURL); err == nil {
		r.host = strings.ToLower(u.Hostname())
	}
	if rec, _, err := r.load(); credential != "" && err == nil && rec != nil && rec.Credential != credential {
		log.Info("started with another token or enrollment code: the owner's passkeys are trusted afresh")
		if err := Reset(dir); err != nil {
			log.Error("the owner's old passkeys are still trusted", "error", logsafe.Err(err))
		}
	}
	return r
}

// Reset forgets the owner, so that the next contact counts as the first. Only an act on the device itself does this: a
// token set by hand (config.md §2), or a machine started with another credential (Open).
func Reset(dir string) error {
	if err := os.Remove(filepath.Join(dir, file)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("owner: %w", err)
	}
	return nil
}

// load reads the record and its bytes; nil when there is none. A file that another user put there is none of this
// device's: a machine's files belong to the agent's user, its record to root (machine.md §1.3).
func (r *Record) load() (*record, []byte, error) {
	f, err := os.OpenFile(r.path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if sys, _ := st.Sys().(*syscall.Stat_t); sys == nil || int(sys.Uid) != euid() {
		return nil, nil, errors.New("it belongs to another user")
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, nil, err
	}
	var rec record
	if err := json.Unmarshal(data, &rec); err != nil {
		return nil, nil, err
	}
	if rec.Version != 1 || rec.DeploymentID == "" {
		return nil, nil, fmt.Errorf("version %d", rec.Version)
	}
	return &rec, data, nil
}

// Apply takes the passkeys and the yes that the router of deploymentID sent, p being nil from an older router, and
// reports whether a yes that counted until now counts no more. The file is read again each time, since Reset can come from
// another process. While it cannot be read or written, or names another deployment, no yes counts.
func (r *Record) Apply(deploymentID string, p *contract.OwnerProof) (ended bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	stood := r.covers != nil
	r.covers, r.unknown = nil, p != nil && p.Yes != nil
	rec, data, err := r.load()
	switch {
	case err != nil:
		r.log.Error("owner.json cannot be read, so no yes of the owner counts here", "error", logsafe.Err(err))
		return stood
	case rec == nil: // none yet, or a reset
		r.unwritten = nil
	case r.unwritten != nil:
		rec = r.unwritten
	}
	switch {
	case rec == nil && (p == nil || len(p.Passkeys) == 0):
		return stood
	case rec == nil:
		rec = &record{Version: 1, DeploymentID: deploymentID, Passkeys: slices.Clone(p.Passkeys), Credential: r.credential}
	case rec.DeploymentID != deploymentID:
		r.log.Error("the router names another deployment than at the first contact, so no yes counts here", "deploymentId", deploymentID)
		return stood
	}
	r.covers, r.unwritten = r.update(rec, p), nil
	if next, _ := json.Marshal(rec); !bytes.Equal(next, data) {
		if err := config.WriteFileAtomic(r.path, next, 0o600); err != nil {
			r.log.Error("owner.json cannot be written, so no yes of the owner counts here", "error", logsafe.Err(err))
			r.covers, r.unwritten = nil, rec
		}
	}
	return stood && r.covers == nil
}

// update brings rec to what p says and returns the modes of the yes that counts then. r.mu is held.
func (r *Record) update(rec *record, p *contract.OwnerProof) (covers map[string][]string) {
	// A date far ahead of this device's clock is a lie: such a yes would outlast each take-back, such an end each new yes.
	latest := r.now().UnixMilli() + contract.OwnerYesAheadMaxMs
	if p != nil {
		rec.Passkeys = slices.DeleteFunc(rec.Passkeys, func(k contract.OwnerPasskey) bool { return !slices.Contains(p.Passkeys, k) })
		if p.EndedAt != nil && *p.EndedAt <= latest {
			rec.EndedAt = max(rec.EndedAt, *p.EndedAt)
		}
	}
	last := rec.EndedAt // a new yes is later than the one held and every one that ended
	if rec.Yes != nil {
		s, err := rec.check(*rec.Yes, r.host)
		last = max(last, s.At)
		switch {
		case p != nil && p.Yes == nil, s.At <= rec.EndedAt: // the owner took it back
			rec.Yes, rec.EndedAt = nil, last
		case err != nil: // for good when its passkey is gone
			r.log.Warn("the owner's yes does not count here", "error", err.Error())
		default:
			covers = s.Modes
		}
	}
	r.unknown = false
	if p != nil && p.Yes != nil {
		s, err := rec.check(*p.Yes, r.host)
		if err == nil && s.At > latest {
			err = errors.New("it is dated ahead of this device's clock")
		}
		r.unknown = errors.Is(err, errUnknownPasskey)
		if err != nil {
			r.log.Warn("the router's yes of the owner does not count here", "error", err.Error())
		} else if s.At > last {
			rec.Yes, covers = p.Yes, s.Modes
		}
	}
	return covers
}

// Covers reports whether the owner's yes covers mode for agent on this device.
func (r *Record) Covers(agent, mode string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Contains(r.covers[agent], mode)
}

// Unknown reports that the router holds a yes that was given with a passkey this device does not trust: it came after the
// first contact, or the record cannot be used. Then only a reset on the device helps (auth.md §6).
func (r *Record) Unknown() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.unknown
}
