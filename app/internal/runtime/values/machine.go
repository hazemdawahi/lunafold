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
	"path"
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
	MyValues(ctx context.Context, lists map[string][]string) (contract.MyValuesResponse, error)
	MyValuesCopy(ctx context.Context, f contract.ValuesFileRef) (contract.MyValuesCopy, error)
}

// MachineDeps are what a Machine works with.
type MachineDeps struct {
	// Dir is <data>/state/values: the key, and a folder of records per deployment.
	Dir string
	API MachineAPI
	// Spaces are the folders of the spaces on this machine as they are now.
	Spaces func() []contract.LocalSpace
	// Projects are the lists of a machine that has only the projects used on it, by space, as they are now: each question to
	// the router has them (values.md §6.1). nil, or a nil answer: this machine has everything.
	Projects func() map[string][]string
	// Owner owns the files (the agents' user); nil: the process.
	Owner *contract.FileOwner
	// DeploymentID and DeviceID are those of the last welcome of an earlier run, "" for none: a machine often learns that
	// it was removed before any welcome.
	DeploymentID, DeviceID string
	// Check is asked for each yes that would hand over a file; nil: no yes counts.
	Check OwnerCheck
	// Secrets is told which of the values given here stay out of chats, events and logs (values.md §6.7), whenever that list
	// is another one, and before a file holds a new value, and once the machine's private key, which opens them; nil: nobody is.
	Secrets func(values []string)
	Clock   contract.Clock
	// Logger must take file paths out of the lines at info and above (logsafe.Handler).
	Logger *slog.Logger
}

// Machine keeps the environment files of this machine as the owner allows them (values.md §6): it asks the router, opens
// what is sealed for its key, and brings it into the projects' own files, where the machine's own values win.
type Machine struct {
	d    MachineDeps
	wake chan struct{}
	// work is held for the records and the files, by one at a time, and never while the router is asked: the look before an
	// agent starts (MoreTrust) must not wait for the network.
	work sync.Mutex
	// said is the last failure logged for each path, so that a pass every half minute does not fill the log.
	said map[string]string
	// secrets is what Secrets was told last.
	secrets []string
	// failed asks came one after the other; the next one waits for rest more ticks. Only Run uses them.
	failed, rest int

	mu                     sync.Mutex
	private, public        string
	deploymentID, deviceID string
	// ask: the next pass of Run asks the router; ready: Ready waits for it. begun and ended count the passes that ask, and
	// done closes when one ended.
	ask, ready   bool
	begun, ended int
	done         chan struct{}
	// What the last answer said is missing (values.md §6.1). Only a pass that Ready waits for adds to asks: the agent's
	// folder is listed again once it runs, and an item that came in between would end it.
	asks    map[contract.ValuesProject]contract.ValuesAsk
	waiting []contract.ValuesWait
	// vain are those of waiting for which a wait ended without the copies: nobody waits again while they stay the same.
	vain []contract.ValuesWait
	// unwritten are the files that cannot be written, by space and path.
	unwritten map[string]unwritten
	// refused: a yes did not count at the last answer; owners counts how often the owner's passkeys were taken in.
	refused bool
	owners  int
	// unsure: the last ask failed on the way, or a file was not fetched, so nobody knows here what is missing. waived are the
	// projects of which a yes did not count.
	unsure bool
	waived map[contract.ValuesProject]bool
}

// unwritten is a file whose values are not in it, and why: "tracked", "link", "too_large" or "failed" (values.md §6.2).
type unwritten struct {
	contract.ValuesFileRef
	reason string
}

// deploymentRE is the form of a deployment's id, which names a folder here.
var deploymentRE = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func NewMachine(d MachineDeps) *Machine {
	return &Machine{d: d, wake: make(chan struct{}, 1), said: map[string]string{}, done: make(chan struct{}),
		deploymentID: d.DeploymentID, deviceID: d.DeviceID}
}

