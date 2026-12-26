package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	simplekind "github.com/hazemdawahi/lunafold/app/internal/agents/basic"
	"github.com/hazemdawahi/lunafold/app/internal/agents/claude"
	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/adaptertest"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/handover"
)

// Here the agents of other kinds are the fake agent as a real program, with the real adapter and the real sync of their
// records into one storage. Claude is the harness's fake.

var fakeAgent string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "engine-agent-test-")
	if err == nil {
		fakeAgent, err = adaptertest.BuildFakeAgent(dir)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// lockedLog is a log that a test reads while the engine writes.
type lockedLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// kindsDevice is a device with real agents of other kinds than Claude.
type kindsDevice struct {
	*harness
	id, home string
	store    *fakes.Storage
	log      *lockedLog
	n        int // of its requests and prompts

	createdMu sync.Mutex
	created   map[string]string // the session of each session.create
}

func newKindsDevice(t *testing.T, store *fakes.Storage, id string, flavors []string, mod ...func(*Deps)) *kindsDevice {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d := &kindsDevice{id: id, home: home, store: store.As(id, id), log: &lockedLog{}, created: map[string]string{}}
	root := filepath.Join(home, "dev")
	if err := os.MkdirAll(filepath.Join(root, "proj"), 0o700); err != nil {
		t.Fatal(err)
	}
	profile := contract.PathProfile{Home: home, Spaces: map[string]string{spaceID: root}, TmpRoot: filepath.Join(home, "tmp"), UID: 501}
	text := func(s string) string { s, _ = agentstate.RedactText(s); return s }
	d.harness = newHarness(t, append([]func(*Deps){func(o *Deps) {
		o.DeviceID = func() string { return id }
		o.Clock = contract.SystemClock // real programs answer in real time
		o.Logger = slog.New(slog.NewTextHandler(d.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
		o.Spaces = func() []contract.LocalSpace { return []contract.LocalSpace{{SpaceID: spaceID, Path: root, Name: "A"}} }
		o.Storage, o.RedactText = d.store, text
		o.SpawnOptions = func(string, string, string, bool) (contract.SpawnOptions, error) {
			return contract.SpawnOptions{LogDir: filepath.Join(home, "logs")}, nil
		}
		o.Handovers = Handovers{Dir: home, Redact: agentstate.RedactEvents,
			Tail: func(kind string) ReadTranscript {
				if kind == claude.Kind {
					return claude.TailTranscript
				}
				return simplekind.ReadRecord(kind)
			},
			Paths: func(name string, data []byte) ([]byte, error) {
				tok, err := agentstate.NewTokenizer(profile)
				if err != nil {
					return nil, err
				}
				return tok.DetokenizeFile(name, data)
			}}
	}}, mod...)...)
	d.root = root
	t.Cleanup(func() { // some of these programs outlive the test that starts them: they stay when their input closes
		d.stop()
		for _, ag := range d.e.Agents() { // a look for the sign-in goes on without the engine, and writes the agent's home
			_, _ = ag.Adapter.AuthStatus(context.Background())
		}
		for _, ap := range d.running() {
			ap.stopping.Store(true)
			_ = ap.proc.Kill()
			select {
			case <-ap.exited:
			case <-time.After(waitMax):
				t.Errorf("agent %d still runs", ap.proc.Pid())
			}
		}
	})
	d.on("session.register", func(m contract.Message) (any, error) {
		s := m.(*contract.SessionRegisterMsg).Session
		if req, ok := s.RequestID.Get(); ok {
			d.createdMu.Lock()
			d.created[req] = s.SessionID
			d.createdMu.Unlock()
			d.store.SetSessionLease(s.SessionID, 1, id, "", "")
		}
		return contract.SessionRegisterResult{SessionID: s.SessionID}, nil
	})
	for _, f := range flavors {
		d.addFlavor(f, profile, text)
	}
	return d
}

func (d *kindsDevice) addFlavor(flavor string, paths contract.PathProfile, text func(string) string) {
	d.t.Helper()
	p, ok := contract.AgentProfileOf(flavor)
	if !ok {
		a := contract.ListedAgent{Kind: flavor, Name: "Agent " + flavor, Version: "1.0.0", Args: []string{"acp"}}
		if flavor == "listed" {
			a.Modes = []contract.ListedMode{{ID: "ask", Name: "Ask"}}
		}
		p = a.Profile()
	}
	home, state := d.agentHome(flavor), filepath.Join(d.home, ".lunafold", "state", "agents", flavor)
	if err := os.MkdirAll(home, 0o700); err != nil {
		d.t.Fatal(err)
	}
	ad, err := simplekind.New(simplekind.Options{Profile: p, Role: contract.DeviceLaptop, Argv: []string{fakeAgent}, Home: home, StateDir: state,
		Environ: func() []string {
			return []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "FAKE_ACP_PROFILE=" + flavor}
		},
		SignedIn: func(context.Context, contract.AgentProfile, []string, []string) (contract.AgentAuthStatus, error) {
			return contract.AgentAuthStatus{Agent: flavor, Kind: contract.AuthOther, OK: true}, nil
		},
		Text: text, Handover: d.e.BuildHandover})
	if err != nil {
		d.t.Fatal(err)
	}
	tok, err := agentstate.NewTokenizer(paths)
	if err != nil {
		d.t.Fatal(err)
	}
	st, err := agentstate.NewSync(contract.AgentDeps{Storage: d.store, Router: d.r, Leases: d.leases, Events: d.sink, Tokenizer: tok, Adapter: ad,
		Role: contract.DeviceLaptop, StateDir: state})
	if err != nil {
		d.t.Fatal(err)
	}
	if err := d.e.AddAgent(Agent{Adapter: ad, State: st}); err != nil {
		d.t.Fatal(err)
	}
}

// running are the agents that the engine started and that did not exit yet.
func (d *kindsDevice) running() []*agentProc {
	d.e.mu.Lock()
	defer d.e.mu.Unlock()
	return slices.Collect(maps.Keys(d.e.agents))
}

func (d *kindsDevice) agentHome(flavor string) string { return filepath.Join(d.home, "home-"+flavor) }

func (d *kindsDevice) next(prefix string) string {
	d.n++
	return fmt.Sprintf("%s%s_%d", prefix, d.id, d.n)
}

// trusted is the owner's yes to all that the agent of kind lists for the folder, itself among it.
func (d *kindsDevice) trusted(kind string) *contract.TrustGrant {
	d.t.Helper()
	ag, ok := d.e.agentOfKind(kind)
	if !ok {
		d.t.Fatalf("no agent %q", kind)
	}
	list, err := ag.Adapter.FolderTrust(d.t.Context(), d.root, d.cwd(), "")
	if err != nil {
		d.t.Fatal(err)
	}
	return grantOf(list.Items...)
}

// begin sends a session.create of kind and returns its request.
func (d *kindsDevice) begin(kind, prompt string, from *contract.HandoverFrom) string {
	d.t.Helper()
	if contract.HostOS() == contract.OSWindows && kind != claude.Kind {
		d.t.Skip("no agent but Claude starts on a PC yet (D-434)")
	}
	req := d.next("req_")
	m := d.createMsg(req, "", prompt)
	m.Agent, m.Cwd, m.HandoverFrom, m.Trust = kind, "proj", from, d.trusted(kind)
	m.Lease.HolderDeviceID = d.id
	if m.Prompt != nil {
		m.Prompt.PromptID = d.next("prm_")
	}
	d.mustAck(m)
	return req
}

// made waits for the session of a request.
func (d *kindsDevice) made(req string) (sid string) {
	d.t.Helper()
	d.waitFor("the session of "+req, func([]contract.Message) bool {
		d.createdMu.Lock()
		defer d.createdMu.Unlock()
		sid = d.created[req]
		return sid != "" || len(d.createFailures()) > 0
	})
	if sid == "" {
		d.t.Fatalf("no session: %+v", d.createFailures()[0].Error)
	}
	return sid
}

// replies waits for n replies of sid to end.
func (d *kindsDevice) replies(sid string, n int) *contract.TurnEndedData {
	d.t.Helper()
	d.waitFor(fmt.Sprintf("the end of reply %d", n), func([]contract.Message) bool { return len(d.eventsOf(sid, contract.EventTurnEnded)) >= n })
	return lastOf[*contract.TurnEndedData](d.t, d.harness, sid, contract.EventTurnEnded)
}

// say prompts sid under epoch and waits for the reply.
func (d *kindsDevice) say(sid string, epoch int64, text string) *contract.TurnEndedData {
	d.t.Helper()
	n := len(d.eventsOf(sid, contract.EventTurnEnded))
	d.mustPrompt(sid, epoch, d.next("prm_"), text)
	return d.replies(sid, n+1)
}

// leave takes the lease of sid from the device, and returns with what another one goes on.
func (d *kindsDevice) leave(sid string, epoch int64, when string) *contract.LeaseReleaseMsg {
	d.t.Helper()
	d.mustAck(&contract.LeaseRevokeMsg{SessionID: sid, Epoch: epoch, Reason: contract.RevokeOwner, When: when})
	return d.left(sid, epoch)
}

func (d *kindsDevice) left(sid string, epoch int64) (m *contract.LeaseReleaseMsg) {
	d.t.Helper()
	d.waitFor("lease.release", func([]contract.Message) bool {
		list := d.releases(sid)
		i := slices.IndexFunc(list, func(r *contract.LeaseReleaseMsg) bool { return r.Epoch == epoch })
		if i >= 0 {
			m = list[i]
		}
		return i >= 0
	})
	d.waitGone(sid)
	return m
}

// come gives sid to the device under epoch with what the last holder left.
func (d *kindsDevice) come(sid, kind string, epoch int64, left *contract.LeaseReleaseMsg) {
	d.t.Helper()
	d.store.SetSessionLease(sid, epoch, d.id, "", "")
	d.ready(sid, epoch, of(kind), func(m *contract.LeaseGrantedMsg) {
		m.Lease.HolderDeviceID, m.ResumeFrom = d.id, &left.ResumeFrom
		m.Continuation, m.Trust = &left.Continuation, d.trusted(kind)
	})
}

// heard are the messages that each session of the agent of flavor has from its user, in no order of the sessions.
func (d *kindsDevice) heard(flavor string) (chats [][]string) {
	d.t.Helper()
	files, _ := filepath.Glob(filepath.Join(d.agentHome(flavor), ".fake-agent", "*.chat"))
	own, _ := filepath.Glob(filepath.Join(d.home, ".lunafold", "state", "agents", flavor, "home", ".fake-agent", "*.chat")) // Gemini CLI
	files = append(files, own...)
	for _, f := range files {
		var chat struct{ Said []struct{ Who, Text string } }
		raw, err := os.ReadFile(f)
		if err == nil {
			err = json.Unmarshal(raw, &chat)
		}
		if err != nil {
			d.t.Fatal(err)
		}
		var texts []string
		for _, s := range chat.Said {
			if s.Who == "user" && !strings.HasPrefix(s.Text, "<session_context>") {
				texts = append(texts, s.Text)
			}
		}
		chats = append(chats, texts)
	}
	return chats
}

// got is the one message to the agent of flavor that holds text.
func (d *kindsDevice) got(flavor, text string) string {
	d.t.Helper()
	var out []string
	for _, chat := range d.heard(flavor) {
		for _, m := range chat {
			if strings.Contains(m, text) {
				out = append(out, m)
			}
		}
	}
	if len(out) != 1 {
		d.t.Fatalf("%d messages to %s hold %q, want 1", len(out), flavor, text)
	}
	return out[0]
}

// put stores a transcript of kind, as the last holder of the session left it, in pieces of 4 MiB.
func putTranscript(t *testing.T, store *fakes.Storage, kind, sid string, data []byte) *contract.TranscriptRef {
	t.Helper()
	st, ns, path := store.As("dev_old", "dev_old"), contract.AgentNamespace(kind), "sessions/"+sid+"/transcript.jsonl"
	st.SetSessionLease(sid, 1, "dev_old", "", "")
	var chunks []contract.Chunk
	for part := range slices.Chunk(data, 4<<20) {
		chunks = append(chunks, contract.Chunk{SHA256: store.AddBlob(part), Size: int64(len(part))})
	}
	auto := true
	if _, err := st.Commit(t.Context(), ns, contract.CommitRequest{IdempotencyKey: contract.NewULID(time.Now()), Epochs: map[string]int64{sid: 1},
		Options: &contract.CommitOptions{AutoParents: &auto},
		Changes: []contract.Change{contract.PutFile(path, contract.BaseAbsent(), chunks, contract.CRC32Hex(crc32.ChecksumIEEE(data)), time.Now().UnixMilli(), false)}}); err != nil {
		t.Fatal(err)
	}
	return transcriptRef(t, store, kind, sid)
}

func transcriptRef(t *testing.T, store *fakes.Storage, kind, sid string) *contract.TranscriptRef {
	t.Helper()
	e, ok := store.Entry(contract.AgentNamespace(kind), "sessions/"+sid+"/transcript.jsonl")
	if !ok {
		t.Fatalf("no transcript of %s in the storage", sid)
	}
	return &contract.TranscriptRef{Version: e.Version, Size: e.Size, ContentID: e.ContentID}
}

// claudeSaid is a transcript of Claude with these messages, the owner's first, then one of each in turn.
func claudeSaid(t *testing.T, sid string, said ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	for i, text := range said {
		at := time.Date(2026, 12, 1, 10, 0, i, 0, time.UTC).Format(time.RFC3339Nano)
		v := map[string]any{"type": "user", "uuid": fmt.Sprintf("00000000-0000-4000-8000-%012d", i), "sessionId": sid, "timestamp": at, "cwd": "@@LF_SPACE:" + spaceID + "@@/proj",
			"entrypoint": "cli", "message": map[string]any{"role": "user", "content": text}}
		if i%2 == 1 {
			v["type"], v["message"] = "assistant", map[string]any{"id": fmt.Sprintf("msg_%d", i), "role": "assistant",
				"content": []map[string]any{{"type": "text", "text": text}}, "stop_reason": "end_turn"}
		}
		raw, err := contract.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(append(raw, '\n'))
	}
	return b.Bytes()
}

func ref(kind, sid string, tr *contract.TranscriptRef) contract.HandoverStint {
	return contract.HandoverStint{Agent: kind, SessionID: sid, Transcript: tr}
}

func newStorage() *fakes.Storage { return fakes.NewStorage("router", "router", nil) }

// Sessions of every kind of agent work at once in one engine, each with its own program: one crashes and goes on, one is
// stopped by the owner, one asks and gets its answer after a reconnect, and one has no modes.
func TestEveryKindSideBySide(t *testing.T) {
	d := newKindsDevice(t, newStorage(), "dev_a", []string{"opencode", "gemini", "listed", "no-modes", "forks"})
	reqs := map[string]string{}
	for kind, prompt := range map[string]string{"claude": "fake:sleep 600000", "opencode": "fake:echo one\nfake:crash", "gemini": "fake:sleep 600000",
		"listed": "fake:permission run it", "no-modes": "fake:echo hello", "forks": "fake:echo hello"} {
		reqs[kind] = d.begin(kind, prompt, nil)
	}
	sids := map[string]string{}
	for kind, req := range reqs {
		sids[kind] = d.made(req)
	}

	for _, kind := range []string{"no-modes", "forks"} {
		if end := d.replies(sids[kind], 1); end.StopReason != contract.TurnEndEndTurn {
			t.Errorf("%s ended its reply with %+v", kind, end)
		}
	}
	// the crashed one starts again and goes on in a second reply
	if end := d.replies(sids["opencode"], 2); end.StopReason != contract.TurnEndEndTurn {
		t.Errorf("after the crash the reply ended with %+v", end)
	}
	if ts := lastOf[*contract.TurnStartedData](t, d.harness, sids["opencode"], contract.EventTurnStarted); ts.Source != "continuation" {
		t.Errorf("the second reply is %+v", ts)
	}

	asks := sids["listed"]
	d.waitEvent(asks, contract.EventPermissionRequested, nil)
	req := lastOf[*contract.PermissionRequestedData](t, d.harness, asks, contract.EventPermissionRequested)
	d.r.SetState(contract.ConnDisconnected)
	d.e.OnDisconnect()
	settle()
	leases := []contract.Lease{}
	for _, sid := range sids {
		l := d.lease(sid, 1, contract.RunnerACP)
		l.HolderDeviceID = d.id
		leases = append(leases, l)
	}
	d.welcomeWith(leases...)
	d.waitFor("the connection's leases", func([]contract.Message) bool { return !d.leases.Suspended(asks) })
	d.mustAck(&contract.SessionPermissionResponseMsg{SessionID: asks, Epoch: 1, RequestID: req.RequestID,
		Outcome: contract.AcpRequestPermissionOutcome(`{"outcome":"selected","optionId":"yes"}`)})
	if end := d.replies(asks, 1); end.StopReason != contract.TurnEndEndTurn {
		t.Errorf("the reply with a question ended with %+v", end)
	}

	d.mustAck(&contract.SessionCancelMsg{SessionID: sids["gemini"], Epoch: 1, Reason: "owner"})
	if end := d.replies(sids["gemini"], 1); end.StopReason != contract.TurnEndCancelled {
		t.Errorf("a Stop ended the reply with %+v", end)
	}
	if n := len(d.eventsOf(sids["claude"], contract.EventTurnEnded)); n != 0 {
		t.Error("Claude's reply ended with those of the others")
	}
	for kind, sid := range sids {
		if n := len(d.eventsOf(sid, contract.EventSessionError)); n != 0 {
			t.Errorf("%s had %d errors", kind, n)
		}
	}
}

// An agent that starts and never answers ends with one sentence after a second try, and its programs are gone.
func TestAMuteProgram(t *testing.T) {
	d := newKindsDevice(t, newStorage(), "dev_a", []string{"mute"}, func(o *Deps) {
		o.Timing.AgentStart, o.Timing.KillGrace = 2*time.Second, 300*time.Millisecond
	})
	d.begin("mute", "hi", nil)
	d.waitFor("session.create_failed", func([]contract.Message) bool { return len(d.createFailures()) == 1 })
	if e := d.createFailures()[0].Error; e.Code != contract.CodeAgentCrashed || e.Message != "Agent mute was started twice and did not answer within 2 seconds, so Lunafold stopped it." {
		t.Errorf("it ended with %+v", e)
	}
	if n := strings.Count(d.log.String(), "did not answer initialize"); n != 2 {
		t.Errorf("%d starts, want 2", n)
	}
	if left := len(d.running()); left != 0 {
		t.Errorf("%d agents still run", left)
	}
}

// A session of a simple agent leaves in a reply, because the lid closes: the other device gets the conversation as text and
// does not go on with the cut reply. When it comes back, its agent gets only what happened since.
func TestASimpleSessionGoesAndComesBack(t *testing.T) {
	for _, kind := range []string{"opencode", "gemini"} {
		t.Run(kind, func(t *testing.T) {
			store := newStorage()
			a, b := newKindsDevice(t, store, "dev_a", []string{kind}), newKindsDevice(t, store, "dev_b", []string{kind})
			sid := a.made(a.begin(kind, "the first message\nfake:echo the first answer", nil))
			a.replies(sid, 1)
			a.mustPrompt(sid, 1, a.next("prm_"), "the second message\nfake:echo half an answer\nfake:sleep 600000")
			a.waitFor("a part of the reply", func([]contract.Message) bool {
				return slices.ContainsFunc(a.events(sid), func(ev contract.CanonicalEventInput) bool { return strings.Contains(string(ev.Data), "half an answer") })
			})
			go a.e.Sleep(contract.ContinuationSleep, "system_sleep", 20*time.Second)
			left := a.left(sid, 1)
			if left.Continuation.Needed || left.ResumeFrom.Transcript == nil {
				t.Fatalf("it left with %+v from %+v", left.Continuation, left.ResumeFrom)
			}
			if end := a.replies(sid, 2); end.StopReason != contract.TurnEndCancelled {
				t.Errorf("the lid ended the reply with %+v", end)
			}

			b.come(sid, kind, 2, left)
			settle()
			if n := len(b.eventsOf(sid, contract.EventTurnStarted)); n != 0 {
				t.Errorf("the other device started %d replies by itself", n)
			}
			b.say(sid, 2, "the third message\nfake:echo the third answer")
			if got := b.got(kind, "the third message"); !strings.Contains(got, "the first answer") || !strings.Contains(got, "half an answer") {
				t.Errorf("the other device's agent got %.1500q", got)
			}
			left = b.leave(sid, 2, "turn_end")

			a.e.Wake(true)
			a.come(sid, kind, 3, left)
			a.say(sid, 3, "the fourth message\nfake:echo the fourth answer")
			if got := a.got(kind, "the fourth message"); !strings.Contains(got, "the third answer") || strings.Contains(got, "the first answer") {
				t.Errorf("back here, its agent got %.1500q", got)
			}
			a.leave(sid, 3, "now")
		})
	}
}

// The owner changes the agent of a conversation from Claude to OpenCode, back to Claude, and to a third one. Each gets all
// that was said before, with the names of who said it, before the owner's message. None of it is in the device's log.
func TestTheAgentOfAConversationChanges(t *testing.T) {
	store := newStorage()
	d := newKindsDevice(t, store, "dev_a", []string{"opencode", "listed"})
	first := putTranscript(t, store, "claude", sidA, claudeSaid(t, sidA, "make a page", "The page is index.html."))

	from := &contract.HandoverFrom{HandoverStint: ref("claude", sidA, first)}
	two := d.made(d.begin("opencode", "make it blue\nfake:echo It is blue now.", from))
	d.replies(two, 1)
	if got := d.got("opencode", "make it blue"); !strings.Contains(got, "Claude") || !strings.Contains(got, "make a page") || !strings.Contains(got, "The page is index.html.") ||
		strings.Index(got, "make a page") > strings.Index(got, "make it blue") {
		t.Errorf("OpenCode got %.2000q", got)
	}
	d.say(two, 1, "and larger\nfake:echo It is larger now.")
	if got := d.got("opencode", "and larger"); strings.Contains(got, "make a page") {
		t.Errorf("OpenCode got the conversation twice: %.2000q", got)
	}
	d.leave(two, 1, "turn_end")

	// Claude again: its program is the harness's
	var mu sync.Mutex
	var prompts []json.RawMessage
	d.mu.Lock()
	d.script = func(p *fakes.Process) {
		serveScripted(p, basic(func(s *scripted, m rpcIn) {
			mu.Lock()
			prompts = append(prompts, m.Params)
			mu.Unlock()
			s.reply(m.ID, map[string]any{"stopReason": "end_turn"})
		}))
	}
	d.mu.Unlock()
	from = &contract.HandoverFrom{HandoverStint: ref("opencode", two, transcriptRef(t, store, "opencode", two)), Earlier: []contract.HandoverStint{from.HandoverStint}}
	three := d.made(d.begin("claude", "", from))
	d.replies(three, 1)
	mu.Lock()
	var in struct{ Prompt []struct{ Text string } }
	if err := json.Unmarshal(prompts[0], &in); err != nil || len(prompts) != 1 || len(in.Prompt) != 2 {
		t.Fatalf("Claude got %d prompts, the first with %d blocks: %v", len(prompts), len(in.Prompt), err)
	}
	mu.Unlock()
	if text := in.Prompt[0].Text; !strings.Contains(text, "OpenCode") || !strings.Contains(text, "make a page") || !strings.Contains(text, "It is larger now.") {
		t.Errorf("Claude got %.2000q", text)
	}
	if ts := lastOf[*contract.TurnStartedData](t, d.harness, three, contract.EventTurnStarted); ts.Source != "continuation" {
		t.Errorf("without a message of the owner the reply is %+v", ts)
	}
	d.leave(three, 1, "turn_end")

	third := putTranscript(t, store, "claude", three, claudeSaid(t, three, "is it done?", "Yes, all of it."))
	from = &contract.HandoverFrom{HandoverStint: ref("claude", three, third), Earlier: append(from.Earlier, from.HandoverStint)}
	four := d.made(d.begin("listed", "then publish it", from))
	d.replies(four, 1)
	got := d.got("listed", "then publish it")
	at := -1
	for _, part := range []string{"make a page", "make it blue", "It is larger now.", "is it done?", "Yes, all of it.", "then publish it"} {
		i := strings.Index(got, part)
		if i <= at {
			t.Errorf("the third agent got %q at %d, after a part at %d", part, i, at)
		}
		at = i
	}
	if files, _ := os.ReadDir(filepath.Join(d.state, "handovers")); len(files) != 0 {
		t.Errorf("%d notes of a change stayed after it", len(files))
	}
	if log := d.log.String(); strings.Contains(log, "make a page") || strings.Contains(log, "It is larger now") || strings.Contains(log, "index.html") {
		t.Error("the conversation is in the log")
	}
}

// A session that began with another agent's conversation keeps it when it moves: the other device asks the router which
// sessions were before.
func TestAChangedSessionMovesWithAllOfIt(t *testing.T) {
	store := newStorage()
	var two string
	chain := func(_ context.Context, sid string) (d contract.SessionDetail, err error) {
		switch d.SessionID = sid; sid {
		case two:
			d.Agent, d.Continues = "opencode", sidA
		case sidA:
			d.Agent = "claude"
		default:
			err = contract.NewError(contract.CodeSessionNotFound, "gone")
		}
		return d, err
	}
	withChain := func(o *Deps) { o.Session = chain }
	a, b := newKindsDevice(t, store, "dev_a", []string{"opencode"}, withChain), newKindsDevice(t, store, "dev_b", []string{"opencode"}, withChain)
	first := putTranscript(t, store, "claude", sidA, claudeSaid(t, sidA, "make a page", "The page is index.html."))
	two = a.made(a.begin("opencode", "make it blue\nfake:echo It is blue now.", &contract.HandoverFrom{HandoverStint: ref("claude", sidA, first)}))
	a.replies(two, 1)
	b.come(two, "opencode", 2, a.leave(two, 1, "turn_end"))
	b.say(two, 2, "and larger")
	if got := b.got("opencode", "and larger"); strings.Count(got, "The page is index.html.") != 1 || !strings.Contains(got, "It is blue now.") {
		t.Errorf("the other device's agent got %.2500q", got)
	}
	b.leave(two, 2, "turn_end")
}

// A conversation of 60 MB becomes a short text that names a file with all of it, and a key that somebody wrote in it is in
// neither.
func TestALongConversationWithASecret(t *testing.T) {
	store := newStorage()
	d := newKindsDevice(t, store, "dev_a", []string{"opencode"})
	key := "gh" + "p_" + strings.Repeat("aB3dE5", 6)
	said := []string{"the key is " + key + " and the port is 4711", "Noted."}
	for i := range 60 {
		said = append(said, fmt.Sprintf("question %d", i), strings.Repeat(fmt.Sprintf("line %d of a long answer\n", i), 1<<20/25))
	}
	said = append(said, "the last question with "+key, "The last answer.")
	data := claudeSaid(t, sidA, said...)
	if len(data) < 60<<20 {
		t.Fatalf("the transcript has only %d bytes", len(data))
	}
	from := &contract.HandoverFrom{HandoverStint: ref("claude", sidA, putTranscript(t, store, "claude", sidA, data))}
	req := d.begin("opencode", "go on", from)
	d.r.WaitFor(5*time.Minute, func([]contract.Message) bool { // the race detector makes it ten times slower; made says what is missing
		return len(d.registrations()) > 0 || len(d.createFailures()) > 0
	})
	sid := d.made(req)
	d.replies(sid, 1)
	got, file := d.got("opencode", "go on"), filepath.Join(d.home, "handovers", sid+".md")
	if len(got) > contract.HandoverWholeMaxBytes || !strings.Contains(got, file) || !strings.Contains(got, "The last answer.") || strings.Contains(got, key) {
		t.Errorf("the agent got %d bytes, with the key: %v", len(got), strings.Contains(got, key))
	}
	whole, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(file); info.Mode().Perm() != 0o600 {
		t.Errorf("the file has the mode %v", info.Mode())
	}
	if len(whole) < 50<<20 || !bytes.Contains(whole, []byte("the port is 4711")) || bytes.Contains(whole, []byte(key)) {
		t.Errorf("the file has %d bytes, with the key: %v", len(whole), bytes.Contains(whole, []byte(key)))
	}
	if strings.Contains(d.log.String(), key) {
		t.Error("the key is in the log")
	}
}

// The router hears of the session of a session.create first as the answer to its request, also when the connection was gone
// in that moment and this device then names all its sessions again (D-986).
func TestANewSessionIsNamedByItsRequestFirst(t *testing.T) {
	store := newStorage()
	d := newKindsDevice(t, store, "dev_a", []string{"opencode"})
	from := &contract.HandoverFrom{HandoverStint: ref("claude", sidA, putTranscript(t, store, "claude", sidA, claudeSaid(t, sidA, "make a page", "The page is index.html.")))}
	known, early := "", []string{}
	d.on("session.register", func(m contract.Message) (any, error) {
		s := m.(*contract.SessionRegisterMsg).Session
		d.createdMu.Lock()
		defer d.createdMu.Unlock()
		if req, ok := s.RequestID.Get(); ok {
			if known == "" {
				known = "asked"
				return nil, contract.NewError(contract.CodeUnavailable, "the connection is gone")
			}
			known, d.created[req] = s.SessionID, s.SessionID
			d.store.SetSessionLease(s.SessionID, 1, "dev_a", "", "")
		} else if known != s.SessionID {
			early = append(early, s.SessionID)
		}
		return contract.SessionRegisterResult{SessionID: s.SessionID}, nil
	})
	req := d.begin("opencode", "go on", from)
	d.waitFor("the first answer", func([]contract.Message) bool { d.createdMu.Lock(); defer d.createdMu.Unlock(); return known != "" })
	d.e.syncRegistrations(t.Context()) // as after a welcome
	sid := d.made(req)
	d.replies(sid, 1)
	d.e.syncRegistrations(t.Context())
	d.createdMu.Lock()
	defer d.createdMu.Unlock()
	if len(early) != 0 {
		t.Errorf("the router heard of %q before the answer to the request", early)
	}
	if n := len(d.registrations()); n < 3 {
		t.Errorf("%d registrations: this device names the session by itself once the router knows it", n)
	}
}

// A change that cannot be made whole starts no agent: the router hears why, in one sentence.
func TestAChangeWithoutTheConversation(t *testing.T) {
	store := newStorage()
	d := newKindsDevice(t, store, "dev_a", []string{"opencode"})
	d.begin("opencode", "go on", &contract.HandoverFrom{HandoverStint: ref("claude", sidA, &contract.TranscriptRef{Version: 7, Size: 10})})
	d.waitFor("session.create_failed", func([]contract.Message) bool { return len(d.createFailures()) == 1 })
	if e := d.createFailures()[0].Error; e.Code != contract.CodeCreateFailed || !strings.HasPrefix(e.Message, "The conversation so far could not be read") {
		t.Errorf("it failed with %+v", e)
	}
	if len(d.heard("opencode")) != 0 {
		t.Error("the agent started")
	}
}

// A change without a message of the owner is over once the new agent answered. So it is told to go on, also when the stored
// conversation holds nothing that was said; with no conversation at all it waits for the first message.
func TestAChangeWithNothingSaid(t *testing.T) {
	store := newStorage()
	d := newKindsDevice(t, store, "dev_a", []string{"opencode"})
	empty := putTranscript(t, store, "claude", sidA, []byte(`{"type":"file-history-snapshot","messageId":"m1","snapshot":{}}`+"\n"))
	d.replies(d.made(d.begin("opencode", "", &contract.HandoverFrom{HandoverStint: ref("claude", sidA, empty)})), 1)
	d.got("opencode", handover.GoOn)

	fresh := d.made(d.begin("opencode", "", &contract.HandoverFrom{HandoverStint: ref("claude", sidB, nil)}))
	d.waitState(fresh, contract.HolderIdle)
	time.Sleep(200 * time.Millisecond)
	if n := len(d.eventsOf(fresh, contract.EventTurnStarted)); n != 0 {
		t.Errorf("%d replies in a conversation without a word", n)
	}
	d.got("opencode", handover.GoOn)
}

// A program that starts again before its agent got the conversation still owes it, and it goes with the next message.
func TestAChangeGoesOnAfterARestart(t *testing.T) {
	store := newStorage()
	d := newKindsDevice(t, store, "dev_a", nil)
	first := putTranscript(t, store, "claude", sidA, claudeSaid(t, sidA, "make a page", "The page is index.html."))
	owed, _ := json.Marshal(handing{Before: []stint{{Agent: "claude", SID: sidA, Version: first.Version}}})
	path := d.e.handingPath(sidB)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, owed, 0o600); err != nil {
		t.Fatal(err)
	}
	d.simple("default=Default")
	var mu sync.Mutex
	var prompts []string
	d.mu.Lock()
	d.script = func(p *fakes.Process) {
		serveScripted(p, basic(func(s *scripted, m rpcIn) {
			mu.Lock()
			prompts = append(prompts, string(m.Params))
			mu.Unlock()
			s.reply(m.ID, map[string]any{"stopReason": "end_turn"})
		}))
	}
	d.mu.Unlock()
	d.ready(sidB, 1, of("simple"), func(m *contract.LeaseGrantedMsg) { m.Lease.HolderDeviceID = d.id })
	d.say(sidB, 1, "make it blue")
	d.say(sidB, 1, "and larger")
	mu.Lock()
	defer mu.Unlock()
	if len(prompts) != 2 || !strings.Contains(prompts[0], "make a page") || !strings.Contains(prompts[0], "make it blue") || strings.Contains(prompts[1], "make a page") {
		t.Errorf("the agent got %.2000q", prompts)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the note of the change is still there: %v", err)
	}
}

// The files of a conversation that the owner deleted go within a day, and those of the others stay.
func TestTheFilesOfADeletedSessionGo(t *testing.T) {
	d := newKindsDevice(t, newStorage(), "dev_a", []string{"opencode"}, func(o *Deps) {
		o.Session = func(_ context.Context, sid string) (d contract.SessionDetail, err error) {
			switch sid {
			case "deleted":
				err = contract.NewError(contract.CodeSessionNotFound, "gone")
			case "unknown":
				err = contract.NewError(contract.CodeUnavailable, "later")
			}
			return d, err
		}
	})
	agents := filepath.Join(d.home, ".lunafold", "state", "agents", "opencode", "handovers")
	old := time.Now().Add(-48 * time.Hour)
	stays := map[string]bool{}
	for _, f := range []struct {
		dir, name string
		stays     bool
	}{{filepath.Join(d.home, "handovers"), "deleted.md", false}, {filepath.Join(d.state, "handovers"), "deleted.json", false}, {agents, "deleted.md", false},
		{agents, "kept.md", true}, {agents, "unknown.md", true}, {agents, "notes.txt", true}, {d.home, "deleted.md", true}} {
		p := filepath.Join(f.dir, f.name)
		if err := os.MkdirAll(f.dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
		stays[p] = f.stays
	}
	d.e.mu.Lock()
	d.e.sweptAt = time.Time{}
	d.e.mu.Unlock()
	d.e.sweepHandovers(t.Context())
	there := func(p string) bool { _, err := os.Stat(p); return err == nil }
	d.waitFor("the end of the look", func([]contract.Message) bool { // the engine's own look can have come first
		return !there(filepath.Join(d.home, "handovers", "deleted.md")) && !there(filepath.Join(d.state, "handovers", "deleted.json")) && !there(filepath.Join(agents, "deleted.md"))
	})
	for p, want := range stays {
		if _, err := os.Stat(p); (err == nil) != want {
			t.Errorf("%s is there: %v, want %v", p, err == nil, want)
		}
	}
}
