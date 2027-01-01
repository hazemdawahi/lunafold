package joining

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// Computer is this computer, for each way in.
type Computer struct {
	// API is the hub. The routes that need no token are used without one.
	API  *routerapi.Client
	Dir  string // the state folder
	Disk *signing.Disk
	Ask  Person
	// Say is for the person, beside what Ask shows.
	Say func(string)
	// KeepToken puts the device token where this computer keeps it.
	KeepToken func(ctx context.Context, token string) error
	// Apart says why this computer gets no .env values: somebody else manages it. nil or "": nobody does.
	Apart func(ctx context.Context) string
	// Pull takes what the other machines sent until now, before one of them counts for nothing (trust.md §18). nil: not here.
	Pull func(ctx context.Context) error
	// Values opens the .env values with the key of the recovery code, once this computer is on the list. nil: later.
	Values func(ctx context.Context, sealPrivate string) error

	clock clock // zero: the real one
}

// Wanted is what a new computer says of itself, and its proof that the owner holds the Cloudflare account.
type Wanted struct {
	AccountProof string `json:"accountProof"`
	Name         string `json:"name"`
	OS           string `json:"os"`
	Arch         string `json:"arch"`
	AppVersion   string `json:"appVersion"`
	RoomBytes    *int64 `json:"roomBytes,omitempty"`
}

// Came is what the caller needs once this computer is in. TotalBytes and Plan are the hub's word, for showing alone.
type Came struct {
	DeploymentID string
	DeviceID     string
	Name         string
	Space        contract.ListSpace
	TotalBytes   int64
	Plan         string
	// Place is where the folder lies on the computer that began, below its home folder; "": not known.
	Place  string
	MadeOn string
	MadeAt int64
}

func (c *Computer) clocks() clock {
	if c.clock.now == nil {
		return realClock
	}
	return c.clock
}

type opened struct {
	RequestID    string `json:"requestId"`
	DeploymentID string `json:"deploymentId"`
	DeviceID     string `json:"deviceId"`
}

// proofWait is how long a hub may not know yet what Cloudflare was told a moment ago.
const proofWait = time.Minute

// Join brings this computer in: with a yes on another one, or with the recovery code. withCode: the person wants the code.
// A run that was cut starts again. When its keys got onto the list meanwhile, nobody says yes a second time.
func (c *Computer) Join(ctx context.Context, w Wanted, withCode bool) (came Came, err error) {
	defer func() { err = c.ended(came.Name+" is in.", err) }()
	// A file that cannot be read now is no missing one: new keys in its place would lose this computer its place (trust.md §10.1).
	if err := c.Disk.Problem(); err != nil && !errors.Is(err, signing.ErrNoList) && !errors.Is(err, signing.ErrTwoLists) {
		fix := "look at the rights of that file. Is it broken? Delete it, then: " + again
		if errors.Is(err, signing.ErrUpdate) {
			fix = again + "@latest"
		}
		return came, &Stop{"unreadable", c.Disk.Words(), fix}
	}
	if of := c.Disk.CopyOf(); of.ID != "" { // that one goes on, and this one takes nobody's place (trust.md §1)
		c.Say("Another computer with this one's key is on as " + of.Name + ", and goes on as it is. This one comes in as a new computer.")
	} else if c.Disk.Me() != "" {
		came, err := c.token(ctx)
		if err == nil {
			_ = c.Disk.Fresh(ctx) // it can see now whether the hub has another list than this computer
		}
		if err == nil && !errors.Is(c.Disk.Problem(), signing.ErrTwoLists) || err != nil && !contract.IsCode(err, contract.CodeUnauthorized) {
			return came, hubSays(err)
		}
		// It is on a list that this hub does not have: another workspace, a new first list of this one, or a second list beside
		// its own (trust.md §11.5).
	}
	keys, err := signing.NewKeys(c.Dir)
	if err != nil {
		return came, err
	}
	w.Name = plainName(w.Name)
	claim := signing.JoinNonce()
	o, err := c.open(ctx, w, claim)
	if err != nil {
		return came, err
	}
	n := &newcomer{Computer: c, w: w, o: o, keys: keys, r: newRequest(c.API, o.RequestID, claim, c.clocks(), c.Say)}
	// A try before this one got its keys onto the list, and the person took them off again, as the screen had told him.
	if lists, err := allLists(ctx, n.r, 0); err == nil && keys.Gone(o.DeploymentID, lists) {
		if n.keys, err = signing.OtherNewKeys(c.Dir); err != nil {
			return came, err
		}
	}
	if err := n.run(ctx, withCode); err != nil {
		why := "person"
		if n.differ {
			why = "number"
		}
		n.r.end(ctx, why)
		return came, err
	}
	if came, err = c.token(ctx); err != nil {
		return came, hubSays(err)
	}
	var v view
	if n.r.call(ctx, http.MethodGet, "", nil, &v) == nil && v.Space != nil {
		came.TotalBytes, came.Plan = v.Space.TotalBytes, string(v.Plan)
	}
	return came, nil
}

