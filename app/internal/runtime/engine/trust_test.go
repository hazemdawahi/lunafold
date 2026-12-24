package engine

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/testrouter"
)

// Folder trust (agents.md §3.9, D-344 to D-346, D-348): the device decides on its own disk whether the folder's own
// commands may start, for a new session and for a prompt to an idle one; a reply that moves never waits and shows one
// line when something new runs.

func trustItem(g contract.TrustGroup, name, value string) contract.TrustItem {
	return contract.TrustItem{Group: g, Name: name, Digest: contract.TrustDigest(g, "proj", name, value)}
}

var (
	hookPre   = trustItem(contract.TrustHooks, "PreToolUse", "./check.sh")
	hookPost  = trustItem(contract.TrustHooks, "PostToolUse", "npm run lint")
	serverGit = trustItem(contract.TrustMCP, "github", "npx gh")
	ruleTest  = trustItem(contract.TrustApprovals, "Bash", "Bash(npm test)")
)

// grantOf is a router's record of the folder that holds items.
func grantOf(items ...contract.TrustItem) *contract.TrustGrant {
	g := &contract.TrustGrant{Items: []string{}, Known: true}
	for _, it := range items {
		g.Items = append(g.Items, it.Digest)
	}
	return g
}

func listing(items ...contract.TrustItem) contract.FolderTrust {
	return contract.NewFolderTrust(items, false)
}

func trusting(h *harness, ft contract.FolderTrust) { h.adapter.SetFolderTrust(ft) }

func onMachine(d *Deps) { d.Role = contract.DeviceMachine }

// created waits for the first create's registration and its first prompt's end, and returns the registration.
func (h *harness) created() contract.SessionRegistration {
	h.t.Helper()
	h.waitFor("session.register", func([]contract.Message) bool { return len(h.registrations()) > 0 })
	reg := h.registrations()[0].Session
	h.waitEvent(reg.SessionID, contract.EventTurnEnded, nil)
	return reg
}

func (h *harness) createWith(requestID string, grant *contract.TrustGrant) *contract.SessionCreateMsg {
	m := h.createMsg(requestID, "", "hello")
	m.Trust = grant
	return m
}

func detailsOf(t *testing.T, f *contract.SessionCreateFailedMsg) contract.FolderTrust {
	t.Helper()
	raw, err := json.Marshal(f.Error.Details)
	if err != nil {
		t.Fatal(err)
	}
	var ft contract.FolderTrust
	if err := json.Unmarshal(raw, &ft); err != nil {
		t.Fatalf("details %s: %v", raw, err)
	}
	return ft
}

// A folder whose commands nobody trusted waits: trust_required names what it lists, and no agent starts.
func TestSessionCreateInAnUntrustedFolderStartsNothing(t *testing.T) {
	for _, role := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		t.Run(string(role), func(t *testing.T) {
			h := newHarness(t, func(d *Deps) { d.Role = role })
			trusting(h, listing(hookPre, serverGit))
			h.mustAck(h.createWith("req_t1", nil))
			h.waitFor("the refusal", func([]contract.Message) bool { return len(h.createFailures()) == 1 })
			f := h.createFailures()[0]
			if f.Error.Code != contract.CodeTrustRequired || f.Error.Retryable {
				t.Fatalf("failure %+v", f.Error)
			}
			if got := detailsOf(t, f); got.AgentTrusted || len(got.Items) != 2 || got.Items[0] != hookPre || got.Items[1] != serverGit {
				t.Fatalf("details %+v", got)
			}
			if h.spawns() != 0 || len(h.registrations()) != 0 {
				t.Fatal("an agent started in an untrusted folder")
			}
			// The refusal goes out first and the lease comes back right after it, without a message.
			for deadline := time.Now().Add(waitMax); ; time.Sleep(time.Millisecond) {
				if _, held := h.leases.Held("req_t1"); !held {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("the lease of a refused create is still held")
				}
			}
			if rec, _ := h.e.loadCreate("req_t1"); rec != nil {
				t.Fatal("a refused create was recorded, so the request cannot start after the tap")
			}
			// A record that does not cover every item is no trust either; one that does starts the session.
			h.mustAck(h.createWith("req_t2", grantOf(hookPre)))
			h.waitFor("the second refusal", func([]contract.Message) bool { return len(h.createFailures()) == 2 })
			again := h.createWith("req_t1", grantOf(hookPre, serverGit))
			again.Lease = h.lease("req_t1", 2, contract.RunnerACP) // the router grants the request again after the tap
			h.mustAck(again)
			reg := h.created()
			if reg.Trust == nil || len(reg.Trust.Items) != 2 || reg.Trust.AgentTrusted {
				t.Fatalf("the registration reports %+v", reg.Trust)
			}
		})
	}
}

