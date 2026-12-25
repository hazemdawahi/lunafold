package node

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/ownertest"
)

type deskAdapter struct {
	*fakes.Adapter
	pids []int64
}

func (a deskAdapter) Terminals([]contract.LocalSpace) []int64 { return a.pids }

// values.md §5.6: what the machine asks comes first and takes the agent's own trust of the folder away; with nothing to
// ask, and on a laptop, the list is the agent's as it was.
func TestTheMachineAddsToTheFoldersTrust(t *testing.T) {
	fake := fakes.NewAdapter()
	hook := contract.TrustItem{Group: contract.TrustHooks, Name: "PreToolUse", Digest: "d1"}
	fake.SetFolderTrust(contract.FolderTrust{Items: []contract.TrustItem{hook}, AgentTrusted: true})
	root := "shop"
	values := contract.TrustItem{Group: contract.TrustValues, Name: "6 values in 2 files", Digest: "d2", Root: &root}
	var items []contract.TrustItem
	a := withMoreTrust(deskAdapter{fake, []int64{7}}, func(_ context.Context, root, cwd string) []contract.TrustItem {
		if root != "/work/dev" || cwd != "/work/dev/shop" {
			t.Errorf("asked for %s in %s", cwd, root)
		}
		return items
	})
	list := func() contract.FolderTrust {
		ft, err := a.FolderTrust(t.Context(), "/work/dev", "/work/dev/shop", "")
		if err != nil {
			t.Fatal(err)
		}
		return ft
	}
	if ft := list(); !ft.AgentTrusted || !slices.Equal(ft.Items, []contract.TrustItem{hook}) {
		t.Errorf("nothing to ask: %+v", ft)
	}
	items = []contract.TrustItem{values}
	if ft := list(); ft.AgentTrusted || !slices.Equal(ft.Items, []contract.TrustItem{values, hook}) {
		t.Errorf("with values: %+v", ft)
	}
	// Making its project ready runs the folder's own code, and that the agent's trust allows already.
	setup := contract.TrustItem{Group: contract.TrustSetup, Name: "npm", Digest: "d3", Root: &root}
	items = []contract.TrustItem{setup}
	if ft := list(); !ft.AgentTrusted || !slices.Equal(ft.Items, []contract.TrustItem{hook}) {
		t.Errorf("a folder that the agent trusts: %+v", ft)
	}
	items = []contract.TrustItem{setup, values}
	if ft := list(); ft.AgentTrusted || !slices.Equal(ft.Items, []contract.TrustItem{values, hook}) {
		t.Errorf("a folder that the agent trusts, with values: %+v", ft)
	}
	own := a.(interface {
		AgentTrusts(ctx context.Context, rootAbs, cwdAbs, picked string) bool
	}).AgentTrusts
	if !own(t.Context(), "/work/dev", "/work/dev/shop", "") {
		t.Error("the values hide that the agent itself trusts the folder")
	}
	fake.SetFolderTrust(contract.FolderTrust{Items: []contract.TrustItem{hook}})
	if own(t.Context(), "/work/dev", "/work/dev/shop", "") {
		t.Error("the agent does not trust the folder")
	}
	items = []contract.TrustItem{setup}
	if ft := list(); ft.AgentTrusted || !slices.Equal(ft.Items, []contract.TrustItem{setup, hook}) {
		t.Errorf("a folder that nobody trusts: %+v", ft)
	}
	if got := a.(interface {
		Terminals([]contract.LocalSpace) []int64
	}).Terminals(nil); !slices.Equal(got, []int64{7}) {
		t.Errorf("the terminals are %v", got)
	}
	if plain := contract.AgentAdapter(fake); withMoreTrust(plain, nil) != plain {
		t.Error("a laptop's adapter is wrapped")
	}
}

// values.md §5.5: a yes to values counts with the passkeys of this device's first contact, and before it not at all.
func TestTheNodeChecksAYesToValues(t *testing.T) {
	k := ownertest.New(t, "psk_1")
	n, p := newNode(t, nil)
	p.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) { w.Owner = ownertest.Proof(nil, k.Public(t)) })
	signed := func(statement string) contract.ValuesYes {
		y := k.Yes(t, "dep_01test", n.cfg.RouterURL, 1, func(c *ownertest.Ceremony) { c.Statement = statement })
		return contract.ValuesYes{YesID: "yes_1", Statement: y.Statement, ClientDataJSON: y.ClientDataJSON, AuthenticatorData: y.AuthenticatorData, Signature: y.Signature}
	}
	good := signed(contract.ValuesYesStatement{Lunafold: "values-yes", V: 1, DeploymentID: "dep_01test", PasskeyID: k.ID, At: 1, Nonce: "n"}.Text())
	if n.CheckValuesYes(good) == nil {
		t.Error("it counts before the first contact")
	}
	run(t, n)
	waitWelcomed(t, n)
	for deadline := time.Now().Add(5 * time.Second); n.CheckValuesYes(good) != nil; time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal(n.CheckValuesYes(good))
		}
	}
	modes := k.Yes(t, "dep_01test", n.cfg.RouterURL, 1)
	if n.CheckValuesYes(contract.ValuesYes{Statement: modes.Statement, ClientDataJSON: modes.ClientDataJSON, AuthenticatorData: modes.AuthenticatorData, Signature: modes.Signature}) == nil {
		t.Error("a yes to modes counts for values")
	}
	forged := good
	forged.Statement = signed(contract.ValuesYesStatement{Lunafold: "values-yes", V: 1, DeploymentID: "dep_01test", PasskeyID: k.ID, At: 2, Nonce: "n"}.Text()).Statement
	if n.CheckValuesYes(forged) == nil {
		t.Error("another statement counts")
	}
}

// The engine reads an agent's modes and its name from its own adapter, which the one with the machine's items hides.
func TestTheAgentsOwnAdapterIsThere(t *testing.T) {
	fake := fakes.NewAdapter()
	a := withMoreTrust(fake, func(context.Context, string, string) []contract.TrustItem { return nil })
	if w, ok := a.(interface{ Unwrap() contract.AgentAdapter }); !ok || w.Unwrap() != contract.AgentAdapter(fake) {
		t.Error("the agent's own adapter is out of reach")
	}
}

// An error of the agent's adapter stays one, and nobody is asked for more then.
func TestAFolderThatCannotBeListed(t *testing.T) {
	fail := errors.New("not a folder")
	a := withMoreTrust(noList{fakes.NewAdapter(), fail}, func(context.Context, string, string) []contract.TrustItem {
		t.Error("asked for more")
		return nil
	})
	if _, err := a.FolderTrust(t.Context(), "/work", "/work", ""); !errors.Is(err, fail) {
		t.Error(err)
	}
}

type noList struct {
	*fakes.Adapter
	err error
}

func (a noList) FolderTrust(context.Context, string, string, string) (contract.FolderTrust, error) {
	return contract.FolderTrust{}, a.err
}
