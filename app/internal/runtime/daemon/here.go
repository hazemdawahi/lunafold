package daemon

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
)

// What the owner may allow on this computer alone (trust.md §5.1): this program makes the text of the question, with a random number
// that it takes once, and does the thing only for that very text, signed with the key of his yes.

// needsYes is what a program hears that cannot give one. The words are those of the command (yes.ErrNoTerminal).
func needsYes(why string) error {
	return contract.NewError(contract.CodeForbidden, why).WithDetails(map[string]any{"rule": contract.RuleNeedsYes})
}

func init() { hereWaiting = (*Daemon).hereWaits }

type hereDoor struct{ d *Daemon }

func (h hereDoor) AskHere(ctx context.Context, a contract.HereAsk) (string, error) {
	t, err := h.d.hereText(ctx, a)
	if err != nil {
		return "", err
	}
	d := h.d
	d.hmu.Lock()
	full := slices.Clone(d.here)
	d.hmu.Unlock()
	if len(full) >= contract.HereWaitsMax { // those that are over make room, and no other one goes
		still := d.hereWaits()
		full = slices.DeleteFunc(full, func(o contract.HereText) bool { return slices.Contains(still, o) })
	} else {
		full = nil
	}
	d.hmu.Lock()
	d.here = slices.DeleteFunc(d.here, func(o contract.HereText) bool { return slices.Contains(full, o) })
	i := slices.IndexFunc(d.here, func(o contract.HereText) bool { return sameHere(o, t) })
	if i >= 0 {
		t = d.here[i] // asked twice, it is one question
	} else {
		random := make([]byte, 16)
		_, _ = rand.Read(random)
		t.Nonce = base64.RawURLEncoding.EncodeToString(random)
		d.here = slices.DeleteFunc(d.here, func(o contract.HereText) bool { return o.HereAsk == t.HereAsk }) // the change of before
		if len(d.here) >= contract.HereWaitsMax {
			d.hmu.Unlock()
			return "", contract.Errorf(contract.CodeQueueFull, "%d questions wait here already. Answer them first: lunafold yes", contract.HereWaitsMax)
		}
		d.here = append(d.here, t)
	}
	d.hmu.Unlock()
	d.Node.Engine.RefreshStatus()
	return hereJSON(t), nil
}

func (h hereDoor) HereWaits(context.Context) []contract.HereText { return h.d.hereWaits() }

func (h hereDoor) NoHere(ctx context.Context, a contract.HereAsk) error {
	h.d.hmu.Lock()
	h.d.here = slices.DeleteFunc(h.d.here, func(o contract.HereText) bool { return o.HereAsk == a })
	h.d.hmu.Unlock()
	h.d.Node.Engine.RefreshStatus()
	return nil
}

// hereJSON is the text that is signed.
func hereJSON(t contract.HereText) string {
	raw, _ := json.Marshal(t)
	return string(raw)
}

// sameHere says whether both are the same thing, whatever their numbers.
func sameHere(a, b contract.HereText) bool {
	a.Nonce, b.Nonce = "", ""
	return a == b
}

// hereText is what there is to allow now, without a number.
func (d *Daemon) hereText(ctx context.Context, a contract.HereAsk) (contract.HereText, error) {
	t := contract.HereText{HereAsk: a}
	switch a.Kind {
	case contract.HereReview:
		if d.opts.Review == nil {
			return t, contract.NewError(contract.CodeNotSupported, "review is not available")
		}
		items, err := d.opts.Review(d.Node.Syncer).Reviews(ctx)
		if err != nil {
			return t, err
		}
		i := slices.IndexFunc(items, func(o control.ReviewItem) bool { return o.Namespace == a.SpaceID && o.Path == a.Path })
		if i < 0 {
			return t, contract.NewError(contract.CodeNotFound, "no review is pending for "+a.Path).WithDetails(map[string]any{"path": a.Path})
		}
		t.From, t.ContentID, t.Stamp = items[i].Writer, items[i].ContentID, items[i].Stamp
		t.Gone = items[i].Deleted && (items[i].Writer != "" || items[i].Seq > 0) // a file from before --recover has neither, and is there
		return t, nil
	case contract.HereSyncAgain:
		at, by, err := d.Node.Keeps().Private(a.SpaceID, a.Path)
		if err != nil {
			return t, err
		}
		t.Path, t.From = at, by
		return t, nil
	case contract.HereJobsOn:
		return contract.HereText{HereAsk: contract.HereAsk{Kind: a.Kind}}, nil
	case contract.HereSecret:
		if a.Path == "" && a.Pattern != "" && len(a.Pattern) <= 512 && slices.ContainsFunc(d.spaces(), func(s contract.LocalSpace) bool { return s.SpaceID == a.SpaceID }) {
			return t, nil
		}
	}
	return t, contract.NewError(contract.CodeBadRequest, "there is no such question")
}

// hereWaits are the questions that somebody asked and nobody answered. One whose change is another one by now, or gone, goes.
func (d *Daemon) hereWaits() []contract.HereText {
	d.hmu.Lock()
	waits := slices.Clone(d.here)
	d.hmu.Unlock()
	return slices.DeleteFunc(waits, func(t contract.HereText) bool {
		now, err := d.hereText(context.Background(), t.HereAsk)
		return err != nil || !sameHere(now, t)
	})
}

// allowed checks the owner's yes to a thing, right before it is done, and gives what he signed. nil without an error: this computer
// never had a list of machines, so nobody could check one (trust.md §3).
func (d *Daemon) allowed(ctx context.Context, a contract.HereAsk, yes *contract.Signed) (*contract.HereText, error) {
	if d.book == nil || !d.book.Begun() {
		return nil, nil
	}
	if yes == nil {
		return nil, needsYes("this needs your person's yes")
	}
	m, err := d.book.Check(contract.PurposeHere, *yes)
	if err != nil || m.ID != d.book.Me() {
		return nil, needsYes("this is no yes of this computer")
	}
	d.hmu.Lock()
	i := slices.IndexFunc(d.here, func(o contract.HereText) bool { return o.Kind == a.Kind && hereJSON(o) == yes.Text })
	if i < 0 {
		d.hmu.Unlock()
		return nil, needsYes("this yes does not count any more, so nothing was done. Do the same again, and say yes to the new question")
	}
	t := d.here[i]
	d.here = slices.Delete(d.here, i, i+1)
	d.hmu.Unlock()
	defer d.Node.Engine.RefreshStatus()
	now, err := d.hereText(ctx, t.HereAsk)
	if err != nil {
		return nil, err
	}
	if !sameHere(now, t) || t.SpaceID != a.SpaceID || t.Kind == contract.HereReview && t.Path != a.Path {
		return nil, contract.NewError(contract.CodeConflict, "this changed a moment ago. Look at it again")
	}
	return &t, nil
}

// guardedReview takes an accept only with the owner's yes to exactly the change that waits.
type guardedReview struct {
	d *Daemon
	control.ReviewBackend
}

func (g guardedReview) Decide(ctx context.Context, r control.ReviewDecision) (err error) {
	if r.Accept {
		if r.Held, err = g.d.allowed(ctx, contract.HereAsk{Kind: contract.HereReview, SpaceID: r.Namespace, Path: r.Path}, r.Yes); err != nil {
			return err
		}
	}
	return g.ReviewBackend.Decide(ctx, r)
}