func (c *Computer) open(ctx context.Context, w Wanted, claim string) (o opened, err error) {
	body := contract.JoinAsk{OS: contract.OS(w.OS), Arch: contract.Arch(w.Arch), AppVersion: w.AppVersion, ClaimSHA256: hexHash(claim),
		AccountProof: w.AccountProof, RoomBytes: w.RoomBytes}
	k := c.clocks()
	for end := k.now().Add(proofWait); ; {
		_, err = c.API.Do(ctx, routerapi.Request{Method: http.MethodPost, Path: "/v1/join-requests", Body: body, NoAuth: true, Retry: true}, &o)
		if !contract.IsCode(err, contract.CodeCodeInvalid) {
			break
		}
		if !k.now().Before(end) {
			return o, &Stop{CodeProof, "Your hub does not know this computer's proof yet.", again}
		}
		if err := k.sleep(ctx, contract.JoinPollMs*time.Millisecond); err != nil {
			return o, err
		}
	}
	if contract.IsCode(err, contract.CodeInvalidRequest) || contract.IsCode(err, contract.CodeNotFound) { // it knows no request without a number
		return o, &Stop{"older", "The hub in your Cloudflare account is from an older Lunafold and cannot be taken over. Your files stay where they are.",
			"set up a new one: npx lunafold uninstall on each computer, then " + again + " init --new on this one. Delete the old hub when you have looked at your files"}
	}
	var e *contract.Error
	if err == nil && o.DeviceID != deviceOf(o.RequestID) {
		return o, &Stop{CodeHub, "Your cloud account answered with something else. Nothing was changed.", again}
	}
	if errors.As(err, &e) && e.Code == contract.CodeInvalidState {
		switch e.Details["state"] {
		case "no_list":
			return o, &Stop{"no_list", "Setup of your other computer is not finished yet.", "finish it there, then run " + again + " here again. Is nothing open there? Run " + again + " there first"}
		case "disk_too_small":
			return o, &Stop{"disk_too_small", "Your files do not fit on this computer's disk. Nothing was changed.", "make room, then run " + again + " again"}
		}
	}
	return o, hubSays(err)
}

// deviceOf is the id that the computer of a request gets, on each side by itself.
func deviceOf(request string) string { return "dev_" + strings.TrimPrefix(request, "jrq_") }

// plainName is name in the form that a list takes (trust.md §3.1).
func plainName(name string) string {
	name = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == ' ' || r == '_' {
			return r
		}
		return '-'
	}, name)
	if name = strings.TrimSpace(name[:min(len(name), contract.DeviceNameMaxChars)]); name == "" {
		return "computer"
	}
	return name
}

// hubSays gives an answer of the hub that this computer cannot go on with a sentence.
func hubSays(err error) error {
	if err == nil || errors.Is(err, context.Canceled) {
		return err
	}
	var e *contract.Error
	if contract.IsCode(err, contract.CodePlatformQuotaExceeded) {
		return &Stop{CodeHub, "Your hub rests: Cloudflare's limit for today is reached.", "after 00:00 UTC, run " + again + " again"}
	}
	if routerapi.Unreachable(err) {
		return &Stop{CodeHub, "Your cloud account does not answer. Nothing was changed.", "try again in a moment: " + again}
	}
	if errors.As(err, &e) {
		return &Stop{CodeHub, "Your cloud account did not take this: " + e.Message + ".", again}
	}
	return err
}

