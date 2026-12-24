package claude

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// says makes Claude's list of live sessions say what the terminal does: busy, waiting or idle.
func (c *liveClaude) says(t *testing.T, r *hookRig, status string) {
	t.Helper()
	pid := strconv.FormatInt(c.pid(), 10)
	writeFile(t, filepath.Join(r.e.cfg, "sessions", pid+".json"),
		`{"pid":`+pid+`,"sessionId":"`+testSID+`","cwd":`+jsonString(r.e.space)+`,"entrypoint":"cli","status":"`+status+`"}`)
}

func (r *hookRig) transcriptGets(t *testing.T, line string) {
	t.Helper()
	f, err := os.OpenFile(r.transcript, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(line); err != nil {
		t.Fatal(err)
	}
}

// states are the session.state sent so far, with what only the terminal can answer behind a slash.
func (r *hookRig) states() []string {
	var out []string
	for _, s := range r.events.States() {
		name := string(s.State)
		if s.TerminalAsk != "" {
			name += "/" + string(s.TerminalAsk)
		}
		out = append(out, name)
	}
	return out
}

// waitStates waits for exactly these states, then a while longer for any that should not come.
func (r *hookRig) waitStates(t *testing.T, want ...string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !slices.Equal(r.states(), want); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("states %v, want %v", r.states(), want)
		}
	}
	time.Sleep(12 * r.h.pollEvery)
	if got := r.states(); !slices.Equal(got, want) {
		t.Fatalf("states %v, want %v and nothing more", got, want)
	}
}

func (r *hookRig) resolvedAsks() string {
	r.relay.mu.Lock()
	defer r.relay.mu.Unlock()
	return strings.Join(r.relay.resolved, ",")
}

// asks are the hooks of what only the terminal can answer, by the state they report (agents.md §4.1, D-367).
var asks = []struct {
	name, event string
	in          map[string]any
	ask         string
}{
	{"a question", "PermissionRequest", map[string]any{"tool_name": "AskUserQuestion", "tool_input": map[string]any{"questions": []any{}}}, "question"},
	{"a plan", "PermissionRequest", map[string]any{"tool_name": "ExitPlanMode", "tool_input": map[string]any{"plan": "1. fix it"}}, "plan"},
	{"a prompt no PermissionRequest reports", "Notification", map[string]any{"notification_type": "permission_prompt"}, "permission"},
	{"a form of an MCP server", "Notification", map[string]any{"notification_type": "elicitation_dialog"}, "question"},
	{"a page an MCP server asks for", "Notification", map[string]any{"notification_type": "elicitation_url_dialog"}, "question"},
}

// askRig is a terminal in the middle of a turn whose Claude called the tool toolu_ask.
func askRig(t *testing.T, tool map[string]any) *hookRig {
	t.Helper()
	r := newHookRig(t)
	r.call(t, "SessionStart", map[string]any{"source": "startup"})
	r.call(t, "UserPromptSubmit", map[string]any{"prompt": "go", "source": "user"})
	r.waitStates(t, "running")
	if tool["tool_name"] != nil {
		r.call(t, "PreToolUse", map[string]any{"tool_name": tool["tool_name"], "tool_input": tool["tool_input"], "tool_use_id": "toolu_ask"})
	}
	return r
}

// A question, a plan and what Claude asks without a PermissionRequest reach nobody but the terminal: the session waits
// and says for what, the hook returns at once without output so that the terminal shows its dialog, and nothing is
// relayed. The tool's result in the transcript ends it (agents.md §3.4).
func TestHookAsksOnlyTheTerminalCanAnswer(t *testing.T) {
	for _, c := range asks {
		t.Run(c.name, func(t *testing.T) {
			r := askRig(t, c.in)
			if out := stdout(r.call(t, c.event, c.in)); out != "" {
				t.Fatalf("output %q", out)
			}
			r.waitStates(t, "running", "awaiting_permission/"+c.ask)
			if n := len(r.relay.toolCall); n != 0 {
				t.Fatalf("%d relayed", n)
			}
			r.transcriptGets(t, toolResult(t, "u2", "toolu_ask", "answered", 5))
			r.waitStates(t, "running", "awaiting_permission/"+c.ask, "running")
			sts := r.events.States()
			if sts[0].TurnID == nil || sts[1].TurnID == nil || sts[2].TurnID == nil || *sts[1].TurnID != *sts[0].TurnID || *sts[2].TurnID != *sts[0].TurnID {
				t.Fatalf("states without the turn: %+v", sts)
			}
			if got := r.resolvedAsks(); got != "" {
				t.Fatalf("resolved %q: the relay never had it", got)
			}
		})
	}
}

