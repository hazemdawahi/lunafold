package manager

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/basic"
	"github.com/hazemdawahi/lunafold/app/internal/agents/profiles"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// OwnLogin is the id of the agent's own sign-in command as a way to sign in. A key's way has the name of its variable.
const OwnLogin = basic.OwnLogin

// signing is a sign-in that runs in this process, or one that waits in a window.
type signing struct {
	since  time.Time
	cancel context.CancelFunc // nil for one in a window
}

func (s *signing) end() {
	if s != nil && s.cancel != nil {
		s.cancel()
	}
}

// Ways are the ways to sign in to an agent that work on such a device (agents.md §3.12). A server has no browser, so each of
// its ways runs in a window of the computer that added it.
func Ways(p contract.AgentProfile, on contract.DeviceKind) (out []contract.AgentSignInMethod) {
	add := func(id, name, where string) {
		if len(out) < contract.DeviceAgentModesMax && len([]rune(id)) <= contract.DisplayNameMaxChars {
			out = append(out, contract.AgentSignInMethod{ID: id, Name: short(name), Where: where})
		}
	}
	switch {
	case p.Listed != nil:
		for _, w := range p.Listed.SignIn {
			if !profiles.UsableSignIn(w) {
				continue
			}
			where := contract.OpensTerminal
			if w.Type == contract.SignInAgent && on == contract.DeviceLaptop {
				where = contract.OpensHere
			}
			name := w.Name
			if name == "" {
				name = p.Name
			}
			add(w.ID, name, where)
		}
	case p.Own != nil:
		if len(p.Own.Login) > 0 {
			add(OwnLogin, p.Name, contract.OpensTerminal)
		}
	default:
		for _, w := range p.SignIn.Ways {
			switch {
			case !slices.Contains(w.On, on):
			case w.Way == "api_key":
				add(w.Env, "API key ("+w.Env+")", contract.OpensTerminal)
			default:
				add(OwnLogin, p.Name, contract.OpensTerminal)
			}
		}
	}
	return out
}

// Statuses are the statuses of this device's agents (agents.md §3.12): those that the engine asked for, each with where its
// agent stands. The router keeps the first deviceAgentsMax, so the order counts.
func (m *Manager) Statuses(asked []contract.AgentAuthStatus) []contract.AgentAuthStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]contract.AgentAuthStatus, 0, len(asked)+len(m.agents))
	of := map[string]contract.AgentAuthStatus{}
	for _, st := range asked {
		if st.Agent != m.o.First {
			of[st.Agent] = st
			continue
		}
		if st.State = contract.AgentReady; !st.OK {
			st.State = contract.AgentNeedsSignIn
		}
		if m.o.Role == contract.DeviceMachine {
			st.SignIn = []contract.AgentSignInMethod{{ID: OwnLogin, Name: contract.AgentName(st.Agent), Where: contract.OpensTerminal}}
		}
		out = append(out, st)
	}
	for _, a := range m.agents {
		st, ok := of[a.Kind]
		if !ok {
			st = contract.AgentAuthStatus{Agent: a.Kind, Kind: contract.AuthNone, OK: a.State == contract.AgentReady, Warnings: []contract.WarningCode{}, CheckedAt: a.CheckedAt}
		}
		st.State, st.Problem, st.Modes, st.PhoneModes, st.Name = a.State, a.Problem, a.Modes, a.Phone, a.Name
		if a.known {
			st.SignIn = Ways(a.profile, m.o.Role)
		}
		if st.State == contract.AgentReady && !st.OK {
			st.State = contract.AgentNeedsSignIn
		}
		if st.OK = st.State == contract.AgentReady; !st.OK && st.State != contract.AgentNeedsSignIn {
			st.Kind = contract.AuthNone
		}
		if a.signing != nil {
			yes := true
			st.SigningIn = &yes
		}
		out = append(out, st)
	}
	return out
}

