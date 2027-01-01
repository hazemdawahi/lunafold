// Package joining brings a machine into the workspace (trust.md §4 and §14 to §18): the first computer with its recovery code,
// another one with the number that both screens show or with the code, a server over the owner's own SSH, and the way out
// again. The hub only passes things on. What lets a machine in is a list that a computer of the owner signed.
package joining

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// Person is the owner at this computer; yes.Asker has it.
type Person interface {
	Show(ctx context.Context, s yes.Screen) (button int, err error)
	ShowCode(ctx context.Context, code string) error
	Code(ctx context.Context, title string, lines []string, check func(code string) error) error
	MakeKey(ctx context.Context, who yes.Who) (contract.MachineYes, error)
	Change(ctx context.Context, d *signing.Disk, q yes.Question, change func(*contract.MachineList) error) error
	Tell(text string, more ...string)
	End(text string)
}

// Stop is why nothing came of it: a word for the program that called, one sentence, and one step for the person.
type Stop struct{ Code, What, Fix string }

func (s *Stop) Error() string { return s.What }

const (
	// CodeNo: the person said no, or the numbers differed. CodeNobody: nobody answered in time.
	CodeNo     = "no"
	CodeNobody = "nobody"
	// CodeProof: the hub does not know the proof of the Cloudflare account.
	CodeProof = "proof"
	// CodeTaken: another computer began first.
	CodeTaken = "taken"
	// CodeScreen: there is no page and no terminal for what only the person may see.
	CodeScreen = "no_screen"
	// CodeRoom: the server has too little room.
	CodeRoom = "no_room"
	// CodeRemoved: a signed list says that this computer was taken off.
	CodeRemoved = "removed"
	// CodeHub: the hub did not answer, or gave what does not check out.
	CodeHub = "hub"
)

var again = contract.SetupCommand("")

// stopOf puts what the page or the terminal answers in words for the program that called.
func stopOf(err error) error {
	var s *Stop
	switch {
	case err == nil || errors.As(err, &s):
		return err
	case errors.Is(err, yes.ErrNo):
		return &Stop{CodeNo, "You said no. Nothing was changed.", ""}
	case errors.Is(err, yes.ErrClosed):
		return &Stop{CodeNobody, "Nobody answered. Nothing was changed.", again}
	case errors.Is(err, yes.ErrNoTerminal):
		return &Stop{CodeScreen, "This needs you at this computer.", "run " + again + " in a terminal of your own"}
	}
	return err
}

// ended is stopOf, and leaves on the page how it ended: done, or what the Stop says.
func (c *Computer) ended(done string, err error) error {
	err = stopOf(err)
	var s *Stop
	if errors.As(err, &s) {
		done = s.What
	} else if err != nil {
		return err
	}
	c.Ask.End(done)
	return err
}

// What goes over the wire is the contract's (trust.md §15.2). Only the steps of a view count, and each of them is checked; the
// rest is shown.
type (
	joinCommit = contract.JoinCommit
	joinAnswer = contract.JoinAnswer
	joinOpen   = contract.JoinOpen
	joinReady  = contract.JoinReady
	joinNo     = contract.JoinNo
	readyText  = contract.JoinReadyText
	view       = contract.JoinView
)

func sideOf(c joinCommit) signing.JoinSide {
	return signing.JoinSide{Day: c.Day, Seal: c.Seal, Name: c.Name}
}

const (
	stateIn    = "in"
	stateNo    = "no"
	stateEnded = "ended"
)

// request is one join at the hub. A new computer has a claim, the other one its token.
type request struct {
	api   *routerapi.Client
	id    string
	claim string
	pause func(ctx context.Context, d time.Duration) error
	say   func(string)
	until time.Time
	now   func() time.Time
}

func newRequest(api *routerapi.Client, id, claim string, c clock, say func(string)) *request {
	return &request{api: api, id: id, claim: claim, pause: c.sleep, now: c.now, say: say, until: c.now().Add(contract.JoinRequestTtlMs * time.Millisecond)}
}

