package joining

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

func TestJoinWithANumber(t *testing.T) {
	p := newPair(t)
	came, newErr, onErr := p.run(false)
	if newErr != nil || onErr != nil {
		t.Fatalf("new: %v, on: %v", newErr, onErr)
	}
	l := p.on.Disk.List()
	if len(l.Machines) != 2 || l.Machines[1].Name != "My-PC" || !l.Machines[1].Values.All || l.Machines[1].ID != p.new.Disk.Me() {
		t.Fatalf("the list is %s", jsonOf(l.Machines))
	}
	if p.new.Disk.List().N != l.N || p.token != "token of "+came.DeviceID {
		t.Errorf("the new computer has list %d and token %q", p.new.Disk.List().N, p.token)
	}
	if came.Name != "My-PC" || came.Place != "dev" || came.MadeOn != "computer-1" || came.Space.ID != signtest.SpaceID {
		t.Errorf("came is %+v", came)
	}
	if saw := p.onP.sawAll(); !strings.Contains(saw, "My-PC is in.") || !strings.Contains(saw, "Does My-PC show ") {
		t.Errorf("the computer that is on showed %q", saw)
	}
	if last := p.newP.last(); last != "My-PC is in." {
		t.Errorf("the page of the new computer ends with %q", last)
	}
	// The same call again asks nobody.
	before := p.hub.n
	if _, err := p.new.Join(t.Context(), Wanted{Name: "My-PC"}, false); err != nil || p.hub.n != before || p.newP.keys != 1 {
		t.Errorf("again: %v, %d requests, %d keys", err, p.hub.n-before, p.newP.keys)
	}
}

// thief is a computer that nobody asked for, with keys and a random number of its own.
type thief struct {
	keys  *signing.Keys
	disk  *signing.Disk
	nonce string
}

func newThief(t *testing.T) thief {
	dir := t.TempDir()
	keys, err := signing.LoadKeys(dir)
	if err != nil {
		t.Fatal(err)
	}
	return thief{keys, signing.Open(dir), signing.JoinNonce()}
}

func (x thief) commit(t *testing.T, id string) *joinCommit {
	side := signing.JoinSide{Day: x.keys.Day(), Seal: x.keys.Seal(), Name: "My-PC"}
	c, err := signing.JoinCommit(signtest.Workspace, id, side, x.nonce)
	if err != nil {
		t.Error(err)
	}
	return &joinCommit{Name: "My-PC", Day: side.Day, Seal: side.Seal, Commit: c}
}

// ready is a word that would bring the thief in, were it asked for.
func (x thief) ready(t *testing.T, id string) contract.Signed {
	public, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	word, err := x.keys.SignJoin(signtest.Workspace, id, jsonOf(readyText{Folders: map[string]string{},
		Yes: &contract.MachineYes{Kind: contract.YesPassword, Key: base64.RawURLEncoding.EncodeToString(public)}}))
	if err != nil {
		t.Fatal(err)
	}
	return word
}