// SignIn is the owner's tap on Sign in: the agent opens the maker's page itself, or a window opens for it. on is the server
// that it is for, "" for this computer.
func (m *Manager) SignIn(ctx context.Context, kind, methodID, on string) error {
	if on != "" {
		host, ok := "", false
		if m.o.ServerOf != nil {
			host, ok = m.o.ServerOf(on)
		}
		if !ok || m.o.Window == nil {
			return contract.NewError(contract.CodeInvalidRequest, "this computer did not add that server")
		}
		if kind != m.o.First || methodID != OwnLogin { // the agent that is always here signs in there as before
			p, known := profileOf(kind)
			if !known || !slices.ContainsFunc(Ways(p, contract.DeviceMachine), func(w contract.AgentSignInMethod) bool { return w.ID == methodID }) {
				return contract.Errorf(contract.CodeInvalidRequest, "%s has no way to sign in called %q on a server", contract.AgentName(kind), methodID)
			}
		}
		return m.o.Window(ctx, append(loginArgs(kind, methodID), "--on", host))
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.agentLocked(kind)
	if a == nil || !a.known || a.adapter == nil {
		return contract.Errorf(contract.CodeInvalidState, "%s is not set up on this device yet", contract.AgentName(kind))
	}
	ways := Ways(a.profile, m.o.Role)
	i := slices.IndexFunc(ways, func(w contract.AgentSignInMethod) bool { return w.ID == methodID })
	switch {
	case i < 0:
		return contract.Errorf(contract.CodeInvalidRequest, "%s has no way to sign in called %q", contract.AgentName(kind), methodID)
	case a.signing != nil:
		return contract.Errorf(contract.CodeInvalidState, "a sign-in to %s runs already", contract.AgentName(kind))
	}
	if ways[i].Where == contract.OpensTerminal {
		if m.o.Window == nil {
			return contract.NewError(contract.CodeNotSupported, "this device has no window for a sign-in")
		}
		if err := m.o.Window(ctx, loginArgs(kind, methodID)); err != nil {
			return err
		}
		a.signing = &signing{since: m.o.Clock.Now()}
	} else {
		run, cancel := context.WithCancel(m.ctx)
		a.signing = &signing{since: m.o.Clock.Now(), cancel: cancel}
		s, ad := a.signing, a.adapter
		m.done.Go(func() {
			defer cancel()
			err := ad.SignIn(run, methodID, basic.SignInIO{})
			m.signedIn(a, s, err, run.Err() != nil)
		})
	}
	go m.changed()
	return nil
}

func loginArgs(kind, methodID string) []string {
	args := []string{"agent", "login", kind}
	if methodID != OwnLogin {
		args = append(args, "--with="+methodID)
	}
	return args
}

func (m *Manager) agentLocked(kind string) *agent {
	if i := slices.IndexFunc(m.agents, func(a *agent) bool { return a.Kind == kind }); i >= 0 {
		return m.agents[i]
	}
	return nil
}

// signedIn ends a sign-in. One that was stopped says nothing about the agent.
func (m *Manager) signedIn(a *agent, s *signing, err error, stopped bool) {
	m.mu.Lock()
	if a.signing != s {
		m.mu.Unlock()
		return
	}
	a.signing = nil
	m.resultLocked(a, err, stopped)
	m.mu.Unlock()
	if err == nil && m.o.Worked != nil {
		m.o.Worked(a.Kind)
	}
	m.wake()
	m.changed()
}

func (m *Manager) resultLocked(a *agent, err error, stopped bool) {
	switch {
	case err == nil:
		a.Problem, a.due, a.fails = "", true, 0 // a hello says the rest
	case !stopped:
		m.log.Warn("sign-in did not work", "agent", a.Kind, "code", string(contract.CodeOf(err)))
		if a.State == contract.AgentNeedsSignIn || a.State == contract.AgentReady {
			a.Problem = contract.ProblemSignInFailed
		}
	}
	m.saveLocked()
}

// CancelSignIn ends a sign-in that runs, also one in a window. on is the server that it is for, "" for this computer.
func (m *Manager) CancelSignIn(kind, on string) {
	if !kindForm.MatchString(kind) { // it is in the name of the file that says which process to stop
		return
	}
	host := ""
	if on != "" {
		if m.o.ServerOf == nil {
			return
		}
		if host, _ = m.o.ServerOf(on); host == "" {
			return
		}
	}
	m.mu.Lock()
	a := m.agentLocked(kind)
	if on == "" && a != nil {
		a.signing.end()
		a.signing = nil
	}
	mark := readMark(MarkPath(m.o.State, kind, host))
	now := m.o.Clock.Now()
	m.mu.Unlock()
	if mark.runs(now) {
		stopProcess(mark.PID)
	}
	m.changed()
}

// Mark is what `lunafold agent login` leaves for the daemon or the runner, which do not run it: no word of the agent, only
// how far the sign-in is.
type Mark struct {
	State string `json:"state"` // running, done or failed
	PID   int    `json:"pid"`
	At    int64  `json:"at"`
}

const (
	MarkRunning = "running"
	MarkDone    = "done"
	MarkFailed  = "failed"
	MarkStopped = "stopped"
)

// MarkPath is the file of a sign-in to kind, on this device or on the server at host.
func MarkPath(state, kind, host string) string {
	name := "sign-in-" + kind
	if host != "" {
		name += "-on-" + contract.SHA256Hex([]byte(host))[:16]
	}
	return filepath.Join(state, name+".json")
}

// WriteMark says how far this process is with a sign-in.
func WriteMark(path, state string, now time.Time) error {
	b, err := json.Marshal(Mark{State: state, PID: os.Getpid(), At: now.UnixMilli()})
	if err == nil {
		if err = os.MkdirAll(filepath.Dir(path), 0o700); err == nil {
			err = config.WriteFileAtomic(path, b, 0o600)
		}
	}
	return err
}

func readMark(path string) (k Mark) {
	b, err := ownfile.Read(path)
	if err != nil || json.Unmarshal(b, &k) != nil {
		return Mark{}
	}
	return k
}

// runs: a process number is used again after a while, so an old mark does not count.
func (k Mark) runs(now time.Time) bool {
	return k.State == MarkRunning && k.PID > 1 && now.Sub(time.UnixMilli(k.At)) < 2*contract.AgentSignInTimeoutMs*time.Millisecond && proc.AliveSince(k.PID, time.UnixMilli(k.At))
}

var errSignIn = errors.New("the sign-in did not work")

// lookAtSignIns reads how far the sign-ins are that run in a terminal, and ends the wait for a window that nobody used.
func (m *Manager) lookAtSignIns() (changed bool) {
	m.mu.Lock()
	var worked []string
	now := m.o.Clock.Now()
	for _, a := range m.agents {
		if a.signing != nil && a.signing.cancel != nil {
			continue // in this process
		}
		mark := readMark(MarkPath(m.o.State, a.Kind, ""))
		switch {
		case mark.runs(now):
			if a.signing == nil {
				a.signing, changed = &signing{since: time.UnixMilli(mark.At)}, true
			}
		case mark.At != 0 && mark.At != a.SignedAt && mark.State != MarkRunning:
			a.SignedAt, a.signing, changed = mark.At, nil, true
			var err error
			if mark.State != MarkDone {
				err = errSignIn
			} else {
				worked = append(worked, a.Kind)
			}
			m.resultLocked(a, err, mark.State == MarkStopped)
		case a.signing != nil && (mark.State == MarkRunning && mark.At >= a.signing.since.UnixMilli() || now.Sub(a.signing.since) > contract.AgentSignInTimeoutMs*time.Millisecond):
			a.signing, changed = nil, true // it was killed, or its window was closed before it began
		}
	}
	m.mu.Unlock()
	for _, kind := range worked {
		if m.o.Worked != nil {
			m.o.Worked(kind)
		}
	}
	return changed
}
