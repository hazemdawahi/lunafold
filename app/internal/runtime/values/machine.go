package values

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// MachineAPI is the part of the router that a machine needs (routerapi.Client).
type MachineAPI interface {
	MyValues(ctx context.Context) (contract.MyValuesResponse, error)
	MyValuesCopy(ctx context.Context, f contract.ValuesFileRef) (contract.MyValuesCopy, error)
}

// MachineDeps are what a Machine works with.
type MachineDeps struct {
	// Dir is <data>/state/values: the key, and a folder of records per deployment.
	Dir string
	API MachineAPI
	// Spaces are the folders of the spaces on this machine as they are now.
	Spaces func() []contract.LocalSpace
	// Owner owns the files (the agents' user); nil: the process.
	Owner *contract.FileOwner
	// DeploymentID and DeviceID are those of the last welcome of an earlier run, "" for none: a machine often learns that
	// it was removed before any welcome.
	DeploymentID, DeviceID string
	Check                  OwnerCheck
	Clock                  contract.Clock
	// Logger must take file paths out of the lines at info and above (logsafe.Handler).
	Logger *slog.Logger
}

// Machine keeps the environment files of this machine as the owner allows them (values.md §6): it asks the router, opens
// what is sealed for its key, and brings it into the projects' own files, where the machine's own values win.
type Machine struct {
	d    MachineDeps
	wake chan struct{}
	// work: one pass at a time.
	work sync.Mutex
	// said is the last failure logged for each path, so that a pass every half minute does not fill the log.
	said map[string]string

	mu                     sync.Mutex
	private, public        string
	deploymentID, deviceID string
	ask                    bool
}

// deploymentRE is the form of a deployment's id, which names a folder here.
var deploymentRE = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func NewMachine(d MachineDeps) *Machine {
	return &Machine{d: d, wake: make(chan struct{}, 1), said: map[string]string{}, deploymentID: d.DeploymentID, deviceID: d.DeviceID}
}

// PublicKey is the public half of this machine's key, for hello. The first call makes the key where there is none, and
// nothing else does: a machine that was removed gets no new one by asking. "" when it cannot be read: then the machine has
// no key for now and asks for nothing.
func (m *Machine) PublicKey() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.public == "" {
		var err error
		if m.private, m.public, err = openKey(m.d.Dir); err != nil {
			m.d.Logger.Error("the machine's seal key cannot be read", "err", err)
		}
	}
	return m.public
}

// key is the pair that the last hello had.
func (m *Machine) key() (private, public string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.private, m.public
}

// Welcome says which deployment this machine is connected to, as which device, and asks for its files.
func (m *Machine) Welcome(deploymentID, deviceID string) {
	m.mu.Lock()
	m.deploymentID, m.deviceID = deploymentID, deviceID
	m.mu.Unlock()
	m.Changed()
}

// Changed asks the router again (values.changed). Many calls make one ask.
func (m *Machine) Changed() {
	m.mu.Lock()
	m.ask = true
	m.mu.Unlock()
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// Run asks when told to, and looks at the files every valuesPassIntervalMs, until ctx ends.
func (m *Machine) Run(ctx context.Context) {
	t := m.d.Clock.NewTicker(time.Duration(contract.ValuesPassIntervalMs) * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.wake:
		case <-t.C():
		}
		m.mu.Lock()
		ask := m.ask
		m.ask = false
		m.mu.Unlock()
		err := m.Pass(ctx, ask)
		if err == nil || ctx.Err() != nil {
			continue
		}
		m.d.Logger.Info("environment files were not looked at in full", "err", err)
		if ask && passing(err) {
			m.mu.Lock()
			m.ask = true // at the next look: a socket that stays open brings no welcome
			m.mu.Unlock()
		}
	}
}

// passing reports whether an error may be gone the next time: the network's, the disk's, or one that the router calls so.
// Any other answer of the router stands until it says that something changed.
func passing(err error) bool {
	var e *contract.Error
	return !errors.As(err, &e) || e.Retryable
}

// Pass brings every file in line with its record, and with ask first gets from the router what is new or has ended. What
// fails for one file is logged, and the others go on; the error is one of the router, or of the records.
func (m *Machine) Pass(ctx context.Context, ask bool) error {
	m.work.Lock()
	defer m.work.Unlock()
	store, deviceID, ok := m.records()
	if !ok {
		return nil
	}
	recs, err := store.load()
	if err != nil {
		return err
	}
	if ask { // first, so that nothing is written once more that has ended
		err = m.fetch(ctx, store, recs, deviceID)
	}
	m.settle(store, recs)
	return err
}

// records are those of the deployment this machine belongs to; ok is false while none is known.
func (m *Machine) records() (s records, deviceID string, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return records{filepath.Join(m.d.Dir, m.deploymentID)}, m.deviceID, deploymentRE.MatchString(m.deploymentID)
}

