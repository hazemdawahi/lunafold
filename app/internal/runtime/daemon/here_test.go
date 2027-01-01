package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/keephere"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
)

// heldReview has one change that waits.
type heldReview struct {
	item control.ReviewItem
	took []control.ReviewDecision
}

func (h *heldReview) Reviews(context.Context) ([]control.ReviewItem, error) {
	return []control.ReviewItem{h.item}, nil
}

func (h *heldReview) Change(context.Context, string, string) (control.ReviewChange, error) {
	return control.ReviewChange{ReviewItem: h.item}, nil
}

func (h *heldReview) Decide(_ context.Context, d control.ReviewDecision) error {
	h.took = append(h.took, d)
	return nil
}

// trust.md §5.1: what a program of the owner cannot do at the daemon's own door, whatever it sends there.
func TestOnlyTheOwnersYesAllowsSomethingHere(t *testing.T) {
	const tasks = "shop/.vscode/tasks.json"
	e := newEnv(t)
	w, _ := e.onList(t, contract.KindComputer, contract.KindComputer, contract.KindServer)
	rv := &heldReview{item: control.ReviewItem{Namespace: e.spaceID, Path: tasks, Kind: "protected", Writer: w.M[2].ID, Seq: 7, ContentID: strings.Repeat("a", 64), Stamp: 5000}}
	e.opts.Review = func(contract.Syncer) control.ReviewBackend { return rv }
	c, _ := e.start(t)
	ctx := t.Context()

	ask := contract.HereAsk{Kind: contract.HereReview, SpaceID: e.spaceID, Path: tasks}
	question := func() string {
		t.Helper()
		text, err := c.AskHere(ctx, ask)
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	yes := func(by int, purpose contract.SignedPurpose, text string) *contract.Signed {
		t.Helper()
		s, err := w.Sign(by, purpose, text)
		if err != nil {
			t.Fatal(err)
		}
		return &s
	}
	accept := func(y *contract.Signed) error {
		return c.Decide(ctx, control.ReviewDecision{Namespace: e.spaceID, Path: tasks, Accept: true, Yes: y})
	}
	refused := func(what string, err error) {
		t.Helper()
		var said *contract.Error
		if !errors.As(err, &said) || said.Code != contract.CodeForbidden || said.Details["rule"] != contract.RuleNeedsYes || len(rv.took) != 0 {
			t.Fatalf("%s: %v, and it took %+v", what, err, rv.took)
		}
	}

	refused("without a yes", accept(nil))
	text := question()
	if text != question() {
		t.Error("asked twice, it is another question")
	}
	var says contract.HereText
	if err := json.Unmarshal([]byte(text), &says); err != nil || says.HereAsk != ask || says.From != w.M[2].ID || says.ContentID != rv.item.ContentID || says.Stamp != 5000 || len(says.Nonce) != 22 {
		t.Fatalf("the question is %s %v", text, err)
	}
	byDay, err := w.M[0].Sign(contract.PurposeAnswer, text)
	if err != nil {
		t.Fatal(err)
	}
	refused("the day key, which every program can use", accept(&byDay))
	refused("a yes to deletes", accept(yes(0, contract.PurposeDeletes, text)))
	refused("a yes on another computer", accept(yes(1, contract.PurposeHere, text)))
	own := says
	own.Nonce = "AAAAAAAAAAAAAAAAAAAAAA"
	refused("a number of its own", accept(yes(0, contract.PurposeHere, hereJSON(own))))
	refused("a yes to a private project", c.SyncAgain(ctx, contract.LocalProjectRequest{SpaceID: e.spaceID, Path: "own", Yes: yes(0, contract.PurposeHere, text)}))
	refused("a private project without a yes", c.SyncAgain(ctx, contract.LocalProjectRequest{SpaceID: e.spaceID, Path: "own"}))

	// The change is another one by the time of his yes.
	old := yes(0, contract.PurposeHere, text)
	rv.item.Stamp++
	if err := accept(old); !contract.IsCode(err, contract.CodeConflict) || len(rv.took) != 0 {
		t.Fatalf("another change: %v %+v", err, rv.took)
	}
	if waits, err := c.HereWaits(ctx); err != nil || len(waits) != 0 {
		t.Fatalf("a question about what is gone: %+v %v", waits, err)
	}

	good := yes(0, contract.PurposeHere, question())
	if waits, err := c.HereWaits(ctx); err != nil || len(waits) != 1 || waits[0].Stamp != 5001 {
		t.Fatalf("what waits: %+v %v", waits, err)
	}
	if err := accept(good); err != nil || len(rv.took) != 1 || rv.took[0].Held == nil || rv.took[0].Held.Stamp != 5001 {
		t.Fatalf("his yes: %v %+v", err, rv.took)
	}
	rv.took = nil
	refused("the same yes once more", accept(good))
	refused("an older yes", accept(old))

	// A no needs nobody, and ends the question.
	question()
	if err := c.NoHere(ctx, ask); err != nil {
		t.Fatal(err)
	}
	if waits, err := c.HereWaits(ctx); err != nil || len(waits) != 0 {
		t.Fatalf("after a no: %+v %v", waits, err)
	}
	if err := c.Decide(ctx, control.ReviewDecision{Namespace: e.spaceID, Path: tasks}); err != nil || len(rv.took) != 1 {
		t.Fatalf("a reject: %v", err)
	}
}

// Without a list nobody could check a yes, and only tests are without one.
func TestWithoutAListAReviewNeedsNoYes(t *testing.T) {
	e := newEnv(t)
	rv := &stubReview{}
	e.opts.Review = func(contract.Syncer) control.ReviewBackend { return rv }
	c, _ := e.start(t)
	if err := c.Decide(t.Context(), control.ReviewDecision{Namespace: "spc_x", Path: "CLAUDE.md", Accept: true}); err != nil || len(rv.got) != 1 {
		t.Fatalf("%v %+v", err, rv.got)
	}
}

// However many questions a program asks, there are never more than hereWaitsMax.
// Nor does one of them take another one away: with hereWaitsMax the new one is refused, and the person's yes to the first still counts.
func TestQuestionsForThisComputerHaveAnEnd(t *testing.T) {
	const tasks = "shop/.vscode/tasks.json"
	e := newEnv(t)
	w, _ := e.onList(t, contract.KindComputer, contract.KindServer)
	rv := &heldReview{item: control.ReviewItem{Namespace: e.spaceID, Path: tasks, Kind: "protected", Writer: w.M[1].ID, Seq: 7, ContentID: strings.Repeat("a", 64), Stamp: 5000}}
	e.opts.Review = func(contract.Syncer) control.ReviewBackend { return rv }
	c, _ := e.start(t)
	first := contract.HereAsk{Kind: contract.HereReview, SpaceID: e.spaceID, Path: tasks}
	text, err := c.AskHere(t.Context(), first)
	if err != nil {
		t.Fatal(err)
	}
	for i := range contract.HereWaitsMax + 5 {
		_, err := c.AskHere(t.Context(), contract.HereAsk{Kind: contract.HereSecret, SpaceID: e.spaceID, Pattern: strings.Repeat("a", i+1)})
		var said *contract.Error
		if i < contract.HereWaitsMax-1 && err != nil {
			t.Fatal(err)
		} else if i >= contract.HereWaitsMax-1 && (!errors.As(err, &said) || said.Code != contract.CodeQueueFull || said.Message != "20 questions wait here already. Answer them first: lunafold yes") {
			t.Fatalf("question %d: %v", i+2, err)
		}
	}
	waits, err := c.HereWaits(t.Context())
	if err != nil || len(waits) != contract.HereWaitsMax || waits[0].Path != tasks {
		t.Fatalf("%d wait, the first is %+v, %v", len(waits), waits[0], err)
	}
	if again, err := c.AskHere(t.Context(), first); err != nil || again != text {
		t.Errorf("the one that waits is asked for again: %q %v", again, err)
	}
	his, err := w.Sign(0, contract.PurposeHere, text)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Decide(t.Context(), control.ReviewDecision{Namespace: e.spaceID, Path: tasks, Accept: true, Yes: &his}); err != nil || len(rv.took) != 1 {
		t.Errorf("his yes: %v, taken %d", err, len(rv.took))
	}
	for _, a := range []contract.HereAsk{{Kind: "let-in"}, {Kind: contract.HereSecret, SpaceID: "spc_other", Pattern: "x"}, {Kind: contract.HereSecret, SpaceID: e.spaceID},
		{Kind: contract.HereReview, SpaceID: e.spaceID, Path: "x"}, {Kind: contract.HereSyncAgain, SpaceID: e.spaceID, Path: "x"}} {
		if text, err := c.AskHere(t.Context(), a); err == nil {
			t.Errorf("%+v is asked: %s", a, text)
		}
	}
	if raw, _ := os.ReadFile(filepath.Join(e.paths.Root, keephere.FileName)); strings.Contains(string(raw), `"x"`) {
		t.Errorf("a question made the folder private: %s", raw)
	}
}
