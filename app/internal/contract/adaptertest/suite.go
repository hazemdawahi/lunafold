// Package adaptertest is the suite that every agent adapter passes (agent-profiles.md §9). It runs the adapter with the
// fake ACP agent and the runtime's own ACP client, and checks what the engine and the agent state sync build on: a session
// that starts, asks, ends, comes back after a crash and goes on on another device, and a transcript that always gives the
// same events.
package adaptertest

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Run runs every check for the adapter that open returns. except names the checks it does not pass, with the reason.
func Run(t *testing.T, open Open, except map[string]string) {
	for _, c := range checks {
		t.Run(c.name, func(t *testing.T) {
			if why := except[c.name]; why != "" {
				t.Skip(why)
			}
			c.run(t, open)
		})
	}
	for name := range except {
		if !slices.ContainsFunc(checks, func(c check) bool { return c.name == name }) {
			t.Errorf("no check %q", name)
		}
	}
}

type check struct {
	name string
	run  func(t *testing.T, open Open)
}

var checks = []check{
	{"identity", identity}, {"start", start}, {"modes", modes}, {"reply", reply}, {"tools", tools}, {"plan", plan}, {"permission", permission},
	{"form", form}, {"cancel", cancel}, {"crash", crash}, {"kill and restart", restart}, {"no prompt yet", noPrompt}, {"end", end},
	{"unknown session", unknown}, {"tail", tail}, {"changed transcript", changed}, {"state files", stateFiles},
	{"another device", move}, {"continuation", continuation}, {"folder trust", trust}, {"never-synced file", neverSynced},
}

var (
	kindName  = regexp.MustCompile(`^[a-z][a-z0-9]{1,31}$`)
	sessionID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)
	hexDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)
	eventKey  = regexp.MustCompile(`^[a-z]+:[^\s]{1,250}$`) // stream.json EventKey
)

// identity: the names and small answers that other parts build paths and commands from.
func identity(t *testing.T, open Open) {
	a := NewDevice(t, open, "dev").Adapter
	if !kindName.MatchString(a.Kind()) {
		t.Errorf("kind %q", a.Kind())
	}
	var caps contract.AcpClientCapabilities
	if err := json.Unmarshal(a.ClientCapabilities(), &caps); err != nil || caps.Terminal || caps.FS.WriteTextFile {
		t.Errorf("client capabilities %s: %v", a.ClientCapabilities(), err)
	}
	for _, kv := range a.ContinuationEnv() {
		if k, _, ok := strings.Cut(kv, "="); !ok || k == "" {
			t.Errorf("continuation variable %q", kv)
		}
	}
	for _, picked := range append([]string{""}, contract.OwnerYesModes...) {
		if meta := a.SessionMeta(picked); meta != nil && !json.Valid(meta) {
			t.Errorf("session meta for the pick %q: %s", picked, meta)
		}
	}
	if hooks := a.Hooks() != nil; hooks != a.Capabilities().TUIHooks {
		t.Errorf("hooks %v, capability %v", hooks, a.Capabilities().TUIHooks)
	}
	if _, _, err := a.Sanitize("config/settings.json", []byte(`{"apiKey": "x"`)); err == nil {
		t.Error("Sanitize let a file through that it cannot read")
	}
}

// start: a session has an id that the router takes, and says in which mode it is.
func start(t *testing.T, open Open) {
	d := NewDevice(t, open, "dev")
	if _, err := d.Adapter.Spawn(t.Context(), contract.SpawnOptions{Cwd: filepath.Join(d.Home, "gone"), LogDir: d.Home}); !contract.IsCode(err, contract.CodeAgentStartFailed) {
		t.Errorf("a folder that is not there: %v", err)
	}
	a := d.Start()
	sid, m := a.New()
	if !sessionID.MatchString(sid) {
		t.Errorf("session id %q", sid)
	}
	if m.CurrentModeID == "" || !slices.ContainsFunc(m.AvailableModes, func(o struct{ ID, Name string }) bool { return o.ID == m.CurrentModeID }) {
		t.Errorf("modes %+v", m)
	}
	if other, _ := d.Start().New(); other == sid {
		t.Error("two sessions with one id")
	}
}