// Claude's own trust counts on a laptop, whatever the record says: the owner's terminal runs the same files there. On a
// machine the synced trust counts only while the router holds no record of the folder (D-345); records of other folders
// change nothing.
func TestSessionCreateWhereClaudeTrustsTheFolder(t *testing.T) {
	t.Run("laptop", func(t *testing.T) {
		h := newHarness(t)
		trusting(h, contract.NewFolderTrust([]contract.TrustItem{hookPre, hookPost}, true))
		h.mustAck(h.createWith("req_c1", grantOf(hookPre)))
		if reg := h.created(); reg.Trust == nil || !reg.Trust.AgentTrusted || len(reg.Trust.Items) != 2 {
			t.Fatalf("the registration reports %+v", reg.Trust)
		}
	})
	t.Run("machine", func(t *testing.T) {
		h := newHarness(t, onMachine)
		trusting(h, contract.NewFolderTrust([]contract.TrustItem{hookPre, hookPost}, true))
		for i, grant := range []*contract.TrustGrant{grantOf(hookPre), grantOf()} { // also a record of a folder that listed nothing
			h.mustAck(h.createWith([]string{"req_c2", "req_c3"}[i], grant))
			h.waitFor("the refusal", func([]contract.Message) bool { return len(h.createFailures()) == i+1 })
			if f := h.createFailures()[i]; f.Error.Code != contract.CodeTrustRequired || !detailsOf(t, f).AgentTrusted {
				t.Fatalf("failure %+v", f.Error)
			}
		}
		elsewhere := grantOf(serverGit)
		elsewhere.Known = false
		h.mustAck(h.createWith("req_c4", elsewhere))
		h.created()
		if h.spawns() != 1 {
			t.Fatalf("%d agents", h.spawns())
		}
	})
}

// A folder that lists nothing starts with no trust and says so: the router's record then shows a later first hook as new.
func TestSessionCreateInAFolderThatListsNothing(t *testing.T) {
	h := newHarness(t, onMachine)
	h.mustAck(h.createWith("req_n1", nil))
	if reg := h.created(); reg.Trust == nil || reg.Trust.Items == nil || len(reg.Trust.Items) != 0 {
		t.Fatalf("the registration reports %+v", reg.Trust)
	}
}

// D-348: a grant that continues no reply starts a new agent on the files as they are now, so an untrusted command waits
// for the owner there too: no agent starts, the router gets the list, and the lease goes back.
func TestPromptToAnIdleSessionWaitsForTrust(t *testing.T) {
	for _, role := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		t.Run(string(role), func(t *testing.T) {
			h := newHarness(t, func(d *Deps) { d.Role = role })
			trusting(h, listing(hookPre, hookPost))
			h.grant(sidA, 7, func(m *contract.LeaseGrantedMsg) { m.Trust = grantOf(hookPre) })
			h.waitRelease(sidA)
			asked := testrouter.OfType[*contract.SessionTrustNeededMsg](h.r)
			if len(asked) != 1 || asked[0].SessionID != sidA || asked[0].Epoch != 7 || len(asked[0].Trust.Items) != 2 {
				t.Fatalf("session.trust_needed %+v", asked)
			}
			if rel := h.releases(sidA)[0]; rel.Continuation.Needed {
				t.Fatalf("release %+v", rel.Continuation)
			}
			if h.spawns() != 0 || len(h.events(sidA)) != 0 {
				t.Fatalf("%d agents, events %v", h.spawns(), h.events(sidA))
			}
			// After the tap the grant covers the list, and the session runs.
			h.ready(sidA, 8, func(m *contract.LeaseGrantedMsg) { m.Trust = grantOf(hookPre, hookPost) })
		})
	}
}

// comesLater makes the folder list one item more from the second look on, for a file that arrives while the agent starts.
func comesLater(h *harness, first, more contract.TrustItem) *atomic.Int32 {
	var looks atomic.Int32
	h.adapter.FolderTrustFunc = func(context.Context, string) (contract.FolderTrust, error) {
		if looks.Add(1) == 1 {
			return listing(first), nil
		}
		return listing(first, more), nil
	}
	return &looks
}

