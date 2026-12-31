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
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// MachineAPI is the part of the router that a machine needs (routerapi.Client).
type MachineAPI interface {
	MyValues(ctx context.Context, lists map[string][]string) (contract.MyValuesResponse, error)
	MyValuesCopy(ctx context.Context, f contract.ValuesFileRef) (contract.MyValuesCopy, error)
}

// MachineBook is the signed list of machines as a server needs it (signing.Disk). It alone says which values this server may have
// (values.md §12.5).
type MachineBook interface {
	Book
	// Workspace is the id that every signature here is for, "" without a list.
	Workspace() string
	// Removed: the newest signed list does not name this server any more.
	Removed() bool
}

// MachineDeps are what a Machine works with.
type MachineDeps struct {
	// Dir is <data>/state/values: the key, and a folder of records per workspace.
	Dir  string
	API  MachineAPI
	Book MachineBook
	// Spaces are the folders of the spaces on this machine as they are now.
	Spaces func() []contract.LocalSpace
	// Projects are the lists of a machine that has only the projects used on it, by space, as they are now: each question to
	// the router has them (values.md §6.1). nil, or a nil answer: this machine has everything.
	Projects func() map[string][]string
	// Owner owns the files (the agents' user); nil: the process.
	Owner *contract.FileOwner
	// Secrets is told which of the values given here stay out of chats, events and logs (values.md §6.7), whenever that list
	// is another one, and before a file holds a new value, and once the machine's private key, which opens them; nil: nobody is.
	Secrets func(values []string)
	Clock   contract.Clock
	// Logger must take file paths out of the lines at info and above (logsafe.Handler).
	Logger *slog.Logger
}

// Machine keeps the environment files of this machine as the signed list of machines allows them (values.md §6, §12): it asks the
// router, takes what a computer of the list signed and sealed for its key, and brings it into the projects' own files, where the
// machine's own values win. The router's word orders the asking and is shown: it gives no right and takes no value out.
type Machine struct {
	d    MachineDeps
	wake chan struct{}
	// work is held for the records and the files, by one at a time, and never while the router is asked: the look before an
	// agent starts (Look) must not wait for the network.
	work sync.Mutex
	// said is the last failure logged for each path, so that a pass every half minute does not fill the log.
	said map[string]string
	// secrets is what Secrets was told last.
	secrets []string
	// failed asks came one after the other; the next one waits for rest more ticks. Only Run uses them.
	failed, rest int

	mu              sync.Mutex
	private, public string
	// ask: the next pass of Run asks the router. begun and ended count the passes that ask, and done closes when one ended.
	ask          bool
	begun, ended int
	done         chan struct{}
	// What the last answer said is missing (values.md §6.1): asks are the projects of which this server may not have the values.
	asks    map[contract.ValuesProject]bool
	waiting []contract.ValuesWait
	// vain are those of waiting for which a wait ended without the copies: nobody waits again while they stay the same.
	vain []contract.ValuesWait
	// unwritten are the files that cannot be written, by space and path.
	unwritten map[string]unwritten
	// late are the projects with a file whose newer text waits to be written.
	late map[contract.ValuesProject]bool
	// unsure: the last ask failed on the way, or a file was not fetched, so nobody knows here what is missing. waived are the
	// projects of which a file is missing here because its copy did not check out.
	unsure bool
	waived map[contract.ValuesProject]bool
	// gone are those of which one is missing since the computer that sent it was removed, with its name.
	gone map[contract.ValuesProject]string
	// unused are the files whose copy did not check out, for lunafold status.
	unused unused
}

// unwritten is a file whose values are not in it, and why: "tracked", "link", "too_large" or "failed" (values.md §6.2).
type unwritten struct {
	contract.ValuesFileRef
	reason string
}