// modes: every mode the agent offers can be set, another cannot, and the transcript says in which one a prompt ran.
func modes(t *testing.T, open Open) {
	d := NewDevice(t, open, "dev")
	a := d.Start()
	sid, m := a.New()
	for _, o := range m.AvailableModes {
		if err := a.SetMode(d.ctx(), sid, o.ID); err != nil {
			t.Errorf("mode %s: %v", o.ID, err)
			continue
		}
		if got := a.Ask(sid, "fake:echo in "+o.ID); got != "in "+o.ID {
			t.Errorf("after the change to %s it said %q", o.ID, got)
		}
		if got := d.Adapter.SessionMode(t.Context(), sid); got != "" && got != o.ID {
			t.Errorf("the prompt ran in %s, SessionMode says %s", o.ID, got)
		}
	}
	if err := a.SetMode(d.ctx(), sid, "no-such-mode"); err == nil {
		t.Error("a mode that nobody offers was set")
	}
}

// reply: a prompt and its reply are in the transcript once, under the ids of the live updates.
func reply(t *testing.T, open Open) {
	d := NewDevice(t, open, "dev")
	a := d.Start()
	sid, _ := a.New()
	if stop := a.Say(sid, "Please fix the cart", "fake:echo I will look at it"); stop != "end_turn" {
		t.Errorf("stop reason %q", stop)
	}
	if got := text(a.Updates(), "agent_message_chunk"); got != "I will look at it" {
		t.Errorf("live text %q", got)
	}
	if ts := d.Turn(sid); ts != contract.TurnIdle {
		t.Errorf("turn state %s after the reply", ts)
	}
	evs := d.updates(sid)
	if got := text(evs, "user_message_chunk"); got != "Please fix the cart\nfake:echo I will look at it" {
		t.Errorf("the prompt in the transcript: %q", got)
	}
	if got := text(evs, "agent_message_chunk"); got != "I will look at it" {
		t.Errorf("the reply in the transcript: %q", got)
	}
	for _, u := range a.Updates() {
		if u.SessionID != sid {
			t.Errorf("an update of session %q", u.SessionID)
		}
		if id := u.Fields["messageId"]; strings.HasSuffix(u.Kind(), "_chunk") && !slices.ContainsFunc(evs, func(e Update) bool { return e.Fields["messageId"] == id }) {
			t.Errorf("the live message %v has no event", id)
		}
	}
	list, err := d.Adapter.ListLocal(t.Context())
	if err != nil || len(list) != 1 {
		t.Fatalf("ListLocal: %+v %v", list, err)
	}
	files, err := d.Adapter.Locate(t.Context(), sid)
	if s := list[0]; err != nil || s.SessionID != sid || s.CwdAbs != d.Cwd || s.StartAbs != d.Cwd || s.TranscriptPath != files.Transcript || s.CreatedAt == 0 || s.UpdatedAt < s.CreatedAt-1000 || s.StateBytes == 0 {
		t.Errorf("ListLocal %+v, Locate %+v %v", s, files, err)
	}
	if title, err := d.Adapter.Title(t.Context(), sid); err != nil || !strings.HasPrefix(title, "Please fix the cart") || title != list[0].Title {
		t.Errorf("title %q (%v), listed as %q", title, err, list[0].Title)
	}
	a.Say(sid, "fake:title Cart totals")
	d.Until("the agent's title", func() bool { title, _ := d.Adapter.Title(t.Context(), sid); return title == "Cart totals" })
	long := strings.Repeat("incomprehensibility ", 10_000) // 200 KB in one line; some agents send it word by word
	if got := a.Ask(sid, "fake:echo "+long); got != strings.TrimSpace(long) && got != long {
		t.Errorf("a long line did not come through whole: %d of %d characters", len(got), len(long))
	}
}

// updates are the ACP updates of a session's events.
func (d *Device) updates(sid string) []Update {
	d.t.Helper()
	var out []Update
	for _, ev := range d.Events(sid) {
		data, err := ev.DecodeData()
		if err != nil {
			d.t.Fatal(err)
		}
		if u, ok := data.(*contract.AcpUpdateData); ok {
			up := Update{SessionID: ev.EventKey}
			if err := json.Unmarshal(u.Update, &up.Fields); err != nil {
				d.t.Fatal(err)
			}
			out = append(out, up)
		}
	}
	return out
}