// Only the result of the tool that asked ends a question: others can run beside it.
func TestHookQuestionOutlastsAnotherToolsResult(t *testing.T) {
	r := askRig(t, asks[0].in)
	r.call(t, "PermissionRequest", asks[0].in)
	r.waitStates(t, "running", "awaiting_permission/question")
	r.transcriptGets(t, toolResult(t, "u2", "toolu_other", "a file", 5))
	r.waitStates(t, "running", "awaiting_permission/question")
	r.transcriptGets(t, toolResult(t, "u3", "toolu_ask", "blue", 6))
	r.waitStates(t, "running", "awaiting_permission/question", "running")
}

// The forms and pages of MCP servers end with a notification of their own, which says nothing about a question of
// Claude's.
func TestHookElicitationEnds(t *testing.T) {
	for _, end := range []string{"elicitation_response", "elicitation_complete"} {
		t.Run(end, func(t *testing.T) {
			r := askRig(t, nil)
			r.call(t, "Notification", map[string]any{"notification_type": end})
			r.call(t, "Notification", map[string]any{"notification_type": "elicitation_dialog"})
			r.call(t, "Notification", map[string]any{"notification_type": end})
			r.waitStates(t, "running", "awaiting_permission/question", "running")
			r.call(t, "PermissionRequest", asks[0].in)
			r.call(t, "Notification", map[string]any{"notification_type": end})
			r.waitStates(t, "running", "awaiting_permission/question", "running", "awaiting_permission/question")
		})
	}
}

// Claude Code notifies about every prompt that waits six seconds, also about one its PermissionRequest hook reported.
func TestHookNotificationAddsNothingToAnOpenAsk(t *testing.T) {
	again := map[string]any{"notification_type": "permission_prompt"}
	t.Run("a question", func(t *testing.T) {
		r := askRig(t, asks[0].in)
		r.call(t, "PermissionRequest", asks[0].in)
		r.call(t, "Notification", again)
		r.waitStates(t, "running", "awaiting_permission/question")
	})
	t.Run("a relayed permission", func(t *testing.T) {
		bash := map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": "make"}}
		r := askRig(t, bash)
		done := make(chan string, 1)
		go func() { done <- stdout(r.call(t, "PermissionRequest", bash)) }()
		waitAsked(t, r.relay)
		r.call(t, "Notification", again)
		r.waitStates(t, "running", "awaiting_permission")
		r.call(t, "Stop", nil)
		if out := <-done; out != "" {
			t.Fatalf("reply %q", out)
		}
		r.waitStates(t, "running", "awaiting_permission", "idle")
	})
}

// That notification can come after the answer it is about: the owner allowed a long command just then. Claude's list of
// live sessions says that the terminal waits no more, so the session does not wait again while the command runs, and no
// phone rings for it. A terminal that does wait is believed.
func TestHookLateNotificationAsksNothing(t *testing.T) {
	bash := map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": "make test"}}
	late := map[string]any{"notification_type": "permission_prompt"}
	for status, want := range map[string]string{"busy": "running", "idle": "idle"} {
		t.Run(status, func(t *testing.T) {
			r := askRig(t, bash)
			c := startClaude(t, r)
			c.says(t, r, "busy")
			done := make(chan string, 1)
			go func() {
				done <- stdout(r.callFrom(t, WithHookCaller(t.Context(), HookCaller{PID: c.pid()}), "PermissionRequest", bash))
			}()
			waitAsked(t, r.relay)
			c.says(t, r, "waiting")
			r.waitStates(t, "running", "awaiting_permission")
			c.says(t, r, status) // allowed in the terminal
			<-done
			r.waitStates(t, "running", "awaiting_permission", want)
			c.hook(t, r, "Notification", late)
			r.waitStates(t, "running", "awaiting_permission", want)
		})
	}
	t.Run("waiting", func(t *testing.T) {
		r := askRig(t, nil)
		c := startClaude(t, r)
		c.says(t, r, "waiting")
		c.hook(t, r, "Notification", late)
		r.waitStates(t, "running", "awaiting_permission/permission")
	})
}

