//go:build !windows

package serverpower

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/machinepower/fakecloud"
)

// users is what the stand-in of AWS knows about the start key's user, in $HOME/iam.json.
type users struct {
	User, Policy bool
	Keys         []string
	Made         int
	// Slow: a new key is made, and then the tool does not end by itself.
	Slow bool
}

// iam answers as the commands that startkey runs with aws.
func iam(args []string) int {
	home := os.Getenv("HOME")
	line, _ := json.Marshal(fakecloud.Call{Pid: os.Getpid(), Tool: "aws", Args: args})
	log, err := os.OpenFile(filepath.Join(home, "fakecloud.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return 99
	}
	_, _ = log.Write(append(line, '\n'))
	var u users
	file := filepath.Join(home, "iam.json")
	if raw, err := os.ReadFile(file); err == nil && json.Unmarshal(raw, &u) != nil {
		return 99
	}
	fail := func(word string) int {
		fmt.Fprintf(os.Stderr, "aws: [ERROR]: An error occurred (%s) when calling the operation: no\n", word)
		return 254
	}
	slow := false
	switch args[1] {
	case "describe-volumes":
		fmt.Println("[]")
	case "create-user":
		if u.User {
			return fail("EntityAlreadyExists")
		}
		u.User = true
	case "put-user-policy":
		u.Policy = true
	case "list-access-keys":
		if !u.User {
			return fail("NoSuchEntity")
		}
		_ = json.NewEncoder(os.Stdout).Encode(append([]string{}, u.Keys...))
	case "create-access-key":
		if len(u.Keys) == 2 {
			return fail("LimitExceeded")
		}
		u.Made++
		id := fmt.Sprintf("AKIAIOSFODNN7EXAMP%02d", u.Made)
		u.Keys = append(u.Keys, id)
		slow = u.Slow
		_ = json.NewEncoder(os.Stdout).Encode(map[string]string{"id": id, "secret": secret})
	case "delete-access-key":
		i := slices.Index(u.Keys, args[slices.Index(args, "--access-key-id")+1])
		if i < 0 {
			return fail("NoSuchEntity")
		}
		u.Keys = slices.Delete(u.Keys, i, i+1)
	case "delete-user-policy":
		if !u.Policy {
			return fail("NoSuchEntity")
		}
		u.Policy = false
	case "delete-user":
		if !u.User {
			return fail("NoSuchEntity")
		}
		u.User = false
	default:
		return 98
	}
	raw, _ := json.Marshal(u)
	if os.WriteFile(file+".new", raw, 0o600) != nil || os.Rename(file+".new", file) != nil {
		return 99
	}
	if slow {
		time.Sleep(time.Hour)
	}
	return 0
}

func (g *rig) users() (u users) {
	g.t.Helper()
	raw, err := os.ReadFile(filepath.Join(g.home, "iam.json"))
	if !errors.Is(err, os.ErrNotExist) {
		must(g.t, err)
		must(g.t, json.Unmarshal(raw, &u))
	}
	return u
}

func (g *rig) setUsers(u users) {
	g.t.Helper()
	raw, err := json.Marshal(u)
	must(g.t, err)
	must(g.t, os.WriteFile(filepath.Join(g.home, "iam.json"), raw, 0o600))
}

func newKey(p contract.PowerPlan, a contract.KeyAction) contract.KeyOrder {
	now := time.Now()
	return contract.KeyOrder{
		OrderID: contract.NewID(contract.IDPrefixPowerOrder, now), MachineID: p.MachineID, PlanHash: p.Hash(), Action: a,
		NotAfter: now.UnixMilli() + contract.StartKeyTapMs,
	}
}

func (g *rig) key(p contract.PowerPlan, a contract.KeyAction) contract.KeyOrderResult {
	g.t.Helper()
	o := newKey(p, a)
	g.Key(o)
	got := answer[contract.KeyOrderResult](g)
	if got.OrderID != o.OrderID || got.MachineID != p.MachineID || got.Action != a {
		g.t.Errorf("the answer to another order: %+v", got)
	}
	return got
}

// keyRig is a computer that has adopted a server at AWS, and a router that has its first key.
func keyRig(t *testing.T) (*rig, contract.PowerPlan, *contract.StartKeyRequest) {
	t.Helper()
	g, p := newRig(t, fakecloud.Cloud{State: "running"}), plan(t, "aws")
	g.adopt(p)
	has := &contract.StartKeyRequest{KeyID: "AKIAIOSFODNN7EXAMP01", OrderID: "pwr_first"}
	g.setUsers(users{User: true, Policy: true, Keys: []string{has.KeyID}, Made: 1})
	g.put = func(_ context.Context, k contract.StartKeyRequest) error { *has = k; return nil }
	g.state = func(context.Context) (contract.StartKeyStatus, error) {
		return contract.StartKeyStatus{State: "ready", OrderID: has.OrderID}, nil
	}
	return g, p, has
}

// noSecret looks for the secret in all that this computer keeps, writes and says.
func (g *rig) noSecret(said ...any) {
	g.t.Helper()
	raw, _ := os.ReadFile(g.orderFile())
	plans, _ := os.ReadFile(g.planFile())
	calls, _ := os.ReadFile(filepath.Join(g.home, "fakecloud.log"))
	if all := g.log.String() + string(raw) + string(plans) + string(calls) + fmt.Sprint(said...); strings.Contains(all, secret) {
		g.t.Errorf("the secret is in\n%s", all)
	}
}

// Whatever becomes of the router's answer, the provider keeps exactly the key that the router has.
func TestKeyAnswers(t *testing.T) {
	broken := errors.New("connection reset by peer " + secret)
	for name, c := range map[string]struct {
		put    func(store func()) error
		class  contract.PowerClass
		words  string
		stored bool
	}{
		"an answer":     {func(store func()) error { store(); return nil }, "ok", "", true},
		"a lost answer": {func(store func()) error { store(); return broken }, "ok", "", true},
		"a lost answer, and the router needs a while": {func(store func()) error {
			time.AfterFunc(40*time.Millisecond, store)
			return broken
		}, "ok", "", true},
		"the router's own trouble after it stored it": {func(store func()) error {
			store()
			return contract.NewError(contract.CodeInternal, "")
		}, "ok", "", true},
		"a second try that has no permit any more": {func(store func()) error {
			store()
			return contract.NewError(contract.CodeForbidden, "")
		}, "ok", "", true},
		"a key that never came": {func(func()) error { return broken }, "unreachable", "the key did not reach the hub", false},
		"a refusal": {func(func()) error {
			e := contract.NewError(contract.CodeStartKeyRefused, "")
			e.Details = map[string]any{"class": "too_many_rights", "message": "it may do more"}
			return e
		}, "too_many_rights", "it may do more", false},
		"no permit": {func(func()) error { return contract.NewError(contract.CodeForbidden, "") }, "failed", "forbidden", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g, p, has := keyRig(t)
			first := has.KeyID
			stored := make(chan contract.StartKeyRequest, 1)
			current := *has
			g.state = func(context.Context) (contract.StartKeyStatus, error) {
				select {
				case current = <-stored:
				default:
				}
				return contract.StartKeyStatus{State: "checking", OrderID: current.OrderID}, nil
			}
			g.put = func(_ context.Context, k contract.StartKeyRequest) error { return c.put(func() { stored <- k }) }
			got := g.key(p, "make")
			if got.Class != c.class || got.Message != c.words {
				t.Errorf("%+v, want %s %q", got, c.class, c.words)
			}
			_, _ = g.state(context.Background())
			if keys := g.users().Keys; !reflect.DeepEqual(keys, []string{current.KeyID}) || (current.KeyID != first) != c.stored {
				t.Errorf("the provider has %v, the router %s, the first was %s", keys, current.KeyID, first)
			}
			g.noSecret(got)
		})
	}
}