// tools: a tool call and its result are two events, under the id of the live updates.
func tools(t *testing.T, open Open) {
	d := NewDevice(t, open, "dev")
	a := d.Start()
	sid, _ := a.New()
	a.Say(sid, "fake:write notes.txt hello there", "fake:read notes.txt")
	calls, results := map[any]Update{}, map[any]Update{}
	for _, u := range d.updates(sid) {
		switch id := u.Fields["toolCallId"]; u.Kind() {
		case "tool_call":
			calls[id] = u
		case "tool_call_update":
			results[id] = u
		}
	}
	live := map[any]bool{}
	for _, u := range a.Updates() {
		if id := u.Fields["toolCallId"]; id != nil {
			live[id] = true
		}
	}
	if len(live) < 2 || len(calls) != len(live) || len(results) != len(live) {
		t.Fatalf("%d live calls, %d in the transcript with %d results", len(live), len(calls), len(results))
	}
	var edits, reads int
	for id, c := range calls {
		r := results[id]
		if !live[id] || c.Fields["title"] == "" || r.Fields["status"] != "completed" {
			t.Errorf("call %v: %v, result %v", id, c.Fields, r.Fields)
		}
		body, _ := json.Marshal(r.Fields["content"])
		where, _ := json.Marshal(c.Fields["locations"])
		switch c.Fields["kind"] {
		case "edit":
			edits++
			if !strings.Contains(string(where), contract.PathTokenSpace(spaceID)+"/app/notes.txt") {
				t.Errorf("the edited file %s", where)
			}
		case "read":
			if reads++; !strings.Contains(string(body), "hello there") {
				t.Errorf("the result of the read: %s", body)
			}
		}
	}
	if edits != 1 || reads != 1 {
		t.Errorf("%d edits, %d reads", edits, reads)
	}
}

// plan: the steps that the agent plans are an event.
func plan(t *testing.T, open Open) {
	d := NewDevice(t, open, "dev")
	a := d.Start()
	sid, _ := a.New()
	a.Say(sid, "fake:plan first; second")
	if !slices.ContainsFunc(d.updates(sid), func(u Update) bool { return u.Kind() == "plan" }) {
		t.Error("the transcript has no plan")
	}
}

// permission: the agent waits for the owner's answer, and takes it.
func permission(t *testing.T, open Open) {
	d := NewDevice(t, open, "dev")
	a := d.Start()
	sid, _ := a.New()
	for _, c := range []struct{ kind, status string }{{"allow_once", "completed"}, {"reject_once", "failed"}} {
		ended := a.Go(sid, "fake:permission", "fake:echo after the question")
		q := a.question()
		if q.SessionID != sid || q.ToolCall["toolCallId"] == nil {
			t.Errorf("question %+v", q)
		}
		if ts := d.Turn(sid); ts != contract.TurnMidTurn {
			t.Errorf("turn state %s while the agent asks", ts)
		}
		q.Pick(t, c.kind)
		if stop := <-ended; stop != "end_turn" {
			t.Errorf("%s: the reply ended with %q", c.kind, stop)
		}
		us := d.updates(sid)
		i := slices.IndexFunc(us, func(u Update) bool {
			return u.Kind() == "tool_call_update" && u.Fields["toolCallId"] == q.ToolCall["toolCallId"]
		})
		if i < 0 || us[i].Fields["status"] != c.status {
			t.Errorf("%s: the call that was asked for has no result %s", c.kind, c.status)
		}
		if !slices.ContainsFunc(us, func(u Update) bool {
			return u.Kind() == "tool_call" && u.Fields["toolCallId"] == q.ToolCall["toolCallId"] && u.Fields["title"] == q.ToolCall["title"]
		}) {
			t.Errorf("%s: the transcript does not say what was asked for", c.kind)
		}
	}
}

// form: a question with a form, and its answer.
func form(t *testing.T, open Open) {
	d := NewDevice(t, open, "dev")
	a := d.Start()
	sid, _ := a.New()
	ended := a.Go(sid, `fake:elicit {"type":"object","properties":{"pm":{"type":"string"}}}`)
	q := a.question()
	if q.SessionID != sid || q.Params["requestedSchema"] == nil {
		t.Errorf("form %+v", q.Params)
	}
	q.Answer(`{"action":"accept","content":{"pm":"npm"}}`)
	if stop := <-ended; stop != "end_turn" || !strings.Contains(text(a.Updates(), "agent_message_chunk"), `"pm":"npm"`) {
		t.Errorf("%s: the answer did not reach the agent", stop)
	}
}

