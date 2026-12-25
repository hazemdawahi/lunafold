// Package manager keeps the agents that the owner added ready on one device (agents.md §3.12): it installs them in the
// background, one at a time, asks each who it is, signs in on the owner's tap, and says how each one stands. The same code
// runs on a computer and on a server. Claude is not its business.
package manager

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/basic"
	"github.com/hazemdawahi/lunafold/app/internal/agents/profiles"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// Node is what the manager needs of this device's node.
type Node interface {
	// AddAgent makes an agent usable here.
	AddAgent(contract.AgentAdapter) error
	// RemoveAgent forgets one that nothing here uses; invalid_state while a session of it runs.
	RemoveAgent(kind string) error
	// RetireAgent stops what runs of one, gives its sessions back and forgets it.
	RetireAgent(kind string) error
}

// Options are what the manager gets from its device.
type Options struct {
	Folders
	Role contract.DeviceKind
	// First is the agent that is always here and that the manager leaves alone.
	First string
	// System is contract.AgentSystem of this device; "" is this program's.
	System string
	// Lockfiles are those of the image, on a machine.
	Lockfiles string
	// Home is the home folder of the person on a laptop, of the agents' user on a machine, and Owner that user.
	Home  string
	Owner *contract.FileOwner
	// Path is the PATH in which programs are looked for on a laptop, and Spaces the folders that Lunafold syncs.
	Path    string
	Spaces  func() []string
	Version string // Lunafold's own
	// Environ is what an agent's environment is made of (default os.Environ).
	Environ func() []string
	// Text takes this device's secrets out of a text.
	Text func(string) string
	// Keys are the keys that the owner gave for an agent, by variable.
	Keys func(ctx context.Context, p contract.AgentProfile) map[string]string
	// Handover gives an agent the conversation as text, with what the agents before it had (engine.BuildHandover). nil: this
	// session alone.
	Handover contract.BuildHandover
	// Note is what a server tells its agents of itself (environment.md §10.6); nil on a computer.
	Note func() string
	// OnAComputer: a computer plays this server (LUNAFOLD_PROVIDER=local). Its /etc is not Lunafold's, so an agent gets
	// Lunafold's settings as on a computer.
	OnAComputer bool
	Node        Node
	// Worked runs when a sign-in to an agent worked, and Changed when an agent stands otherwise than before.
	Worked  func(kind string)
	Changed func()
	// Window opens a terminal window on this computer that runs lunafold with args; nil on a machine.
	Window func(ctx context.Context, args []string) error
	// ServerOf is the address of a server that this computer added, by its device id.
	ServerOf func(deviceID string) (host string, ok bool)
	// Rests: this server is being stopped, and no work begins until that is taken back; nil: never.
	Rests  func() bool
	Clock  contract.Clock
	Logger *slog.Logger

	// prepare and ask are for tests: how a copy gets here, and what an agent says of itself.
	prepare func(ctx context.Context, p contract.AgentProfile) (program, error)
	ask     func(ctx context.Context, a *Adapter) (profiles.HelloResult, error)
}

// Folders are where the manager keeps things.
type Folders struct {
	Copies string // Lunafold's copies of the agents, one folder each
	Own    string // the person's own files; "" on a machine
	State  string // manager.json and the marks of sign-ins
	// Records has the folder of each agent's adapter. On a machine the agents' user passes through it.
	Records string
}

// OnComputer are the folders below ~/.lunafold and its state folder.
func OnComputer(root, state string) Folders {
	own := filepath.Join(root, "agents")
	return Folders{Copies: filepath.Join(own, "list"), Own: own, State: filepath.Join(state, "agents"), Records: filepath.Join(state, "agents", "records")}
}

// OnMachine are the folders on a server's volume.
func OnMachine(data string) Folders {
	return Folders{Copies: filepath.Join(data, "agents"), State: filepath.Join(data, "state", "agents"), Records: filepath.Join(data, "agent-records")}
}

// program is how an agent starts on this device.
type program struct {
	argv []string
	// copied: from Lunafold's own copy, which nothing changes while somebody holds it.
	copied bool
}