// orderRelay notes which states had gone out when a request was resolved.
type orderRelay struct {
	*recordingRelay
	states func() []string
	before []string
}

func (o *orderRelay) Resolve(sid, requestID, by string) error {
	o.before = o.states()
	return o.recordingRelay.Resolve(sid, requestID, by)
}

// A command allowed in the terminal can run for hours before its result is in the transcript. Claude's list of live
// sessions says at once that the terminal no longer waits, so the relayed request ends then, before the session goes on:
// the phone neither shows it nor rings for it while the command runs.
func TestHookPermissionAnsweredInTheTerminalEndsAtOnce(t *testing.T) {
	bash := map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": "make test"}}
	for status, want := range map[string]string{"busy": "running", "idle": "idle"} {
		t.Run(status, func(t *testing.T) {
			r := askRig(t, bash)
			order := &orderRelay{recordingRelay: r.relay, states: r.states}
			r.h.d.Permissions = order
			c := startClaude(t, r)
			c.says(t, r, "busy")
			done := make(chan string, 1)
			go func() {
				done <- stdout(r.callFrom(t, WithHookCaller(t.Context(), HookCaller{PID: c.pid()}), "PermissionRequest", bash))
			}()
			waitAsked(t, r.relay)
			r.waitStates(t, "running", "awaiting_permission") // busy: its dialog is not up yet
			c.says(t, r, "waiting")
			r.waitStates(t, "running", "awaiting_permission")
			c.says(t, r, status)
			select {
			case out := <-done:
				if out != "" {
					t.Fatalf("reply %q", out)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the relayed ask was not ended by the terminal's answer")
			}
			r.waitStates(t, "running", "awaiting_permission", want)
			if got := r.resolvedAsks(); got != "toolu_ask:terminal" || len(order.before) != 2 {
				t.Fatalf("resolved %q after the states %v", got, order.before)
			}
		})
	}
	// A Claude Code whose list says nothing: the result of the tool is the first sign.
	t.Run("its result", func(t *testing.T) {
		r := askRig(t, bash)
		done := make(chan string, 1)
		go func() { done <- stdout(r.call(t, "PermissionRequest", bash)) }()
		waitAsked(t, r.relay)
		r.waitStates(t, "running", "awaiting_permission")
		r.transcriptGets(t, toolResult(t, "u2", "toolu_ask", "ok", 5))
		r.waitStates(t, "running", "awaiting_permission", "running")
		if out, got := <-done, r.resolvedAsks(); out != "" || got != "toolu_ask:terminal" {
			t.Fatalf("reply %q, resolved %q", out, got)
		}
	})
}

// The end of the turn ends a question, and so does a claude that is gone; neither leaves the session waiting or running.
func TestHookQuestionEndsWithItsTerminal(t *testing.T) {
	t.Run("Esc", func(t *testing.T) {
		r := askRig(t, asks[0].in)
		r.call(t, "PermissionRequest", asks[0].in)
		r.waitStates(t, "running", "awaiting_permission/question")
		r.call(t, "Interrupt", map[string]any{"source": "user", "reason": "permission_denied"})
		r.transcriptGets(t, toolResult(t, "u2", "toolu_ask", "rejected", 5))
		r.waitStates(t, "running", "awaiting_permission/question", "idle")
	})
	t.Run("killed", func(t *testing.T) {
		r := askRig(t, asks[0].in)
		c := startClaude(t, r)
		c.hook(t, r, "PermissionRequest", asks[0].in)
		r.waitStates(t, "running", "awaiting_permission/question")
		c.exit()
		r.waitStates(t, "running", "awaiting_permission/question", "idle")
	})
	// A hook started by something else than claude: its end says nothing about the question.
	t.Run("another process", func(t *testing.T) {
		r := askRig(t, asks[0].in)
		c := startClaude(t, r)
		if err := os.Remove(filepath.Join(r.e.cfg, "sessions", strconv.FormatInt(c.pid(), 10)+".json")); err != nil {
			t.Fatal(err)
		}
		c.hook(t, r, "PermissionRequest", asks[0].in)
		c.exit()
		r.waitStates(t, "running", "awaiting_permission/question")
	})
}

// The terminal's answer can be noticed just as the turn ends: the turn's end has the last word.
func TestHookLateAnswerSaysNothing(t *testing.T) {
	r := askRig(t, asks[0].in)
	r.call(t, "PermissionRequest", asks[0].in)
	r.waitStates(t, "running", "awaiting_permission/question")
	r.h.mu.Lock()
	ask := r.h.sessions[testSID].ask
	r.h.mu.Unlock()
	r.call(t, "Interrupt", map[string]any{"source": "user", "reason": "permission_denied"})
	r.h.answered(testSID, ask, contract.HolderRunning)
	r.waitStates(t, "running", "awaiting_permission/question", "idle")
}

// A question outlives a short loss of the network, which suspends the lease; without the lease nothing is sent.
func TestHookQuestionAndTheLease(t *testing.T) {
	r := askRig(t, asks[1].in)
	r.call(t, "PermissionRequest", asks[1].in)
	r.waitStates(t, "running", "awaiting_permission/plan")
	r.oracle.Fence(testSID)
	r.oracle.Resume(testSID)
	r.transcriptGets(t, toolResult(t, "u2", "toolu_ask", "approved", 5))
	r.waitStates(t, "running", "awaiting_permission/plan", "running")

	r.oracle.Lose(testSID)
	r.call(t, "PermissionRequest", asks[1].in)
	r.call(t, "Notification", map[string]any{"notification_type": "permission_prompt"})
	r.waitStates(t, "running", "awaiting_permission/plan", "running")
}

// heldBack is an event sink like the daemon's own: while the lease is suspended a state waits, and goes out once the
// router has confirmed the lease (modes.md §5.5).
type heldBack struct {
	*fakes.Events
	oracle *fakes.Leases
}

func (e heldBack) State(ctx context.Context, msg contract.SessionStateMsg) error {
	for {
		if _, held := e.oracle.Held(msg.SessionID); held {
			return e.Events.State(ctx, msg)
		}
		if _, ended := e.oracle.LastHolder(msg.SessionID); ended {
			return contract.NewError(contract.CodeNotLeaseHolder, "lease lost while suspended")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Millisecond):
		}
	}
}