// When nobody can say whether the router has the key, both stay, and the next key leaves one.
func TestKeyNobodyKnows(t *testing.T) {
	t.Parallel()
	g, p, has := keyRig(t)
	put, state := g.put, g.state
	g.put = func(ctx context.Context, k contract.StartKeyRequest) error {
		_ = put(ctx, k)
		return errors.New("reset")
	}
	g.state = func(context.Context) (contract.StartKeyStatus, error) {
		return contract.StartKeyStatus{}, errors.New("no route")
	}
	if got := g.key(p, "make"); got.Class != "timeout" {
		t.Errorf("%+v", got)
	}
	if keys := g.users().Keys; len(keys) != 2 || !slices.Contains(keys, has.KeyID) {
		t.Errorf("the provider has %v, the router %s", keys, has.KeyID)
	}
	g.put, g.state = put, state
	if got := g.key(p, "make"); got.Class != "ok" {
		t.Errorf("%+v", got)
	}
	if keys := g.users().Keys; !reflect.DeepEqual(keys, []string{has.KeyID}) {
		t.Errorf("the provider has %v, the router %s", keys, has.KeyID)
	}
}

// The daemon ends while it makes a key: the same order again makes none. The router knows itself whether it has the new
// one, and nobody says here that the old one is deleted.
func TestKeyAfterARestart(t *testing.T) {
	t.Parallel()
	g, p, has := keyRig(t)
	o := newKey(p, "make")
	_, _, err := g.claim(o.OrderID)
	must(t, err)
	g.commands()
	g.restart()
	has.OrderID = o.OrderID
	g.Key(o)
	if got := answer[contract.KeyOrderResult](g); got.Class != "timeout" {
		t.Errorf("%+v", got)
	}
	if ran := g.commands(); len(ran) != 0 {
		t.Errorf("ran %q", ran)
	}
}