// token gets the device token with this computer's own key (trust.md §10.2), and says what came of the join.
func (c *Computer) token(ctx context.Context) (Came, error) {
	if err := signing.Renew(ctx, c.API, c.Disk, HostOf(c.API.BaseURL), c.clocks().now().UnixMilli(), c.KeepToken); err != nil {
		return Came{}, err
	}
	return c.came(), nil
}

// HostOf is the hub's host as it knows itself, with a port that is not the usual one.
func HostOf(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	host := strings.ToLower(u.Host)
	if u.Scheme == "https" {
		host = strings.TrimSuffix(host, ":443")
	}
	return host
}

// came is read from the list alone: a hub that lies chooses no folder for this computer.
func (c *Computer) came() Came {
	l := c.Disk.List()
	out := Came{DeploymentID: c.Disk.Workspace(), DeviceID: c.Disk.Me()}
	if len(l.Spaces) > 0 {
		out.Space = l.Spaces[0]
	}
	for _, m := range l.Machines {
		if m.ID == out.DeviceID {
			out.Name = m.Name
		} else if m.Kind == contract.KindComputer && (out.MadeOn == "" || m.Since < out.MadeAt) {
			out.MadeOn, out.MadeAt = m.Name, m.Since
			out.Place = below(m.Folders[out.Space.ID])
		}
	}
	return out
}