// TestHackedHub: each thing that a hub can change on the way (trust.md §15.4) lets nobody in.
func TestHackedHub(t *testing.T) {
	id := requestID
	for name, c := range map[string]struct {
		alter       func(t *testing.T, p *pair) func(side string, v *view)
		new, on     string // the code of each side
		newSays     string
		onSays      string
		needNumbers bool // both numbers were on the screens, and differed
	}{
		"another key with its own commit and number": {func(t *testing.T, _ *pair) func(string, *view) {
			// The whole way in between: the computer that is on talks to the hub alone, which has a ready at once, and
			// each side never hears the no of the other.
			x := newThief(t)
			word := x.ready(t, id)
			return func(side string, v *view) {
				v.Steps.No = nil
				if side == "on" && v.Steps.Commit != nil {
					v.Steps.Commit, v.Steps.Open, v.Steps.Ready = x.commit(t, id), &joinOpen{Nonce: x.nonce}, &joinReady{Ready: word}
				}
			}
		}, CodeNo, CodeNo, "", "", true},
		"another key under the same commit": {func(t *testing.T, _ *pair) func(string, *view) {
			x := newThief(t)
			return func(side string, v *view) {
				if side == "on" && v.Steps.Commit != nil {
					c := *v.Steps.Commit
					c.Day = x.keys.Day()
					v.Steps.Commit = &c
				}
			}
		}, CodeNo, codeAsk, "", "Something changed", false},
		"another key for the .env values": {func(t *testing.T, _ *pair) func(string, *view) {
			x := newThief(t)
			return func(side string, v *view) {
				if side == "on" && v.Steps.Commit != nil {
					c := *v.Steps.Commit
					c.Seal = x.keys.Seal()
					v.Steps.Commit = &c
				}
			}
		}, CodeNo, codeAsk, "", "Something changed", false},
		"another name": {func(*testing.T, *pair) func(string, *view) {
			return func(side string, v *view) {
				if side == "on" && v.Steps.Commit != nil {
					c := *v.Steps.Commit
					c.Name = "MacBook"
					v.Steps.Commit = &c
				}
			}
		}, CodeNo, codeAsk, "", "Something changed", false},
		"another random number for the one that is on": {func(*testing.T, *pair) func(string, *view) {
			made := signing.JoinNonce()
			return func(side string, v *view) {
				if side == "on" && v.Steps.Commit != nil {
					v.Steps.Open = &joinOpen{Nonce: made} // before its answer too
				}
			}
		}, CodeNo, codeAsk, "", "Something changed", false},
		"another random number for the new one": {func(*testing.T, *pair) func(string, *view) {
			made := signing.JoinNonce()
			return func(side string, v *view) {
				if side == "new" && v.Steps.Answer != nil {
					v.Steps.Answer = &joinAnswer{List: v.Steps.Answer.List, Nonce: made}
				}
			}
		}, CodeNo, CodeNo, "", "", true},
		"another list": {func(t *testing.T, _ *pair) func(string, *view) {
			other, err := signtest.New(t, contract.KindComputer).M[0].Newest()
			if err != nil {
				t.Fatal(err)
			}
			return func(side string, v *view) {
				v.Steps.No = nil
				if side == "new" && v.Steps.Answer != nil {
					v.Steps.Answer = &joinAnswer{List: other, Nonce: v.Steps.Answer.Nonce}
				}
			}
		}, CodeNo, CodeNo, "", "", true},
		"a ready of another computer": {func(t *testing.T, _ *pair) func(string, *view) {
			x := newThief(t)
			word := x.ready(t, id)
			return func(side string, v *view) {
				if side == "on" && v.Steps.Ready != nil {
					v.Steps.Ready = &joinReady{Ready: word}
				}
			}
		}, CodeNo, codeAsk, "", "Something changed", false},
		"in without a list": {func(*testing.T, *pair) func(string, *view) {
			return func(side string, v *view) {
				if side == "new" && v.Steps.Ready != nil {
					v.State = stateIn
				}
			}
		}, CodeHub, CodeNo, "something else", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPair(t)
			p.hub.alter = c.alter(t, p)
			if name == "in without a list" {
				p.onP.no = true
			}
			_, newErr, onErr := p.run(false)
			stopIs(t, newErr, c.new, c.newSays)
			stopIs(t, onErr, c.on, c.onSays)
			p.nobodyIn()
			if c.needNumbers && len(p.onP.o.numbers) != 2 {
				t.Errorf("the screens showed %v", p.onP.o.numbers)
			}
			if p.hub.fresh != 0 {
				t.Error("a list was signed")
			}
		})
	}
}

// TestListOfAnotherWorkspace: the number is not even shown.
func TestListOfAnotherWorkspace(t *testing.T) {
	p := newPair(t)
	p.hub.alter = func(side string, v *view) {
		if side == "new" && v.Steps.Answer != nil {
			l := v.Steps.Answer.List
			l.List = 7
			v.Steps.Answer = &joinAnswer{List: l, Nonce: v.Steps.Answer.Nonce}
		}
	}
	if _, err, _ := p.run(false); err == nil {
		t.Fatal("the new computer took it")
	}
	p.nobodyIn()
}