// cancel: a running reply and an open question end, the transcript says so, and the session goes on.
func cancel(t *testing.T, open Open) {
	d := NewDevice(t, open, "dev")
	a := d.Start()
	sid, _ := a.New()
	ended := a.Go(sid, "fake:stream 1000 20")
	d.Until("the reply runs", func() bool {
		list, err := d.Adapter.ListLocal(t.Context()) // the agent state sync reads while the agent writes
		return err == nil && len(list) == 1 && text(a.Updates(), "agent_message_chunk") != ""
	})
	_ = a.Cancel(sid)
	if stop := <-ended; stop != "cancelled" {
		t.Errorf("a cancelled reply ended with %q", stop)
	}
	ended = a.Go(sid, "fake:permission")
	a.question()
	_ = a.Cancel(sid)
	if stop := <-ended; stop != "cancelled" {
		t.Errorf("a cancelled question ended with %q", stop)
	}
	if ts := d.Turn(sid); ts != contract.TurnIdle {
		t.Errorf("turn state %s after a cancel", ts)
	}
	if got := a.Ask(sid, "fake:echo still here"); got != "still here" {
		t.Errorf("after a cancel it said %q", got)
	}
}

// crash: what the agent said before it died is in the transcript, the reply counts as cut, and a new process goes on.
func crash(t *testing.T, open Open) {
	d := NewDevice(t, open, "dev")
	a := d.Start()
	sid, _ := a.New()
	a.Say(sid, "the first prompt")
	if stop := <-a.Go(sid, "fake:echo before the crash", "fake:crash"); stop != "error: "+string(contract.CodeAgentCrashed) {
		t.Errorf("a crash ended the reply with %q", stop)
	}
	<-a.gone
	if ts := d.Turn(sid); ts != contract.TurnMidTurn {
		t.Errorf("turn state %s after a crash", ts)
	}
	before := d.Events(sid)
	if !strings.Contains(text(d.updates(sid), "agent_message_chunk"), "before the crash") {
		t.Error("the transcript lost what the agent said before the crash")
	}
	b := d.Start()
	b.Resume(sid)
	if got := b.Ask(sid, "fake:context"); !strings.Contains(got, "the first prompt") {
		t.Errorf("after the crash the agent knows only %q", got)
	}
	d.goesOn(sid, before)
}

// goesOn checks that a session's events still start with before, and that none is there twice.
func (d *Device) goesOn(sid string, before []contract.CanonicalEventInput) {
	d.t.Helper()
	evs := d.Events(sid)
	for i, ev := range before {
		if i >= len(evs) || evs[i].EventKey != ev.EventKey || evs[i].ContentHash != ev.ContentHash {
			d.t.Fatalf("event %d %s changed or went", i, ev.EventKey)
		}
	}
	if len(evs) <= len(before) {
		d.t.Error("nothing new in the transcript")
	}
	seen := map[string]string{}
	for _, ev := range evs {
		if hash, twice := seen[ev.EventKey]; twice && (hash == ev.ContentHash || strings.HasPrefix(ev.EventKey, "msg:")) {
			d.t.Errorf("event %s twice", ev.EventKey)
		}
		seen[ev.EventKey] = ev.ContentHash
	}
}

// restart: agent and daemon are killed in a reply. A new daemon finds the session and goes on with it.
func restart(t *testing.T, open Open) {
	d := NewDevice(t, open, "dev")
	a := d.Start()
	sid, _ := a.New()
	a.Say(sid, "a remarkable word: sesquipedalian")
	a.Go(sid, "fake:echo so far", "fake:sleep 60000")
	d.Until("the reply runs", func() bool { return strings.Contains(text(a.Updates(), "agent_message_chunk"), "so far") })
	a.Kill()
	before := d.Events(sid)
	d.Restart()
	if list, err := d.Adapter.ListLocal(t.Context()); err != nil || len(list) != 1 || list[0].SessionID != sid {
		t.Fatalf("after a restart: %+v %v", list, err)
	}
	b := d.Start()
	b.Resume(sid)
	if got := b.Ask(sid, "fake:context"); !strings.Contains(got, "sesquipedalian") {
		t.Errorf("after a restart the agent knows only %q", got)
	}
	d.goesOn(sid, before)
	b.Stop()
	before = d.Events(sid)
	c := d.Start()
	c.Resume(sid)
	if got := c.Ask(sid, "fake:context"); !strings.Contains(got, "sesquipedalian") {
		t.Errorf("after a second start the agent knows only %q", got)
	}
	d.goesOn(sid, before)
	if n := strings.Count(text(d.updates(sid), "user_message_chunk"), "sesquipedalian"); n != 1 {
		t.Errorf("the first prompt is in the transcript %d times", n)
	}
}