// The connection goes for a moment (a hub that restarts does that too) while the terminal asks or takes the answer. The
// router hears of both once it is back: untold, a question would ring for nobody, and an answered one after its answer.
func TestHookAsksWhileTheConnectionIsGone(t *testing.T) {
	for _, c := range asks {
		t.Run(c.name, func(t *testing.T) {
			rig := func() (*hookRig, *liveClaude) {
				r := askRig(t, c.in)
				r.h.d.Events = heldBack{r.events, r.oracle}
				claude := startClaude(t, r)
				claude.says(t, r, "waiting")
				return r, claude
			}
			t.Run("answered meanwhile", func(t *testing.T) {
				r, claude := rig()
				claude.hook(t, r, c.event, c.in)
				r.waitStates(t, "running", "awaiting_permission/"+c.ask)
				r.oracle.Fence(testSID)
				claude.says(t, r, "busy")
				r.waitStates(t, "running", "awaiting_permission/"+c.ask)
				r.oracle.Resume(testSID)
				r.waitStates(t, "running", "awaiting_permission/"+c.ask, "running")
			})
			t.Run("asked meanwhile", func(t *testing.T) {
				r, claude := rig()
				r.oracle.Fence(testSID)
				claude.hook(t, r, c.event, c.in)
				r.waitStates(t, "running")
				r.oracle.Resume(testSID)
				r.waitStates(t, "running", "awaiting_permission/"+c.ask)
				claude.says(t, r, "busy")
				r.waitStates(t, "running", "awaiting_permission/"+c.ask, "running")
			})
			t.Run("the lease ended", func(t *testing.T) {
				r, claude := rig()
				r.oracle.Fence(testSID)
				claude.hook(t, r, c.event, c.in)
				claude.says(t, r, "busy")
				r.oracle.Lose(testSID)
				r.waitStates(t, "running")
				claude.hook(t, r, c.event, c.in)
				r.waitStates(t, "running")
			})
		})
	}
}