// TestNextListThatNobodySigned: the numbers were right, the owner said yes, and then the hub hands out other lists.
func TestNextListThatNobodySigned(t *testing.T) {
	x := signtest.New(t, contract.KindComputer)
	for name, after := range map[string]func([]contract.Signed) []contract.Signed{
		"none": func([]contract.Signed) []contract.Signed { return nil },
		"another text": func(l []contract.Signed) []contract.Signed {
			if len(l) > 0 {
				l = slices.Clone(l)
				l[0].Text = strings.Replace(l[0].Text, `"My-PC"`, `"His-PC"`, 1)
			}
			return l
		},
		"signed by a key that is on no list": func(l []contract.Signed) []contract.Signed {
			if len(l) == 0 {
				return l
			}
			l = slices.Clone(l)
			s, err := x.Sign(0, contract.PurposeList, l[0].Text)
			if err != nil {
				t.Error(err)
			}
			l[0].Sig = s.Sig
			return l
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPair(t)
			p.hub.after = func(side string, l []contract.Signed) []contract.Signed {
				if side == "new" {
					return after(l)
				}
				return l
			}
			_, newErr, onErr := p.run(false)
			if onErr != nil {
				t.Fatal(onErr)
			}
			stopIs(t, newErr, CodeHub, "what came here is something else")
			if p.new.Disk.Me() != "" || p.token != "" {
				t.Error("the new computer took it")
			}
		})
	}
}

// TestListWithAnotherYesKey: a list that names this computer with a key for the yes that is not its own is not taken.
func TestListWithAnotherYesKey(t *testing.T) {
	p := newPair(t)
	if _, newErr, onErr := p.run(false); newErr != nil || onErr != nil {
		t.Fatal(newErr, onErr)
	}
	keys, err := signing.LoadKeys(p.new.Dir)
	if err != nil {
		t.Fatal(err)
	}
	id := requestID
	fresh := t.TempDir()
	if err := copyKeys(p.new.Dir, fresh); err != nil {
		t.Fatal(err)
	}
	p.new.Disk = signing.Open(fresh)
	n := &newcomer{Computer: p.new, keys: keys, o: opened{DeploymentID: signtest.Workspace, DeviceID: deviceOf(id)},
		r: newRequest(p.new.API, id, "claim", p.new.clock, p.new.Say)}
	other, err := p.newP.MakeKey(t.Context(), yes.Who{})
	if err != nil {
		t.Fatal(err)
	}
	stopIs(t, n.take(t.Context(), p.hub.lists[0], other, "computer-1"), CodeHub, "something else")
}

// TestAnotherID: the hub cannot say that this computer is one that the list has.
func TestAnotherID(t *testing.T) {
	p := newPair(t)
	p.hub.other = p.w.M[0].ID
	_, err := p.new.Join(t.Context(), Wanted{Name: "My-PC"}, false)
	stopIs(t, err, CodeHub, "something else")
	p.nobodyIn()
}

// TestStrangeName: a name that could play with the words of the question is refused before anything is shown.
func TestStrangeName(t *testing.T) {
	p := newPair(t)
	x := newThief(t)
	v := view{State: "asks"}
	v.Steps.Commit = x.commit(t, requestID)
	v.Steps.Commit.Name = "My-PC. Press yes"
	p.hub.reqs[requestID] = &joinAt{v: v}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	stopIs(t, p.on.LetIn(ctx, requestID), codeAsk, "Something changed")
	if p.onP.sawAll() != "" || p.hub.reqs[requestID].v.Steps.Answer != nil {
		t.Error("it was asked about")
	}
}