// record is what stays of an agent when this process ends: with it a known good agent is there at the next start at once.
type record struct {
	Kind string `json:"kind"`
	// Stamp is the profile that it was set up from, and File the program of the person's.
	Stamp  string   `json:"stamp,omitempty"`
	File   string   `json:"file,omitempty"`
	Argv   []string `json:"argv,omitempty"`
	Copied bool     `json:"copied,omitempty"`
	// Name is that of an agent the person added.
	Name      string                   `json:"name,omitempty"`
	State     contract.AgentState      `json:"state"`
	Problem   contract.AgentProblem    `json:"problem,omitempty"`
	Modes     []contract.AgentModeName `json:"modes,omitempty"`
	Phone     []string                 `json:"phoneModes,omitzero"`
	CheckedAt int64                    `json:"checkedAt,omitempty"`
	SignedAt  int64                    `json:"signedAt,omitempty"` // the last mark of a sign-in that was read
}

// file is manager.json.
type file struct {
	Agents []record `json:"agents"`
	// Leaving are the agents whose copies still have to go.
	Leaving []string `json:"leaving,omitempty"`
}

// agent is one agent that this device keeps.
type agent struct {
	record
	profile contract.AgentProfile
	known   bool     // this version of Lunafold can run it
	wrong   bool     // the person's file cannot be read
	adapter *Adapter // in the node; nil: not yet

	due   bool      // as soon as its turn comes
	next  time.Time // else then; zero: not by itself
	fails int
	asked int // how often in a row it was asked and nobody was signed in
	// signing is a sign-in that runs or waits in a window.
	signing *signing
}

// Manager keeps the agents of one device.
type Manager struct {
	o       Options
	scanner *profiles.Scanner
	log     *slog.Logger
	poke    chan struct{}
	ctx     context.Context
	stop    context.CancelFunc
	done    sync.WaitGroup

	mu      sync.Mutex
	agents  []*agent // the added ones in the owner's order, then those of the person's files
	leaving map[string]*agent
	scanned time.Time
	// current is what the worker does now, and cancel ends it.
	current string
	cancel  context.CancelFunc
}