// PublicKey is the public half of this machine's key, for hello. The first call makes the key where there is none, and
// nothing else does: a machine that was removed gets no new one by asking. "" when it cannot be read: then the machine has
// no key for now and asks for nothing.
func (m *Machine) PublicKey() string {
	m.mu.Lock()
	first := m.public == ""
	if first {
		var err error
		if m.private, m.public, err = openKey(m.d.Dir); err != nil {
			m.d.Logger.Error("the machine's seal key cannot be read", "err", err)
		}
	}
	private, public := m.private, m.public
	m.mu.Unlock()
	if first && private != "" && m.d.Secrets != nil {
		m.d.Secrets([]string{private})
	}
	return public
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
	if m.deploymentID != deploymentID || m.deviceID != deviceID {
		m.asks = nil
	}
	m.deploymentID, m.deviceID = deploymentID, deviceID
	m.mu.Unlock()
	m.askSoon(false)
}

// Changed asks the router again (values.changed). Many calls make one ask.
func (m *Machine) Changed() { m.askSoon(false) }

// OwnerChanged is told when this device took in the owner's passkeys. The first welcome brings them after the values were
// asked for, so a yes that did not count is looked at again (values.md §5.5).
func (m *Machine) OwnerChanged() {
	m.mu.Lock()
	m.owners++
	refused := m.refused
	m.mu.Unlock()
	if refused {
		m.askSoon(false)
	}
}

// askSoon makes Run ask the router, and returns how many such passes began until now.
func (m *Machine) askSoon(ready bool) (begun int) {
	m.mu.Lock()
	m.ask, m.ready = true, m.ready || ready
	begun = m.begun
	m.mu.Unlock()
	select {
	case m.wake <- struct{}{}:
	default:
	}
	return begun
}

// Ready is this machine's part of step A4 (values.md §6.5) for a session in the folder cwd of a space: it asks the router
// and brings the files in line, and while a computer can still seal some for the folder's project it waits for those, at
// most valuesReadyWaitMs in all. Whatever fails, the agent starts, and the file comes when it can.
func (m *Machine) Ready(ctx context.Context, spaceID, cwd string) {
	if _, _, ok := m.records(); !ok {
		return
	}
	if _, public := m.key(); public == "" {
		return
	}
	limit := m.d.Clock.NewTimer(contract.ValuesReadyWaitMs * time.Millisecond)
	defer limit.Stop()
	over := false
	for begun := m.askSoon(true); ; {
		m.mu.Lock()
		asked, done := m.ended > begun, m.done
		m.mu.Unlock()
		if asked {
			wait := m.waitsFor(spaceID, cwd)
			if !wait.Soon {
				return
			}
			if over {
				m.mu.Lock()
				m.vain = append(m.vain, wait)
				m.mu.Unlock()
			}
		}
		if over {
			return
		}
		select {
		case <-done:
		case <-limit.C():
			over = true // and once more: the answer can have come at the same moment
		case <-ctx.Done():
			return
		}
	}
}

// waitsFor is what the last answer says is still to come for the project of the folder cwd in a space, zero for nothing, and
// for what somebody waited for in vain. A project that comes here for the first time has no folder yet: then it is the one
// with the longest root that holds cwd.
func (m *Machine) waitsFor(spaceID, cwd string) (wait contract.ValuesWait) {
	project, err := m.projectIn(spaceID, cwd)
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, w := range m.waiting {
		holds := w.Root == project.Root
		if err != nil {
			holds = (w.Root == "" || strings.HasPrefix(cwd+"/", w.Root+"/")) && len(w.Root) >= len(wait.Root)
		}
		if w.SpaceID == spaceID && holds {
			wait = w
		}
	}
	if slices.Contains(m.vain, wait) {
		return contract.ValuesWait{}
	}
	return wait
}

