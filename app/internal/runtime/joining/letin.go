package joining

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// The side of the computer that is on (trust.md §15.3).

const codeAsk = "code"

// changed is said when what came does not belong together: somebody between the two computers changed it.
var changed = &Stop{codeAsk, "Something changed what your computers sent to each other. Nobody was let in.", differ}

// Waiting are the computers that ask to come in now.
func (c *Computer) Waiting(ctx context.Context) ([]contract.JoinRequest, error) {
	st, err := c.API.Status(ctx)
	if err != nil {
		return nil, err
	}
	var out []contract.JoinRequest
	for _, j := range st.Joins {
		if j.State == contract.JoinAsks && j.Via == contract.JoinViaAccount {
			out = append(out, j)
		}
	}
	return out, nil
}

// Answer answers the first computer that asks while this one is the only computer that is on: so the number is there when the
// person comes. It binds this computer once in joinRequestTtlMs, and signs nothing (trust.md §15.3).
func (c *Computer) Answer(ctx context.Context) error {
	waits, err := c.Waiting(ctx)
	if err != nil {
		return err
	}
	return c.AnswerOf(ctx, waits)
}

// AnswerOf is Answer for those that Waiting gave.
func (c *Computer) AnswerOf(ctx context.Context, waits []contract.JoinRequest) error {
	if len(waits) == 0 {
		return nil
	}
	j := slices.MinFunc(waits, func(a, b contract.JoinRequest) int { return cmp.Compare(a.CreatedAt, b.CreatedAt) })
	h := &host{Computer: c, r: newRequest(c.API, j.RequestID, "", c.clocks(), c.Say), id: j.RequestID}
	var v view
	if err := h.r.call(ctx, http.MethodGet, "", nil, &v); err != nil || len(v.On) != 1 || v.Steps.Commit == nil || v.Steps.Answer != nil || v.Steps.No != nil {
		return err
	}
	if v.Steps.Commit.Name != plainName(v.Steps.Commit.Name) {
		return nil // the person hears of it when he opens it
	}
	_, ok, err := h.answer(ctx, v.Steps.Commit.Commit, true)
	if !ok && err == nil {
		return nil
	}
	return err
}

// LetIn asks the person of this computer whether the computer of one request may join: one question, with its number.
func (c *Computer) LetIn(ctx context.Context, id string) (err error) {
	defer func() { err = stopOf(err) }()
	h := &host{Computer: c, r: newRequest(c.API, id, "", c.clocks(), c.Say), id: id}
	err = h.run(ctx)
	why := ""
	switch {
	case !h.bound: // it may be another computer's question
	case errors.Is(err, changed):
		why = codeAsk
	case errors.Is(err, errNumber):
		why = "number"
	case errors.Is(err, yes.ErrNo), errors.Is(err, errGone):
		why = "person"
	}
	// One that nobody answered stays open: he may come back to it.
	if why != "" {
		h.r.end(ctx, why)
	}
	return err
}

// errGone: a list never takes back the keys of a machine that was taken off (trust.md §3.2), and says nothing about it.
var errGone = &Stop{CodeRemoved, "Nobody was let in: that computer was taken off your list before, and it came with the same keys.", "on that computer, once more: " + again}

var errNumber = &Stop{CodeNo, "The numbers were not the same, so nobody was let in.", differ}

type host struct {
	*Computer
	r     *request
	id    string
	bound bool
	name  string // of the new computer, as it committed to it
}

// answer binds this computer to its newest list and a random number for the commit of this request, and tells the new one.
func (h *host) answer(ctx context.Context, commit string, alone bool) (b signing.Bound, ok bool, err error) {
	_ = h.Disk.Fresh(ctx) // without an answer it goes on with the list here
	if b, ok, err = h.Disk.BindJoin(h.id, commit, alone, h.clocks().now().UnixMilli()); err != nil || !ok {
		return b, ok, err
	}
	return b, true, h.r.put(ctx, "answer", joinAnswer{List: b.List, Nonce: b.Nonce})
}

// said is the no of the new computer.
func (h *host) said(v view) error {
	switch {
	case v.Steps.No == nil:
		return nil
	case v.Steps.No.Why == "number":
		return errNumber
	case v.Steps.No.Why == codeAsk:
		return changed
	}
	return &Stop{CodeNo, h.name + " stopped. Nothing was changed.", ""}
}