func (r *request) call(ctx context.Context, method, path string, body, out any) error {
	_, err := r.api.Do(ctx, routerapi.Request{Method: method, Path: "/v1/join-requests/" + r.id + path, Body: body, NoAuth: r.claim != "", Claim: r.claim, Retry: true}, out)
	return err
}

func (r *request) put(ctx context.Context, step string, body any) error {
	return r.call(ctx, http.MethodPut, "/steps/"+step, body, nil)
}

// end tells the other side that nothing comes of it. It has a little time of its own: the person may have pressed Ctrl-C.
func (r *request) end(ctx context.Context, why string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	_ = r.put(ctx, "no", joinNo{Why: why})
}

var errEnded = &Stop{CodeNobody, "Nobody said yes in time, or your cloud account did not pass it on. Nothing was changed.", again}

// watch asks how the request stands until done says so. It ends by this computer's own clock, so a hub that always says
// "wait" holds nobody up for longer, and one that does not answer is said once.
func (r *request) watch(ctx context.Context, done func(view) (bool, error)) error {
	silent := 0
	for {
		var v view
		err := r.call(ctx, http.MethodGet, "", nil, &v)
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err == nil:
			silent = 0
			if ok, err := done(v); ok || err != nil {
				return err
			}
			if v.State == stateEnded {
				return errEnded
			}
		case !passes(err):
			return err
		default:
			if silent++; silent == 2 {
				r.say("Your cloud account does not answer right now. Trying again.")
			}
		}
		if !r.now().Before(r.until) {
			return errEnded
		}
		if err := r.pause(ctx, contract.JoinPollMs*time.Millisecond); err != nil {
			return err
		}
	}
}

// passes: the hub may answer the same question in a moment.
func passes(err error) bool {
	var e *contract.Error
	return routerapi.Unreachable(err) || errors.As(err, &e) && e.Retryable
}

// Lists and PutList make the request a signing.Hub for a computer that has no token yet.
func (r *request) Lists(ctx context.Context, after int64) ([]contract.Signed, bool, error) {
	var out struct {
		Lists []contract.Signed `json:"lists"`
		More  bool              `json:"more"`
	}
	err := r.call(ctx, http.MethodGet, "/trust?after="+strconv.FormatInt(after, 10), nil, &out)
	return out.Lists, out.More, err
}

func (r *request) PutList(ctx context.Context, l contract.Signed) error {
	return r.call(ctx, http.MethodPut, "/trust/"+strconv.FormatInt(l.List, 10), l, nil)
}

// allLists are those with a number above after.
func allLists(ctx context.Context, h signing.Hub, after int64) ([]contract.Signed, error) {
	var all []contract.Signed
	for {
		lists, more, err := h.Lists(ctx, after)
		if err != nil {
			return nil, err
		}
		all = append(all, lists...)
		if !more || len(lists) == 0 {
			return all, nil
		}
		last := lists[len(lists)-1].List
		if last <= after {
			return nil, fmt.Errorf("the lists of machines came in no order")
		}
		after = last
	}
}

// beside runs ask, which waits for the person, and watch, which waits for the other side. The first that ends takes the other
// one back. asked is what the person's part gave, also when both ended at once.
func beside(ctx context.Context, ask, watch func(context.Context) error) (asked, watched error, person bool) {
	ctx, cancel := yes.Until(ctx)
	defer cancel()
	a, w := make(chan error, 1), make(chan error, 1)
	go func() { a <- ask(ctx) }()
	go func() { w <- watch(ctx) }()
	select {
	case asked = <-a:
		cancel()
		return asked, <-w, true
	case watched = <-w:
		cancel()
		asked = <-a
		return asked, watched, asked == nil // he had pressed already
	}
}

type clock struct {
	now   func() time.Time
	sleep func(ctx context.Context, d time.Duration) error
}

var realClock = clock{time.Now, func(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}}

func hexHash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}