// A file that comes between the look and the start is loaded by the agent unseen. The agent ends before its first prompt, the
// owner is asked, and after the tap the same request makes its session.
func TestAFileThatComesWhileANewSessionStarts(t *testing.T) {
	h := newHarness(t, onMachine)
	comesLater(h, hookPre, serverGit)
	h.mustAck(h.createWith("req_l1", grantOf(hookPre)))
	h.waitFor("the refusal", func([]contract.Message) bool { return len(h.createFailures()) == 1 })
	if f := h.createFailures()[0]; f.Error.Code != contract.CodeTrustRequired || len(detailsOf(t, f).Items) != 2 {
		t.Fatalf("failure %+v", f.Error)
	}
	if len(h.registrations()) != 0 || h.spawns() != 1 {
		t.Fatalf("%d registrations, %d agents", len(h.registrations()), h.spawns())
	}
	h.waitFor("the end of the first attempt", func([]contract.Message) bool { return !h.e.creatingNow("req_l1") })
	again := h.createWith("req_l1", grantOf(hookPre, serverGit))
	again.Lease = h.lease("req_l1", 2, contract.RunnerACP)
	h.mustAck(again)
	if reg := h.created(); reg.Trust == nil || len(reg.Trust.Items) != 2 {
		t.Fatalf("the registration reports %+v", reg.Trust)
	}
}

func TestAFileThatComesWhileAnIdleSessionResumes(t *testing.T) {
	h := newHarness(t, onMachine)
	looks := comesLater(h, hookPre, serverGit)
	h.grant(sidA, 7, func(m *contract.LeaseGrantedMsg) { m.Trust = grantOf(hookPre) })
	h.waitRelease(sidA)
	asked := testrouter.OfType[*contract.SessionTrustNeededMsg](h.r)
	if len(asked) != 1 || len(asked[0].Trust.Items) != 2 || h.spawns() != 1 || looks.Load() != 2 {
		t.Fatalf("session.trust_needed %+v, %d agents, %d looks", asked, h.spawns(), looks.Load())
	}
	h.ready(sidA, 8, func(m *contract.LeaseGrantedMsg) { m.Trust = grantOf(hookPre, serverGit) })
}

// The agent that loaded such a file may not end by itself: it is killed, and a session goes back only when it is gone (D-402).
func TestAnAgentWithAnUntrustedFileThatDoesNotStop(t *testing.T) {
	t.Run("a new session", func(t *testing.T) {
		h := newHarness(t, onMachine)
		slowStopper(h, -1, false)
		comesLater(h, hookPre, serverGit)
		h.mustAck(h.createWith("req_l2", grantOf(hookPre)))
		h.waitFor("the refusal", func([]contract.Message) bool { return len(h.createFailures()) == 1 })
		h.advanceUntil("SIGKILL", time.Second, time.Minute, func() bool { return killed(h.proc(0)) })
	})
	t.Run("an idle session", func(t *testing.T) {
		h := newHarness(t, onMachine)
		slowStopper(h, -1, false)
		early := h.earlyReleases()
		comesLater(h, hookPre, serverGit)
		h.grant(sidA, 7, func(m *contract.LeaseGrantedMsg) { m.Trust = grantOf(hookPre) })
		h.advanceUntil("the release", time.Second, time.Minute, func() bool { return len(testrouter.OfType[*contract.LeaseReleaseMsg](h.r)) == 1 })
		if early.Load() != 0 || h.spawns() != 1 {
			t.Fatalf("%d releases while the agent ran, %d agents", early.Load(), h.spawns())
		}
	})
}

// A router older than session.trust_needed acks it unread and would grant a merely released session again at once: the
// holder stops the session there with an error.
func TestTrustNeededWithAnOlderRouterStopsTheSession(t *testing.T) {
	h := newHarness(t)
	h.on(contract.TypeSessionTrustNeeded, func(contract.Message) (any, error) { return nil, nil })
	trusting(h, listing(hookPre))
	h.grant(sidA, 2)
	h.waitEvent(sidA, contract.EventSessionError, func(d contract.EventData) bool {
		b := d.(*contract.SessionErrorData).Error
		return b.Code == contract.CodeInternal && b.Details["cause"] == string(contract.CodeTrustRequired)
	})
	h.waitRelease(sidA)
	if h.spawns() != 0 {
		t.Fatal("an agent started")
	}
}

// A connection that drops before the router has the list is no answer of the router: the release alone goes out, and the
// next grant lists the folder again.
func TestTrustNeededThatTheRouterNeverGotOnlyReleases(t *testing.T) {
	h := newHarness(t)
	h.on(contract.TypeSessionTrustNeeded, func(contract.Message) (any, error) {
		return nil, contract.NewError(contract.CodeUnavailable, "router not connected")
	})
	trusting(h, listing(hookPre))
	h.grant(sidA, 2)
	h.waitRelease(sidA)
	if h.spawns() != 0 || len(h.events(sidA)) != 0 {
		t.Fatalf("%d agents, events %v", h.spawns(), h.events(sidA))
	}
}