// New reads what this device had and gives the node the agents that were good, without starting one. Start does the rest.
func New(o Options) *Manager {
	if o.System == "" {
		o.System = contract.AgentSystem(runtime.GOOS, runtime.GOARCH)
	}
	if o.Clock == nil {
		o.Clock = contract.SystemClock
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.Spaces == nil {
		o.Spaces = func() []string { return nil }
	}
	m := &Manager{o: o, scanner: profiles.NewScanner(o.Path, o.Spaces, o.Clock), log: o.Logger, poke: make(chan struct{}, 1), leaving: map[string]*agent{}}
	m.ctx, m.stop = context.WithCancel(context.Background())
	if m.o.prepare == nil {
		m.o.prepare = m.prepare
	}
	if m.o.ask == nil {
		m.o.ask = func(ctx context.Context, a *Adapter) (profiles.HelloResult, error) { return a.Hello(ctx) }
	}
	records, _ := os.ReadDir(o.Records)
	for _, of := range records { // before anything of this process can start one
		profiles.EndLeft(basic.RunningDir(filepath.Join(o.Records, of.Name())))
	}
	was := readFile(o.State)
	for _, kind := range was.Leaving {
		m.leaving[kind] = &agent{record: record{Kind: kind, Copied: true}, due: true}
	}
	own := m.ownFiles()
	for _, r := range was.Agents {
		a, ok := own[r.Kind]
		if !ok {
			if len(r.Kind) > 1 && r.Kind[:2] == contract.OwnAgentPrefix && !isShipped(r.Kind) {
				continue // its file is gone
			}
			a = shipped(r.Kind)
		}
		a.record, a.due = r, true
		delete(own, r.Kind)
		if a.known && a.Stamp == stamp(a.profile) && len(a.Argv) > 0 && (a.State == contract.AgentReady || a.State == contract.AgentNeedsSignIn) {
			if err := m.give(a, program{a.Argv, a.Copied}); err != nil {
				m.log.Warn("an agent waits for its check", "agent", a.Kind, "code", string(contract.CodeOf(err)))
			}
		}
		if a.adapter == nil && a.known {
			a.State, a.Problem = contract.AgentInstalling, ""
		}
		m.agents = append(m.agents, a)
	}
	for _, kind := range slices.Sorted(maps.Keys(own)) {
		m.agents = append(m.agents, own[kind])
	}
	for _, a := range m.agents { // its keys are secrets of this device before the first event goes out
		if a.known && o.Keys != nil {
			o.Keys(m.ctx, a.profile)
		}
	}
	m.sortLocked()
	return m
}

// Start begins the work in the background.
func (m *Manager) Start() { m.done.Go(m.run) }

// Close ends the work, an install that runs too, and waits for it. The agents stay with the node.
func (m *Manager) Close() {
	m.stop()
	m.done.Wait()
}

// Want is the owner's list: what is new is set up, and what is gone is removed. again tries at once what failed.
func (m *Manager) Want(kinds []string, again bool) {
	m.mu.Lock()
	var list []*agent
	for _, kind := range kinds {
		if kind == m.o.First || !kindForm.MatchString(kind) || slices.ContainsFunc(list, func(a *agent) bool { return a.Kind == kind }) {
			continue
		}
		i := slices.IndexFunc(m.agents, func(a *agent) bool { return a.Kind == kind && a.profile.Own == nil && !a.wrong })
		switch old := m.leaving[kind]; {
		case i >= 0:
			a := m.agents[i]
			if again && a.State == contract.AgentFailed {
				a.due, a.fails = true, 0
			}
			list = append(list, a)
		case old != nil && m.current != kind && old.profile.Kind != "": // it did not leave yet
			delete(m.leaving, kind)
			if old.due, old.fails = true, 0; old.adapter == nil {
				old.State, old.Problem = contract.AgentInstalling, ""
			}
			list = append(list, old)
		default:
			a := shipped(kind)
			a.due = true
			list = append(list, a)
		}
	}
	for _, a := range m.agents {
		switch {
		case a.profile.Own != nil || a.wrong:
			list = append(list, a) // its file is the yes
		case !slices.Contains(list, a):
			m.leaveLocked(a)
		}
	}
	m.agents = list
	m.sortLocked()
	m.saveLocked()
	m.mu.Unlock()
	m.wake()
	m.changed()
}

// leaveLocked begins the removal of a: what runs for it ends.
func (m *Manager) leaveLocked(a *agent) {
	if m.current == a.Kind && m.cancel != nil {
		m.cancel()
	}
	a.signing.end()
	a.due, a.fails = true, 0
	m.leaving[a.Kind] = a
}

func (m *Manager) sortLocked() {
	slices.SortStableFunc(m.agents, func(a, b *agent) int {
		own := func(a *agent) int {
			if a.profile.Own != nil || a.wrong {
				return 1
			}
			return 0
		}
		return cmp.Compare(own(a), own(b))
	})
}

// wake lets the worker look again.
func (m *Manager) wake() {
	select {
	case m.poke <- struct{}{}:
	default:
	}
}

func (m *Manager) changed() {
	if m.o.Changed != nil {
		m.o.Changed()
	}
}

// run is the one worker: nothing of an agent happens beside something of another, but for a sign-in, which waits for a
// person. Everything is looked at again after a short time, by the clock of the wall: it can jump, and a lid can close.
func (m *Manager) run() {
	for {
		busy := (m.o.Rests == nil || !m.o.Rests()) && m.step()
		if m.ctx.Err() != nil {
			return
		}
		if busy {
			continue
		}
		t := m.o.Clock.NewTimer(contract.RunnerHealthIntervalMs * time.Millisecond)
		select {
		case <-m.ctx.Done():
		case <-m.poke:
		case <-t.C():
		}
		t.Stop()
	}
}

// step does the first thing that is due, and reports whether there was one.
func (m *Manager) step() bool {
	m.look()
	m.mu.Lock()
	now := m.o.Clock.Now()
	for _, kind := range slices.Sorted(maps.Keys(m.leaving)) {
		if a := m.leaving[kind]; a.isDue(now) {
			ctx, end := m.beginLocked(a)
			m.mu.Unlock()
			m.remove(ctx, a)
			end()
			return true
		}
	}
	for _, a := range m.agents {
		if a.isDue(now) {
			ctx, end := m.beginLocked(a)
			m.mu.Unlock()
			m.setUp(ctx, a)
			end()
			return true
		}
	}
	m.mu.Unlock()
	return false
}

// Busy reports whether an agent is being set up, asked or taken away here, or is about to be. One that waits for its next
// try is not.
func (m *Manager) Busy() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.o.Clock.Now()
	due := func(a *agent) bool { return a.isDue(now) }
	return m.current != "" || slices.ContainsFunc(m.agents, due) || slices.ContainsFunc(slices.Collect(maps.Values(m.leaving)), due)
}

