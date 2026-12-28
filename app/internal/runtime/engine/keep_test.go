package engine

import (
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// keptList is a list of kept folders that also knows a session that worked in one.
type keptList struct {
	fakes.Kept
	worked string
}

func (k *keptList) Private(sid string, _ []contract.KeptWork) bool { return sid == k.worked }

// keep-here.md §2: the lease of a private session goes back, and names no path and no text of it.
func TestTheReleaseOfAPrivateSession(t *testing.T) {
	for _, c := range []struct {
		name string
		kept string // the folder that is kept while the session runs in proj
		sid  string // the session that worked in a kept folder
		says bool
	}{
		{name: "its folder is kept", kept: "proj"},
		{name: "it worked in a kept folder", kept: "other", sid: sidA},
		{name: "another folder is kept", kept: "other", sid: sidB, says: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			kept := &keptList{worked: c.sid}
			h := newHarness(t, func(d *Deps) {
				spaces := d.Spaces
				d.Spaces = func() []contract.LocalSpace {
					l := spaces()
					l[0].Kept = kept
					return l
				}
			})
			h.grant(sidA, 3, withContinuation(contract.Continuation{Needed: true, Reason: contract.ContinuationOwner, TurnState: contract.TurnMidTurn,
				PendingPaths: []string{"proj/a.txt"}, CutText: "The page is", Prompt: &contract.QueuedPrompt{PromptID: "prm_1",
					Content: []contract.PromptContentBlock{contract.TextBlock("make a page")}, From: contract.PromptSource{Kind: "web_session", ID: "ws_1"},
					QueuedAt: t0.UnixMilli(), State: "queued"}}))
			h.waitFor("resume", func([]contract.Message) bool { return h.spawns() == 1 && h.received(0, "session/resume") == 1 })
			kept.Set(c.kept, contract.KeepStopping)
			deadline := int64(30000)
			h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 3, Reason: contract.RevokeOwner, When: "now", DeadlineMs: &deadline})
			got := h.waitRelease(sidA).Continuation
			if says := len(got.PendingPaths) > 0; says != c.says || (got.CutText != "") != c.says || (got.Prompt != nil) != c.says {
				t.Errorf("it names %q, says %q and has the message %v", got.PendingPaths, got.CutText, got.Prompt)
			}
		})
	}
}