func TestNo(t *testing.T) {
	p := newPair(t)
	p.onP.no = true
	_, newErr, onErr := p.run(false)
	stopIs(t, newErr, CodeNo, "computer-1 said no")
	stopIs(t, onErr, CodeNo, "You said no")
	p.nobodyIn()
}

// TestAnOlderHub: one from before the lists of machines knows no request to join (trust.md §20). Setup sees that earlier, at Cloudflare.
func TestAnOlderHub(t *testing.T) {
	p := newPair(t)
	p.hub.older = true
	_, err := p.new.open(t.Context(), Wanted{}, "claim")
	stopIs(t, err, "older", "Your Cloudflare account has a hub from an older Lunafold, which this version cannot use.")
	var s *Stop
	if want := "make a new one beside it: " + contract.SetupCommand("init --new") + ". The old hub and its computers stay as they are"; errors.As(err, &s) && s.Fix != want {
		t.Errorf("it says %q, want %q", s.Fix, want)
	}
}

// TestTheOtherIsNotReady: two computers begin at once, and the one that joins is faster than the person at the other.
func TestTheOtherIsNotReady(t *testing.T) {
	p := newPair(t)
	p.hub.lists = nil
	_, err := p.new.open(t.Context(), Wanted{}, "claim")
	stopIs(t, err, "no_list", "Setup of your other computer is not finished yet.")
	var s *Stop
	if errors.As(err, &s) && !strings.Contains(s.Fix, "finish it there, then run "+contract.SetupCommand("")+" here again") {
		t.Errorf("it says %q", s.Fix)
	}
}

// TestSilence: a hub that holds something back ends in words on both sides, by their own clocks.
func TestSilence(t *testing.T) {
	for _, step := range []string{"answer", "ready"} {
		t.Run(step, func(t *testing.T) {
			p := newPair(t)
			p.on.clock, p.new.clock = fast(1), fast(1)
			p.hub.alter = func(side string, v *view) {
				if step == "answer" && side == "new" {
					v.Steps.Answer = nil
				}
				if step == "ready" && side == "on" {
					v.Steps.Ready = nil
				}
				v.Steps.No = nil
			}
			_, newErr, onErr := p.run(false)
			stopIs(t, newErr, CodeNobody, "did not pass it on")
			stopIs(t, onErr, CodeNobody, "did not pass it on")
			p.nobodyIn()
		})
	}
	t.Run("no answer at all", func(t *testing.T) {
		p := newPair(t)
		p.new.clock = fast(1)
		p.hub.down = true
		_, err := p.new.Join(t.Context(), Wanted{Name: "My-PC"}, false)
		stopIs(t, err, CodeHub, "cloud account")
		p.nobodyIn()
	})
}

// TestCutAfterTheYes: the list names the new computer, and its program was killed before it had written that down.
func TestCutAfterTheYes(t *testing.T) {
	p := newPair(t)
	p.hub.after = func(side string, l []contract.Signed) []contract.Signed {
		if side == "new" {
			return nil // as if it had never got there
		}
		return l
	}
	if _, newErr, onErr := p.run(false); newErr == nil || onErr != nil {
		t.Fatalf("new: %v, on: %v", newErr, onErr)
	}
	p.hub.after = nil
	p.again()
	came, newErr, onErr := p.run(false)
	if newErr != nil || onErr != nil {
		t.Fatalf("the second run: new %v, on %v", newErr, onErr)
	}
	if n := len(p.on.Disk.List().Machines); n != 2 || p.hub.fresh != 1 || p.newP.keys != 1 {
		t.Errorf("%d machines, %d lists, %d keys: half a machine stayed, or he was asked twice", n, p.hub.fresh, p.newP.keys)
	}
	if came.DeviceID != p.new.Disk.Me() || p.token == "" {
		t.Errorf("came is %+v", came)
	}
}