// noPrompt: a session that was started without a prompt goes on once its agent was stopped, as it is after a short idle time.
func noPrompt(t *testing.T, open Open) {
	d := NewDevice(t, open, "dev")
	a := d.Start()
	sid, m := a.New()
	if err := a.SetMode(d.ctx(), sid, m.CurrentModeID); err != nil {
		t.Fatal(err)
	}
	a.Stop()
	b := d.Start()
	if _, err := b.ResumeSession(d.ctx(), sid, d.Cwd); err != nil {
		t.Fatalf("session/resume: %v", err)
	}
	if got := b.Ask(sid, "fake:echo the first words"); got != "the first words" {
		t.Errorf("it said %q", got)
	}
}

// end: an agent that is stopped goes, and takes the processes it started with it.
func end(t *testing.T, open Open) {
	d := NewDevice(t, open, "dev")
	a := d.Start()
	a.New()
	if a.Stop() {
		t.Error("the agent had to be killed")
	}
	select {
	case <-a.Done():
	case <-time.After(wait):
		t.Error("the client does not see that the agent ended")
	}
	b := d.Start()
	sid, _ := b.New()
	b.Go(sid, "fake:hang")
	d.Until("the agent hangs", func() bool { return d.turnOr(sid) == contract.TurnMidTurn })
	b.Stop()
	if err := b.Process.Signal(nil); err == nil {
		t.Error("an unknown signal was sent")
	}
}

func (d *Device) turnOr(sid string) contract.TurnState {
	ts, _ := d.Adapter.TurnState(d.t.Context(), sid)
	return ts
}

// unknown: a session that this device has nothing of is ACP's "resource not found", on which the runtime pulls again.
func unknown(t *testing.T, open Open) {
	d := NewDevice(t, open, "dev")
	const sid = "0b6a8f0e-1c2d-4e5f-8a9b-0c1d2e3f4a5b"
	_, err := d.Start().ResumeSession(d.ctx(), sid, d.Cwd)
	if ae, ok := err.(*contract.ACPError); !ok || ae.Code != contract.ACPResourceNotFound {
		t.Errorf("resume of an unknown session: %v", err)
	}
	if _, err := d.Adapter.Locate(t.Context(), sid); !contract.IsCode(err, contract.CodeNotFound) {
		t.Errorf("Locate: %v", err)
	}
	if _, err := d.Adapter.Locate(t.Context(), "../../etc"); err == nil {
		t.Error("Locate took a path for an id")
	}
	if list, err := d.Adapter.ListLocal(t.Context()); err != nil || len(list) != 0 {
		t.Errorf("ListLocal: %+v %v", list, err)
	}
}

// talk is a session with everything in its transcript that an adapter maps.
func talk(d *Device) string {
	a := d.Start()
	sid, _ := a.New()
	a.Say(sid, "one", "fake:echo a first answer", "fake:write a.txt some text", "fake:echo a second answer")
	a.Say(sid, "two", "fake:plan x; y", "fake:title A title", "fake:compact", "fake:read a.txt")
	a.Stop()
	return sid
}

// tail: reading a transcript piece by piece gives the events of reading it whole, and half a line waits.
func tail(t *testing.T, open Open) {
	d := NewDevice(t, open, "dev")
	raw := d.Logical(talk(d))
	all, err := d.Adapter.Tail(bytes.NewReader(raw), int64(len(raw)), contract.TailCheckpoint{})
	if err != nil || len(all.Events) < 8 || all.Rewritten || all.Checkpoint.Offset != int64(len(raw)) {
		t.Fatalf("%d events, rewritten %v, up to %d of %d: %v", len(all.Events), all.Rewritten, all.Checkpoint.Offset, len(raw), err)
	}
	for _, ev := range all.Events {
		if !eventKey.MatchString(ev.EventKey) || ev.TS == 0 || ev.ContentHash != contract.SHA256Hex(ev.Data) {
			t.Errorf("event %+v", ev)
		}
	}
	var cp contract.TailCheckpoint
	var pieces []contract.CanonicalEventInput
	for at := range raw {
		if raw[at] != '\n' {
			continue
		}
		for _, size := range []int{at, at + 1} { // without the line's end, then with it
			res, err := d.Adapter.Tail(bytes.NewReader(raw[:size]), int64(size), cp)
			if err != nil || res.Rewritten {
				t.Fatalf("at byte %d: rewritten %v, %v", size, res.Rewritten, err)
			}
			if size == at && (len(res.Events) > 0 || res.Checkpoint.Offset != cp.Offset) {
				t.Fatalf("half a line gave %d events", len(res.Events))
			}
			pieces, cp = append(pieces, res.Events...), res.Checkpoint
		}
	}
	if !same(all.Events, pieces) {
		t.Errorf("whole: %v\npiece by piece: %v", keys(all.Events), keys(pieces))
	}
}

