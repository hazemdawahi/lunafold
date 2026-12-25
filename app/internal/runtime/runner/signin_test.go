package runner

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
)

// machine.md §1.3, D-356: `init` can install a server before the laptop's daemon says hello. Its agents then live in
// /home/luna, the owner signs Claude in there, and the laptop's home is known only later. The home that holds the
// login stays the home at the next start, also once the welcome names the laptop's, with mirror_unavailable for that
// one. Without a login the agents move, and a home with a login of its own is never left out. An agent that the owner
// added keeps its home too, once it works there (D-985).
func TestAHomeThatHoldsALoginStays(t *testing.T) {
	for _, c := range []struct {
		name   string
		logins []string
		added  string // what manager.json says of an added agent
		want   string
	}{
		{"signed in", []string{"/home/luna"}, "", "/home/luna"},
		{"not signed in", nil, "", "/Users/sam"},
		{"signed in in both", []string{"/home/luna", "/Users/sam"}, "", "/Users/sam"},
		{"another agent works there", nil, `"state":"ready","checkedAt":1`, "/home/luna"},
		{"another agent works there, and Claude in both", []string{"/home/luna", "/Users/sam"}, `"state":"failed","checkedAt":1`, "/home/luna"},
		{"nobody is signed in to the other agent", nil, `"state":"sign_in","checkedAt":1`, "/Users/sam"},
		{"the other agent never answered", nil, `"state":"failed"`, "/Users/sam"},
	} {
		t.Run(c.name, func(t *testing.T) {
			g := newRig(t, func(e *Env) { e.PathMode, e.Provider = nil, "own" })
			built := recordAdapters(g)
			g.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) { w.Settings.PathMode = contract.PathModeMirror })
			cancel, done := g.run(t)
			eventually(t, "ready", func() bool { return g.health(t).State == StateReady })
			if h := g.health(t); h.AgentHome != "/home/luna" {
				t.Fatalf("health.json before the laptop's hello: %+v", h)
			}
			cancel()
			<-done
			for _, home := range c.logins {
				writeTestFile(t, filepath.Join(g.root, home, ".claude", ".credentials.json"), "{}")
			}
			if c.added != "" { // of a kind that this version does not know, so nothing is started or installed for it
				writeTestFile(t, filepath.Join(g.data, "state", "agents", "manager.json"), `{"agents":[{"kind":"acme",`+c.added+`}]}`)
			}
			g.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) {
				w.Settings.PathMode = contract.PathModeMirror
				w.LaptopPaths = &contract.PathProfile{Home: "/Users/sam", Spaces: map[string]string{"spc_1": "/Users/sam/proj"}, UID: 501}
				w.Spaces = []contract.Space{{SpaceID: "spc_1", Name: "proj", DavName: "proj"}}
			})
			for range 2 { // the second time welcome.json names the laptop's home from the first hello on
				from := len(g.router.Hellos())
				g.agent, g.syncer = fakes.NewAgentState(), fakes.NewSyncer()
				cancel, done = g.run(t)
				eventually(t, "ready again", func() bool { return g.health(t).State == StateReady })
				hs := g.router.Hellos()[from:]
				last, ads := hs[len(hs)-1].Paths, built()
				if last.Home != c.want || last.ClaudeConfigDir != c.want+"/.claude" || last.Spaces["spc_1"] != "/Users/sam/proj" || ads[len(ads)-1].Home != c.want {
					t.Fatalf("home %q, config dir %q, adapter's home %q, want %q", last.Home, last.ClaudeConfigDir, ads[len(ads)-1].Home, c.want)
				}
				if h := g.health(t); h.AgentHome != c.want {
					t.Fatalf("health.json %+v, want agentHome %s", h, c.want)
				}
				kept := func(ms []contract.Message) bool {
					for _, m := range ms {
						if ds, ok := m.(*contract.DeviceStatusMsg); ok {
							for _, w := range ds.Status.Warnings {
								if w.Code == contract.WarnMirrorUnavailable && w.Details["path"] == "/Users/sam" && strings.Contains(w.Message, "signed in") {
									return true
								}
							}
						}
					}
					return false
				}
				if stays := c.want == "/home/luna"; stays != g.router.WaitFor(map[bool]time.Duration{true: 10 * time.Second, false: 0}[stays], kept) {
					t.Fatalf("mirror_unavailable for the laptop's home: %v, want %v", !stays, stays)
				}
				cancel()
				<-done
			}
		})
	}
}