// Missing says why an agent that starts in the folder cwd of a space has not all the values that the owner allowed its
// project here, and what helps (values.md §6.5); "" when it has them, or when he allowed none.
func (m *Machine) Missing(spaceID, cwd string) string {
	project, err := m.projectIn(spaceID, cwd)
	if err != nil {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range slices.Sorted(maps.Keys(m.unwritten)) {
		if u := m.unwritten[k]; u.ValuesProject == project {
			return fmt.Sprintf(unwrittenWords[u.reason], u.Name)
		}
	}
	for _, w := range m.waiting {
		if w.ValuesProject != project {
			continue
		}
		if w.Soon {
			return "The computer that has them did not send them in time. They come here as soon as it does. If they don't, run lunafold doctor on that computer: it says why."
		}
		// It can be removed by now, and another one can have them too: the router says neither.
		return "The computer that had them last is asleep or away. They come here when a computer that has them is back."
	}
	return ""
}

// What a start (jobs.md §13.4) hears of the values of its project (Asked).
const (
	AskedNothing = ""        // all that the owner allowed is here, or he allowed nothing and is asked nothing
	AskedYes     = "yes"     // the hub asks for his yes
	AskedSoon    = "soon"    // copies come by themselves: a computer that is on seals them, or this machine writes them again
	AskedNone    = "none"    // no computer can send them now, or their file cannot be written here (Missing says why)
	AskedUnknown = "unknown" // the last ask did not get an answer that says it
)

// Asked is what is known of the values of the project of the folder cwd in a space, after Ready, and next closes when a later
// pass has asked the router: then it can be another answer. Only a pass of Ready says of which projects he is asked. A file that git tracks here is there already, and stops nothing.
func (m *Machine) Asked(spaceID, cwd string) (state string, next <-chan struct{}) {
	project, err := m.projectIn(spaceID, cwd)
	m.mu.Lock()
	defer m.mu.Unlock()
	next = m.done
	if m.unsure || err != nil || m.ended == 0 || m.waived[project] {
		return AskedUnknown, next
	}
	if _, asks := m.asks[project]; asks {
		return AskedYes, next
	}
	for _, w := range m.waiting {
		if w.ValuesProject == project {
			if w.Soon {
				return AskedSoon, next
			}
			state = AskedNone
		}
	}
	for _, u := range m.unwritten {
		switch {
		case u.ValuesProject != project || u.reason == "tracked":
		case u.reason == "failed":
			return AskedSoon, next
		default:
			state = AskedNone
		}
	}
	return state, next
}

// unwrittenWords say of a file that it cannot be written, and what helps.
var unwrittenWords = map[string]string{
	"tracked":   "Git tracks %s on this machine, so it stays as it is. Take it out of git there, and the values come.",
	"link":      "%s is a link on this machine or has a second name, so it stays as it is. Delete it there, and the values come.",
	"too_large": "%s is too large on this machine, so it stays as it is. Delete it there, and the values come.",
	"failed":    "This machine could not write %s: its disk may be full. It tries again by itself.",
}

// Warnings are the files that this machine cannot write, for device.status (values.md §6.2).
func (m *Machine) Warnings() (out []contract.Warning) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range slices.Sorted(maps.Keys(m.unwritten)) {
		u := m.unwritten[k]
		path := (&record{ValuesFileRef: u.ValuesFileRef}).path()
		out = append(out, contract.Warning{Code: contract.WarnValuesNotWritten, Message: fmt.Sprintf(unwrittenWords[u.reason], path),
			Details: map[string]any{"spaceId": u.SpaceID, "path": path, "reason": u.reason}})
	}
	return out
}

// MoreTrust is what the owner is asked besides the trust of a session's folder: the values of its project, when he has not
// decided on them for this machine (values.md §5.6). root is the space's folder and cwd the session's. The project's files
// can have come after Ready, so it first brings the environment files in line once more; it asks the router nothing.
func (m *Machine) MoreTrust(_ context.Context, root, cwd string) []contract.TrustItem {
	store, deviceID, ok := m.records()
	if !ok {
		return nil
	}
	if err := m.look(store); err != nil {
		m.d.Logger.Warn("environment files were not looked at before an agent", "err", err)
	}
	_, public := m.key()
	m.mu.Lock()
	asks := m.asks // replaced as a whole, never changed
	m.mu.Unlock()
	spaces := m.d.Spaces()
	i := slices.IndexFunc(spaces, func(s contract.LocalSpace) bool { return filepath.Clean(s.Path) == filepath.Clean(root) })
	if len(asks) == 0 || i < 0 || public == "" {
		return nil
	}
	project, err := projectOf(root, cwd)
	if err != nil {
		m.d.Logger.Warn("the project of a session's folder is not known, so its values are not asked for", "err", err)
		return nil
	}
	ask, is := asks[contract.ValuesProject{SpaceID: spaces[i].SpaceID, Root: project}]
	if !is {
		return nil
	}
	return []contract.TrustItem{{Group: contract.TrustValues, Name: count(ask.Names, "value") + " in " + count(ask.Files, "file"), Root: &project,
		Digest: contract.TrustDigest(contract.TrustValues, project, "values", []string{ask.SpaceID, deviceID, public})}}
}