// fetch asks the router and takes what is new into the records (values.md §6.1). A file that the answer does not name
// stays as it is: only what it names as ended goes.
func (m *Machine) fetch(ctx context.Context, store records, recs map[contract.ValuesFileRef]*record, deviceID string) error {
	private, public := m.key()
	if public == "" {
		return nil
	}
	mine, err := m.d.API.MyValues(ctx)
	if err != nil {
		return err
	}
	deploymentID := filepath.Base(store.dir)
	var failed error
	for _, f := range mine.Files {
		log := m.d.Logger.With("spaceId", f.SpaceID, "path", f.Root+"/"+f.Name)
		if !m.isPlace(f.ValuesFileRef) || !allowed(mine.Yeses, deploymentID, m.d.Check, f.ValuesProject, deviceID, public) {
			log.Warn("the router named an environment file that has no place here or no yes of the owner")
			continue
		}
		r := recs[f.ValuesFileRef]
		if r != nil && r.Ended { // allowed again before its values were out: they stay, and stay known as given
			r.Ended = false
			if err := store.save(r); err != nil {
				return err
			}
		}
		next := record{ValuesFileRef: f.ValuesFileRef}
		if r != nil {
			next = *r
		}
		// A new version, or the last one again after its values went out, since the owner said yes again: never an older one.
		taken := next.Taken[deviceID]
		fresh := func(v int64) bool { return v > taken || v == taken && !next.holds() }
		if !fresh(f.Version) {
			if f.Version < taken {
				log.Warn("the router names an older version of an environment file than this machine took", "version", f.Version, "taken", taken)
			}
			continue
		}
		c, err := m.d.API.MyValuesCopy(ctx, f.ValuesFileRef)
		if err != nil {
			log.Warn("an environment file was not fetched", "err", err)
			if failed == nil || passing(err) {
				failed = err
			}
			continue
		}
		text, err := contract.OpenSealed(private, contract.EnvSealContext(deploymentID, deviceID, f.ValuesFileRef, c.Version), c.Sealed)
		if err != nil || !fresh(c.Version) || len(text) > contract.ValueFileMaxBytes {
			log.Warn("an environment file was not taken", "version", c.Version, "taken", taken, "err", err)
			continue
		}
		if next.Next != nil && next.Folder != "" { // its write may have been cut
			next.Given = append(slices.Clone(next.Given[:min(len(next.Given), 1)]), next.Next)
		}
		next.Next, next.Taken = text, maps.Clone(next.Taken)
		if next.Taken == nil {
			next.Taken = map[string]int64{}
		}
		next.Taken[deviceID] = c.Version
		if err := store.save(&next); err != nil {
			return err
		}
		recs[f.ValuesFileRef] = &next
		log.Info("a new environment file came", "version", c.Version)
	}
	for _, f := range mine.Ended {
		if r := recs[f]; r != nil && !r.Ended && r.holds() {
			r.Ended = true
			if err := store.save(r); err != nil {
				return err
			}
		}
	}
	return failed
}

// isPlace reports whether the router may name this place at all: a path of an environment file in a space of this machine.
func (m *Machine) isPlace(f contract.ValuesFileRef) bool {
	r := record{ValuesFileRef: f}
	return (f.Root == "" || lfsync.ValidPath(f.Root)) && lfsync.ValidPath(f.Name) && lfsync.ValidPath(r.path()) && contract.IsValuesFile(f.Name) &&
		slices.ContainsFunc(m.d.Spaces(), func(s contract.LocalSpace) bool { return s.SpaceID == f.SpaceID })
}

// settle brings each file in line with its record. Two projects can name one path: the longer root counts.
func (m *Machine) settle(store records, recs map[contract.ValuesFileRef]*record) {
	folders := map[string]string{}
	for _, s := range m.d.Spaces() {
		folders[s.SpaceID] = s.Path
	}
	at := map[string][]*record{}
	for _, r := range recs {
		k := r.SpaceID + "\x00" + r.path()
		at[k] = append(at[k], r)
	}
	for _, k := range slices.Sorted(maps.Keys(at)) {
		same := at[k]
		slices.SortFunc(same, func(a, b *record) int { return cmp.Compare(len(b.Root), len(a.Root)) })
		var live []*record
		var err error
		for _, r := range same {
			if !r.Ended {
				if r.holds() {
					live = append(live, r)
				}
				continue
			}
			e := m.take(r.Folder, r)
			if e == nil {
				r.empty()
				e = store.save(r)
			}
			err = cmp.Or(err, e)
		}
		if folder := folders[same[0].SpaceID]; err == nil && len(live) > 0 && folder != "" {
			err = m.give(store, folder, live[0], live[1:])
		}
		switch {
		case err == nil || errors.Is(err, errWaits):
			delete(m.said, k)
		case m.said[k] != err.Error():
			m.said[k] = err.Error()
			m.d.Logger.Warn("an environment file was left as it is", "spaceId", same[0].SpaceID, "path", same[0].path(), "err", err)
		}
	}
}