// A prompt that was typed without a connection begins a turn that nobody here knows. It can end while the connection is
// gone once more: the session is idle then, and does not wait, or ring, for a question that is over.
func TestHookTurnNobodySawEndsWithoutAConnection(t *testing.T) {
	r := newHookRig(t)
	r.h.d.Events = heldBack{r.events, r.oracle}
	r.call(t, "SessionStart", map[string]any{"source": "startup"})
	r.req.Err = contract.NewError(contract.CodeUnavailable, "offline")
	r.call(t, "UserPromptSubmit", map[string]any{"prompt": "go", "source": "user"})
	r.req.Err = nil
	r.call(t, "PermissionRequest", asks[0].in)
	r.waitStates(t, "awaiting_permission/question")
	r.oracle.Fence(testSID)
	r.call(t, "Interrupt", map[string]any{"source": "user"})
	r.waitStates(t, "awaiting_permission/question")
	r.oracle.Resume(testSID)
	r.waitStates(t, "awaiting_permission/question", "idle")
}

// A daemon that is stopped without a connection does not wait for one: what the terminal said last is dropped.
func TestHookCloseWithoutAConnection(t *testing.T) {
	r := askRig(t, asks[1].in)
	r.h.d.Events = heldBack{r.events, r.oracle}
	r.h.closeMax = 50 * time.Millisecond
	r.oracle.Fence(testSID)
	r.call(t, "PermissionRequest", asks[1].in)
	done := make(chan struct{})
	go func() {
		_ = r.h.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close waits for the connection")
	}
	r.waitStates(t, "running")
}

// A permission that waits for the phone is denied when the connection goes (modes.md §5.5, CR-30), and Claude goes on
// without the tool: the router hears that the session runs, as soon as it can. With a lease that ended nothing is sent.
func TestHookPermissionDeniedWithoutAConnection(t *testing.T) {
	bash := map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": "make"}}
	for name, c := range map[string]struct {
		then func(r *hookRig)
		want []string
	}{
		"back again": {func(r *hookRig) { r.oracle.Resume(testSID) }, []string{"running", "awaiting_permission", "running"}},
		"lost":       {func(r *hookRig) { r.oracle.Lose(testSID) }, []string{"running", "awaiting_permission"}},
	} {
		t.Run(name, func(t *testing.T) {
			r := askRig(t, bash)
			r.h.d.Events = heldBack{r.events, r.oracle}
			done := make(chan string, 1)
			go func() { done <- stdout(r.call(t, "PermissionRequest", bash)) }()
			waitAsked(t, r.relay)
			r.waitStates(t, "running", "awaiting_permission")
			r.oracle.Fence(testSID)
			if out := <-done; out != deniedInLunafold {
				t.Fatalf("reply %q", out)
			}
			r.waitStates(t, "running", "awaiting_permission")
			c.then(r)
			r.waitStates(t, c.want...)
		})
	}
}

// A plain terminal's reply goes on by itself after a sleep, which gave its lease back. The lease of its next tool brings
// it back to the router: the session runs, and the end of the reply is taken, so that a long one rings.
func TestHookReplyGoesOnAfterASleep(t *testing.T) {
	r := askRig(t, nil)
	r.oracle.Release(testSID)
	r.events.SetEpoch(testSID, 2) // the router takes nothing of the lease before
	r.req.Grant.Epoch = 2
	r.call(t, "PreToolUse", map[string]any{"tool_name": "Read", "tool_use_id": "toolu_2", "tool_input": map[string]any{"file_path": "/x"}})
	r.waitStates(t, "running", "running")
	r.call(t, "Stop", nil)
	r.waitStates(t, "running", "running", "idle")
	stored := r.events.Stored(testSID)
	if len(stored) != 2 || stored[1].Type != contract.EventTurnEnded || stored[1].Epoch != 2 {
		t.Fatalf("events %+v", stored)
	}
	sts := r.events.States()
	if sts[1].Epoch != 2 || sts[1].TurnID == nil || *sts[1].TurnID != *sts[0].TurnID {
		t.Fatalf("states %+v", sts)
	}
	// Between two replies a tool's lease says nothing about a turn.
	r.oracle.Release(testSID)
	r.events.SetEpoch(testSID, 3)
	r.req.Grant.Epoch = 3
	r.call(t, "PreToolUse", map[string]any{"tool_name": "Read", "tool_use_id": "toolu_3", "tool_input": map[string]any{"file_path": "/x"}})
	r.waitStates(t, "running", "running", "idle")
}