// isDue: a time that lies further away than the longest wait was made by a clock that has jumped since.
func (a *agent) isDue(now time.Time) bool {
	return a.due || !a.next.IsZero() && (!now.Before(a.next) || a.next.Sub(now) > pause(len(contract.AgentInstallDelaysMs)))
}

func (m *Manager) beginLocked(a *agent) (ctx context.Context, end func()) {
	ctx, cancel := context.WithCancel(m.ctx)
	a.due, a.next, m.current, m.cancel = false, time.Time{}, a.Kind, cancel
	return ctx, func() {
		cancel()
		m.mu.Lock()
		m.current, m.cancel = "", nil
		m.mu.Unlock()
	}
}

// pause is the wait after so many failures in a row.
func pause(fails int) time.Duration {
	ms := contract.AgentInstallDelaysMs
	return time.Duration(ms[min(max(fails, 1), len(ms))-1]) * time.Millisecond
}

// remove takes an agent away: what runs of it is stopped, and its copy goes once nobody holds it. What the agent keeps in the
// person's home folder, its sign-in too, stays.
func (m *Manager) remove(ctx context.Context, a *agent) {
	var err error
	if a.adapter != nil {
		if err = m.o.Node.RetireAgent(a.Kind); err == nil {
			m.mu.Lock()
			a.adapter = nil
			m.mu.Unlock()
		}
	}
	if err == nil {
		wait, cancel := context.WithTimeout(ctx, contract.AgentExitWaitMs*time.Millisecond)
		err = profiles.RemoveListed(wait, m.o.Copies, a.Kind)
		cancel()
	}
	m.mu.Lock()
	switch {
	case m.ctx.Err() != nil: // the next start goes on
	case err == nil:
		delete(m.leaving, a.Kind)
		_ = os.Remove(MarkPath(m.o.State, a.Kind, ""))
		m.log.Info("agent removed", "agent", a.Kind)
	default:
		a.fails++
		a.next = m.o.Clock.Now().Add(pause(a.fails))
		m.log.Warn("agent not removed yet", "agent", a.Kind, "code", string(contract.CodeOf(err)))
	}
	m.saveLocked()
	m.mu.Unlock()
	m.changed()
}

// setUp installs an agent when it has to and asks it who it is.
func (m *Manager) setUp(ctx context.Context, a *agent) {
	before := m.standing(a)
	problem, final, err := m.tryOnce(ctx, a)
	m.mu.Lock()
	if ctx.Err() != nil { // removed, or the device stops: neither is a failure
		m.mu.Unlock()
		return
	}
	waited := a.asked > 0
	switch good := a.State == contract.AgentReady || a.State == contract.AgentNeedsSignIn; {
	case problem == "" && a.State == contract.AgentNeedsSignIn: // he can sign in without Lunafold, so it is asked again
		a.fails, a.asked = 0, a.asked+1
		a.next = m.o.Clock.Now().Add(pause(a.asked))
	case problem == "":
		a.fails, a.asked = 0, 0
	case final:
		a.State, a.Problem = contract.AgentUnsupported, problem
	default:
		a.fails++
		a.next = m.o.Clock.Now().Add(pause(a.fails))
		if !good || a.wrong || a.adapter == nil || a.fails > 1 { // one that was good has a second try, such as after a moment without a network
			a.State, a.Problem = contract.AgentFailed, problem
		}
		m.log.Warn("agent not ready", "agent", a.Kind, "problem", string(problem), "try", a.fails, "error", m.text(err))
	}
	m.saveLocked()
	after := a.record
	m.mu.Unlock()
	if !before.same(after) || waited {
		m.log.Info("agent", "agent", a.Kind, "state", string(after.State), "problem", string(after.Problem))
		m.changed()
	}
}

func (r record) same(b record) bool {
	return r.State == b.State && r.Problem == b.Problem && slices.Equal(r.Modes, b.Modes) && slices.Equal(r.Phone, b.Phone) && (r.Phone == nil) == (b.Phone == nil)
}

func (m *Manager) standing(a *agent) record {
	m.mu.Lock()
	defer m.mu.Unlock()
	return a.record
}

