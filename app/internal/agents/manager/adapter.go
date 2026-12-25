package manager

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/hazemdawahi/lunafold/app/internal/agents/basic"
	"github.com/hazemdawahi/lunafold/app/internal/agents/profiles"
	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/handover"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// Adapter is the general adapter of an agent whose copy stays as it is while the agent runs.
type Adapter struct {
	*basic.Adapter
	profile contract.AgentProfile
	program program
	copies  string // "" for a program of the person's
	// before runs before each start: root's settings are written again. started runs after it.
	before  func() error
	started func(missing bool)
}

// adapter makes the adapter of p for a program that is here.
func (m *Manager) adapter(p contract.AgentProfile, from program) (*Adapter, error) {
	ad, err := newAdapter(m.o, p, from)
	if err != nil {
		return nil, err
	}
	ad.before = func() error { return m.settings(p) }
	ad.started = func(missing bool) { m.started(p.Kind, missing) }
	return ad, nil
}

func newAdapter(o Options, p contract.AgentProfile, from program) (*Adapter, error) {
	records := filepath.Join(o.Records, p.Kind)
	if o.Owner != nil { // the agent reads its trust list there
		if err := os.MkdirAll(o.Records, 0o711); err != nil {
			return nil, err
		}
	}
	keys := func(ctx context.Context) map[string]string {
		if o.Keys == nil {
			return nil
		}
		return o.Keys(ctx, p)
	}
	build := o.Handover
	if build == nil {
		build = handover.Build
	}
	b, err := basic.New(basic.Options{Profile: p, Role: o.settingsRole(), Argv: from.argv, StateDir: records, Home: o.Home, Owner: o.Owner, Environ: o.Environ,
		Keys: keys, SignedIn: profiles.SignedIn, Text: o.Text, Version: o.Version, Handover: build, Note: o.Note, Clock: o.Clock, Logger: o.Logger})
	if err != nil {
		return nil, err
	}
	ad := &Adapter{Adapter: b, profile: p, program: from}
	if from.copied {
		ad.copies = o.Copies
	}
	return ad, nil
}

// hold keeps the copy as it is until release.
func (a *Adapter) hold(ctx context.Context) (release func(), err error) {
	if a.copies == "" {
		return func() {}, nil
	}
	return profiles.HoldListed(ctx, a.copies, a.Kind())
}

// Spawn starts the agent for a session. Its copy stays until the process ended.
func (a *Adapter) Spawn(ctx context.Context, opts contract.SpawnOptions) (contract.AgentProcess, error) {
	release, err := a.hold(ctx)
	if err != nil {
		if a.started != nil && ctx.Err() == nil {
			a.started(true)
		}
		return nil, err
	}
	if a.before != nil {
		if err := a.before(); err != nil {
			release()
			return nil, contract.Errorf(contract.CodeAgentStartFailed, "%s does not start: its settings: %v", a.profile.Name, err)
		}
	}
	p, err := a.Adapter.Spawn(ctx, opts)
	if err != nil {
		release()
		return nil, err
	}
	if a.started != nil {
		a.started(false)
	}
	return &process{AgentProcess: p, release: sync.OnceFunc(release)}, nil
}

type process struct {
	contract.AgentProcess
	release func()
}

func (p *process) Wait() error {
	defer p.release()
	return p.AgentProcess.Wait()
}

// Hello asks the agent who it is.
func (a *Adapter) Hello(ctx context.Context) (profiles.HelloResult, error) {
	release, err := a.hold(ctx)
	if err != nil {
		return profiles.HelloResult{}, err
	}
	defer release()
	return a.Adapter.Hello(ctx)
}

// SignIn signs in by one of the ways of the list, and says whether the agent works then.
func (a *Adapter) SignIn(ctx context.Context, methodID string, person basic.SignInIO) error {
	release, err := a.hold(ctx)
	if err != nil {
		return err
	}
	defer release()
	return a.Adapter.SignIn(ctx, methodID, person)
}

// prove says whether Lunafold's settings are in force.
func (a *Adapter) prove(ctx context.Context) error {
	release, err := a.hold(ctx)
	if err != nil {
		return err
	}
	defer release()
	return a.Adapter.Prove(ctx)
}

// modes are those that the agent named, else those that its profile has.
func (a *Adapter) modes(said profiles.HelloResult) (out []contract.AgentModeName) {
	add := func(id, name string) {
		if id != "" && utf8.RuneCountInString(id) <= contract.DisplayNameMaxChars && len(out) < contract.DeviceAgentModesMax {
			out = append(out, contract.AgentModeName{ID: id, Name: short(cmp.Or(name, id))})
		}
	}
	if l := a.profile.Listed; l != nil {
		modes := said.Modes
		if len(modes) == 0 {
			modes = l.Modes
		}
		for _, m := range modes {
			if p, _ := a.profile.Mode(m.ID); p.Asks != "" {
				m.Name = p.Name
			}
			add(m.ID, m.Name)
		}
		return out
	}
	for _, m := range a.profile.Modes {
		add(m.ID, m.Name)
	}
	return out
}

// phoneModes are the modes in which a page may start the agent: nil for one without modes, none for one that starts from no
// page.
func phoneModes(a *Adapter) []string {
	modes := a.PhoneModes()
	if modes == nil {
		return nil
	}
	out := []string{}
	for _, m := range modes {
		if utf8.RuneCountInString(m.ID) <= contract.DisplayNameMaxChars && len(out) < contract.DeviceAgentModesMax && !slices.Contains(out, m.ID) {
			out = append(out, m.ID)
		}
	}
	return out
}