// The local runner has one home, whatever health.json says.
func TestLocalRunnerKeepsNoOtherHome(t *testing.T) {
	r := &runner{env: Env{Provider: "local"}, o: Options{PathRoot: t.TempDir()}, lastHome: "/home/luna"}
	writeTestFile(t, filepath.Join(r.o.PathRoot, "home", "luna", loginFile), "{}")
	l := computeLayout(contract.PathModeRewrite, nil, nil, localBase("/tmp/h", "/tmp/d", 501, ""))
	if got := r.keepHome(l); got.Profile.Home != "/tmp/h" || len(got.Warnings) != 0 {
		t.Fatalf("%+v", got)
	}
}

func setSignIn(t *testing.T, data string, at int64) {
	t.Helper()
	raw, _ := json.Marshal(map[string]int64{"claude": at})
	writeTestFile(t, signInPath(data), string(raw))
}

// agents.md §2.2, D-355: of an API key and the agent's own sign-in the newer one counts. When it is the sign-in, the
// runner drops the credential from its own environment, which the adapter reads, and passes it to no agent; its value
// stays one of the device's own secrets. A key that is set later counts again. A token never does: it is used only
// until the agent has signed in, whatever date an older Lunafold gave it afterwards.
func TestTheNewerOfCredentialAndSignInCounts(t *testing.T) {
	at := func(ms int64) *int64 { return &ms }
	const key, token = contract.AuthAPIKey, contract.AuthSubscription
	for _, c := range []struct {
		name   string
		kind   contract.AuthKind
		set    *int64 // LUNAFOLD_AGENT_CREDENTIAL_SET_AT
		signIn int64  // 0: none
		login  bool
	}{
		{"no sign-in", key, at(1000), 0, false},
		{"a newer sign-in", key, at(1000), 1001, true},
		{"a newer key", key, at(1000), 999, false},
		{"the same time", key, at(1000), 1000, false},
		{"a key without a date", key, nil, 1, true},
		{"no sign-in, no date", key, nil, 0, false},
		{"a token and no sign-in", token, at(1000), 0, false},
		{"a token from before the sign-in", token, at(1000), 1001, true},
		{"a token with a later date", token, at(1000), 999, true},
		{"a token without a date", token, nil, 1, true},
	} {
		t.Setenv(EnvOAuthToken, "sk-ant-oat01-FAKE")
		t.Setenv(EnvAPIKey, "sk-ant-api03-FAKE")
		t.Setenv(EnvCredentialSetAt, "1000")
		data := t.TempDir()
		if c.signIn != 0 {
			setSignIn(t, data, c.signIn)
		}
		r := &runner{data: data, log: slog.New(slog.DiscardHandler), versions: &claudeVersions{}, env: Env{CredentialSetAt: c.set,
			Credential:      &contract.AgentCredential{Kind: c.kind, Value: "sk-ant-FAKE-credential"},
			CredentialWarns: []contract.WarningCode{contract.WarnMultipleCredentials}}}
		if seen := r.signedIn(); seen != (c.signIn != 0) || r.signedIn() {
			t.Errorf("%s: a sign-in seen: %v, or seen twice", c.name, seen)
		}
		o, err := r.spawn(contract.SpawnOptions{})
		if err != nil || (o.Credential == nil) != c.login || (len(r.agentWarnings()) == 0) != c.login {
			t.Errorf("%s: credential %+v, warnings %v, %v", c.name, o.Credential, r.agentWarnings(), err)
		}
		for _, name := range []string{EnvOAuthToken, EnvAPIKey, EnvCredentialSetAt} {
			if _, there := os.LookupEnv(name); there == c.login {
				t.Errorf("%s: %s in the environment: %v", c.name, name, there)
			}
		}
	}
}