// TestTakesItsOldPlace: a computer that lost its keys comes in again, and the one from before goes.
func TestTakesItsOldPlace(t *testing.T) {
	p := newPair(t)
	if _, newErr, onErr := p.run(false); newErr != nil || onErr != nil {
		t.Fatal(newErr, onErr)
	}
	old := p.new.Disk.Me()
	if err := signing.DropKeys(p.new.Dir); err != nil {
		t.Fatal(err)
	}
	p.new.Disk = signing.Open(p.new.Dir)
	p.again()
	if _, newErr, onErr := p.run(false); newErr != nil || onErr != nil {
		t.Fatal(newErr, onErr)
	}
	l := p.on.Disk.List()
	if len(l.Machines) != 2 || l.Machines[1].ID == old || l.Machines[1].Name != "My-PC" {
		t.Errorf("the list is %s", jsonOf(l.Machines))
	}
	if !strings.Contains(p.onP.sawAll(), "It takes the place of My-PC from before.") {
		t.Error("nobody was told")
	}
}

// TestRemovedAndBack: a computer that a signed list took off joins again as a new one, with no key from before.
func TestRemovedAndBack(t *testing.T) {
	p := newPair(t)
	if _, newErr, onErr := p.run(false); newErr != nil || onErr != nil {
		t.Fatal(newErr, onErr)
	}
	old := p.on.Disk.List().Machines[1]
	if err := p.on.Remove(t.Context(), "My-PC", Removal{}); err != nil {
		t.Fatal(err)
	}
	p.new.Disk.Hub = p.new.API
	if _ = p.new.Disk.Fresh(t.Context()); !p.new.Disk.Removed() {
		t.Fatal("it does not know that it was removed")
	}
	p.again()
	if _, newErr, onErr := p.run(false); newErr != nil || onErr != nil {
		t.Fatal(newErr, onErr)
	}
	now := p.on.Disk.List().Machines[1]
	if now.ID == old.ID || now.Day == old.Day || now.Seal == old.Seal || now.Yes.Key == old.Yes.Key {
		t.Error("a key that was taken off came back")
	}
}

// TestWasIsOnlyAHint: a new computer cannot take the one off that lets it in, or a server.
func TestWasIsOnlyAHint(t *testing.T) {
	w := signtest.New(t, contract.KindComputer, contract.KindServer)
	l := w.M[0].List()
	side := signing.JoinSide{Name: "computer-1"}
	for _, was := range []string{w.M[0].ID, w.M[1].ID, "dev_none"} {
		next := l
		next.Machines = slices.Clone(l.Machines)
		letIn(&next, "dev_x", side, readyText{Was: was}, 1, w.M[0].ID)
		if len(next.Machines) != 3 {
			t.Errorf("was %s took a machine off", was)
		}
		if n := next.Machines[2].Name; n != "computer-1 2" {
			t.Errorf("the name is %q", n)
		}
	}
	next := l
	next.Machines = slices.Clone(l.Machines)
	letIn(&next, "dev_x", side, readyText{Apart: "managed"}, 1, w.M[0].ID)
	if v := next.Machines[2].Values; v.All || v.Only == nil || len(v.Only) != 0 {
		t.Errorf("a computer that somebody else manages gets %+v", v)
	}
}