func (h *host) run(ctx context.Context) error {
	h.name = "The other computer"
	var v view
	wait := func(there func() bool) error {
		return h.r.watch(ctx, func(now view) (bool, error) {
			v = now
			return there(), h.said(now)
		})
	}
	if err := wait(func() bool { return v.Steps.Commit != nil }); err != nil {
		return hubSays(err)
	}
	commit := *v.Steps.Commit
	if commit.Name != plainName(commit.Name) {
		return changed
	}
	h.name = commit.Name

	b, _, err := h.answer(ctx, commit.Commit, false)
	if errors.Is(err, signing.ErrOtherCommit) {
		h.bound = true // to the one of before
		return changed
	} else if contract.IsCode(err, contract.CodeAlreadyResolved) {
		return h.elsewhere(ctx, h.Disk.List())
	} else if err != nil {
		return hubSays(err)
	}
	h.bound = true
	if v.Steps.Ready == nil {
		h.Ask.Tell("Waiting for " + h.name + ". It asks for your finger or a password first.")
	}
	if err := wait(func() bool { return v.Steps.Open != nil && v.Steps.Ready != nil }); err != nil {
		return hubSays(err)
	}
	ws, theirs := h.Disk.Workspace(), v.Steps.Open.Nonce
	if got, err := signing.JoinCommit(ws, h.id, sideOf(commit), theirs); err != nil || got != commit.Commit {
		return changed
	}
	list, hash, err := signing.ReadList(ws, b.List)
	if err != nil {
		return err
	}
	number, err := signing.JoinNumber(ws, h.id, sideOf(commit), hash, theirs, b.Nonce)
	if err != nil {
		return changed
	}
	return h.sign(ctx, list, commit, v.Steps.Ready.Ready, number)
}

// elsewhere: the hub has an answer to this request already.
func (h *host) elsewhere(ctx context.Context, list contract.MachineList) error {
	other := "another computer"
	_ = h.r.watch(ctx, func(v view) (bool, error) {
		if i := slices.IndexFunc(list.Machines, func(m contract.Machine) bool { return m.ID == v.AnsweredBy }); i >= 0 {
			other = list.Machines[i].Name
		}
		if v.AnsweredBy == h.Disk.Me() {
			other = "this computer already"
		}
		return true, nil
	})
	return &Stop{CodeNo, "This is open on " + other + ".", "answer it there, or run npx lunafold on " + h.name + " again"}
}

// sign asks for the yes and signs the list with the new computer.
func (h *host) sign(ctx context.Context, list contract.MachineList, commit joinCommit, word contract.Signed, number string) error {
	if signing.CheckReady(h.Disk.Workspace(), h.id, commit.Day, word) != nil {
		return changed
	}
	var ready readyText
	if json.Unmarshal([]byte(word.Text), &ready) != nil {
		return changed
	}
	here := func(l contract.MachineList) bool {
		return slices.ContainsFunc(l.Machines, func(m contract.Machine) bool { return m.Day == commit.Day && m.Seal == commit.Seal })
	}
	if ready.Yes == nil {
		if !here(list) {
			return changed
		}
		// It was on the list before and lost only its copy. It takes the list by this number, so he sees it here too.
		button, err := h.Ask.Show(ctx, yes.Screen{Title: number, Lines: []string{h.name + " is on your list already. Does it show the same number?"},
			Buttons: []string{"The same", "Not the same"}})
		if err != nil {
			return err
		}
		if button != 0 {
			return errNumber
		}
		h.Ask.Tell(h.name + " is in.")
		return nil
	}
	me := h.Disk.Me()
	// The yes itself asks for the number: nothing signs before the person compared.
	lines := []string{"Does " + h.name + " show " + number + " too? If not, say No."}
	if i := slices.IndexFunc(list.Machines, func(m contract.Machine) bool {
		return m.ID == ready.Was && m.ID != me && m.Kind == contract.KindComputer
	}); i >= 0 {
		old := list.Machines[i].Name
		lines = append(lines, "It takes the place of "+old+" from before.")
		if line := h.pull(ctx, old); line != "" {
			lines = append(lines, line)
		}
	} else {
		ready.Was = ""
	}
	switch contract.ValuesApart(ready.Apart) { // values.md §12.4
	case contract.ValuesManaged:
		lines = append(lines, "It is managed by a company, so it gets no .env values.")
	case contract.ValuesShared:
		lines = append(lines, "Another person has admin rights on it, so it gets no .env values.")
	}
	at := h.clocks().now().UnixMilli()
	asked, watched, person := beside(ctx, func(ctx context.Context) error {
		return h.Ask.Change(ctx, h.Disk, yes.Question{Lines: lines}, func(l *contract.MachineList) error {
			letIn(l, deviceOf(h.id), sideOf(commit), ready, at, me)
			return nil
		})
	}, func(ctx context.Context) error {
		return h.r.watch(ctx, func(v view) (bool, error) { return false, h.said(v) })
	})
	if !person {
		// What this computer signed counts, whatever the hub said in the same moment.
		if here(h.Disk.List()) {
			return h.in()
		}
		return hubSays(watched)
	}
	if asked != nil {
		return asked
	}
	if !here(h.Disk.List()) {
		return errGone
	}
	return h.in()
}

func (h *host) in() error {
	if h.Disk.Unsent() {
		h.Ask.Tell("You said yes, but your cloud account does not take the new list. " + h.name + " comes in as soon as it does.")
		return nil
	}
	h.Ask.Tell(h.name + " is in.")
	return nil
}