// give writes the file when a new text came or the file is gone, else it only remembers how the file stands there
// (values.md §6.2). A cut at any place ends right the next time: the record knows a new text before the file has it, and
// calls it given only when the file is on the disk. others name the same path with a shorter root: what they gave is not
// the machine's own.
func (m *Machine) give(store records, folder string, r *record, others []*record) error {
	if r.Folder != "" && r.Folder != folder { // the space moved to another folder: the values do not stay in the old one
		if err := m.take(r.Folder, r); err != nil {
			return err
		}
		r.Folder = ""
		if err := store.save(r); err != nil {
			return err
		}
	}
	d, err := m.open(folder, r)
	if err != nil {
		return err
	}
	defer d.Close()
	cur, there, err := read(d, r.path())
	if err != nil {
		return err
	}
	ours := r.Folder != "" // the file that stands there is the one we wrote, whatever became of it
	if r.Next == nil && there && ours {
		if bytes.Equal(cur, r.Seen) {
			return nil
		}
		r.Seen = cur
		return store.save(r)
	}
	if there && len(cur) == 0 {
		// A program that writes the file empties it first ("tool > .env"), so an empty one counts only when it stays so.
		if st, err := d.Lstat(r.path()); err != nil || m.d.Clock.Now().Sub(st.ModTime()).Abs() < contract.ValuesPassIntervalMs*time.Millisecond {
			return cmp.Or(err, errWaits)
		}
	}
	text, stood, given := r.Next, cur, slices.Clone(r.Given)
	if text == nil {
		text = r.Given[0]
	}
	if !there {
		stood = r.Seen
	} else if !ours {
		given = nil // nothing was given in this file
	}
	for _, o := range others {
		given = append(given, o.texts()...)
	}
	merged := envfile.Merge(text, envfile.OwnOf(stood, text, given...))
	if !there || !ours || !bytes.Equal(cur, merged) {
		if err := m.replace(store, d, folder, r, cur, there, merged); err != nil {
			return err
		}
	}
	r.Given, r.Next, r.Seen = [][]byte{text}, nil, merged
	if err := store.save(r); err != nil {
		return err
	}
	for _, o := range others { // not in the file any more: its text comes anew when the longer root ends
		if o.Folder != "" {
			if o.Next == nil {
				o.Next = o.Given[0]
			}
			o.Given, o.Seen, o.Folder = nil, nil, ""
			if err := store.save(o); err != nil {
				return err
			}
		}
	}
	return nil
}

// replace writes the merged text over cur, the file as it was read.
func (m *Machine) replace(store records, d *lfsync.ConfinedDir, folder string, r *record, cur []byte, there bool, merged []byte) error {
	space, err := os.OpenRoot(folder)
	if err != nil {
		return err
	}
	tracked := envfile.Tracked(space, r.path())
	space.Close()
	if tracked {
		return errors.New("git tracks the file here")
	}
	if r.Folder == "" { // known before the first write, so that the values are found there after a cut
		r.Folder = folder
		if err := store.save(r); err != nil {
			return err
		}
	}
	// Once more, right before it is replaced, so that an edit of the last moment is not lost.
	if again, still, err := read(d, r.path()); err != nil || still != there || !bytes.Equal(again, cur) {
		return cmp.Or(err, errors.New("the file changed just now"))
	}
	return write(d, r.path(), merged)
}

// take takes what was given out of the file and leaves the machine's own values, also when git tracks the file by now
// (values.md §6.4). folder is the space's folder that it was written to, "" for none.
func (m *Machine) take(folder string, r *record) error {
	if folder == "" {
		return nil
	}
	d, err := m.open(folder, r)
	if errors.Is(err, errWaits) {
		return nil // the file went with its folder
	}
	if err != nil {
		return err
	}
	defer d.Close()
	cur, there, err := read(d, r.path())
	if err != nil || !there {
		return err
	}
	rest, empty := envfile.TakeBack(cur, r.texts()...)
	switch {
	case empty:
		if err := d.Remove(r.path()); err != nil {
			return err
		}
		return d.SyncDir(parent(r.path()))
	case !bytes.Equal(rest, cur):
		return write(d, r.path(), rest)
	}
	return nil
}

