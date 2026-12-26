package engine

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// bigFiles are the big files of a device: needed lets the wait of a new holder go, with its error.
type bigFiles struct {
	needed chan error
	mu     sync.Mutex
	asked  []string
	coming []contract.ComingFile
}

func (b *bigFiles) Needed(ctx context.Context, spaceID, cwd string) error {
	b.note("needed " + spaceID + " " + cwd)
	select {
	case err := <-b.needed:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (b *bigFiles) Coming(spaceID, cwd string) []contract.ComingFile {
	b.note("coming " + spaceID + " " + cwd)
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.coming
}

func (b *bigFiles) note(what string) {
	b.mu.Lock()
	b.asked = append(b.asked, what)
	b.mu.Unlock()
}

func (b *bigFiles) notes() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.asked...)
}

func newBigFiles() *bigFiles {
	return &bigFiles{needed: make(chan error, 1), coming: []contract.ComingFile{{Path: "proj/data/train.bin", Size: 400_000_000_000, Left: 399_000_000_000}}}
}

const comingSentence = "Big files are still on their way to this machine, and each one appears only once it is whole: proj/data/train.bin (400.0 GB). " +
	"Wait for those you need, and do not make them again."

// A new holder waits for the big files that git needs to be whole, and starts no agent before (handoff.md §2.2 A2).
func TestAGrantWaitsForWhatGitNeeds(t *testing.T) {
	b := newBigFiles()
	h := newHarness(t, func(d *Deps) { d.BigFiles = b })
	h.grant(sidA, 4)
	h.waitFor("the question", func([]contract.Message) bool { return len(b.notes()) > 0 })
	settle()
	if got := b.notes()[0]; got != "needed "+spaceID+" proj" {
		t.Errorf("asked %q", got)
	}
	if h.spawns() != 0 {
		t.Error("an agent started before the big files were here")
	}
	b.needed <- nil
	h.waitState(sidA, contract.HolderIdle)
}

// While none of them moves the session goes back with what it was granted.
func TestAGrantWithoutWhatGitNeeds(t *testing.T) {
	b := newBigFiles()
	h := newHarness(t, func(d *Deps) { d.BigFiles = b })
	b.needed <- contract.NewError(contract.CodeSyncTimeout, "the big files do not move")
	h.grant(sidA, 4, withContinuation(cutText("train the model")))
	if rel := h.waitRelease(sidA); !rel.Continuation.Needed || rel.Continuation.Prompt == nil {
		t.Errorf("released with %+v", rel.Continuation)
	}
	var code contract.ErrorCode
	for _, ev := range h.eventsOf(sidA, contract.EventSessionError) {
		code = decode[*contract.SessionErrorData](t, ev).Error.Code
	}
	if code != contract.CodeSyncTimeout || h.spawns() != 0 {
		t.Errorf("the session says %q, and %d agents started", code, h.spawns())
	}
}

// A release waits for no big file, and says nothing of them: they come to the next holder by themselves.
func TestAReleaseLeavesBigFilesAlone(t *testing.T) {
	b := newBigFiles()
	h := newHarness(t, func(d *Deps) { d.BigFiles = b })
	b.needed <- nil
	h.ready(sidA, 2)
	asked := len(b.notes())
	h.mustAck(&contract.LeaseRevokeMsg{SessionID: sidA, Epoch: 2, Reason: contract.RevokeOwner, When: "turn_end"})
	if c := h.waitRelease(sidA).Continuation; c.SpaceComplete != nil || len(c.PendingPaths) > 0 {
		t.Errorf("released with %+v", c)
	}
	if got := b.notes()[asked:]; len(got) > 0 {
		t.Errorf("the release asked %q", got)
	}
}

// The agent hears once which big files are on their way: with the prompt that goes on with a cut reply, or with the first
// message after a move (handoff.md §11 rule 8).
func TestTheAgentHearsWhatIsOnItsWay(t *testing.T) {
	t.Run("a cut reply", func(t *testing.T) {
		b := newBigFiles()
		b.needed <- nil
		w := newCutWorld()
		w.know("turn:" + firstTurn + ":start")
		m := w.machine(t, func(d *Deps) { d.BigFiles = b })
		m.grant(sidA, 4, withContinuation(cutText("train the model")))
		m.advanceUntil("the message", 250*time.Millisecond, 30*time.Second, func() bool { return len(m.texts()) > 0 })
		if got := m.texts()[0]; !strings.HasSuffix(got, " "+comingSentence) && !strings.HasSuffix(got, " + "+comingSentence) {
			t.Errorf("the agent got %q", got)
		}
	})
	t.Run("a terminal", func(t *testing.T) {
		b := newBigFiles()
		b.needed <- nil
		w := newCutWorld()
		w.know("turn:" + firstTurn + ":start")
		if _, prompt := w.machine(t, func(d *Deps) { d.BigFiles = b }).tuiGrant(4, cutText("train the model")); prompt == nil || !strings.HasSuffix(*prompt, " "+comingSentence) {
			t.Errorf("the terminal starts with %v", prompt)
		}
	})
	t.Run("the first message", func(t *testing.T) {
		b := newBigFiles()
		b.needed <- nil
		m := newCutWorld().machine(t, func(d *Deps) { d.BigFiles = b })
		m.ready(sidA, 4)
		m.mustPrompt(sidA, 4, "prm_1", "train the model")
		m.waitFor("the first message", func([]contract.Message) bool { return len(m.texts()) == 1 })
		m.waitState(sidA, contract.HolderIdle)
		m.mustPrompt(sidA, 4, "prm_2", "and now?")
		m.waitFor("the second message", func([]contract.Message) bool { return len(m.texts()) == 2 })
		if got := m.texts(); got[0] != "train the model + "+comingSentence || got[1] != "and now?" {
			t.Errorf("the agent got %q", got)
		}
	})
}

// A message with the sentence is still the owner's message for a later look, and a command stays one.
func TestAMessageWithWhatIsOnItsWayIsFound(t *testing.T) {
	coming := contract.ComingFilesText(newBigFiles().coming)
	for _, text := range []string{"go on", "/review 12"} {
		message := []contract.PromptContentBlock{contract.TextBlock(text)}
		got := promptText(withComing(message, coming))
		if !strings.HasPrefix(got, text) || !strings.HasSuffix(got, comingSentence) || strings.HasPrefix(text, "/") && got != text+" "+comingSentence {
			t.Errorf("%q goes as %q", text, got)
		}
		for _, got := range []string{got, promptText(withComing(sentAgain(message, []string{"a.csv"}), coming))} {
			if !(userRecord{text: got}).holds(message) {
				t.Errorf("%q is not found as %q", text, got)
			}
		}
		if (userRecord{text: text + " and more"}).holds([]contract.PromptContentBlock{contract.TextBlock("go")}) {
			t.Error("another message is found")
		}
	}
}