// text is an error for this device's own log.
func (m *Manager) text(err error) string {
	if err == nil {
		return ""
	}
	if m.o.Text != nil {
		return m.o.Text(err.Error())
	}
	return err.Error()
}

// tryOnce makes the agent ready. A final problem is not tried again before something changes.
func (m *Manager) tryOnce(ctx context.Context, a *agent) (problem contract.AgentProblem, final bool, err error) {
	switch {
	case strings.HasPrefix(m.o.System, "windows-"): // Lunafold starts only Claude there (DECISIONS.md D-434)
		return contract.ProblemNoBuild, true, nil
	case a.wrong:
		return contract.ProblemOwnFileWrong, false, nil
	case !a.known:
		return contract.ProblemOutdated, true, nil
	}
	p, err := m.o.prepare(ctx, a.profile)
	if err != nil {
		problem = problemOf(err)
		return problem, problem == contract.ProblemNoBuild || problem == contract.ProblemOutdated, err
	}
	if err := m.settings(a.profile); err != nil {
		return contract.ProblemOther, false, err
	}
	m.mu.Lock()
	ad, moved := a.adapter, a.adapter != nil && (a.Stamp != stamp(a.profile) || !slices.Equal(a.Argv, p.argv))
	m.mu.Unlock()
	if moved { // not under a session: it goes on with the program that it began with
		if err := m.o.Node.RemoveAgent(a.Kind); err != nil {
			return contract.ProblemOther, false, err
		}
		m.mu.Lock()
		a.adapter, ad = nil, nil
		m.mu.Unlock()
	}
	fresh := ad == nil
	if fresh {
		if ad, err = m.adapter(a.profile, p); err != nil {
			return contract.ProblemOther, false, err
		}
	}
	said, problem, err := m.hello(ctx, ad)
	if problem != "" {
		return problem, false, err
	}
	modes, phone := ad.modes(said), phoneModes(ad)
	m.mu.Lock()
	defer m.mu.Unlock()
	if ctx.Err() != nil {
		return "", false, ctx.Err()
	}
	a.Stamp, a.File, a.Argv, a.Copied, a.Modes, a.Phone = stamp(a.profile), fileStamp(p), p.argv, p.copied, modes, phone
	if a.CheckedAt = m.o.Clock.Now().UnixMilli(); phone != nil && len(phone) == 0 && !said.NeedsSignIn {
		return contract.ProblemNoMode, true, nil
	}
	if fresh {
		if err := m.giveLocked(a, ad); err != nil {
			return contract.ProblemOther, false, err
		}
	}
	a.State, a.Problem = contract.AgentReady, ""
	if said.NeedsSignIn {
		a.State = contract.AgentNeedsSignIn
	}
	return "", false, nil
}

// hello asks an agent who it is, within the time that a start may take.
func (m *Manager) hello(ctx context.Context, ad *Adapter) (r profiles.HelloResult, problem contract.AgentProblem, err error) {
	ctx, cancel := context.WithTimeout(ctx, contract.AgentStartTimeoutMs*time.Millisecond)
	defer cancel()
	r, err = m.o.ask(ctx, ad)
	switch l := ad.profile.Listed; {
	case err == nil:
	case l != nil && r.Version != "" && l.OtherVersion(r.Version) != "":
		return r, contract.ProblemWrongVersion, err
	case r.Protocol == 0 || ctx.Err() != nil: // it said nothing before it ended, or before the time was over
		return r, contract.ProblemNoAnswer, err
	default:
		return r, contract.ProblemOther, err
	}
	if ad.profile.Listed == nil {
		if err := ad.prove(ctx); err != nil { // it could act without asking
			return r, contract.ProblemOther, err
		}
	}
	return r, "", nil
}

// give makes an adapter for a and hands it to the node.
func (m *Manager) give(a *agent, p program) error {
	ad, err := m.adapter(a.profile, p)
	if err != nil {
		return err
	}
	return m.giveLocked(a, ad)
}

func (m *Manager) giveLocked(a *agent, ad *Adapter) error {
	if err := m.o.Node.AddAgent(ad); err != nil {
		return err
	}
	a.adapter = ad
	return nil
}