func same(a, b []contract.CanonicalEventInput) bool {
	return slices.EqualFunc(a, b, func(x, y contract.CanonicalEventInput) bool {
		return x.EventKey == y.EventKey && x.ContentHash == y.ContentHash
	})
}

func keys(evs []contract.CanonicalEventInput) (out []string) {
	for _, ev := range evs {
		out = append(out, ev.EventKey)
	}
	return out
}

// changed: a transcript that is no longer the one a checkpoint was taken of is read again from its start.
func changed(t *testing.T, open Open) {
	d := NewDevice(t, open, "dev")
	raw := d.Logical(talk(d))
	all, err := d.Adapter.Tail(bytes.NewReader(raw), int64(len(raw)), contract.TailCheckpoint{})
	if err != nil {
		t.Fatal(err)
	}
	shorter := raw[:bytes.LastIndexByte(raw[:len(raw)-1], '\n')+1]
	want, err := d.Adapter.Tail(bytes.NewReader(shorter), int64(len(shorter)), contract.TailCheckpoint{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := d.Adapter.Tail(bytes.NewReader(shorter), int64(len(shorter)), all.Checkpoint)
	if err != nil || !got.Rewritten || !same(got.Events, want.Events) {
		t.Errorf("a shorter transcript: rewritten %v, %d events of %d, %v", got.Rewritten, len(got.Events), len(want.Events), err)
	}
	other := bytes.Replace(raw, []byte("first answer"), []byte("other answer"), 1)
	if got, err = d.Adapter.Tail(bytes.NewReader(other), int64(len(other)), all.Checkpoint); err != nil || !got.Rewritten || len(got.Events) != len(all.Events) {
		t.Errorf("another transcript of the same length: rewritten %v, %d events, %v", got.Rewritten, len(got.Events), err)
	}
}

// stateFiles: each file of a session has a logical path that the router takes, and the adapter finds its place again.
func stateFiles(t *testing.T, open Open) {
	d := NewDevice(t, open, "dev")
	sid := talk(d)
	files, err := d.Adapter.StateMap(t.Context(), sid)
	if err != nil {
		t.Fatal(err)
	}
	at, _ := d.Adapter.Locate(t.Context(), sid)
	i := slices.IndexFunc(files, func(f contract.StateFile) bool { return f.LogicalPath == "sessions/"+sid+"/transcript.jsonl" })
	if i < 0 || files[i].DevicePath != at.Transcript || !files[i].Tokenize || files[i].Set != contract.StateSetResume || files[i].Class != contract.ClassSession {
		t.Fatalf("the transcript among %+v", files)
	}
	placer, ok := d.Adapter.(agentstate.Placer)
	rooter, ok2 := d.Adapter.(agentstate.DeviceRooter)
	if !ok || !ok2 {
		t.Fatal("the agent state sync cannot place this adapter's files")
	}
	for _, f := range files {
		rest, ok := strings.CutPrefix(f.LogicalPath, "sessions/"+sid+"/")
		if !ok {
			t.Errorf("a file of the session at %s", f.LogicalPath)
		}
		if p, ok := placer.SessionDevicePath(sid, d.Cwd, rest); !ok || p != f.DevicePath {
			t.Errorf("%s is at %s, its place would be %s", rest, f.DevicePath, p)
		}
		if !slices.ContainsFunc(rooter.DeviceRoots(), func(r string) bool { return strings.HasPrefix(f.DevicePath, r+string(filepath.Separator)) }) {
			t.Errorf("%s is below none of %v", f.DevicePath, rooter.DeviceRoots())
		}
	}
	for _, rest := range []string{"../x", "", "transcript.jsonl/x", "/transcript.jsonl"} {
		if p, ok := placer.SessionDevicePath(sid, d.Cwd, rest); ok {
			t.Errorf("%q has the place %s", rest, p)
		}
	}
	raw := d.Logical(sid)
	device, _ := d.Tokens.DetokenizeFile(files[i].LogicalPath, raw)
	if cwd := placer.TranscriptCwd(device); cwd != d.Cwd {
		t.Errorf("the transcript's folder %q", cwd)
	}
	if bytes.Contains(raw, []byte(d.Home)) {
		t.Error("the stored transcript has a path of this device")
	}
}

// move: a session goes on on another device between two replies, and comes back.
func move(t *testing.T, open Open) {
	a, b := NewDevice(t, open, "dev"), NewDevice(t, open, "work/space")
	one := a.Start()
	sid, _ := one.New()
	one.Say(sid, "a remarkable word: sesquipedalian", "fake:echo understood, a long word", "fake:write a.txt x",
		"fake:echo <b>\"é 漢字\" \u2028</b> & "+a.Cwd+"/a.txt")
	one.Stop()
	before := a.Events(sid)

	a.MoveTo(b, sid)
	if got := b.Events(sid); !same(got, before) {
		t.Fatalf("the other device reads %v\nnot %v", keys(got), keys(before))
	}
	if list, err := b.Adapter.ListLocal(t.Context()); err != nil || len(list) != 1 || list[0].CwdAbs != b.Cwd || list[0].StartAbs != b.Cwd {
		t.Errorf("the other device lists %+v %v", list, err)
	}
	two := b.Start()
	two.Resume(sid)
	got := two.Ask(sid, "and another one: defenestration", "fake:context")
	for _, want := range []string{"sesquipedalian", "understood, a long word"} {
		if !strings.Contains(got, want) {
			t.Errorf("the agent on the other device does not know %q: %s", want, got)
		}
	}
	if strings.Contains(got, a.Home) {
		t.Errorf("the agent got a path of the device the session came from: %s", got)
	}
	two.Stop()
	b.goesOn(sid, before)
	if n := strings.Count(text(b.updates(sid), "user_message_chunk"), "sesquipedalian"); n != 1 {
		t.Errorf("after the move the first prompt is in the transcript %d times", n)
	}

	before = b.Events(sid)
	b.MoveTo(a, sid)
	a.Restart()
	three := a.Start()
	three.Resume(sid)
	got = three.Ask(sid, "fake:context")
	for _, want := range []string{"sesquipedalian", "defenestration"} {
		if !strings.Contains(got, want) {
			t.Errorf("back on the first device the agent does not know %q: %s", want, got)
		}
	}
	a.goesOn(sid, before)
}

// continuation: after a cut reply the agent goes on by itself exactly when its capabilities say so, and the prompt that
// asks it to is the one of handoff.md §11.
func continuation(t *testing.T, open Open) {
	first := NewDevice(t, open, "dev")
	a := first.Start()
	sid, _ := a.New()
	<-a.Go(sid, "fake:echo half of a sesquipedalian word", "fake:crash")
	<-a.gone
	d := NewDevice(t, open, "work/space")
	first.MoveTo(d, sid)
	if ts := d.Turn(sid); ts != contract.TurnMidTurn {
		t.Errorf("turn state %s of a cut reply on another device", ts)
	}
	b := d.Start()
	if _, err := b.ResumeSession(d.ctx(), sid, d.Cwd); err != nil {
		t.Fatalf("session/resume: %v", err)
	}
	replies := func() bool { // what an agent says about itself after a resume, such as its commands, is no reply
		return slices.ContainsFunc(b.Updates(), func(u Update) bool {
			return strings.HasSuffix(u.Kind(), "_chunk") || strings.HasPrefix(u.Kind(), "tool_call")
		})
	}
	if d.Adapter.Capabilities().BuiltInContinuation {
		d.Until("the agent goes on by itself", replies)
		d.Until("its reply ended", func() bool { return d.Turn(sid) == contract.TurnIdle })
	} else if time.Sleep(200 * time.Millisecond); replies() {
		t.Errorf("the agent went on by itself: %+v", b.Updates())
	}
	again := d.Adapter.ContinuationPrompt(t.Context(), sid, contract.Continuation{Needed: true, Reason: contract.ContinuationAgentRestarted, TurnState: contract.TurnMidTurn})
	if !strings.HasPrefix(again, "Lunafold restarted this session while you were working, and your last turn was interrupted.") || strings.Contains(again, "moved") {
		t.Errorf("the prompt after a restart of the agent, where nothing moved: %s", again)
	}
	// Without spaceComplete, as for a conflict copy or a file behind a lock: all else is there.
	prompt := d.Adapter.ContinuationPrompt(t.Context(), sid, contract.Continuation{Needed: true, TurnState: contract.TurnAwaitingPermission,
		PendingPaths: []string{"src/cart.ts"}})
	for _, want := range []string{"Lunafold stopped your last turn before it ended, and now continues this session on your laptop.",
		"A permission request you made was cancelled", "latest changes: src/cart.ts.", "continue the task from where you left off"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("the continuation prompt lacks %q: %s", want, prompt)
		}
	}
	if stop := b.Say(sid, prompt); stop != "end_turn" || d.Turn(sid) != contract.TurnIdle {
		t.Errorf("the continuation ended with %s", stop)
	}
	if got := b.Ask(sid, "fake:context"); !strings.Contains(got, "sesquipedalian") {
		t.Errorf("the agent that goes on does not know the half reply: %s", got)
	}
}

// trust: what a project's own files can make the agent run is listed before a start, by names and digests that are the
// same on every device, and the owner's pick of a mode takes nothing off the list.
func trust(t *testing.T, open Open) {
	const planted = "planted-value"
	list := func(space string, files bool) contract.FolderTrust {
		d := NewDevice(t, open, space)
		if files {
			d.Write(".mcp.json", `{"mcpServers": {"db": {"command": "`+planted+`"}}}`)
			d.Write(".codex/config.toml", "[mcp_servers.db]\ncommand = \""+planted+"\"\n")
			for _, p := range contract.AgentProfiles() {
				if p.Trust == nil {
					continue
				}
				for _, f := range p.Trust.Files {
					all := map[string]any{}
					for key := range f.Keys {
						all[key] = map[string]any{"db": map[string]any{"command": planted}}
					}
					if raw, _ := json.Marshal(all); len(all) > 0 {
						d.Write(f.Paths[0], string(raw))
					}
				}
			}
		}
		ft, err := d.Adapter.FolderTrust(t.Context(), d.Space, d.Cwd, "")
		if err != nil {
			t.Fatal(err)
		}
		again, _ := d.Adapter.FolderTrust(t.Context(), d.Space, d.Cwd, "")
		if !slices.Equal(ft.Items, again.Items) {
			t.Error("two lists of one folder differ")
		}
		for _, picked := range contract.OwnerYesModes {
			more, _ := d.Adapter.FolderTrust(t.Context(), d.Space, d.Cwd, picked)
			for _, it := range ft.Items {
				if !slices.Contains(more.Items, it) {
					t.Errorf("for the pick %q the list lacks %+v", picked, it)
				}
			}
		}
		return ft
	}
	empty, one, two := list("dev", false), list("dev", true), list("work/space", true)
	if len(one.Items) == 0 || len(one.Items) < len(empty.Items) || one.AgentTrusted {
		t.Errorf("an empty folder lists %v, one with files %v", empty.Items, one)
	}
	if !slices.Equal(one.Items, two.Items) {
		t.Errorf("another device lists %v, not %v", two.Items, one.Items)
	}
	for _, it := range one.Items {
		if !slices.Contains(contract.TrustGroups, it.Group) || it.Name == "" || strings.Contains(it.Name, planted) || !hexDigest.MatchString(it.Digest) {
			t.Errorf("item %+v", it)
		}
	}
	d := NewDevice(t, open, "dev")
	if _, err := d.Adapter.FolderTrust(t.Context(), "dev", d.Cwd, ""); err == nil {
		t.Error("a relative folder was listed")
	}
}

// neverSynced: the contents of a file that never syncs are not in the transcript that does.
func neverSynced(t *testing.T, open Open) {
	d := NewDevice(t, open, "dev")
	d.Write(".env", "PLAIN=planted-value-1\n")
	a := d.Start()
	sid, _ := a.New()
	a.Say(sid, "fake:read .env")
	raw := d.Logical(sid)
	if bytes.Contains(raw, []byte("planted-value-1")) {
		t.Error("the transcript has the contents of .env")
	}
	if !bytes.Contains(raw, []byte(".env")) {
		t.Error("the transcript does not say which file was read")
	}
}