// projectOf is the project of the folder cwd in the space at root (values.md §1).
func projectOf(root, cwd string) (string, error) {
	rel, err := filepath.Rel(root, cwd)
	if err != nil {
		return "", err
	}
	if rel = filepath.ToSlash(rel); rel == "." {
		rel = ""
	}
	space, err := os.OpenRoot(root)
	if err != nil {
		return "", err
	}
	defer space.Close()
	return envfile.ProjectRoot(space, rel)
}

// projectIn is the same for a path in a space of this machine.
func (m *Machine) projectIn(spaceID, cwd string) (contract.ValuesProject, error) {
	for _, s := range m.d.Spaces() {
		if s.SpaceID == spaceID {
			root, err := projectOf(s.Path, filepath.Join(s.Path, filepath.FromSlash(cwd)))
			return contract.ValuesProject{SpaceID: spaceID, Root: root}, err
		}
	}
	return contract.ValuesProject{}, fs.ErrNotExist
}

func count(n int64, what string) string {
	if n != 1 {
		what += "s"
	}
	return fmt.Sprintf("%d %s", n, what)
}

// Run asks when told to, and looks at the files every valuesPassIntervalMs, until ctx ends.
func (m *Machine) Run(ctx context.Context) {
	t := m.d.Clock.NewTicker(time.Duration(contract.ValuesPassIntervalMs) * time.Millisecond)
	defer t.Stop()
	for {
		again := false
		select {
		case <-ctx.Done():
			return
		case <-m.wake: // it can come late, for an ask that is over
		case <-t.C():
			again = m.rest == 1
			m.rest = max(0, m.rest-1)
		}
		m.mu.Lock()
		if m.ask { // told to, so the pauses start anew
			m.failed, m.rest = 0, 0
		}
		ask, ready := m.ask || again, m.ready
		m.ask, m.ready = false, false
		if ask {
			m.begun++
		}
		m.mu.Unlock()
		err := m.pass(ctx, ask, ready)
		if ask {
			m.mu.Lock()
			m.ended, m.unsure = m.begun, err != nil && passing(err)
			close(m.done)
			m.done = make(chan struct{})
			m.mu.Unlock()
		}
		if err == nil || ctx.Err() != nil {
			continue
		}
		m.d.Logger.Info("environment files were not looked at in full", "err", err)
		if ask && passing(err) { // a socket that stays open brings no welcome
			m.failed++
			m.rest = 1 << min(m.failed-1, 30)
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
func (m *Machine) Pass(ctx context.Context, ask bool) error { return m.pass(ctx, ask, false) }

func (m *Machine) pass(ctx context.Context, ask, ready bool) error {
	store, deviceID, ok := m.records()
	if !ok {
		return nil
	}
	var err error
	if ask { // first, so that nothing is written once more that has ended
		err = m.fetch(ctx, store, deviceID, ready)
	}
	if e := m.look(store); e != nil {
		return e
	}
	return err
}

// look brings every file in line with its record, on this disk alone.
func (m *Machine) look(store records) error {
	m.work.Lock()
	defer m.work.Unlock()
	recs, err := store.load()
	if err != nil {
		return err
	}
	if list := secretsOf(recs); m.d.Secrets != nil && !slices.Equal(list, m.secrets) {
		m.secrets = list
		m.d.Secrets(list) // before the files have them
	}
	m.settle(store, recs)
	return nil
}

// Given are the values that this machine was given and that stay out of chats, and its private key, for a process that starts.
func (m *Machine) Given() (list []string) {
	if private, _, err := readKey(m.d.Dir); err == nil {
		list = append(list, private)
	}
	store, _, ok := m.records()
	if !ok {
		return list
	}
	m.work.Lock()
	defer m.work.Unlock()
	recs, err := store.load()
	if err != nil {
		m.d.Logger.Error("the values given to this machine cannot be read", "err", err)
		return list
	}
	return append(list, secretsOf(recs)...)
}

// secretsOf are the values in the texts of the records that stay out of chats.
func secretsOf(recs map[contract.ValuesFileRef]*record) []string {
	var out []string
	for _, r := range recs {
		for _, text := range r.texts() {
			out = append(out, envfile.SecretValues(filepath.Join(r.Folder, filepath.FromSlash(r.path())), text)...)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// records are those of the deployment this machine belongs to; ok is false while none is known.
func (m *Machine) records() (s records, deviceID string, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return records{filepath.Join(m.d.Dir, m.deploymentID)}, m.deviceID, deploymentRE.MatchString(m.deploymentID)
}

// mine asks the router what this machine may have, with the lists of its projects as they are now.
func (m *Machine) mine(ctx context.Context) (contract.MyValuesResponse, error) {
	var lists map[string][]string
	if m.d.Projects != nil {
		lists = m.d.Projects()
	}
	return m.d.API.MyValues(ctx, lists)
}

// fetch asks the router and takes what is new into the records (values.md §6.1). A file that the answer does not name
// stays as it is: only what it names as ended goes.
func (m *Machine) fetch(ctx context.Context, store records, deviceID string, ready bool) error {
	private, public := m.key()
	if public == "" {
		return nil
	}
	m.mu.Lock()
	owners := m.owners
	m.mu.Unlock()
	mine, err := m.mine(ctx)
	m.heard(mine, err, ready)
	if err != nil {
		return err
	}
	deploymentID := filepath.Base(store.dir)
	var failed error
	refused, waived, spaces := false, map[contract.ValuesProject]bool{}, m.d.Spaces()
	for _, f := range mine.Files {
		if outside(spaces, f.ValuesFileRef) {
			continue
		}
		log := m.d.Logger.With("spaceId", f.SpaceID, "path", f.Root+"/"+f.Name)
		place := m.isPlace(f.ValuesFileRef)
		if !place || !allowed(mine.Yeses, deploymentID, m.d.Check, f.ValuesProject, deviceID, public) {
			log.Warn("the router named an environment file that has no place here or no yes of the owner")
			refused, waived[f.ValuesProject] = refused || place, place
			continue
		}
		fresh, taken, err := m.wants(store, f, deviceID)
		if err != nil {
			return err
		}
		if !fresh && f.Version < taken {
			log.Warn("the router names an older version of an environment file than this machine took", "version", f.Version, "taken", taken)
		}
		if fresh {
			c, err := m.d.API.MyValuesCopy(ctx, f.ValuesFileRef)
			if err != nil {
				log.Warn("an environment file was not fetched", "err", err)
				if failed == nil || passing(err) {
					failed = err
				}
				continue
			}
			text, err := contract.OpenSealed(private, contract.EnvSealContext(deploymentID, deviceID, f.ValuesFileRef, c.Version), c.Sealed)
			took := false
			if err == nil && len(text) <= contract.ValueFileMaxBytes {
				if took, err = m.accept(store, f, deviceID, public, c.Version, text); err != nil {
					return err
				}
			}
			if !took {
				log.Warn("an environment file was not taken", "version", c.Version, "taken", taken, "err", err)
				continue
			}
			log.Info("a new environment file came", "version", c.Version)
		}
		if f.Again != nil {
			if err := m.change(store, f.ValuesFileRef, func(r *record) bool {
				if !r.holds() || *f.Again <= r.Again {
					return false
				}
				r.Again, r.Anew = *f.Again, true
				return true
			}); err != nil {
				return err
			}
		}
	}
	for _, f := range mine.Ended {
		if outside(spaces, f) {
			continue
		}
		if err := m.change(store, f, func(r *record) bool {
			ends := !r.Ended && r.holds()
			r.Ended = r.Ended || ends
			return ends
		}); err != nil {
			return err
		}
	}
	m.mu.Lock()
	m.refused, m.waived = refused, waived
	late := refused && m.owners != owners // the passkeys came while the yes was looked at
	m.mu.Unlock()
	if late {
		m.askSoon(false)
	}
	return failed
}

// heard keeps what an answer says is missing. Without an answer nobody waits for a copy.
func (m *Machine) heard(mine contract.MyValuesResponse, err error, ready bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.waiting = mine.Waiting; err != nil {
		m.waiting = nil
		return
	}
	m.vain = slices.DeleteFunc(m.vain, func(w contract.ValuesWait) bool { return !slices.Contains(m.waiting, w) })
	asks := map[contract.ValuesProject]contract.ValuesAsk{}
	for _, a := range mine.Asks {
		if _, had := m.asks[a.ValuesProject]; had || ready {
			asks[a.ValuesProject] = a
		}
	}
	m.asks = asks
}

// change changes one record, when edit says so.
func (m *Machine) change(store records, f contract.ValuesFileRef, edit func(*record) bool) error {
	m.work.Lock()
	defer m.work.Unlock()
	r, err := store.get(f)
	if err != nil || !edit(r) {
		return err
	}
	return store.save(r)
}

// wants reports whether this machine fetches a file that the owner allows, and the highest version it took of it.
func (m *Machine) wants(store records, f contract.MyValuesFile, deviceID string) (fresh bool, taken int64, err error) {
	err = m.change(store, f.ValuesFileRef, func(r *record) bool {
		fresh, taken = r.fresh(deviceID, f.Version), r.Taken[deviceID]
		again := r.Ended // allowed again before its values were out: they stay, and stay known as given
		r.Ended = false
		return again
	})
	return fresh, taken, err
}

// accept takes one text into its record; took is false when a later one is there, or when the machine was removed while the
// router was asked: then it has another key or none, and nothing new comes to it.
func (m *Machine) accept(store records, f contract.MyValuesFile, deviceID, public string, version int64, text []byte) (took bool, err error) {
	err = m.change(store, f.ValuesFileRef, func(r *record) bool {
		if _, now := m.key(); now != public || !r.fresh(deviceID, version) {
			return false
		}
		if r.Next != nil && r.Folder != "" { // its write may have been cut
			r.Given = append(r.Given, r.Next)
		}
		if !r.holds() && f.Again != nil { // he asked for the computer's values when this file had none here
			r.Again = max(r.Again, *f.Again)
		}
		if r.Taken == nil {
			r.Taken = map[string]int64{}
		}
		r.Next, r.Taken[deviceID], took = text, version, true
		return true
	})
	return took && err == nil, err
}

// isPlace reports whether the router may name this place at all: a path of an environment file in a space of this machine.
func (m *Machine) isPlace(f contract.ValuesFileRef) bool {
	r := record{ValuesFileRef: f}
	return (f.Root == "" || lfsync.ValidPath(f.Root)) && lfsync.ValidPath(f.Name) && lfsync.ValidPath(r.path()) && contract.IsValuesFile(f.Name) &&
		slices.ContainsFunc(m.d.Spaces(), func(s contract.LocalSpace) bool { return s.SpaceID == f.SpaceID })
}

// settle brings each file in line with its record. Two projects can name one path: the longer root counts.
func (m *Machine) settle(store records, recs map[contract.ValuesFileRef]*record) {
	folders, spaces := map[string]string{}, m.d.Spaces()
	for _, s := range spaces {
		folders[s.SpaceID] = s.Path
	}
	at, failed := map[string][]*record{}, map[string]unwritten{}
	for _, r := range recs {
		k := r.SpaceID + "\x00" + r.path()
		at[k] = append(at[k], r)
	}
	for _, k := range slices.Sorted(maps.Keys(at)) {
		same := at[k]
		if outside(spaces, same[0].ValuesFileRef) {
			continue // the file stays as it is
		}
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
			var e error
			if r.Seen != nil { // what lacks in the file from now on is not what the machine took out
				r.Seen = nil
				e = store.save(r)
			}
			if e == nil {
				e = m.take(r.Folder, r)
			}
			if e == nil {
				r.empty()
				e = store.save(r)
			}
			err = cmp.Or(err, e)
		}
		if folder := folders[same[0].SpaceID]; err == nil && len(live) > 0 && folder != "" {
			if err = m.give(store, folder, live[0], live[1:]); err != nil && !errors.Is(err, errWaits) {
				failed[k] = unwritten{live[0].ValuesFileRef, reasonOf(err)}
			}
		}
		switch {
		case err == nil || errors.Is(err, errWaits):
			delete(m.said, k)
		case m.said[k] != err.Error():
			m.said[k] = err.Error()
			m.d.Logger.Warn("an environment file was left as it is", "spaceId", same[0].SpaceID, "path", same[0].path(), "err", err)
		}
	}
	m.mu.Lock()
	m.unwritten = failed
	m.mu.Unlock()
}

var (
	errTracked  = errors.New("git tracks the file here")
	errTooLarge = errors.New("the file is too large")
)

// reasonOf is the word for why a file cannot be written (values.md §6.2).
func reasonOf(err error) string {
	switch {
	case errors.Is(err, errTracked):
		return "tracked"
	case errors.Is(err, errTooLarge):
		return "too_large"
	case errors.Is(err, errNoFolder), lfsync.IsUnsafePath(err):
		return "link"
	}
	return "failed"
}

// give writes the file when a new text came or the file is gone, else it only remembers how the file stands there
// (values.md §6.2). A cut at any place ends right the next time: the record knows a new text before the file has it, and
// calls it given only when the file is on the disk. While Seen is nil, nothing is known of how the text stood in the file, so
// what lacks there was not taken out by the machine. others name the same path with a shorter root: what they gave is not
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
	changed := there && ours && r.Seen != nil && !bytes.Equal(cur, r.Seen)
	if r.Next == nil && there && ours && !r.Anew && r.Seen != nil {
		switch {
		case !changed || len(cur) == 0: // a program may write it just now
			return nil
		case m.tracked(folder, r): // git put it there, with an old commit
			return errTracked
		}
		r.Seen = cur
		return store.save(r)
	}
	if there && (len(cur) == 0 || changed && !r.Anew) {
		// A program that writes the file empties it first ("tool > .env"), or writes it in parts.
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
	if there && r.Seen == nil && len(others) == 0 { // a copy of the example is nobody's own
		for _, name := range examples {
			if example, is, err := read(d, path.Join(parent(r.path()), name)); err == nil && is {
				given = append(given, example)
			}
		}
	}
	for _, o := range others {
		given = append(given, o.texts()...)
	}
	own := envfile.OwnOf(stood, text, given...)
	maps.DeleteFunc(own, func(_ string, line *string) bool { return line == nil && (r.Anew || r.Seen == nil && len(others) == 0) })
	if r.Anew { // only what this machine made for itself stays: a database here has it as its password
		var drop []byte
		maps.DeleteFunc(own, func(_ string, line *string) bool {
			if strings.HasPrefix(strings.TrimSpace(*line), envfile.Mark) {
				return false
			}
			drop = append(append(drop, *line...), '\n')
			return true
		})
		if there { // known before the write: what the machine changes after a cut is its own again
			r.Given, r.Next, r.Seen, r.Anew = append(r.Given, drop), text, nil, false
			if err := store.save(r); err != nil {
				return err
			}
		}
	}
	merged := envfile.Merge(text, own)
	if !there || !ours || !bytes.Equal(cur, merged) {
		if err := m.replace(store, d, folder, r, cur, there, merged); err != nil {
			return err
		}
	}
	r.Given, r.Next, r.Seen, r.Anew = [][]byte{text}, nil, append([]byte{}, merged...), false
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

// examples are the names of the files that a project shows its environment files with.
var examples = []string{".env.example", ".env.sample", ".env.template"}

// tracked reports whether git tracks the file; what cannot be told counts as tracked.
func (m *Machine) tracked(folder string, r *record) bool {
	space, err := os.OpenRoot(folder)
	if err != nil {
		return true
	}
	defer space.Close()
	return envfile.Tracked(space, r.path())
}

// replace writes the merged text over cur, the file as it was read.
func (m *Machine) replace(store records, d *lfsync.ConfinedDir, folder string, r *record, cur []byte, there bool, merged []byte) error {
	if m.tracked(folder, r) {
		return errTracked
	}
	if r.Folder == "" { // known before the first write, so that the values are found there after a cut
		r.Folder = folder
		if err := store.save(r); err != nil {
			return err
		}
	}
	// Once more, right before it is replaced, so that an edit of the last moment is not lost.
	if again, still, err := read(d, r.path()); err != nil || still != there || !bytes.Equal(again, cur) {
		return cmp.Or(err, errWaits)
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
	_, err := m.mine(ctx)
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

var (
	// errWaits: the file's folder is not on this machine, which the file sync may bring, since nothing here makes one; or a
	// program writes the file just now.
	errWaits    = errors.New("the file cannot be written yet")
	errNoFolder = errors.New("a link or a file stands in the place of its folder")
)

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
		err = errNoFolder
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
		err = errTooLarge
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