// A prompt that a schedule or a loop sent says so: such a reply rings as finished for nobody (push.md §1).
func TestHookScheduledPrompts(t *testing.T) {
	r := newHookRig(t)
	r.call(t, "SessionStart", map[string]any{"source": "startup"})
	for _, src := range promptSources {
		r.call(t, "UserPromptSubmit", map[string]any{"prompt": "go", "source": src})
		r.call(t, "Stop", nil)
	}
	_ = r.h.Close()
	var got []string
	for _, ev := range r.events.Stored(testSID) {
		var start contract.TurnStartedData
		if ev.Type == contract.EventTurnStarted && json.Unmarshal(ev.Data, &start) == nil {
			got = append(got, promptSources[len(got)]+":"+strconv.FormatBool(start.Scheduled))
		}
	}
	want := []string{"user:false", "sdk:false", "system:true", "loop_wakeup:true", "schedule_wakeup:true", "poll_event:true"}
	if !slices.Equal(got, want) {
		t.Fatalf("scheduled %v, want %v", got, want)
	}
}

// StopFailure names the type of its error (agents.md §4.1): the words, here chosen to mislead, decide only for a type
// this version does not know.
func TestTurnErrorFollowsTheType(t *testing.T) {
	const auth, busy, internal = contract.CodeAgentAuthFailed, contract.CodeUnavailable, contract.CodeInternal
	for typ, want := range map[string]contract.ErrorCode{
		"authentication_failed": auth, "oauth_org_not_allowed": auth, "account_on_hold": auth, "cloud_credential_error": auth,
		"rate_limit": busy, "server_error": busy,
		"billing_error": internal, "invalid_request": internal, "model_not_found": internal, "max_output_tokens": internal, "unknown": internal,
	} {
		body := turnError(json.RawMessage(`"`+typ+`"`), json.RawMessage(`"401 or 500, billing or auth"`))
		if body.Code != want || body.Retryable != (want == busy) {
			t.Errorf("%s: %s, retryable %v, want %s", typ, body.Code, body.Retryable, want)
		}
		if body.Message != typ+": 401 or 500, billing or auth" {
			t.Errorf("%s: message %q", typ, body.Message)
		}
	}
	for words, want := range map[string]contract.ErrorCode{
		`"error 401 from the gateway"`:                       auth,
		`{"type":"overloaded_error","message":"Overloaded"}`: busy,
		`"billing"`:         internal,
		`"something else"`:  internal,
		`null`:              internal,
		`"quota_exhausted"`: internal,
	} {
		if body := turnError(json.RawMessage(words), nil); body.Code != want {
			t.Errorf("%s: %s, want %s", words, body.Code, want)
		}
	}
}

// The terminals with a session of a space open: not a session of another folder, one that an SDK runs, or one whose
// process is gone.
func TestTerminalsOfTheSpaces(t *testing.T) {
	r := newHookRig(t)
	live := func(cwd, entrypoint string) int64 {
		c := startClaude(t, r)
		pid := strconv.FormatInt(c.pid(), 10)
		writeFile(t, filepath.Join(r.e.cfg, "sessions", pid+".json"),
			`{"pid":`+pid+`,"sessionId":"`+testSID+`","cwd":`+jsonString(cwd)+`,"entrypoint":"`+entrypoint+`"}`)
		return c.pid()
	}
	want := []int64{live(r.e.space, "cli"), live(filepath.Join(r.e.space, "sub"), "cli")}
	live(r.e.home, "cli")
	live(r.e.space, "sdk-ts")
	gone := startClaude(t, r)
	gone.exit()
	got := r.e.a.Terminals([]contract.LocalSpace{{SpaceID: "spc_a", Path: r.e.space}})
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("terminals %v, want %v", got, want)
	}
}
