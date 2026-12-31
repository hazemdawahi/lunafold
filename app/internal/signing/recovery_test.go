package signing

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestRecoveryCodeGivesTheKeysOfTheContract(t *testing.T) {
	v := readJoinVectors(t)
	c, err := ParseCode(v.Code.Text)
	if err != nil {
		t.Fatal(err)
	}
	k, err := c.Keys(v.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	if c.Text() != v.Code.Text {
		t.Error("the text did not come back")
	}
	if got := k.Public(); got.Sign != v.Code.Sign || got.Seal != v.Code.Seal {
		t.Errorf("the public halves are %+v", got)
	}
	private, err := k.SealPrivate()
	if err != nil {
		t.Fatal(err)
	}
	if public, err := contract.SealPublicKey(private); err != nil || public != v.Code.Seal {
		t.Errorf("the values cannot be opened with it: %v", err)
	}
	if other, _ := c.Keys("dep_01kdq0000000000000000000zz"); other.Public() == k.Public() {
		t.Error("one code gives the same keys in two workspaces")
	}
}

func TestRecoveryCodeIsReadAsAPersonTypesIt(t *testing.T) {
	for range 200 {
		c := NewCode()
		text := c.Text()
		if len(text) != 39 || strings.Count(text, "-") != 7 {
			t.Fatalf("a code has %d characters", len(text))
		}
		typed := strings.NewReplacer("-", " ", "0", "o", "1", "l").Replace(strings.ToLower(text)) + "\n"
		if back, err := ParseCode(typed); err != nil || back != c {
			t.Fatalf("a code did not come back: %v", err)
		}
	}
	text := NewCode().Text()
	for _, wrong := range []string{"", text[1:], text + "0", "U" + text[1:], "é" + text[1:]} {
		_, err := ParseCode(wrong)
		if err == nil {
			t.Error("a wrong code was taken")
		} else if len(wrong) > 8 && strings.Contains(err.Error(), wrong[2:8]) {
			t.Error("the error holds a part of the code")
		}
	}
}

func TestRecoveryCodeAndItsKeysPrintNothing(t *testing.T) {
	c := NewCode()
	k, _ := c.Keys(joinWorkspace)
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%x", "%d"} {
		for _, secret := range []any{c, k, &c, &k} {
			if got := fmt.Sprintf(verb, secret); !strings.Contains(got, "a recovery code") || len(got) > 40 {
				t.Errorf("%s shows it", verb)
			}
		}
	}
}

func TestTheCodeLetsAComputerInWithoutAnotherOne(t *testing.T) {
	k, _, first := joinWorld(t)
	pc := newJoinPeer(t, "2", "My-PC")
	lists, err := k.Lists(joinWorkspace, []contract.Signed{first})
	if err != nil {
		t.Fatal(err)
	}
	next, err := k.SignNext(joinWorkspace, lists[len(lists)-1], 2, func(l *contract.MachineList) { l.Machines = append(l.Machines, pc.m) })
	if err != nil {
		t.Fatal(err)
	}
	if err := pc.disk.Begin(joinWorkspace, append(slices.Clone(lists), next)...); err != nil || pc.disk.Me() != pc.m.ID {
		t.Fatalf("not in: %v", err)
	}
}

// A hub that somebody took over makes a list of its own, signs one that follows, or shows the state of before.
func TestTheCodeTakesNoListThatTheHubMadeUp(t *testing.T) {
	k, _, first := joinWorld(t)
	thief := newRecoveryKey(t)
	theirs := newJoinPeer(t, "3", "theirs")
	made, err := thief.SignFirst(joinWorkspace, contract.MachineList{Machines: []contract.Machine{theirs.m}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.Lists(joinWorkspace, []contract.Signed{made}); !errors.Is(err, ErrNotThisCode) {
		t.Errorf("a list of another code: %v", err)
	}
	// The name of the right code alone, without its signature.
	var l contract.MachineList
	_ = json.Unmarshal([]byte(made.Text), &l)
	l.Recovery = k.Public()
	text, _ := json.Marshal(l)
	named := made
	named.Text = string(text)
	if _, err := k.Lists(joinWorkspace, []contract.Signed{named}); !errors.Is(err, ErrNotThisCode) {
		t.Errorf("a list that only names the code: %v", err)
	}
	next, err := thief.SignNext(joinWorkspace, first, 3, func(l *contract.MachineList) { l.Machines = append(l.Machines, theirs.m) })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.Lists(joinWorkspace, []contract.Signed{first, next}); err == nil {
		t.Error("a list that another key signed was taken")
	}
	if _, err := k.Lists(joinWorkspace, nil); !errors.Is(err, ErrNotThisCode) {
		t.Errorf("no list: %v", err)
	}
}

func TestAnOlderCodeOpensNothing(t *testing.T) {
	old, _, first := joinWorld(t)
	newer := newRecoveryKey(t)
	next, err := old.SignNext(joinWorkspace, first, 2, func(l *contract.MachineList) { l.Recovery = newer.Public() })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := newer.Lists(joinWorkspace, []contract.Signed{first, next}); err == nil {
		t.Error("a new code counts that did not sign for itself")
	}
	if next, err = newer.Cosign(joinWorkspace, next); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Lists(joinWorkspace, []contract.Signed{first, next}); !errors.Is(err, ErrOldCode) {
		t.Errorf("the old code: %v", err)
	}
	if got, err := newer.Lists(joinWorkspace, []contract.Signed{first, next}); err != nil || len(got) != 1 {
		t.Errorf("the new code: %d lists, %v", len(got), err)
	}
	if _, err := newer.Cosign(joinWorkspace, first); err == nil {
		t.Error("a code signed for a list that does not name it")
	}
}