// signInRig is a runner on an own machine whose agents start with the credential of the environment, a token that
// Anthropic refuses, until Claude has a login: then a turn goes through.
type signInRig struct {
	*rig
	ad      *fakes.Adapter
	secrets []string // what the tokenizer got as this device's own secrets
	mu      sync.Mutex
	creds   []*contract.AgentCredential // of each agent that started
}

const oldToken = "sk-ant-oat01-FAKE-old-token"

func newSignInRig(t *testing.T) *signInRig {
	t.Helper()
	g := &signInRig{ad: fakes.NewAdapter()}
	set := int64(1000)
	g.rig = newRig(t, func(e *Env) {
		e.Provider, e.CredentialSetAt = "own", &set
		e.Credential = &contract.AgentCredential{Kind: contract.AuthSubscription, Value: oldToken}
	})
	method := "oauth_token"
	g.ad.Auth = contract.AgentAuthStatus{Agent: "claude", Kind: contract.AuthSubscription, OK: true, Method: &method}
	g.ad.SpawnFunc = func(_ context.Context, o contract.SpawnOptions) (contract.AgentProcess, error) {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.creds = append(g.creds, o.Credential)
		p := fakes.NewProcess(6000 + len(g.creds))
		go serveSignIn(p, o.Credential == nil)
		return p, nil
	}
	g.opts.Components.AgentAdapter = func(node.AdapterOptions) (contract.AgentAdapter, error) { return g.ad, nil }
	g.opts.Components.Tokenizer = func(p contract.PathProfile, secrets ...string) (contract.Tokenizer, error) {
		g.secrets = secrets
		return fakes.NewTokenizer(p), nil
	}
	return g
}

// serveSignIn is an ACP agent that is signed in or not (the adapter's -32000).
func serveSignIn(p *fakes.Process, signedIn bool) {
	r := bufio.NewReader(p.AgentIn())
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			p.Exit(nil)
			return
		}
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(line, &m) != nil || len(m.ID) == 0 {
			continue
		}
		out := map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{}}
		switch {
		case m.Method == "initialize":
			out["result"] = map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{}}
		case m.Method == "session/resume":
			out["result"] = map[string]any{"modes": map[string]any{"currentModeId": "default", "availableModes": []map[string]any{{"id": "default", "name": "Default"}}}}
		case m.Method == "session/prompt" && signedIn:
			out["result"] = map[string]any{"stopReason": "end_turn"}
		case m.Method == "session/prompt":
			delete(out, "result")
			out["error"] = map[string]any{"code": -32000, "message": "Not logged in"}
		}
		b, _ := json.Marshal(out)
		_, _ = p.AgentOut().Write(append(b, '\n'))
	}
}

func (g *signInRig) agents() []*contract.AgentCredential {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.creds)
}

// prompt grants the session at epoch and sends it a prompt, as the router does.
func (g *signInRig) prompt(t *testing.T, epoch int64) {
	t.Helper()
	now := time.Now().UnixMilli()
	push := func(m contract.Message) {
		t.Helper()
		if err := g.router.Push(m); err != nil {
			t.Fatal(err)
		}
	}
	push(&contract.LeaseGrantedMsg{Lease: contract.Lease{SessionID: moveSID, HolderDeviceID: "dev_01test", Epoch: epoch, Kind: contract.RunnerACP,
		Status: contract.LeaseGranted, GrantedAt: now, ExpiresAt: now + 60_000}, Reason: contract.GrantPrompt,
		Session: contract.SessionSummary{SessionID: moveSID, Agent: "claude", SpaceID: "spc_1", Cwd: ""}})
	if !g.router.WaitFor(20*time.Second, func(ms []contract.Message) bool { return sessionState(ms, moveSID, epoch) }) {
		t.Fatalf("the machine did not take the session at epoch %d", epoch)
	}
	push(&contract.SessionPromptMsg{SessionID: moveSID, Epoch: epoch, Prompt: contract.QueuedPrompt{PromptID: "prm_1",
		Content: []contract.PromptContentBlock{contract.TextBlock("go on")}, From: contract.PromptSource{Kind: "web_session", ID: "ws_1"}, QueuedAt: now, State: "delivering"}})
}