// TestTheOnlyComputerAnswersOnce: the program answers one request by itself in the time of a join, however many the hub
// shows; the person then gets that very number, and closing the question does not end it.
func TestTheOnlyComputerAnswersOnce(t *testing.T) {
	p := newPair(t)
	x := newThief(t)
	add := func(id string, at int64) *joinAt {
		v := view{State: "asks", On: []string{"computer-1"}}
		v.Steps.Commit = x.commit(t, id)
		j := &joinAt{v: v, at: at}
		p.hub.reqs[id] = j
		return j
	}
	first, second := add(requestID, 1), add(requestID[:len(requestID)-1]+"8", 2)
	for range 3 {
		if err := p.on.Answer(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if first.v.Steps.Answer == nil || second.v.Steps.Answer != nil {
		t.Fatalf("answered: the first %v, the second %v", first.v.Steps.Answer != nil, second.v.Steps.Answer != nil)
	}
	delete(p.hub.reqs, requestID)
	if err := p.on.Answer(t.Context()); err != nil || second.v.Steps.Answer != nil {
		t.Errorf("a second one in the same time was answered: %v", err)
	}
	two := *second
	two.v.On = []string{"computer-1", "My PC"}
	p.hub.reqs = map[string]*joinAt{requestID: &two}
	p.on.Dir = p.w.M[0].Dir
	if b, ok, err := p.on.Disk.BindJoin(requestID, first.v.Steps.Commit.Commit, false, p.on.clock.now().UnixMilli()); err != nil || !ok || b.Nonce != first.v.Steps.Answer.Nonce {
		t.Errorf("the person got another number than the one that was sent: %v", err)
	}
	if p.onP.sawAll() != "" || len(p.on.Disk.List().Machines) != 1 {
		t.Error("it asked or signed something")
	}
}

// TestTwoOnAnswerNothing: with two computers on, the person chooses where he looks.
func TestTwoOnAnswerNothing(t *testing.T) {
	p := newPair(t)
	j := &joinAt{v: view{State: "asks", On: []string{"computer-1", "My PC"}}}
	j.v.Steps.Commit = newThief(t).commit(t, requestID)
	p.hub.reqs[requestID] = j
	if err := p.on.Answer(t.Context()); err != nil || j.v.Steps.Answer != nil {
		t.Errorf("it answered by itself: %v", err)
	}
}

// TestYesThereFirst: a yes on the other computer takes nothing from the person here. He compares too, and his no counts.
func TestYesThereFirst(t *testing.T) {
	for _, same := range []bool{true, false} {
		p := newPair(t)
		p.newP.late = func(ctx context.Context) bool {
			for p.new.Disk.Me() == "" && ctx.Err() == nil {
				if p.hub.has(2) {
					time.Sleep(50 * time.Millisecond) // the program here has heard of it many times by now
					return same
				}
				time.Sleep(time.Millisecond)
			}
			t.Error("it went on without the person")
			return true
		}
		_, err, _ := p.run(false)
		if same {
			if err != nil || p.new.Disk.Me() == "" {
				t.Errorf("the same: %v", err)
			}
			continue
		}
		stopIs(t, err, CodeNo, "Did you say yes on computer-1? Then remove My-PC there")
		if p.new.Disk.Me() != "" || p.token != "" {
			t.Error("it came in")
		}
	}
}

func TestOneAnswersOnly(t *testing.T) {
	p := newPair(t)
	first, err := p.w.M[0].Newest()
	if err != nil {
		t.Fatal(err)
	}
	x := newThief(t)
	v := view{State: "asks", AnsweredBy: p.w.M[0].ID}
	v.Steps.Commit, v.Steps.Answer = x.commit(t, requestID), &joinAnswer{List: first, Nonce: signing.JoinNonce()}
	p.hub.reqs[requestID] = &joinAt{v: v}
	stopIs(t, p.on.LetIn(context.Background(), requestID), CodeNo, "This is open on this computer already.")
	if p.hub.reqs[requestID].v.Steps.No != nil {
		t.Error("it ended a question that is open elsewhere")
	}
}

func TestJoinWithTheCode(t *testing.T) {
	for name, c := range map[string]struct {
		code    func(w *signtest.World, own string) string
		says    string
		refused bool
	}{
		"right":        {func(_ *signtest.World, own string) string { return own }, "", false},
		"another code": {func(*signtest.World, string) string { return signing.NewCode().Text() }, signing.ErrNotThisCode.Error(), true},
		"too short":    {func(_ *signtest.World, own string) string { return own[:len(own)-1] }, "32", true},
	} {
		t.Run(name, func(t *testing.T) {
			p, own := pairWithCode(t)
			p.newP.code = c.code(p.w, own)
			_, err, _ := p.run(true)
			if c.refused {
				stopIs(t, err, CodeNobody, "Nothing was changed")
				if p.newP.codeNo == nil || !strings.Contains(p.newP.codeNo.Error(), c.says) {
					t.Errorf("the check says %v", p.newP.codeNo)
				}
				if p.new.Disk.Me() != "" || p.token != "" || p.hub.fresh != 0 {
					t.Error("it came in")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := p.on.Disk.Fresh(t.Context()); err != nil || len(p.on.Disk.List().Machines) != 2 {
				t.Errorf("the other computer: %v, %s", err, jsonOf(p.on.Disk.List().Machines))
			}
			if !strings.Contains(strings.Join(p.said, "\n"), "nobody can say whether your cloud account shows the newest state") {
				t.Errorf("it said %q", p.said)
			}
		})
	}
}

// pairWithCode is a pair whose list was begun with a code that the test knows.
func pairWithCode(t *testing.T) (*pair, string) {
	p := newPair(t)
	code := signing.NewCode()
	key, err := code.Keys(signtest.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	first, err := key.SignFirst(signtest.Workspace, p.w.M[0].List())
	if err != nil {
		t.Fatal(err)
	}
	if err := p.w.M[0].Begin(signtest.Workspace, first); err != nil {
		t.Fatal(err)
	}
	p.hub.lists = []contract.Signed{first}
	return p, code.Text()
}

// TestCodeTwiceAtOnce: another computer changed the list in the same moment, and a run is cut after the hub had the list.
func TestCodeTwiceAtOnce(t *testing.T) {
	p, own := pairWithCode(t)
	p.newP.code = own
	moved := false
	p.hub.put = func(l contract.Signed) *contract.Error {
		if moved {
			return nil
		}
		moved = true
		p.hub.lists = append(p.hub.lists, p.w.Next(0, func(l *contract.MachineList) { l.Machines[0].Name = "Air" }))
		return &contract.Error{Code: contract.CodeConflict}
	}
	if _, err, _ := p.run(true); err != nil {
		t.Fatal(err)
	}
	if l := p.new.Disk.List(); l.N != 3 || l.Machines[0].Name != "Air" || p.newP.keys != 1 {
		t.Errorf("list %d, %d keys", l.N, p.newP.keys)
	}

	p, own = pairWithCode(t)
	p.newP.code = own
	if _, err, _ := p.run(true); err != nil {
		t.Fatal(err)
	}
	me := p.new.Disk.Me()
	// lists.json never came to the disk.
	fresh := t.TempDir()
	if err := copyKeys(p.new.Dir, fresh); err != nil {
		t.Fatal(err)
	}
	p.new.Dir, p.new.Disk = fresh, signing.Open(fresh)
	if _, err, _ := p.run(true); err != nil || p.new.Disk.Me() != me || p.hub.fresh != 1 || p.newP.keys != 1 {
		t.Errorf("again: %v, %d lists, %d keys", err, p.hub.fresh, p.newP.keys)
	}
}

func TestReadyHasFolders(t *testing.T) {
	var m map[string]any
	if err := json.Unmarshal([]byte(jsonOf(readyText{Folders: map[string]string{}})), &m); err != nil || len(m) != 1 || m["folders"] == nil {
		t.Errorf("ready is %v", m)
	}
}

// The computer that wants to join names the icon only where the hub says that one can be.
func TestWhereToSayYes(t *testing.T) {
	for _, c := range []struct {
		on, icon []string
		want     string
	}{
		{[]string{"MacBook Air"}, []string{"MacBook Air"}, "On MacBook Air: click Lunafold's icon, or type: lunafold yes"},
		{[]string{"MacBook Air", "My PC"}, []string{"My PC", "MacBook Air"}, "On MacBook Air or My PC: click Lunafold's icon, or type: lunafold yes"},
		{[]string{"nas-desk"}, nil, "On nas-desk: type lunafold yes"},
	} {
		if got := sayYesOn(c.on, c.icon); got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
}