func trustNotices(h *harness, sid string) []string {
	var out []string
	for _, ev := range h.events(sid) {
		if !strings.HasPrefix(ev.EventKey, "notice:trust:") {
			continue
		}
		var d struct {
			Update struct {
				SessionUpdate, Severity, Title, Description string
			} `json:"update"`
		}
		if json.Unmarshal(ev.Data, &d) == nil && d.Update.SessionUpdate == "notice" && d.Update.Title == contract.TrustNoticeTitle {
			out = append(out, ev.EventKey+" "+d.Update.Severity+" "+d.Update.Description)
		}
	}
	return out
}

var cutReply = withContinuation(contract.Continuation{Needed: true, Reason: contract.ContinuationSleep, TurnState: contract.TurnMidTurn})

// A reply that moves never waits: it goes on, and one quiet line names what nobody trusted there. The line's key is the
// news itself, so another lease with the same news repeats the event and the router keeps one.
func TestMovedReplyRunsAndNamesWhatIsNew(t *testing.T) {
	h := newHarness(t, onMachine)
	trusting(h, contract.NewFolderTrust([]contract.TrustItem{hookPre, hookPost}, true))
	h.grant(sidA, 3, cutReply, func(m *contract.LeaseGrantedMsg) { m.Trust = grantOf(hookPre) })
	h.waitFor("the notice", func([]contract.Message) bool { return len(trustNotices(h, sidA)) > 0 })
	want := "notice:trust:" + contract.SHA256Hex([]byte(hookPost.Digest))[:16] + " info 1 hook (PostToolUse)."
	if got := trustNotices(h, sidA); len(got) != 1 || got[0] != want {
		t.Fatalf("notices %q, want %q", got, want)
	}
	if len(h.releases(sidA)) != 0 || len(testrouter.OfType[*contract.SessionTrustNeededMsg](h.r)) != 0 {
		t.Fatal("the reply waits for trust")
	}
}

func TestMovedReplyShowsNoLineWhenNothingNewRuns(t *testing.T) {
	for _, tc := range []struct {
		name  string
		role  contract.DeviceKind
		ft    contract.FolderTrust
		grant *contract.TrustGrant
	}{
		{"covered", contract.DeviceMachine, listing(hookPre), grantOf(hookPre, hookPost)},
		{"removed only", contract.DeviceLaptop, listing(), grantOf(hookPre)},
		{"Claude trusts it on the laptop", contract.DeviceLaptop, contract.NewFolderTrust([]contract.TrustItem{hookPost}, true), grantOf(hookPre)},
		{"Claude trusts it and no record", contract.DeviceMachine, contract.NewFolderTrust([]contract.TrustItem{hookPost}, true), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, func(d *Deps) { d.Role = tc.role })
			read := make(chan struct{}, 4)
			h.adapter.FolderTrustFunc = func(context.Context, string) (contract.FolderTrust, error) {
				read <- struct{}{}
				return tc.ft, nil
			}
			h.grant(sidA, 2, cutReply, func(m *contract.LeaseGrantedMsg) { m.Trust = tc.grant })
			<-read
			settle()
			if got := trustNotices(h, sidA); len(got) != 0 {
				t.Fatalf("notices %q", got)
			}
		})
	}
}

// "Yes, and don't ask again" makes the agent write an allow rule into the folder's settings. It is the owner's own: this
// device remembers it, also across a restart, and the next session there does not ask about it.
func TestTheOwnersOwnAllowRuleAsksNothing(t *testing.T) {
	h := newHarness(t, onMachine)
	var written atomic.Bool
	h.adapter.FolderTrustFunc = func(context.Context, string) (contract.FolderTrust, error) {
		if written.Load() {
			return listing(hookPre, ruleTest), nil
		}
		return listing(hookPre), nil
	}
	answers := askingAgent(h, "execute", map[string]string{"allow-once": "allow_once", allowWithUpdates: "allow_always", "reject": "reject_once"})
	h.ready(sidA, 2, func(m *contract.LeaseGrantedMsg) { m.Trust = grantOf(hookPre) })
	h.mustPrompt(sidA, 2, "prm_1", "run the tests")
	h.waitEvent(sidA, contract.EventPermissionRequested, nil)
	req := lastOf[*contract.PermissionRequestedData](t, h, sidA, contract.EventPermissionRequested)
	h.mustAck(&contract.SessionPermissionResponseMsg{SessionID: sidA, Epoch: 2, RequestID: req.RequestID,
		Outcome: contract.AcpRequestPermissionOutcome(`{"outcome":"selected","optionId":"` + allowWithUpdates + `"}`)})
	h.waitFor("the answer", func([]contract.Message) bool { return slices.Equal(answers(), []string{allowWithUpdates}) })
	written.Store(true)
	h.advanceUntil("the rule remembered", 100*time.Millisecond, 10*time.Second, func() bool {
		h.e.mu.Lock()
		defer h.e.mu.Unlock()
		return slices.Equal(h.e.ownRules, []string{ruleTest.Digest})
	})
	for _, e := range []*Engine{h.e, {d: Deps{StateDir: h.state, Role: contract.DeviceMachine}, log: h.e.log}} {
		if !e.trustStarts(listing(hookPre, ruleTest), grantOf(hookPre)) {
			t.Fatal("the next session asks about the owner's own rule")
		}
		if e.trustStarts(listing(hookPre, trustItem(contract.TrustApprovals, "Bash", "Bash(curl *)")), grantOf(hookPre)) {
			t.Fatal("a rule that no answer wrote counts")
		}
	}
}

