package signing

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const joinWorkspace = "dep_01kdq0000000000000000000aa"

// joinVectors is what this file reads of examples/trust/SignedVectors.json.
type joinVectors struct {
	Workspace string
	Code      struct{ Text, SignSeed, Sign, Seal string }
	Signed    []struct {
		Purpose contract.SignedPurpose
		Head    contract.SignedHead
		Parts   []string
		Hash    string
		Number  string
	}
}

func readJoinVectors(t *testing.T) (v joinVectors) {
	t.Helper()
	b, err := os.ReadFile("../../../contracts/examples/trust/SignedVectors.json")
	if err == nil {
		err = json.Unmarshal(b, &v)
	}
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestJoinNumberIsTheOneOfTheContract(t *testing.T) {
	v := readJoinVectors(t)
	seen := 0
	for _, s := range v.Signed {
		side := func() JoinSide { return JoinSide{Day: s.Parts[0], Seal: s.Parts[1], Name: s.Parts[2]} }
		switch s.Purpose {
		case contract.PurposeJoinCommit:
			if got, err := JoinCommit(v.Workspace, s.Head.By, side(), s.Parts[3]); err != nil || got != s.Hash {
				t.Errorf("commit %s, %v", got, err)
			}
		case contract.PurposeJoinNumber:
			got, err := JoinNumber(v.Workspace, s.Head.By, side(), s.Parts[3], s.Parts[4], s.Parts[5])
			if err != nil || strings.ReplaceAll(got, " ", "") != s.Number || len(got) != 7 {
				t.Errorf("number %q, %v", got, err)
			}
			// Whatever a hub changes on the way, the two screens differ. A list has one of these hashes.
			for i := range s.Parts {
				p := slices.Clone(s.Parts)
				p[i] += "x"
				if other, _ := JoinNumber(v.Workspace, s.Head.By, JoinSide{p[0], p[1], p[2]}, p[3], p[4], p[5]); other == got {
					t.Errorf("part %d is not in the number", i)
				}
			}
			if other, _ := JoinNumber("dep_01kdq0000000000000000000zz", s.Head.By, side(), s.Parts[3], s.Parts[4], s.Parts[5]); other == got {
				t.Error("the workspace is not in the number")
			}
		default:
			continue
		}
		seen++
	}
	if seen != 2 {
		t.Errorf("%d of the two vectors", seen)
	}
}

// joinPeer is a machine with keys of its own, for a list.
type joinPeer struct {
	disk *Disk
	m    contract.Machine
}

func newJoinPeer(t *testing.T, id, name string) joinPeer {
	t.Helper()
	dir := t.TempDir()
	k, err := LoadKeys(dir)
	if err != nil {
		t.Fatal(err)
	}
	return joinPeer{Open(dir), contract.Machine{ID: "dev_01kdq00000000000000000000" + id, Name: name, Kind: contract.KindComputer, Day: k.Day(), Seal: k.Seal(), Values: contract.ValuesScope{All: true}}}
}

func joinWorld(t *testing.T) (RecoveryKey, joinPeer, contract.Signed) {
	t.Helper()
	k := newRecoveryKey(t)
	mac := newJoinPeer(t, "1", "MacBook Air")
	list, err := k.SignFirst(joinWorkspace, contract.MachineList{At: 1, Spaces: []contract.ListSpace{{ID: "spc_01kdq0000000000000000000dd", Name: "dev"}}, Machines: []contract.Machine{mac.m}})
	if err != nil {
		t.Fatal(err)
	}
	return k, mac, list
}

func newRecoveryKey(t *testing.T) RecoveryKey {
	t.Helper()
	k, err := NewCode().Keys(joinWorkspace)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestTheFirstListWaitsUntilTheHubHasIt(t *testing.T) {
	_, mac, list := joinWorld(t)
	if err := mac.disk.BeginFirst(joinWorkspace, list); err != nil {
		t.Fatal(err)
	}
	down := errors.New("the hub does not answer")
	sent := 0
	put := func(answer error) func(context.Context, contract.Signed) error {
		return func(_ context.Context, l contract.Signed) error {
			if l.Text != list.Text {
				t.Error("another list was sent")
			}
			sent++
			return answer
		}
	}
	if err := mac.disk.SendFirst(t.Context(), put(down)); !errors.Is(err, down) || mac.disk.Me() != mac.m.ID {
		t.Fatalf("a hub that is down: me %q, %v", mac.disk.Me(), err)
	}
	for range 2 { // the second time there is nothing to send
		if err := mac.disk.SendFirst(t.Context(), put(nil)); err != nil {
			t.Fatal(err)
		}
	}
	if newest, err := mac.disk.Newest(); err != nil || newest.Text != list.Text || sent != 2 {
		t.Errorf("sent %d times, %v", sent, err)
	}
}

func TestAnotherComputerWasFirst(t *testing.T) {
	_, mac, list := joinWorld(t)
	if err := mac.disk.BeginFirst(joinWorkspace, list); err != nil {
		t.Fatal(err)
	}
	err := mac.disk.SendFirst(t.Context(), func(context.Context, contract.Signed) error {
		return contract.NewError(contract.CodeConflict, "list 1 is there")
	})
	if !errors.Is(err, ErrNotFirst) || mac.disk.Me() != "" {
		t.Fatalf("me %q, %v", mac.disk.Me(), err)
	}
	if k, err := LoadKeys(mac.disk.stateDir); err != nil || k.Day() != mac.m.Day {
		t.Errorf("its keys went too: %v", err)
	}
}

func TestAComputerThatLostItsKeySaysWhichOneItWas(t *testing.T) {
	_, mac, list := joinWorld(t)
	if err := mac.disk.Begin(joinWorkspace, list); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(dayPath(mac.disk.stateDir)); err != nil {
		t.Fatal(err)
	}
	if k, err := LoadKeys(mac.disk.stateDir); err != nil || k.Day() == mac.m.Day {
		t.Fatalf("no new key: %v", err)
	}
	if was := mac.disk.Was(mac.disk.List()); was != mac.m.ID || mac.disk.Me() != "" {
		t.Errorf("was %q, me %q", was, mac.disk.Me())
	}
	// A recovery gave its id to another computer: that one keeps its place.
	other := mac.disk.List()
	other.Machines = slices.Clone(other.Machines)
	other.Machines[0].Day = newJoinPeer(t, "9", "fresh").m.Day
	if was := mac.disk.Was(other); was != "" {
		t.Errorf("the other computer with its id would go: %q", was)
	}
}

func TestReadyCountsForItsOwnRequestAndKey(t *testing.T) {
	pc := newJoinPeer(t, "2", "My-PC")
	const request = "jrq_01kdq0000000000000000000ee"
	keys, err := LoadKeys(pc.disk.stateDir)
	if err != nil {
		t.Fatal(err)
	}
	ready, err := keys.SignJoin(joinWorkspace, request, `{"folders":{}}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckReady(joinWorkspace, request, pc.m.Day, ready); err != nil {
		t.Fatal(err)
	}
	other := newJoinPeer(t, "3", "theirs")
	changed := ready
	changed.Text = `{"folders":{},"yes":{}}`
	for what, err := range map[string]error{
		"another key":       CheckReady(joinWorkspace, request, other.m.Day, ready),
		"another request":   CheckReady(joinWorkspace, "jrq_01kdq0000000000000000000ff", pc.m.Day, ready),
		"another workspace": CheckReady("dep_01kdq0000000000000000000zz", request, pc.m.Day, ready),
		"another text":      CheckReady(joinWorkspace, request, pc.m.Day, changed),
	} {
		if err == nil {
			t.Errorf("ready counts with %s", what)
		}
	}
}

// TestNewKeysCountWithTheListAlone: this machine is what it was until a list with the new keys is on the disk, whatever ends the way
// in before that. A program that was killed right after it goes on where it stopped (trust.md §10.1).
func TestNewKeysCountWithTheListAlone(t *testing.T) {
	k, mac, list := joinWorld(t)
	dir := mac.disk.stateDir
	if err := mac.disk.Begin(joinWorkspace, list); err != nil {
		t.Fatal(err)
	}
	day, seal := dayPath(dir), sealPath(dir)
	was := map[string]string{day: readFile(t, day), seal: readFile(t, seal)}
	stays := func(when string) {
		t.Helper()
		d := Open(dir)
		if d.Me() != mac.m.ID || readFile(t, day) != was[day] || readFile(t, seal) != was[seal] {
			t.Fatalf("%s it is %q, or its keys are others", when, d.Me())
		}
	}
	if err := os.Mkdir(newOf(seal), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := NewKeys(dir); err == nil {
		t.Fatal("a key was kept where none can be")
	}
	stays("with a disk that takes no new key")
	if err := os.Remove(newOf(seal)); err != nil {
		t.Fatal(err)
	}
	fresh, err := NewKeys(dir)
	if err != nil {
		t.Fatal(err)
	}
	stays("with new keys beside")
	if again, err := NewKeys(dir); err != nil || again.Day() != fresh.Day() || again.Seal() != fresh.Seal() || fresh.Day() == mac.m.Day || fresh.Seal() == mac.m.Seal {
		t.Fatalf("a run that goes on has other keys: %v", err)
	}
	came := contract.Machine{ID: "dev_01kdq000000000000000000007", Name: "again", Kind: contract.KindComputer, Since: 2, Day: fresh.Day(), Seal: fresh.Seal(), Values: contract.ValuesScope{All: true}}
	next, err := k.SignNext(joinWorkspace, list, 2, func(l *contract.MachineList) { l.Machines = append(l.Machines, came) })
	if err != nil {
		t.Fatal(err)
	}
	// Its background program took the list meanwhile, which has both.
	if err := mac.disk.Take([]contract.Signed{next}); err != nil {
		t.Fatal(err)
	}
	stays("with a list that has both")

	news := map[string]string{day: readFile(t, newOf(day)), seal: readFile(t, newOf(seal))}
	if err := mac.disk.Begin(joinWorkspace, list, next); err != nil {
		t.Fatal(err)
	}
	isNew := func(when string) {
		t.Helper()
		if d := Open(dir); d.Me() != came.ID || readFile(t, day) != news[day] || readFile(t, seal) != news[seal] {
			t.Fatalf("%s it is %q, or its keys are others", when, d.Me())
		}
		if _, err := os.Lstat(newOf(day)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%s the new key lies there twice: %v", when, err)
		}
	}
	isNew("after its list")
	// Killed after the list was written, before the first and before the second file had its place.
	for _, cut := range [][]string{{day, seal}, {day}} {
		for _, p := range cut {
			if err := errors.Join(os.WriteFile(newOf(p), []byte(news[p]), 0o600), os.WriteFile(p, []byte(was[p]), 0o600)); err != nil {
				t.Fatal(err)
			}
		}
		isNew("after a kill")
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