// turnEnd is the end of the session's n-th turn.
func (g *signInRig) turnEnd(t *testing.T, n int) contract.TurnEndedData {
	t.Helper()
	var ends []contract.TurnEndedData
	ok := g.router.WaitFor(30*time.Second, func(ms []contract.Message) bool {
		ends = nil
		for _, m := range ms {
			ev, ok := m.(*contract.SessionEventsMsg)
			for i := 0; ok && i < len(ev.Events); i++ {
				var d contract.TurnEndedData
				if ev.Events[i].Type == contract.EventTurnEnded && json.Unmarshal(ev.Events[i].Data, &d) == nil {
					ends = append(ends, d)
				}
			}
		}
		return len(ends) >= n
	})
	if !ok {
		t.Fatalf("turn %d did not end: %+v", n, ends)
	}
	return ends[n-1]
}

// agents.md §3.10, D-357: a turn that could not sign in marks the agent as failed until the owner signs in on the
// machine. Within runnerHealthIntervalMs the runner sees the sign-in, sends its status, so the router runs the prompt
// that waited, and starts agents without the old credential, all without a restart. (The failure stayed until the
// container restarted.)
func TestASignInEndsAFailedOne(t *testing.T) {
	g := newSignInRig(t)
	for _, name := range []string{EnvOAuthToken, EnvCredentialSetAt} {
		t.Setenv(name, "set")
	}
	g.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) {
		w.Spaces = []contract.Space{{SpaceID: "spc_1", Name: "proj", DavName: "proj"}}
	})
	g.opts.PathRoot = string(filepath.Separator)
	g.opts.Env.Provider = "local" // the session's folder has to be there
	g.run(t)
	eventually(t, "ready", func() bool { return g.health(t).State == StateReady })
	status := func(what string, ok bool, method string) {
		t.Helper()
		if !g.router.WaitFor(30*time.Second, func(ms []contract.Message) bool {
			for _, m := range ms {
				if ds, is := m.(*contract.DeviceStatusMsg); is && len(ds.Status.Agents) == 1 && ds.Status.Agents[0].OK == ok && *ds.Status.Agents[0].Method == method {
					return true
				}
			}
			return false
		}) {
			t.Fatalf("%s: no device.status with ok %v and %s", what, ok, method)
		}
	}

	g.prompt(t, 1)
	if te := g.turnEnd(t, 1); te.Error == nil || te.Error.Code != contract.CodeAgentAuthFailed {
		t.Fatalf("the turn with the old token: %+v", te)
	}
	status("after the failed turn", false, "oauth_token")

	var out bytes.Buffer
	st, err := AgentLogin(context.Background(), g.opts, false, nil, &out, &out, func() { t.Error("the machine is ready") })
	if err != nil || !st.OK {
		t.Fatalf("sign in: %+v %v", st, err)
	}
	status("after the sign-in", true, "claude.ai")
	for _, name := range []string{EnvOAuthToken, EnvCredentialSetAt} {
		if _, there := os.LookupEnv(name); there {
			t.Errorf("%s is still in the runner's environment", name)
		}
	}
	g.prompt(t, 2)
	if te := g.turnEnd(t, 2); te.Error != nil {
		t.Fatalf("the turn after the sign-in: %+v", te)
	}
	if as := g.agents(); len(as) != 2 || as[0] == nil || as[0].Value != oldToken || as[1] != nil {
		t.Fatalf("the agents' credentials: %+v", as)
	}
}