// short is a name as a status has it.
func short(name string) string { return contract.OneLine(name, contract.DisplayNameMaxChars) }

var kindForm = regexp.MustCompile(`^[a-z][a-z0-9]{1,31}$`)

// shipped is a kind of the owner's list as this version of Lunafold knows it.
func shipped(kind string) *agent {
	a := &agent{record: record{Kind: kind, State: contract.AgentInstalling}}
	a.profile, a.known = profileOf(kind)
	return a
}

// profileOf is the profile of an agent that the general adapter runs: one with a profile of its own, or one of the list.
func profileOf(kind string) (contract.AgentProfile, bool) {
	if p, ok := contract.AgentProfileOf(kind); ok {
		return p, p.Level == contract.AgentLevelBasic
	}
	if l, ok := contract.ListedAgentOf(kind); ok {
		return l.Profile(), true
	}
	return contract.AgentProfile{}, false
}

func isShipped(kind string) bool {
	_, ok := profileOf(kind)
	return ok
}

// ownFiles are the agents of the person's files. A file that is wrong is one too: he finds out why nothing happens.
func (m *Manager) ownFiles() map[string]*agent {
	out := map[string]*agent{}
	if m.o.Own == "" {
		return out
	}
	ps, wrong := profiles.Load(m.o.Own, agentstate.DetectSecret)
	for _, p := range ps {
		if p.Own != nil {
			out[p.Kind] = &agent{record: record{Kind: p.Kind, Name: p.Name, State: contract.AgentInstalling}, profile: p, known: true, due: true}
		}
	}
	for _, w := range wrong {
		name := strings.TrimSuffix(filepath.Base(w.File), ".json")
		if kind := contract.OwnAgentPrefix + name; kindForm.MatchString(kind) && filepath.Ext(w.File) == ".json" {
			out[kind] = &agent{record: record{Kind: kind, Name: name, State: contract.AgentFailed, Problem: contract.ProblemOwnFileWrong}, wrong: true}
		}
	}
	return out
}

// stamp is what an agent is set up from: another one means that it has to be set up again.
func stamp(p contract.AgentProfile) string {
	var from any = p
	switch {
	case p.Listed != nil:
		from = p.Listed
	case p.Own != nil:
		from = p.Own
	}
	b, _ := contract.Marshal(from)
	return contract.SHA256Hex(b)
}

// fileStamp changes with a program of the person's; "" for a copy of Lunafold's.
func fileStamp(p program) string {
	if p.copied || len(p.argv) == 0 {
		return ""
	}
	st, err := os.Stat(p.argv[0])
	if err != nil {
		return "missing"
	}
	return fmt.Sprintf("%d %d", st.Size(), st.ModTime().UnixNano())
}

// prepare finds or installs the program of an agent. The error's detail "problem" says what is missing.
func (m *Manager) prepare(ctx context.Context, p contract.AgentProfile) (program, error) {
	switch {
	case p.Listed != nil:
		if !slices.Contains(p.Listed.Systems, m.o.System) {
			return program{}, failed(contract.ProblemNoBuild, "%s has nothing for %s", p.Name, m.o.System)
		}
		argv, err := m.scanner.InstallListed(ctx, *p.Listed, m.o.Copies, m.o.System)
		return program{argv, true}, err
	case m.o.Role == contract.DeviceMachine:
		argv, err := profiles.Install(ctx, p, m.o.Copies, m.o.Lockfiles)
		return program{argv, true}, err
	}
	// The person's own program, when this Lunafold knows its version.
	for _, f := range m.scanner.Scan(ctx, []contract.AgentProfile{p}) {
		if f.Path != "" && (p.Own != nil || !f.TooOld && !f.TooNew) {
			return program{[]string{f.Path}, false}, nil
		}
	}
	if p.Own != nil {
		return program{}, failed(contract.ProblemOwnFileWrong, "the program of %s is not on this computer", p.Name)
	}
	argv, err := m.scanner.InstallPinned(ctx, p, m.o.Copies, m.o.System)
	return program{argv, true}, err
}

// settingsRole says in which way an agent gets Lunafold's settings here.
func (o Options) settingsRole() contract.DeviceKind {
	if o.OnAComputer {
		return contract.DeviceLaptop
	}
	return o.Role
}

func failed(problem contract.AgentProblem, format string, args ...any) error {
	return contract.Errorf(contract.CodeInstallFailed, format, args...).WithDetails(map[string]any{"problem": string(problem)})
}

// settings writes Lunafold's rules for an agent where a server's root keeps them (agent-profiles.md §4). The agent cannot
// change them, and a container that was made again has none.
func (m *Manager) settings(p contract.AgentProfile) error {
	if m.o.settingsRole() != contract.DeviceMachine {
		return nil
	}
	for file, text := range p.SettingsFiles(m.o.Role) {
		if had, err := os.ReadFile(file); err == nil && bytes.Equal(had, text) {
			continue
		}
		err := os.MkdirAll(filepath.Dir(file), 0o755)
		if err = errors.Join(err, config.WriteFileAtomic(file, text, 0o644)); err != nil {
			return err
		}
	}
	return nil
}