// deploymentRE is the form of a deployment's id, which names a folder here.
var deploymentRE = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func NewMachine(d MachineDeps) *Machine {
	return &Machine{d: d, wake: make(chan struct{}, 1), said: map[string]string{}, done: make(chan struct{})}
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

// Changed asks the router again, and looks at the list again: after a welcome, values.changed and a new list. Many calls make one
// ask.
func (m *Machine) Changed() { m.askSoon() }

// askSoon makes Run ask the router, and returns how many such passes began until now.
func (m *Machine) askSoon() (begun int) {
	m.mu.Lock()
	m.ask = true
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
	if _, ok := m.records(); !ok {
		return
	}
	if _, public := m.key(); public == "" {
		return
	}
	limit := m.d.Clock.NewTimer(contract.ValuesReadyWaitMs * time.Millisecond)
	defer limit.Stop()
	over := false
	for begun := m.askSoon(); ; {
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
	if by := m.gone[project]; by != "" {
		return "They were sent by " + statustext.Safe(by) + ", which you removed. They come again when another computer that has them is on. Does none have them? On a computer, type: lunafold yes --code"
	}
	if m.asks[project] {
		return "This server may not use the .env values of this project yet. Allow it on a computer of yours: " + m.allows(project)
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

// plainWord is what every shell takes as one word, as it stands.
var plainWord = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_./-]*$`)

// allows is the command that gives this server a project's values.
func (m *Machine) allows(p contract.ValuesProject) string {
	me, _ := onList(m.d.Book, m.d.Book.Me())
	name := me.Name
	if !plainWord.MatchString(name) {
		name = me.ID
	}
	line := "lunafold values allow " + name
	if plainWord.MatchString(p.Root) {
		line += " " + p.Root
	}
	return line
}

// What a start (jobs.md §13.4) hears of the values of its project (Asked).
const (
	AskedNothing = ""        // all that the owner allowed is here, or he allowed nothing and is asked nothing
	AskedYes     = "yes"     // the owner did not allow them, and the hub knows of some
	AskedSoon    = "soon"    // copies come by themselves: a computer that is on seals them, or this machine writes them again
	AskedNone    = "none"    // no computer can send them now, or their file cannot be written here (Missing says why)
	AskedUnknown = "unknown" // the last ask did not get an answer that says it
)

// Asked is what is known of the values of the project of the folder cwd in a space, after Ready, and next closes when a later
// pass has asked the router: then it can be another answer. A file that git
// tracks here is there already, and stops nothing.
func (m *Machine) Asked(spaceID, cwd string) (state string, next <-chan struct{}) {
	project, err := m.projectIn(spaceID, cwd)
	m.mu.Lock()
	defer m.mu.Unlock()
	next = m.done
	if m.gone[project] != "" && !m.unsure {
		return AskedNone, next // nothing would ever end the wait
	}
	if m.unsure || err != nil || m.ended == 0 || m.waived[project] {
		return AskedUnknown, next
	}
	if m.asks[project] {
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
	if state == AskedNothing && m.late[project] { // the file has the text of before
		state = AskedSoon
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

// Look brings the environment files in line once more, right before a program starts: the project's files can have come after Ready.
// It asks the router nothing.
func (m *Machine) Look() {
	store, ok := m.records()
	if !ok {
		return
	}
	if err := m.look(store); err != nil {
		m.d.Logger.Warn("environment files were not looked at before a program", "err", err)
	}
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
		ask := m.ask || again
		m.ask = false
		if ask {
			m.begun++
		}
		m.mu.Unlock()
		err := m.Pass(ctx, ask)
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
func (m *Machine) Pass(ctx context.Context, ask bool) error {
	if m.d.Book.Removed() {
		return m.Removed()
	}
	store, ok := m.records()
	if !ok {
		return nil
	}
	var err error
	if ask {
		err = m.fetch(ctx, store)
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
	if err == nil {
		err = m.rights(store, recs)
	}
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

// rights brings the records in line with the newest signed list: the values of a project that it does not give this server end, and
// nothing else ends them (values.md §12.5). A list that cannot be read now says nothing.
func (m *Machine) rights(store records, recs map[contract.ValuesFileRef]*record) error {
	me, ok := onList(m.d.Book, m.d.Book.Me())
	if !ok {
		return nil
	}
	for _, r := range recs {
		ends := !may(me, r.ValuesProject)
		if ends == r.Ended || !r.holds() {
			continue
		}
		r.Ended = ends // given again before its values were out: they stay, and stay known as given
		if err := store.save(r); err != nil {
			return err
		}
	}
	return nil
}

// Given are the values that this machine was given and that stay out of chats, and its private key, for a process that starts.
func (m *Machine) Given() (list []string) {
	if private, _, err := readKey(m.d.Dir); err == nil {
		list = append(list, private)
	}
	store, ok := m.records()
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
		for _, p := range append([]place{{r.Folder, r.texts()}}, r.Old...) {
			for _, text := range p.Given {
				out = append(out, envfile.SecretValues(filepath.Join(p.Folder, filepath.FromSlash(r.path())), text)...)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// records are those of the workspace whose list this machine follows; ok is false without a list, or while it cannot be read.
func (m *Machine) records() (s records, ok bool) {
	id := m.d.Book.Workspace()
	return records{filepath.Join(m.d.Dir, id)}, deploymentRE.MatchString(id)
}

// mine asks the router what this machine may have, with the lists of its projects as they are now.
func (m *Machine) mine(ctx context.Context) (contract.MyValuesResponse, error) {
	var lists map[string][]string
	if m.d.Projects != nil {
		lists = m.d.Projects()
	}
	return m.d.API.MyValues(ctx, lists)
}

// fetch asks the router and takes what is new into the records (values.md §6.1, §12.2). A file that the answer does not name, or
// names as ended, stays as it is.
func (m *Machine) fetch(ctx context.Context, store records) error {
	private, public := m.key()
	me, listed := onList(m.d.Book, m.d.Book.Me())
	if public == "" || !listed {
		return nil
	}
	mine, err := m.mine(ctx)
	m.heard(mine, err)
	if err != nil {
		return err
	}
	var failed error
	waived, gone := map[contract.ValuesProject]bool{}, map[contract.ValuesProject]string{}
	spaces, book := m.d.Spaces(), &asksOnce{Book: m.d.Book}
	for _, f := range mine.Files {
		if outside(spaces, f.ValuesFileRef) {
			continue
		}
		log := m.d.Logger.With("spaceId", f.SpaceID, "path", f.Root+"/"+f.Name)
		if !m.isPlace(f.ValuesFileRef) || !may(me, f.ValuesProject) {
			log.Warn("the router named an environment file that has no place here, or that the list of machines does not give this server")
			continue
		}
		r, err := store.get(f.ValuesFileRef)
		if err != nil {
			return err
		}
		taken := counts(m.d.Book, r.Taken[me.ID], r.Far, r.By)
		if !r.fresh(m.d.Book, me.ID, f.Version) {
			if f.Version == taken { // the router's word: it takes no line out of lunafold status
				continue
			}
			m.unused.add(f.ValuesFileRef, true, "")
			log.Warn("the router names an older version of an environment file than this machine took", "version", f.Version, "taken", taken)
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
		// From here on only the signed text says what this is.
		t, from, err := checked(ctx, book, c.Signed, me.ID, f.ValuesFileRef)
		var text []byte
		if err == nil {
			text, err = contract.OpenSealed(private, contract.EnvSealContext(m.d.Book.Workspace(), me.ID, f.ValuesFileRef, t.Version), t.Sealed)
		}
		took := false
		if err == nil && len(text) <= contract.ValueFileMaxBytes {
			if took, err = m.accept(store, t, from.ID, text); err != nil {
				return err
			}
		}
		if !took {
			by := leftBy(m.d.Book, c.Signed, me.ID, f.ValuesFileRef)
			if !book.silent() {
				m.unused.add(f.ValuesFileRef, len(r.Taken) > 0 || r.Far > 0, by)
				if by != "" && !r.holds() {
					gone[f.ValuesProject] = by
				}
			}
			waived[f.ValuesProject] = waived[f.ValuesProject] || !r.holds()
			log.Warn("an environment file was not taken", "version", t.Version, "taken", taken, "err", err)
			continue
		}
		m.unused.drop(f.ValuesFileRef)
		log.Info("a new environment file came", "version", t.Version)
	}
	m.mu.Lock()
	m.waived, m.gone = waived, gone
	m.mu.Unlock()
	return failed
}

// heard keeps what an answer says is missing. The router only knows that there is more: whether it may come, or the owner is
// asked, the list of this server says. Without an answer nobody waits for a copy.
func (m *Machine) heard(mine contract.MyValuesResponse, err error) {
	me, _ := onList(m.d.Book, m.d.Book.Me())
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.waiting = nil; err != nil {
		return
	}
	m.asks = map[contract.ValuesProject]bool{}
	for _, w := range mine.Waiting {
		if may(me, w.ValuesProject) {
			m.waiting = append(m.waiting, w)
		} else {
			m.asks[w.ValuesProject] = true
		}
	}
	for _, a := range mine.Asks {
		if may(me, a.ValuesProject) {
			m.waiting = append(m.waiting, contract.ValuesWait{ValuesProject: a.ValuesProject, Files: a.Files, Soon: true})
		} else {
			m.asks[a.ValuesProject] = true
		}
	}
	m.vain = slices.DeleteFunc(m.vain, func(w contract.ValuesWait) bool { return !slices.Contains(m.waiting, w) })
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

// accept takes one text into its record; took is false when a later one is there, or when the list does not give this server the
// project any more: one that came while the router was asked counts.
func (m *Machine) accept(store records, t contract.ValuesText, by string, text []byte) (took bool, err error) {
	err = m.change(store, t.ValuesFileRef, func(r *record) bool {
		me, ok := onList(m.d.Book, m.d.Book.Me())
		if !ok || !may(me, t.ValuesProject) || !r.fresh(m.d.Book, me.ID, t.Version) || r.older(m.d.Book, t, by) {
			return false
		}
		if r.Next != nil && r.Folder != "" { // its write may have been cut
			r.Given = append(r.Given, r.Next)
		}
		if r.Taken == nil {
			r.Taken = map[string]int64{}
		}
		now := m.d.Clock.Now().UnixMilli()
		if r.Far = 0; isFar(t.Version, now) {
			r.Far = t.Version
		} else {
			r.Taken[me.ID] = t.Version
		}
		r.Next, r.By, r.Edited, took = text, by, min(t.Edited, now), true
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
	at, failed, late := map[string][]*record{}, map[string]unwritten{}, map[contract.ValuesProject]bool{}
	for _, r := range recs {
		k := r.SpaceID + "\x00" + r.path()
		at[k] = append(at[k], r)
	}
	for _, k := range slices.Sorted(maps.Keys(at)) {
		same := at[k]
		kept := outside(spaces, same[0].ValuesFileRef) // then the file stays as it is, but for what the owner takes back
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
			for _, p := range append([]place{{r.Folder, r.texts()}}, r.Old...) {
				if e == nil {
					e = m.take(p.Folder, r, p.Given)
				}
			}
			if e == nil {
				r.empty()
				e = store.save(r)
			}
			err = cmp.Or(err, e)
		}
		if folder := folders[same[0].SpaceID]; err == nil && len(live) > 0 && folder != "" && !kept {
			if err = m.give(store, folder, live[0], live[1:]); err != nil && !errors.Is(err, errWaits) {
				failed[k] = unwritten{live[0].ValuesFileRef, reasonOf(err)}
			} else if err != nil && live[0].Next != nil {
				late[live[0].ValuesProject] = true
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
	m.unwritten, m.late = failed, late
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
	d, err := m.open(folder, r)
	if err != nil {
		return err
	}
	defer d.Close()
	cur, there, err := read(d, r.path())
	if err != nil {
		return err
	}
	ours := r.Folder == folder // the file that stands there is the one we wrote, whatever became of it
	changed := there && ours && r.Seen != nil && !bytes.Equal(cur, r.Seen)
	if r.Next == nil && there && ours && r.Seen != nil {
		switch {
		case !changed || len(cur) == 0: // a program may write it just now
			return nil
		case m.tracked(folder, r): // git put it there, with an old commit
			return errTracked
		}
		r.Seen = cur
		return store.save(r)
	}
	if there && (len(cur) == 0 || changed) {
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
		given = nil // nothing was given in this file, unless the space had this folder before
		for _, p := range r.Old {
			if p.Folder == folder {
				given = append(given, p.Given...)
			}
		}
	}
	unseen := r.Seen == nil || there && !ours
	if there && unseen && len(others) == 0 { // a copy of the example is nobody's own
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
	maps.DeleteFunc(own, func(_ string, line *string) bool { return line == nil && unseen && len(others) == 0 })
	merged := envfile.Merge(text, own)
	if !ours && r.Folder != "" {
		if m.tracked(folder, r) {
			return errTracked
		}
		r.Old, r.Folder = append(r.Old, place{r.Folder, r.texts()}), ""
		if err := store.save(r); err != nil {
			return err
		}
	}
	if !there || !ours || !bytes.Equal(cur, merged) {
		if err := m.replace(store, d, folder, r, cur, there, merged); err != nil {
			return err
		}
	}
	r.Given, r.Next, r.Seen = [][]byte{text}, nil, append([]byte{}, merged...)
	r.Old = slices.DeleteFunc(r.Old, func(p place) bool { return p.Folder == folder })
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
// (values.md §6.4). folder is the space's folder that it was written to, "" for none, and given what may stand there.
func (m *Machine) take(folder string, r *record, given [][]byte) error {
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
	rest, empty := envfile.TakeBack(cur, given...)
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

// Removed is for a server that a signed list took off (trust.md §3.5): every given value leaves the files, and the records and the
// key go. Without such a list it changes nothing, whatever the router says. After an error something is left: the device token must
// stay, so that the next start goes on.
func (m *Machine) Removed() error {
	if !m.d.Book.Removed() {
		return nil
	}
	if err := m.Empty(); err != nil {
		return err
	}
	m.work.Lock()
	defer m.work.Unlock()
	return m.dropKey()
}

// Empty is Removed for the next start, which has made its new keys: it leaves them.
func (m *Machine) Empty() error {
	if !m.d.Book.Removed() {
		return nil
	}
	m.work.Lock()
	defer m.work.Unlock()
	stores, err := m.stores()
	if err != nil {
		return err
	}
	for _, store := range stores {
		files, err := m.clear(store)
		if err != nil {
			return err
		}
		m.d.Logger.Info("a computer of the owner took this server off its list: the environment values are out of its files", "files", files)
	}
	return nil
}

// Unused is the line of lunafold status about copies that were not used; "" without one.
func (m *Machine) Unused() string {
	return m.unused.line("no computer of yours signed them for this server, or they are older than what is here.", "It comes again from another computer that has it.")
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
