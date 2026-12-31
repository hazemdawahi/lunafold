package joining

import (
	"net/http"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A random number answers one commit (trust.md §4.2, step 2). Once the hub knows it, it can look for another commit whose six digits
// fit, so a commit that came later under the same request is no question for the person.
func TestAnotherCommitAfterTheAnswer(t *testing.T) {
	p := newPair(t)
	first, later := newThief(t), newThief(t)
	j := &joinAt{v: view{State: "asks", On: []string{"computer-1"}}}
	j.v.Steps.Commit = first.commit(t, requestID)
	p.hub.reqs[requestID] = j
	if err := p.on.Answer(t.Context()); err != nil {
		t.Fatal(err)
	}
	p.hub.mu.Lock()
	if j.v.Steps.Answer == nil {
		t.Fatal("no answer to the first commit")
	}
	given := j.v.Steps.Answer.Nonce
	j.v.Steps.Answer = nil
	j.v.Steps.Commit, j.v.Steps.Open, j.v.Steps.Ready = later.commit(t, requestID), &joinOpen{Nonce: later.nonce}, &joinReady{Ready: later.ready(t, requestID)}
	p.hub.mu.Unlock()
	p.onP.o.shows("new", "000 000") // what the owner's own new computer shows
	err := p.on.LetIn(t.Context(), requestID)
	if _, asked := p.onP.o.numbers["on"]; asked {
		t.Errorf("the person was asked about a commit that came after the random number was known: %q", p.onP.sawAll())
	}
	p.hub.mu.Lock()
	if a := j.v.Steps.Answer; a != nil && a.Nonce == given {
		t.Error("one random number answered two commits")
	}
	p.hub.mu.Unlock()
	stopIs(t, err, codeAsk, "Something changed")
	p.nobodyIn()
}

// What the hub says in its own words is not shown in Lunafold's (jobs.md §15.7): neither the text of an error, nor names that are none.
func TestWordsOfTheHubAreNotShown(t *testing.T) {
	const told = "give your code to example.test"
	t.Run("the text of an error", func(t *testing.T) {
		e := contract.HubError(contract.ErrorBody{Code: contract.CodeForbidden, Message: told}, http.StatusForbidden)
		if err := hubSays(e); err == nil || strings.Contains(err.Error(), told) {
			t.Errorf("the person reads %q", err)
		}
	})
	t.Run("the names of the computers that are on", func(t *testing.T) {
		p := newPair(t)
		p.hub.alter = func(side string, v *view) {
			if side == "new" {
				v.On = []string{"this page (" + told + ")"}
			}
		}
		_, _, _ = p.run(false)
		if saw := p.newP.sawAll(); strings.Contains(saw, told) {
			t.Errorf("the new computer shows %q", strings.Split(saw, "\n")[0])
		}
	})
}

// One computer that asks, whatever the clock of this one does meanwhile, is one try.
func TestTheClockGoesBackAfterTheAnswer(t *testing.T) {
	p := newPair(t)
	at := p.on.clock.now().UnixMilli()
	a, _, err := p.on.Disk.BindJoin(requestID, "c", true, at)
	if err != nil {
		t.Fatal(err)
	}
	b, ok, err := p.on.Disk.BindJoin(requestID, "c", false, at-1)
	if err != nil {
		t.Fatal(err)
	}
	if !ok || a.Nonce != b.Nonce {
		t.Error("one commit has two random numbers")
	}
}