// started runs at each start of a session: the first of a day asks for a check beside it, and one that found no copy for a
// new one.
func (m *Manager) started(kind string, missing bool) {
	m.mu.Lock()
	i := slices.IndexFunc(m.agents, func(a *agent) bool { return a.Kind == kind })
	due := i >= 0 && (missing || !sameDay(time.UnixMilli(m.agents[i].CheckedAt), m.o.Clock.Now()))
	if due {
		m.agents[i].due = true
	}
	m.mu.Unlock()
	if due {
		m.wake()
	}
}

func sameDay(a, b time.Time) bool {
	return a.Local().Format(time.DateOnly) == b.Local().Format(time.DateOnly)
}

// look reads what can change without a word of the owner's: the marks of sign-ins, his own files and his own programs.
func (m *Manager) look() {
	changed := m.lookAtSignIns()
	now := m.o.Clock.Now()
	m.mu.Lock()
	for _, a := range m.agents { // the start of a session found nobody signed in
		if a.asked == 0 && a.adapter != nil && a.adapter.SignedOut() {
			a.asked, a.next = 1, now.Add(pause(1))
		}
	}
	scan := m.o.Role == contract.DeviceLaptop && (now.Sub(m.scanned) >= contract.AgentScanMs*time.Millisecond || now.Before(m.scanned))
	if scan {
		m.scanned = now
	}
	m.mu.Unlock()
	if scan {
		own := m.ownFiles()
		m.mu.Lock()
		changed = m.takeOwnLocked(own) || changed
		for _, a := range m.agents {
			if !a.Copied && len(a.Argv) > 0 && a.File != fileStamp(program{argv: a.Argv}) {
				a.File, a.due = fileStamp(program{argv: a.Argv}), true
			}
		}
		m.mu.Unlock()
	}
	if changed {
		m.changed()
	}
}

// takeOwnLocked brings the agents of the person's files in line with what the files say now.
func (m *Manager) takeOwnLocked(now map[string]*agent) (changed bool) {
	var list []*agent
	for _, a := range m.agents {
		if a.profile.Own == nil && !a.wrong {
			list = append(list, a)
			delete(now, a.Kind) // cannot be: own kinds are theirs alone
			continue
		}
		b, there := now[a.Kind]
		delete(now, a.Kind)
		switch {
		case !there:
			m.leaveLocked(a)
			changed = true
			continue
		case b.wrong != a.wrong || stamp(b.profile) != stamp(a.profile):
			a.profile, a.known, a.wrong, a.Name, a.due, a.fails = b.profile, b.known, b.wrong, b.Name, true, 0
			changed = true
		}
		list = append(list, a)
	}
	for _, kind := range slices.Sorted(maps.Keys(now)) {
		list, changed = append(list, now[kind]), true
	}
	m.agents = list
	return changed
}

// saveLocked writes manager.json. Nothing depends on it but the next start, so a failure is only logged.
func (m *Manager) saveLocked() {
	f := file{Agents: []record{}}
	for _, a := range m.agents {
		f.Agents = append(f.Agents, a.record)
	}
	f.Leaving = slices.Sorted(maps.Keys(m.leaving))
	b, err := json.MarshalIndent(f, "", "  ")
	if err == nil {
		if err = os.MkdirAll(m.o.State, 0o700); err == nil {
			err = config.WriteFileAtomic(filepath.Join(m.o.State, fileName), append(b, '\n'), 0o600)
		}
	}
	if err != nil {
		m.log.Warn("the agents' record was not written", "error", err.Error())
	}
}

const fileName = "manager.json"

func readFile(state string) (f file) {
	b, err := os.ReadFile(filepath.Join(state, fileName))
	if err == nil && json.Unmarshal(b, &f) != nil {
		return file{}
	}
	return f
}

// SignedIn reports whether an agent that the owner added worked on this device when it was asked last, in the home of that
// time. What its sign-in is, a file or a key, only the agent knows.
func SignedIn(f Folders) bool {
	return slices.ContainsFunc(readFile(f.State).Agents, func(r record) bool {
		return r.CheckedAt != 0 && r.State != contract.AgentNeedsSignIn
	})
}

// problemOf is what an install says of itself.
func problemOf(err error) contract.AgentProblem {
	var e *contract.Error
	if errors.As(err, &e) {
		if p, ok := e.Details["problem"].(string); ok {
			return contract.AgentProblem(p)
		}
	}
	return contract.ProblemOther
}