// A sleep while the key is made takes it away again; one while the router has it keeps both, since nobody knows.
func TestKeyAndSleep(t *testing.T) {
	t.Run("while it is made", func(t *testing.T) {
		t.Parallel()
		g, p, has := keyRig(t)
		u := g.users()
		u.Slow = true
		g.setUsers(u)
		g.Key(newKey(p, "make"))
		for len(g.users().Keys) != 2 {
			time.Sleep(5 * time.Millisecond)
		}
		g.BeforeSleep(context.Background())
		if got := answer[contract.KeyOrderResult](g); got.Class != "timeout" {
			t.Errorf("%+v", got)
		}
		if keys := g.users().Keys; !reflect.DeepEqual(keys, []string{has.KeyID}) {
			t.Errorf("the provider has %v, the router %s", keys, has.KeyID)
		}
	})
	t.Run("while the router has it", func(t *testing.T) {
		t.Parallel()
		g, p, _ := keyRig(t)
		sent := make(chan struct{})
		g.put = func(ctx context.Context, _ contract.StartKeyRequest) error {
			close(sent)
			<-ctx.Done()
			return ctx.Err()
		}
		g.Key(newKey(p, "make"))
		<-sent
		g.BeforeSleep(context.Background())
		if got := answer[contract.KeyOrderResult](g); got.Class != "timeout" || len(g.users().Keys) != 2 {
			t.Errorf("%+v, keys %v", got, g.users().Keys)
		}
	})
}

// A key that the router forgot is deleted at the provider, also that of a removed machine whose server is gone.
func TestKeyRemove(t *testing.T) {
	t.Parallel()
	g, p, has := keyRig(t)
	if got := g.key(p, "remove"); got.Class != "ok" || !reflect.DeepEqual(g.users().Keys, []string{}) || g.users().User {
		t.Errorf("%+v, left %+v", got, g.users())
	}
	if got := g.key(p, "make"); got.Class != "ok" || got.Message != "" || has.Secret != secret || has.OrderID != got.OrderID ||
		!reflect.DeepEqual(g.users().Keys, []string{has.KeyID}) {
		t.Errorf("a key where there was none: %+v, the router has %s, the provider %v", got, has.KeyID, g.users().Keys)
	}
	// The machine is removed, and its server is gone at the provider.
	g.list()
	g.set(fakecloud.Cloud{State: "terminated"})
	if got := g.key(p, "remove"); got.Class != "ok" || g.users().User {
		t.Errorf("%+v, left %+v", got, g.users())
	}
	// Only then does the router say that this computer can forget it.
	g.Servers(nil, []string{machine})
	if got := g.key(p, "remove"); got.Class != "not_adopted" || len(g.Adopted()) != 0 {
		t.Errorf("after that: %+v, adopted %v", got, g.Adopted())
	}
}

// The owner switched the tool's default to another account: the key is made with the sign-in that sees the server.
func TestKeySignIn(t *testing.T) {
	t.Parallel()
	g, p, has := keyRig(t)
	no := fakecloud.Reply{Exit: 254, Stderr: "aws: [ERROR]: An error occurred (InvalidInstanceID.NotFound) when calling the DescribeInstances operation: no"}
	g.set(fakecloud.Cloud{State: "running", Tag: machine, SignIns: []string{"work"}, Blind: map[string]fakecloud.Reply{"": no}})
	if got := g.key(p, "make"); got.Class != "ok" || !reflect.DeepEqual(g.users().Keys, []string{has.KeyID}) {
		t.Errorf("%+v, keys %v", got, g.users().Keys)
	}
	for _, ran := range g.commands() {
		if strings.Contains(ran, " iam ") && !strings.HasSuffix(ran, " --profile work") {
			t.Errorf("ran %q", ran)
		}
	}
}

// No key is made for a server that is gone or another machine's, at a provider that has none, or too late.
func TestNoKey(t *testing.T) {
	t.Parallel()
	g, p := newRig(t, fakecloud.Cloud{State: "running"}), plan(t, "aws")
	g.put = func(context.Context, contract.StartKeyRequest) error { t.Error("a key was sent"); return nil }
	g.state = func(context.Context) (contract.StartKeyStatus, error) {
		return contract.StartKeyStatus{State: "none"}, nil
	}
	g.adopt(p)
	g.set(fakecloud.Cloud{State: "terminated", Tag: machine})
	if got := g.key(p, "make"); got.Class != "not_found" {
		t.Errorf("a server that is gone: %+v", got)
	}
	g.set(fakecloud.Cloud{State: "running", Tag: another})
	if got := g.key(p, "make"); got.Class != "not_tagged" {
		t.Errorf("another machine's server: %+v", got)
	}
	g.set(fakecloud.Cloud{State: "running", Tag: machine})
	late := newKey(p, "make")
	late.NotAfter = time.Now().Add(-time.Second).UnixMilli()
	g.Key(late)
	if got := answer[contract.KeyOrderResult](g); got.Class != "timeout" {
		t.Errorf("a late order: %+v", got)
	}
	if got := g.key(p, "renew"); got.Class != "no_way" {
		t.Errorf("an action of a later version: %+v", got)
	}
	h := plan(t, "hetzner")
	g.adopt(h)
	if got := g.key(h, "make"); got.Class != "no_way" || len(g.commands()) != 0 {
		t.Errorf("Hetzner: %+v", got)
	}
	if u := g.users(); u.User || u.Made != 0 {
		t.Errorf("made %+v", u)
	}
}