// D-345: a laptop sends the list of each folder its agent trusts with the newest registration of a session there, and
// again when it changed, so the router's record follows the owner's own edits. A machine sends none.
func TestALaptopReportsTheListsOfFoldersItsAgentTrusts(t *testing.T) {
	reg := func(sid, cwd string, at int64) contract.SessionRegistration {
		return contract.SessionRegistration{SessionID: sid, Agent: "claude", SpaceID: spaceID, Cwd: cwd, UpdatedAt: at, Kind: contract.RunnerTUI, StateSync: contract.StateSyncFull}
	}
	for _, role := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		h := newHarness(t, func(d *Deps) { d.Role = role })
		var items atomic.Pointer[[]contract.TrustItem]
		items.Store(&[]contract.TrustItem{hookPre})
		h.adapter.FolderTrustFunc = func(_ context.Context, cwd string) (contract.FolderTrust, error) {
			return contract.NewFolderTrust(*items.Load(), strings.HasSuffix(cwd, "trusted")), nil
		}
		h.agent.Regs = []contract.SessionRegistration{reg("s-old", "trusted", 1), reg("s-new", "trusted", 2), reg("s-other", "other", 3)}
		lists := func() map[string][]int {
			out := map[string][]int{}
			for _, m := range h.registrations() {
				if m.Session.Trust != nil {
					out[m.Session.SessionID] = append(out[m.Session.SessionID], len(m.Session.Trust.Items))
				}
			}
			return out
		}
		h.e.kickRegistrations()
		if role == contract.DeviceMachine {
			h.waitFor("the registrations", func([]contract.Message) bool { return len(h.registrations()) == 3 })
			settle()
			if got := lists(); len(got) != 0 {
				t.Fatalf("a machine reports %v", got)
			}
			continue
		}
		h.waitFor("the list", func([]contract.Message) bool { return len(lists()) > 0 })
		items.Store(&[]contract.TrustItem{hookPre, hookPost})
		h.advanceUntil("the changed list", 5*time.Second, 5*time.Minute, func() bool { return len(lists()["s-new"]) == 2 })
		if got := lists(); len(got) != 1 || !slices.Equal(got["s-new"], []int{1, 2}) {
			t.Fatalf("lists %v, want the newest session's: 1 item, then 2", got)
		}
	}
}

// A folder outside its space starts nothing, whoever names it.
func TestAFolderOutsideTheSpaceIsRefused(t *testing.T) {
	h := newHarness(t)
	for i, cwd := range []string{"../outside", "/etc", "a/../../b"} {
		m := h.createMsg([]string{"req_o1", "req_o2", "req_o3"}[i], "", "hello")
		m.Cwd = cwd
		h.mustAck(m)
	}
	h.waitFor("the refusals", func([]contract.Message) bool { return len(h.createFailures()) == 3 })
	h.grant(sidA, 2, func(m *contract.LeaseGrantedMsg) { m.Session.Cwd = "../outside" })
	h.waitRelease(sidA)
	if h.spawns() != 0 {
		t.Fatal("an agent started outside the space")
	}
}

// askingAgent makes the agents of h ask one permission question of the tool kind on every prompt, with options (id to
// kind), and end the turn once it is answered; answers lists the option ids the agents got.
func askingAgent(h *harness, kind string, options map[string]string) (answers func() []string) {
	var list []map[string]any
	for id, k := range options {
		list = append(list, map[string]any{"optionId": id, "name": id, "kind": k})
	}
	return questionAgent(h, map[string]any{"toolCallId": "tc_1", "title": "npm test", "kind": kind, "status": "pending"}, list, nil)
}