// below is the part of a folder's path after the home folder of its computer: "dev" of /Users/ana/dev. "" for any other.
func below(folder string) string {
	parts := strings.Split(strings.ReplaceAll(folder, `\`, "/"), "/")
	home := len(parts) > 3 && (parts[0] == "" || len(parts[0]) == 2 && parts[0][1] == ':') && slices.Contains([]string{"users", "home"}, strings.ToLower(parts[1]))
	if !home || slices.ContainsFunc(parts[2:], func(p string) bool { return strings.HasPrefix(p, ".") || p == "" }) {
		return ""
	}
	return strings.Join(parts[3:], "/")
}

// newcomer is one try to come in.
type newcomer struct {
	*Computer
	w    Wanted
	o    opened
	keys *signing.Keys
	r    *request
	// differ: the person said that the numbers are not the same.
	differ bool
}

// sayYesOn says what to do on a computer that is on. icon are those where Lunafold's icon can be, by the hub's word: the command
// works on each of them.
func sayYesOn(on, icon []string) string {
	where := "On " + strings.Join(on, " or ") + ": "
	if slices.ContainsFunc(on, func(name string) bool { return !slices.Contains(icon, name) }) {
		return where + "type lunafold yes"
	}
	return where + "click Lunafold's icon, or type: lunafold yes"
}

// names are those that can be a computer's on a list: the hub says them, and they stand on the page that alone counts.
func names(said []string) (out []string) {
	for _, n := range said {
		if len(out) < 5 && plainName(n) == n {
			out = append(out, yes.Name(n))
		}
	}
	if len(said) > 0 && len(out) == 0 {
		return []string{"your other computer"}
	}
	return out
}

var differ = "try once more: " + again + ". If it happens again, change the password of your Cloudflare account"

func (n *newcomer) side() signing.JoinSide {
	return signing.JoinSide{Day: n.keys.Day(), Seal: n.keys.Seal(), Name: n.w.Name}
}

// others are the computers that the hub calls on, without this one: before its key was gone it was one of them itself, and nobody can
// say yes on a computer to itself. A copy has the name of another one, which can.
func (n *newcomer) others(on []string) []string {
	if n.Disk.CopyOf().ID != "" {
		return on
	}
	own := n.Disk.Name()
	return slices.DeleteFunc(slices.Clone(on), func(name string) bool { return own != "" && name == own })
}

func (n *newcomer) run(ctx context.Context, withCode bool) error {
	nonce := signing.JoinNonce()
	commit, err := signing.JoinCommit(n.o.DeploymentID, n.o.RequestID, n.side(), nonce)
	if err != nil {
		return err
	}
	if err := n.r.put(ctx, "commit", joinCommit{Name: n.w.Name, Day: n.keys.Day(), Seal: n.keys.Seal(), Commit: commit}); err != nil {
		return hubSays(err)
	}
	var first view
	if err := n.r.watch(ctx, func(v view) (bool, error) { first = v; return true, nil }); err != nil {
		return hubSays(err)
	}
	if withCode {
		return n.byCode(ctx)
	}
	answered := func(v view) (bool, error) {
		if v.Steps.No != nil {
			return false, &Stop{CodeNo, "Your other computer said no. Nothing was changed.", ""}
		}
		first = v
		return v.Steps.Answer != nil, nil
	}
	watch := func(ctx context.Context) error { return n.r.watch(ctx, answered) }
	// The code is the second choice, and the first one only when no computer is on (trust.md §15.3).
	var asked, watched error
	var person bool
	if len(n.others(first.On)) == 0 {
		var code signing.RecoveryKey
		var lists []contract.Signed
		asked, watched, person = beside(ctx, func(ctx context.Context) (err error) {
			code, lists, err = n.code(ctx, "Your hub says that no computer of yours is on.", "Is one on? Open Lunafold there: that is the safer way.")
			return err
		}, watch)
		if person && asked == nil {
			return n.withCode(ctx, code, lists)
		}
	} else {
		title := sayYesOn(names(n.others(first.On)), names(first.Icon))
		asked, watched, person = beside(ctx, func(ctx context.Context) error {
			_, err := n.Ask.Show(ctx, yes.Screen{Title: title, Lines: []string{"It asks there whether " + n.w.Name + " may join."}, Buttons: []string{"No computer is on? Use your recovery code"}})
			return err
		}, watch)
		if person && asked == nil {
			return n.byCode(ctx)
		}
	}
	if person {
		return asked
	}
	if watched != nil {
		return hubSays(watched)
	}
	return n.byNumber(ctx, first, nonce)
}

// byNumber goes on once the other computer is bound to its list and its random number.
func (n *newcomer) byNumber(ctx context.Context, v view, nonce string) error {
	theirs := *v.Steps.Answer
	list, hash, err := signing.ReadList(n.o.DeploymentID, theirs.List)
	if err != nil {
		return fmt.Errorf("the other computer's list of machines: %w", err)
	}
	other := "your other computer"
	if i := slices.IndexFunc(list.Machines, func(m contract.Machine) bool { return m.ID == v.AnsweredBy }); i >= 0 {
		other = list.Machines[i].Name // the number says whether this list is true
	}
	// A join never brings back whom this computer took off (trust.md §11.5).
	if off, err := n.Disk.Dropped(list); err != nil {
		return err
	} else if len(off) > 0 {
		return &Stop{CodeNo, off[0].Name + " is on the list of " + other + ", and you removed it here.", "remove it on " + other + " first, then type once more: " + again}
	}
	if err := n.r.put(ctx, "open", joinOpen{Nonce: nonce}); err != nil {
		return hubSays(err)
	}
	// It is on that list already: a run before this one was cut after the yes.
	here := slices.ContainsFunc(list.Machines, func(m contract.Machine) bool { return m.Day == n.keys.Day() && m.Seal == n.keys.Seal() })
	ready := readyText{Folders: map[string]string{}}
	if !here {
		key, err := n.Ask.MakeKey(ctx, yes.Who{Workspace: n.o.DeploymentID, ID: n.o.DeviceID, Name: n.w.Name, Space: spaceName(list.Spaces)})
		if err != nil {
			return err
		}
		ready.Yes = &key
		ready.Was = n.Disk.Was(list)
		if n.Apart != nil {
			ready.Apart = n.Apart(ctx)
		}
	}
	text, err := json.Marshal(ready)
	if err != nil {
		return err
	}
	word, err := n.keys.SignJoin(n.o.DeploymentID, n.o.RequestID, string(text))
	if err != nil {
		return err
	}
	if err := n.r.put(ctx, "ready", joinReady{Ready: word}); err != nil {
		return hubSays(err)
	}

	number, err := signing.JoinNumber(n.o.DeploymentID, n.o.RequestID, n.side(), hash, nonce, theirs.Nonce)
	if err != nil {
		return err
	}
	// The hub says that the other computer said yes, or no. A yes takes nothing from the person here: he compares too.
	in := func(v view) (bool, error) {
		switch {
		case v.State == stateIn:
			return true, nil
		case v.Steps.No == nil:
			return false, nil
		case v.Steps.No.Why == "person":
			return false, &Stop{CodeNo, other + " said no. Nothing was changed.", ""}
		}
		return false, &Stop{CodeNo, "The numbers were not the same, so nobody was let in.", differ}
	}
	button := 0
	asked, watched, person := beside(ctx, func(ctx context.Context) (err error) {
		button, err = n.Ask.Show(ctx, yes.Screen{Title: number, Lines: []string{sayYesOn([]string{other}, v.Icon), "Does it show the same number? Say yes there, and here.",
			"Only its own window counts: the address begins with localhost, and it asks for your finger or password. A number on any other page is false."},
			Buttons: []string{"The same", "Not the same"}})
		return err
	}, func(ctx context.Context) error {
		return n.r.watch(ctx, func(v view) (bool, error) { _, err := in(v); return false, err })
	})
	if !person {
		return hubSays(watched)
	}
	if asked != nil {
		return asked
	}
	if button != 0 {
		n.differ = true
		return &Stop{CodeNo, "The numbers were not the same, so nothing was changed here. Did you say yes on " + other + "? Then remove " + n.w.Name + " there.", differ}
	}
	if here {
		return n.Disk.Begin(n.o.DeploymentID, theirs.List)
	}
	n.Ask.Tell("Now say yes on " + other + ".")
	if err := n.r.watch(ctx, in); err != nil {
		return hubSays(err)
	}
	return n.take(ctx, theirs.List, *ready.Yes, other)
}

// take begins with the list whose number the person compared. What follows it has to name this computer, with its own keys.
func (n *newcomer) take(ctx context.Context, first contract.Signed, key contract.MachineYes, other string) error {
	wrong := &Stop{CodeHub, other + " said yes, but what came here is something else. Nothing was changed.", again}
	next, err := allLists(ctx, n.r, first.List)
	if err != nil {
		return hubSays(err)
	}
	// Up to the first one that names this computer: another list may have come after it already.
	mine := func(s contract.Signed) bool {
		l, _, err := signing.ReadList(n.o.DeploymentID, s)
		return err == nil && slices.ContainsFunc(l.Machines, func(m contract.Machine) bool {
			return m.ID == n.o.DeviceID && m.Kind == contract.KindComputer && m.Day == n.keys.Day() && m.Seal == n.keys.Seal() && m.Yes != nil && *m.Yes == key
		})
	}
	i := slices.IndexFunc(next, mine)
	if i < 0 {
		return wrong
	}
	lists := append([]contract.Signed{first}, next[:i+1]...)
	if err := n.Disk.Begin(n.o.DeploymentID, lists...); errors.Is(err, signing.ErrUnreadable) {
		return err
	} else if err != nil {
		return wrong
	}
	return nil
}

func (n *newcomer) byCode(ctx context.Context) error {
	code, lists, err := n.code(ctx, "Your recovery code lets this computer in.", "Or open Lunafold on another computer of yours and say yes there.")
	if err != nil {
		return err
	}
	return n.withCode(ctx, code, lists)
}

// code asks for the recovery code until it is the one that vouches for the lists of the hub.
func (n *newcomer) code(ctx context.Context, title, safer string) (key signing.RecoveryKey, lists []contract.Signed, err error) {
	var down error
	err = n.Ask.Code(ctx, title, []string{"Paste your recovery code here, and nowhere else.", safer, "No code and no other computer? " + contract.SetupCommand("--recover")}, func(text string) error {
		down = nil
		code, err := signing.ParseCode(text)
		if err != nil {
			return err
		}
		if key, err = code.Keys(n.o.DeploymentID); err != nil {
			return err
		}
		all, err := allLists(ctx, n.r, 0)
		if err != nil {
			down = hubSays(err)
			return down
		}
		lists, err = key.Lists(n.o.DeploymentID, all)
		return err
	})
	return key, lists, err
}

// withCode adds this computer to the newest list, signed by the code (trust.md §16.1).
func (n *newcomer) withCode(ctx context.Context, code signing.RecoveryKey, lists []contract.Signed) error {
	var key *contract.MachineYes
	who := chosen{seen: map[string]bool{}, out: map[string]bool{}, lost: map[string]bool{}}
	for range contract.TrustRetriesMax {
		last, _, err := signing.ReadList(n.o.DeploymentID, lists[len(lists)-1])
		if err != nil {
			return err
		}
		was := n.Disk.Was(last)
		// A run before this one was cut after the hub had its list.
		if !slices.ContainsFunc(last.Machines, func(m contract.Machine) bool { return m.Day == n.keys.Day() && m.Seal == n.keys.Seal() }) {
			if err := n.whoComes(ctx, last, who); err != nil {
				return err
			}
			if key == nil {
				k, err := n.Ask.MakeKey(ctx, yes.Who{Workspace: n.o.DeploymentID, ID: n.o.DeviceID, Name: n.w.Name, Space: spaceName(last.Spaces)})
				if err != nil {
					return err
				}
				key = &k
			}
			now := n.clocks().now().UnixMilli()
			ready := readyText{Folders: map[string]string{}, Yes: key}
			if n.Apart != nil {
				ready.Apart = n.Apart(ctx)
			}
			next, err := code.SignNext(n.o.DeploymentID, lists[len(lists)-1], now, func(l *contract.MachineList) {
				for _, m := range l.Machines {
					if who.lost[m.ID] {
						l.Lost = append(l.Lost, m.ID)
					}
				}
				l.Machines = slices.DeleteFunc(l.Machines, func(m contract.Machine) bool { return who.out[m.ID] })
				for i := range l.Machines {
					if m := &l.Machines[i]; m.Kind == contract.KindServer { // an older list can name a right that he took back since
						m.Values = contract.ValuesScope{Only: []contract.ValuesProject{}}
					}
				}
				letIn(l, n.o.DeviceID, n.side(), ready, now, "")
			})
			if err != nil {
				return err
			}
			if err := n.r.PutList(ctx, next); contract.IsCode(err, contract.CodeConflict) {
				all, err := allLists(ctx, n.r, 0) // another computer changed something a moment before
				if err == nil {
					lists, err = code.Lists(n.o.DeploymentID, all)
				}
				if err != nil {
					return hubSays(err)
				}
				continue
			} else if err != nil {
				return hubSays(err)
			}
			lists = append(slices.Clone(lists), next)
		}
		old := ""
		if i := slices.IndexFunc(last.Machines, func(m contract.Machine) bool { return m.ID == was }); i >= 0 {
			old = last.Machines[i].Name
		}
		if err := n.Disk.Begin(n.o.DeploymentID, lists...); err != nil {
			return err
		}
		if old != "" { // the code takes nobody off: whoever has it alone sees only what the hub shows
			n.Say("This computer was " + old + " before, which is still on your list. Once your files are here, take it off: lunafold remove \"" + old + "\"")
		}
		n.Say("No other computer was on, so nobody can say whether your cloud account shows the newest state.")
		return n.openValues(ctx, code)
	}
	return signing.ErrMoved
}

const takeOut = "Take out "

// chosen is what the person said about the machines of the hub's list, by their ids: whom he has seen, who is out, and which of these he lost.
type chosen struct{ seen, out, lost map[string]bool }

// day is the day of ms, with its year when that is another one.
func (c *Computer) day(ms int64) string {
	at := time.UnixMilli(ms)
	if at.Year() != c.clocks().now().Year() {
		return at.Format("January 2, 2006")
	}
	return at.Format("January 2")
}

// whoComes shows who comes along, since the hub can show an older list, with a machine on it that he removed since
// (trust.md §16.1). A name that he has seen is not asked about again. Whom this computer took off is out before he looks.
//
// Whoever is taken out was lost or was removed before, and only the person knows which. What a lost one wrote is his: it comes. What one wrote
// that he removed can be of whoever had it then, and an old list of the hub would bring it back.
func (n *newcomer) whoComes(ctx context.Context, l contract.MachineList, who chosen) error {
	off, err := n.Disk.Dropped(l)
	if err != nil {
		return err
	}
	for _, m := range off {
		if !who.out[m.ID] {
			who.out[m.ID] = true
			n.Say(m.Name + " was removed here, so it does not come along.")
		}
	}
	was := n.Disk.Was(l)
	for {
		// The computer that this one was stays until this one has its files, so it has no button.
		var names, buttons, ids []string
		asked := true
		for _, m := range l.Machines {
			if who.out[m.ID] {
				continue
			}
			names = append(names, m.Name+", since "+n.day(m.Since))
			if m.ID != was {
				asked = asked && who.seen[m.ID]
				buttons, ids = append(buttons, takeOut+m.Name), append(ids, m.ID)
			}
		}
		if asked {
			return nil
		}
		i, err := n.Ask.Show(ctx, yes.Screen{Title: "Who comes along?", Lines: []string{"These machines come along: " + strings.Join(names, "; ") + ".",
			"Did you remove one of them, or lose it? Take it out here."}, Buttons: append(buttons, "All of these are mine")})
		if err != nil {
			return err
		}
		if i < len(ids) {
			name := strings.TrimPrefix(buttons[i], takeOut)
			// The two are easy to take for each other. The wrong one costs all files of a lost computer, or lets in what a thief wrote.
			why, err := n.Ask.Show(ctx, yes.Screen{Title: takeOut + name, Lines: []string{
				"Did you take it out before, also because it was lost or stolen? Then nothing of it comes here.",
				"Is it lost or broken now? Then what it wrote until now comes to this computer."},
				Buttons: []string{"I took it out before", "It is lost or broken now", "Back"}})
			if err == nil && why == 0 {
				var sure int
				if sure, err = n.Ask.Show(ctx, yes.Screen{Title: takeOut + name, Lines: []string{
					"Then files that only " + name + " had sent do not come to this computer. You cannot change that later."},
					Buttons: []string{"Leave them out", "Back"}}); sure > 0 {
					continue
				}
			}
			if err != nil {
				return err
			}
			if why < 2 {
				who.out[ids[i]], who.lost[ids[i]] = true, why == 1
			}
			continue
		}
		for _, id := range ids {
			who.seen[id] = true
		}
	}
}

// openValues does not hold the join up: this computer is in, and the copies stay at the hub.
func (n *newcomer) openValues(ctx context.Context, code signing.RecoveryKey) error {
	if n.Values == nil {
		return nil
	}
	private, err := code.SealPrivate()
	if err == nil {
		// The copies are given to a device of the list alone, so its token comes first.
		if _, err = n.token(ctx); err == nil {
			err = n.Values(ctx, private)
		}
	}
	if err != nil {
		n.Say("Your .env values did not come back yet: " + statustext.Why(err) + ". Try again: lunafold yes --code. They also come by themselves when another computer of yours is on. Keep your recovery code.")
	}
	return nil
}

// letIn adds a new computer to a list, in the place of the one that it was before. me is the computer that says yes.
func letIn(l *contract.MachineList, id string, s signing.JoinSide, ready readyText, at int64, me string) {
	if ready.Was != "" && ready.Was != me {
		l.Machines = slices.DeleteFunc(l.Machines, func(m contract.Machine) bool { return m.ID == ready.Was && m.Kind == contract.KindComputer })
	}
	m := contract.Machine{ID: id, Name: freeName(*l, s.Name), Kind: contract.KindComputer, Since: at, Day: s.Day, Seal: s.Seal, Yes: ready.Yes, Values: contract.ValuesScope{All: true}}
	if len(ready.Folders) > 0 {
		m.Folders = ready.Folders
	}
	if ready.Apart != "" {
		m.Values = contract.ValuesScope{Only: []contract.ValuesProject{}}
	}
	l.Machines = append(l.Machines, m)
}

// freeName is name, with a 2 or more behind it when a machine has it already.
func freeName(l contract.MachineList, name string) string {
	taken := func(name string) bool {
		return slices.ContainsFunc(l.Machines, func(m contract.Machine) bool { return strings.EqualFold(m.Name, name) })
	}
	free := name
	for i := 2; taken(free); i++ {
		end := fmt.Sprintf(" %d", i)
		free = name[:min(len(name), contract.DeviceNameMaxChars-len(end))] + end
	}
	return free
}