// Removed asks the router whether it refuses this machine because the owner removed it. Then it takes every given value
// out of the files, and the records and the key go (values.md §6.4). Any other answer changes nothing, nor does a router
// that is away. After an error something is left: the device token must stay, so that the next start goes on.
func (m *Machine) Removed(ctx context.Context) error {
	_, err := m.d.API.MyValues(ctx)
	var ce *contract.Error
	if !errors.As(err, &ce) || ce.Code != contract.CodeUnauthorized || ce.Details["reason"] != "revoked" {
		return nil
	}
	m.work.Lock()
	defer m.work.Unlock()
	stores, err := m.stores()
	if err != nil {
		return err
	}
	files := 0
	for _, store := range stores {
		n, err := m.clear(store)
		if files += n; err != nil {
			return err
		}
	}
	m.d.Logger.Info("the owner removed this machine: his environment values are out of its files", "files", files)
	return m.dropKey()
}

// Copied is for a machine that runs on a copy of another one's disk and is about to join as one of its own (machine.md
// §1.4). What the other one was given leaves the files as when a yes was taken back (values.md §6.4): a file that is in
// the way is tried again at every look. Then the key goes, and the next hello brings a new one. After an error the other
// machine's key is still here, and this one must not join.
func (m *Machine) Copied() error {
	m.work.Lock()
	defer m.work.Unlock()
	stores, err := m.stores()
	if err != nil {
		return err
	}
	for _, store := range stores {
		recs, err := store.load()
		if err != nil {
			return err
		}
		for _, r := range recs { // all of them before the first file: a cut leaves none as if it were given here
			r.Ended, r.Taken = true, nil // the other machine took those versions
			if err := store.save(r); err != nil {
				return err
			}
		}
		m.settle(store, recs)
	}
	m.d.Logger.Info("this machine runs on a copy of another one: what that one was given leaves its files, and it gets a key of its own")
	return m.dropKey()
}

// stores are the records of every hub that this machine had, not only of the present one.
func (m *Machine) stores() ([]records, error) {
	entries, err := os.ReadDir(m.d.Dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var out []records
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, records{filepath.Join(m.d.Dir, e.Name())})
		}
	}
	return out, nil
}

func (m *Machine) dropKey() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.private, m.public = "", ""
	if err := os.Remove(filepath.Join(m.d.Dir, keyFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// clear takes what one hub gave out of the files, and what a cut write left beside them: the file sync, which cleans that
// up, ends with the removal. Then its records go.
func (m *Machine) clear(store records) (files int, err error) {
	recs, err := store.load()
	if err != nil {
		return 0, err
	}
	var written []record
	for _, r := range recs {
		if r.Ended = true; r.Folder != "" {
			written = append(written, *r)
		}
	}
	m.settle(store, recs)
	left := 0
	for _, r := range recs {
		if r.holds() {
			left++
		}
	}
	if left > 0 {
		return 0, fmt.Errorf("%d of %d environment files still hold the owner's values", left, len(written))
	}
	for _, r := range written {
		d, err := m.open(r.Folder, &r)
		if err == nil {
			err = d.RemoveTemps(parent(r.path()))
			d.Close()
		}
		if err != nil && !errors.Is(err, errWaits) {
			return 0, err
		}
	}
	return len(written), os.RemoveAll(store.dir)
}

// errWaits: the file's folder is not on this machine; the file sync may bring it. Nothing here makes one.
var errWaits = errors.New("the folder is not here yet")

// open opens the space's folder for a file whose own folder is there. No link is followed in it.
func (m *Machine) open(folder string, r *record) (*lfsync.ConfinedDir, error) {
	if st, err := os.Stat(folder); err != nil || !st.IsDir() {
		return nil, errWaits
	}
	d, err := lfsync.OpenConfinedDir(folder, true, m.d.Owner)
	if err != nil {
		return nil, err
	}
	st, err := d.Lstat(parent(r.path()))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		err = errWaits
	case err == nil && !st.IsDir():
		err = errors.New("a link or a file stands in the place of its folder")
	}
	if err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

// read reads the file as it stands there; there is false when it is missing. A link is not followed, and a file that has
// another name too is not read: it may be one that the agents themselves cannot read.
func read(d *lfsync.ConfinedDir, rel string) (text []byte, there bool, err error) {
	f, err := d.OpenRW(rel)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	const limit = 2 * contract.ValueFileMaxBytes // the given text, and as much again of the machine's own
	if text, err = io.ReadAll(io.LimitReader(f, limit+1)); err == nil && len(text) > limit {
		err = errors.New("the file is too large")
	}
	return text, true, err
}

// write replaces the file, 0600 and the agents' user's, and is done when it is on the disk.
func write(d *lfsync.ConfinedDir, rel string, text []byte) error {
	if err := d.WriteFile(rel, text, false); err != nil {
		return err
	}
	return d.SyncDir(parent(rel))
}

func parent(p string) string { return p[:max(0, strings.LastIndexByte(p, '/'))] }