// A restart brings the container's old environment back: the sign-in from before it still counts, from the first agent
// on, and the old token stays one of this device's own secrets, so a transcript that holds it goes up without it.
func TestASignInCountsAfterARestart(t *testing.T) {
	g := newSignInRig(t)
	g.opts.PathRoot = string(filepath.Separator)
	g.opts.Env.Provider = "local"
	g.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) {
		w.Spaces = []contract.Space{{SpaceID: "spc_1", Name: "proj", DavName: "proj"}}
	})
	setSignIn(t, g.data, 1001)
	g.opts.HealthEvery = time.Hour // the start itself looks, not the first health.json after it
	g.run(t)
	eventually(t, "ready", func() bool { return g.health(t).State == StateReady })
	g.prompt(t, 1)
	if te := g.turnEnd(t, 1); te.Error != nil {
		t.Fatalf("the first turn: %+v", te)
	}
	if as := g.agents(); len(as) != 1 || as[0] != nil {
		t.Fatalf("the agent's credential: %+v", as)
	}
	if !slices.Contains(g.secrets, oldToken) {
		t.Fatal("the old token is no secret of this device any more")
	}
}

// A machine without a credential is no error: Claude's own login is used (agents.md §2.2).
func TestNoCredentialIsNoError(t *testing.T) {
	g := newRig(t, func(e *Env) { e.Credential = nil })
	var log syncBuffer
	g.opts.Logger = slog.New(slog.NewJSONHandler(&log, nil))
	g.run(t)
	eventually(t, "ready", func() bool { return g.health(t).State == StateReady })
	if s := log.String(); strings.Contains(s, `"level":"ERROR"`) || strings.Contains(s, "credential") {
		t.Fatalf("log:\n%s", s)
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// loginOptions are a machine's for `lunafold agent login`: installed tells whether the pinned claude is there. built
// are the adapters it made.
func loginOptions(t *testing.T, installed bool, ad *fakes.Adapter) (Options, func() []node.AdapterOptions) {
	t.Helper()
	g := newRig(t, func(e *Env) { e.Provider, e.Credential = "own", nil })
	var mu sync.Mutex
	var built []node.AdapterOptions
	g.opts.Components.AgentAdapter = func(o node.AdapterOptions) (contract.AgentAdapter, error) {
		mu.Lock()
		defer mu.Unlock()
		built = append(built, o)
		return ad, nil
	}
	if err := os.MkdirAll(filepath.Join(g.data, "claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if installed {
		installClaude(t, g.opts)
	}
	return g.opts, func() []node.AdapterOptions {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(built)
	}
}

func installClaude(t *testing.T, o Options) {
	t.Helper()
	r := &runner{o: o, env: o.Env, data: o.Env.Data, log: slog.New(slog.DiscardHandler)}
	if _, err := r.newVersions().pinned(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func setHealth(t *testing.T, o Options, state string, age time.Duration) {
	t.Helper()
	(&healthFile{path: filepath.Join(o.Env.Data, "state", "health.json"), clock: fakeClock{time.Now().Add(-age)},
		probe: func() (bool, int, string) { return true, 0, "/Users/sam" }}).set(state)
}

// agents.md §3.10: the sign-in waits until the runner is ready, since the agents' home can still move before that, and
// until the pinned claude is complete; then it runs that claude in the home health.json names, on the terminal it got,
// and leaves its time for the runner. Nothing that goes through the terminal lands in a file of the machine.
func TestAgentLoginWaitsForTheMachine(t *testing.T) {
	ad := fakes.NewAdapter()
	var typed string
	ad.SignInFunc = func(_ context.Context, ifNeeded bool, stdin io.Reader, stdout, _ io.Writer) (contract.AgentAuthStatus, error) {
		b, _ := io.ReadAll(stdin)
		typed = string(b)
		_, _ = io.WriteString(stdout, "https://claude.ai/oauth/authorize?fake=1")
		return contract.AgentAuthStatus{Agent: "claude", OK: ifNeeded}, nil
	}
	o, built := loginOptions(t, false, ad)
	steps := []func(){
		func() { setHealth(t, o, StateStarting, 0) },
		func() { installClaude(t, o) },
		func() { setHealth(t, o, StateReady, healthMaxAge+time.Second) }, // from before a power cut
		func() { setHealth(t, o, StateReady, 0) },
	}
	waits, going := 0, make(chan struct{})
	go func() {
		defer close(going)
		for _, step := range steps {
			time.Sleep(signInLook + 300*time.Millisecond)
			if len(built()) != 0 {
				t.Error("signed in before the machine was ready")
			}
			step()
		}
	}()
	before := time.Now().UnixMilli()
	var out bytes.Buffer
	st, err := AgentLogin(context.Background(), o, true, strings.NewReader("fake-code"), &out, nil, func() { waits++ })
	<-going
	if err != nil || !st.OK || waits != 1 || typed != "fake-code" || out.String() != "https://claude.ai/oauth/authorize?fake=1" {
		t.Fatalf("%+v %v, %d waits, typed %q, shown %q", st, err, waits, typed, out.String())
	}
	want := node.AdapterOptions{Role: contract.DeviceMachine, Executable: filepath.Join(o.Env.Data, "claude", "2.1.347", "node_modules", ".bin", "claude"),
		Home: "/Users/sam", ConfigDir: "/Users/sam/.claude", DataDir: o.Env.Data}
	if b := built(); len(b) != 1 || b[0] != want {
		t.Fatalf("adapter %+v, want %+v", b, want)
	}
	if at := signIns(o.Env.Data)["claude"]; at < before || at > time.Now().UnixMilli() {
		t.Fatalf("agent-sign-in.json says %d, now %d", at, before)
	}
	if fi, err := os.Stat(signInPath(o.Env.Data)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("agent-sign-in.json: %v %v", fi, err)
	}
	err = filepath.WalkDir(o.Env.Data, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(p, "claude.exe") {
			return err
		}
		if s := readFile(p); strings.Contains(s, "fake-code") || strings.Contains(s, "oauth/authorize") {
			t.Errorf("%s holds what went through the terminal", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// The time of a sign-in is after the credential it replaces and after the sign-in before it, whatever the clocks say,
// or the runner would not see it. One that did not happen leaves no time.
func TestAgentLoginTimes(t *testing.T) {
	ad := fakes.NewAdapter()
	o, _ := loginOptions(t, true, ad)
	setHealth(t, o, StateReady, 0)
	login := func() (int64, error) {
		_, err := AgentLogin(context.Background(), o, false, nil, nil, nil, func() { t.Error("the machine is ready") })
		return signIns(o.Env.Data)["claude"], err
	}
	ad.SignInFunc = func(context.Context, bool, io.Reader, io.Writer, io.Writer) (contract.AgentAuthStatus, error) {
		return contract.AgentAuthStatus{}, contract.NewError(contract.CodeAgentAuthMissing, "the sign-in was not finished")
	}
	if at, err := login(); !contract.IsCode(err, contract.CodeAgentAuthMissing) || at != 0 {
		t.Fatalf("a sign-in that did not happen: %d %v", at, err)
	}
	ad.SignInFunc = nil
	set := time.Now().Add(time.Hour).UnixMilli() // the date of a key from a clock that is ahead
	o.Env.CredentialSetAt = &set
	if at, err := login(); err != nil || at != set+1 {
		t.Fatalf("after the credential: %d %v, want %d", at, err, set+1)
	}
	if at, err := login(); err != nil || at != set+2 {
		t.Fatalf("after the last sign-in: %d %v, want %d", at, err, set+2)
	}

	// Signing out leaves the time, so the older credential does not come back into use.
	if err := AgentLogout(context.Background(), o, nil, nil, nil); err != nil || signIns(o.Env.Data)["claude"] != set+2 {
		t.Fatalf("signed out: %v %v", signIns(o.Env.Data), err)
	}
	if st, _ := ad.AuthStatus(context.Background()); st.OK {
		t.Fatal("still signed in")
	}
}

// agents.md §3.10: with --if-needed a machine that uses an API key signs in to nothing, so a key that the owner set after
// his last sign-in outlives an update of the server, which looks at the sign-in again. It does not even wait for the
// machine. Without the flag, or once the sign-in is the newer one, or for a pasted token, the sign-in goes on.
func TestAgentLoginLeavesAKeyInUse(t *testing.T) {
	at := func(ms int64) *int64 { return &ms }
	for _, c := range []struct {
		name     string
		kind     contract.AuthKind
		set      *int64 // LUNAFOLD_AGENT_CREDENTIAL_SET_AT
		signIn   int64  // the last one before, 0: none
		ifNeeded bool
		stays    bool
	}{
		{"a key set after the sign-in", contract.AuthAPIKey, at(2000), 1000, true, true},
		{"a key and no sign-in yet", contract.AuthAPIKey, at(2000), 0, true, true},
		{"a key without a date and no sign-in yet", contract.AuthAPIKey, nil, 0, true, true},
		{"without --if-needed", contract.AuthAPIKey, at(2000), 1000, false, false},
		{"a key from before the sign-in", contract.AuthAPIKey, at(2000), 3000, true, false},
		{"a key without a date", contract.AuthAPIKey, nil, 1000, true, false},
		{"a pasted token", contract.AuthSubscription, at(2000), 1000, true, false},
	} {
		o, built := loginOptions(t, true, fakes.NewAdapter())
		o.Env.Credential, o.Env.CredentialSetAt = &contract.AgentCredential{Kind: c.kind, Value: "sk-ant-FAKE"}, c.set
		if c.signIn != 0 {
			setSignIn(t, o.Env.Data, c.signIn)
		}
		if !c.stays {
			setHealth(t, o, StateReady, 0)
		}
		_, err := AgentLogin(context.Background(), o, c.ifNeeded, nil, nil, nil, func() { t.Errorf("%s: waited", c.name) })
		if errors.Is(err, ErrKeyInUse) != c.stays || (err == nil) == c.stays || (len(built()) == 0) != c.stays {
			t.Errorf("%s: %v, %d adapters", c.name, err, len(built()))
		}
		if got := signIns(o.Env.Data)["claude"]; (got == c.signIn) != c.stays {
			t.Errorf("%s: agent-sign-in.json says %d, before %d", c.name, got, c.signIn)
		}
	}
}

// A machine that does not get ready ends the wait with what to look at; a sign-out does not wait at all, since
// `lunafold agent auth set --now` does not wait for a server either; under the test agent claude is the one on PATH.
func TestAgentLoginWithoutTheMachine(t *testing.T) {
	ad := fakes.NewAdapter()
	o, built := loginOptions(t, false, ad)
	setHealth(t, o, StateReady, 0)
	short, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := AgentLogin(short, o, false, nil, nil, nil, func() {}); err == nil || !strings.Contains(err.Error(), "docker logs lunafold-machine") {
		t.Fatalf("claude never came: %v", err)
	}
	// Ctrl-C while it waits reads as at Claude's own screen, not as "context canceled".
	stopped, stop := context.WithCancel(context.Background())
	var left *contract.Error
	if _, err := AgentLogin(stopped, o, false, nil, nil, nil, stop); !errors.As(err, &left) || left.Code != contract.CodeAgentAuthMissing || left.Message != "the sign-in was not finished" {
		t.Fatalf("Ctrl-C: %v", err)
	}
	start := time.Now()
	if err := AgentLogout(context.Background(), o, nil, nil, nil); err == nil || time.Since(start) > 5*time.Second || len(built()) != 0 {
		t.Fatalf("sign out without claude: %v after %s", err, time.Since(start))
	}
	installClaude(t, o)
	setHealth(t, o, StateStarting, time.Hour)
	if err := AgentLogout(context.Background(), o, nil, nil, nil); err != nil || built()[0].Home != "/Users/sam" {
		t.Fatalf("sign out on a machine that is not ready: %v %+v", err, built())
	}

	o, built = loginOptions(t, false, ad)
	o.Env.TestAgentCommand = []string{"/bin/fake-acp-agent"}
	setHealth(t, o, StateReady, 0)
	if _, err := AgentLogin(context.Background(), o, false, nil, nil, nil, func() { t.Error("waited for a claude that nothing installs") }); err != nil || built()[0].Executable != "" {
		t.Fatalf("test agent: %v %+v", err, built())
	}
}

// D-356: an own server signs Claude in only where the agents' home lies under a volume, by the container's own mount
// table. A login on the container's file system would end at the next update, while the credential that it replaced
// would stay out of use. Claude's sign-in does not open, and no time is left.
func TestAgentLoginNeedsAHomeOnAVolume(t *testing.T) {
	const root = "711 532 0:63 / / rw,relatime master:269 - overlay overlay rw\n715 711 254:1 /d /data rw,relatime - ext4 /dev/vda1 rw\n"
	volume := func(at string) string { return root + "716 711 254:1 /v " + at + " rw,relatime - ext4 /dev/vda1 rw\n" }
	for _, c := range []struct {
		name, provider, mounts string
		refused                bool
	}{
		{"no volume", "own", root, true},
		{"a volume for the other home", "own", volume("/home/luna"), true},
		{"a volume beside the home", "own", volume("/Users/sam2"), true},
		{"a volume that holds the home", "own", volume("/Users"), false},
		{"a volume that is the home", "own", volume("/Users/sam"), false},
		{"the local runner", "local", root, false},
	} {
		ad := fakes.NewAdapter()
		o, _ := loginOptions(t, true, ad)
		o.Env.Provider = c.provider
		setHealth(t, o, StateReady, 0) // the agents' home is /Users/sam
		writeTestFile(t, filepath.Join(o.PathRoot, "proc", "self", "mountinfo"), c.mounts)
		_, err := AgentLogin(context.Background(), o, false, nil, nil, nil, func() { t.Errorf("%s: waited", c.name) })
		st, _ := ad.AuthStatus(context.Background())
		if errors.Is(err, ErrHomeNotKept) != c.refused || (err == nil) == c.refused || st.OK == c.refused || (signIns(o.Env.Data)["claude"] == 0) != c.refused {
			t.Errorf("%s: %v, signed in %v, agent-sign-in.json %v", c.name, err, st.OK, signIns(o.Env.Data))
		}
	}
}

// machine.md §3.1: a machine that starts with an API key which counts before Claude's own login ends that login, so
// that it has a key or a login, never a login that nobody uses. A key from before the sign-in does not, and neither
// does a token, which a login always replaces.
func TestAKeyThatCountsEndsTheLogin(t *testing.T) {
	at := func(ms int64) *int64 { return &ms }
	for _, c := range []struct {
		name   string
		kind   contract.AuthKind
		set    *int64 // LUNAFOLD_AGENT_CREDENTIAL_SET_AT
		signIn int64  // 0: none
		login  bool   // the agents' home holds one
		ends   bool
	}{
		{"a key set after the sign-in", contract.AuthAPIKey, at(2000), 1000, true, true},
		{"a key and a login that left no time", contract.AuthAPIKey, at(2000), 0, true, true},
		{"a key from before the sign-in", contract.AuthAPIKey, at(2000), 3000, true, false},
		{"a key and no login", contract.AuthAPIKey, at(2000), 1000, false, false},
		{"a token with a later date", contract.AuthSubscription, at(2000), 1000, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			ad, method := fakes.NewAdapter(), "claude.ai"
			ad.Auth = contract.AgentAuthStatus{Agent: "claude", Kind: contract.AuthSubscription, OK: true, Method: &method}
			g := newRig(t, func(e *Env) {
				e.Provider, e.CredentialSetAt = "own", c.set
				e.Credential = &contract.AgentCredential{Kind: c.kind, Value: "sk-ant-FAKE-credential"}
			})
			g.opts.Components.AgentAdapter = func(node.AdapterOptions) (contract.AgentAdapter, error) { return ad, nil }
			if c.signIn != 0 {
				setSignIn(t, g.data, c.signIn)
			}
			if c.login {
				writeTestFile(t, filepath.Join(g.root, "home", "luna", loginFile), "{}")
			}
			g.run(t)
			eventually(t, "ready", func() bool { return g.health(t).State == StateReady })
			if st, _ := ad.AuthStatus(context.Background()); (st.Kind == contract.AuthNone) != c.ends {
				t.Fatalf("Claude's own login after the start: %+v, ended: want %v", st, c.ends)
			}
		})
	}
}
