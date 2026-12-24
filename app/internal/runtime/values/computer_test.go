package values

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
)

// laptop is a computer with its own copy of the space, and the project shop in it.
type laptop struct {
	*Computer
	space string
}

func newLaptop(t *testing.T, h *hub, id string, trusts ...*server) *laptop {
	t.Helper()
	space, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	l := &laptop{&Computer{API: from{h, id}, Dir: t.TempDir(), DeploymentID: trustDep, DeviceID: id, Now: time.Now}, space}
	l.write(t, "shop/.git/HEAD", "x")
	for _, s := range trusts {
		if _, err := l.Trust(t.Context(), s.PublicKey()); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { // no value is in its files
		for _, f := range []string{"seal-keys.json", "state/values.json"} {
			if data, err := os.ReadFile(filepath.Join(l.Dir, f)); err == nil && strings.Contains(string(data), "s3cret") {
				t.Errorf("a value stands in %s", f)
			}
			if st, err := os.Stat(filepath.Join(l.Dir, f)); err == nil && st.Mode().Perm() != 0o600 {
				t.Errorf("%s has mode %v", f, st.Mode())
			}
		}
	})
	return l
}

func (l *laptop) write(t *testing.T, rel, text string) {
	t.Helper()
	p := filepath.Join(l.space, rel)
	if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(text), 0o600)); err != nil {
		t.Fatal(err)
	}
}

func (l *laptop) send(t *testing.T, folder string) Report {
	t.Helper()
	rep, err := l.Send(t.Context(), contract.LocalSpace{SpaceID: spc, Path: l.space, Name: "dev"}, folder)
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := json.Marshal(rep); strings.Contains(string(data), "s3cret") {
		t.Errorf("a value stands in the report: %s", data)
	}
	return rep
}

// outcome is what a report says of the one file .env for a machine.
func (r Report) outcome(t *testing.T, machine string) Outcome {
	t.Helper()
	for _, f := range r.Files {
		if f.Name == ".env" {
			return f.Outcomes[machine]
		}
	}
	t.Errorf("no .env in %+v", r)
	return ""
}

func (h *hub) version(to string) int64 {
	for _, f := range h.files {
		for _, c := range f.Copies {
			if f.Name == ".env" && c.To == to {
				return c.Version
			}
		}
	}
	return 0
}

// From a computer through the hub into the project's file on a server, and nothing readable on the way.
func TestFromAComputerToAServer(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	s.mkdir(t, "shop/apps/web")
	mac := newLaptop(t, h, "dev_mac", s)
	mac.write(t, "shop/.env", "DATABASE_URL=s3cret-db\nx.y=s3cret-odd\n")
	mac.write(t, "shop/apps/web/.env.local", "KEY=\"s3cret\ntwo lines\"\n")
	mac.write(t, "shop/.env.example", "DATABASE_URL=\n")
	rep := mac.send(t, "shop/apps") // any folder of the project
	if rep.Project.Root != "shop" || len(rep.Files) != 2 || rep.Files[0].Values != 2 || rep.outcome(t, "dev_box") != Sent {
		t.Fatalf("report %+v", rep)
	}
	if got := h.files[0]; !slices.Equal(got.Names, []string{"DATABASE_URL"}) || got.ValuesFileRef != fileRef("shop", ".env") {
		t.Errorf("the hub lists %+v", got)
	}
	if data := fmt.Sprintf("%+v %+v %+v", h.files, h.sealed, h.puts); strings.Contains(data, "s3cret") {
		t.Error("the hub can read a value")
	}
	s.ask(t)
	s.has(t, "before the yes", "shop/.env", "-")
	h.allow("shop", "dev_box")
	s.ask(t)
	s.has(t, "after the yes", "shop/.env", "DATABASE_URL=s3cret-db\nx.y=s3cret-odd\n")
	s.has(t, "after the yes", "shop/apps/web/.env.local", "KEY=\"s3cret\ntwo lines\"\n")

	// Its own value there, and an edit here.
	s.put(t, "shop/.env", "DATABASE_URL=s3cret-local\nx.y=s3cret-odd\n")
	mac.write(t, "shop/.env", "DATABASE_URL=s3cret-db2\nx.y=s3cret-odd2\n")
	mac.send(t, "shop")
	s.ask(t)
	s.has(t, "after an edit on both sides", "shop/.env", "DATABASE_URL=s3cret-local\nx.y=s3cret-odd2\n")
}

// A workspace can be one project: its own folder is the root, written as "".
func TestTheWorkspaceIsAProject(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	s.mkdir(t, "web")
	mac := newLaptop(t, h, "dev_mac", s)
	mac.write(t, ".git/HEAD", "x")
	mac.write(t, ".env", "A=s3cret-1\n")
	mac.write(t, "web/.env", "B=s3cret-2\n")
	mac.write(t, "shop/.env", "C=s3cret-3\n") // a project of its own, which this yes does not cover
	if rep := mac.send(t, "web"); rep.Project != (contract.ValuesProject{SpaceID: spc}) || len(rep.Files) != 2 || rep.outcome(t, "dev_box") != Sent {
		t.Fatalf("report %+v", rep)
	}
	mac.send(t, "shop")
	takeBack := h.allow("", "dev_box")
	s.ask(t)
	s.has(t, "at the top", ".env", "A=s3cret-1\n")
	s.has(t, "in a folder", "web/.env", "B=s3cret-2\n")
	s.has(t, "another project", "shop/.env", "-")
	s.put(t, ".env", "A=s3cret-1\nOWN=s3cret-own\n")
	takeBack()
	s.ask(t)
	s.has(t, "taken back at the top", ".env", "OWN=s3cret-own\n")
	s.has(t, "taken back in a folder", "web/.env", "-")
}

// The table of values.md §4.4, row by row, with two computers.
func TestTheLatestEditWinsAndNothingUnseenIsReplaced(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	a, b := newLaptop(t, h, "dev_a", s), newLaptop(t, h, "dev_b", s)
	h.allow("*", "*")
	step := func(what string, got, want Outcome, version int64, text string) {
		t.Helper()
		if got != want || h.version("dev_box") != version {
			t.Errorf("%s: %s with version %d, want %s with %d", what, got, h.version("dev_box"), want, version)
		}
		s.ask(t)
		s.has(t, what, "shop/.env", text)
	}
	a.write(t, "shop/.env", "V=s3cret-a1\n")
	step("nothing is there", a.send(t, "shop").outcome(t, "dev_box"), Sent, 1, "V=s3cret-a1\n")
	step("again", a.send(t, "shop").outcome(t, "dev_box"), Same, 1, "V=s3cret-a1\n")

	b.write(t, "shop/.env", "V=s3cret-b1\n")
	step("another computer looks for the first time", b.send(t, "shop").outcome(t, "dev_box"), Other, 1, "V=s3cret-a1\n")
	step("and again", b.send(t, "shop").outcome(t, "dev_box"), Other, 1, "V=s3cret-a1\n")
	b.write(t, "shop/.env", "V=s3cret-b2\n")
	step("it changes its file", b.send(t, "shop").outcome(t, "dev_box"), Sent, 2, "V=s3cret-b2\n")
	step("the first one looks", a.send(t, "shop").outcome(t, "dev_box"), Other, 2, "V=s3cret-b2\n")
	a.write(t, "shop/.env", "V=s3cret-a2\n")
	step("the first one changes its file", a.send(t, "shop").outcome(t, "dev_box"), Sent, 3, "V=s3cret-a2\n")

	if err := os.Remove(filepath.Join(a.Dir, "state/values.json")); err != nil {
		t.Fatal(err)
	}
	step("its own copy, and its record is lost", a.send(t, "shop").outcome(t, "dev_box"), Sent, 4, "V=s3cret-a2\n")
	if err := os.WriteFile(filepath.Join(b.Dir, "state/values.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	step("another one's copy, and the record is damaged", b.send(t, "shop").outcome(t, "dev_box"), Other, 4, "V=s3cret-a2\n")

	// Another copy comes between the look and the sending: it asks and decides again, once.
	a.write(t, "shop/.env", "V=s3cret-a3\n")
	h.first = func() { h.seal(t, "dev_box", fileRef("shop", ".env"), "V=s3cret-c1\n") }
	step("one came first", a.send(t, "shop").outcome(t, "dev_box"), Sent, 6, "V=s3cret-a3\n")
	a.write(t, "shop/.env", "V=s3cret-a4\n")
	h.first = func() {
		h.seal(t, "dev_box", fileRef("shop", ".env"), "V=s3cret-c2\n")
		h.first = func() { h.seal(t, "dev_box", fileRef("shop", ".env"), "V=s3cret-c3\n") }
	}
	step("one came first twice", a.send(t, "shop").outcome(t, "dev_box"), Refused, 8, "V=s3cret-c3\n")
	step("the next time", a.send(t, "shop").outcome(t, "dev_box"), Sent, 9, "V=s3cret-a4\n")

	// A file that is gone here deletes nothing.
	if err := os.Remove(filepath.Join(a.space, "shop/.env")); err != nil {
		t.Fatal(err)
	}
	a.send(t, "shop")
	s.ask(t)
	s.has(t, "the file is gone on the computer", "shop/.env", "V=s3cret-a4\n")
}

// A hub whose storage came back from an earlier time counts from there again, and a server takes no version twice. So the
// computer counts on from its own last one (values.md §4.4).
func TestAHubThatWentBack(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	h.allow("*", "*")
	mac := newLaptop(t, h, "dev_mac", s)
	edit := func(what, text string, version int64) {
		t.Helper()
		mac.write(t, "shop/.env", text)
		if rep := mac.send(t, "shop"); rep.outcome(t, "dev_box") != Sent || h.version("dev_box") != version {
			t.Errorf("%s: %s with version %d, want %d", what, rep.outcome(t, "dev_box"), h.version("dev_box"), version)
		}
		s.ask(t)
		s.has(t, what, "shop/.env", text)
	}
	edit("the first text", "A=s3cret-1\n", 1)
	edit("the second one", "A=s3cret-2\n", 2)
	edit("the third one", "A=s3cret-3\n", 3)
	h.files[0].Copies[0].Version = 1
	if got := mac.send(t, "shop").outcome(t, "dev_box"); got != Same {
		t.Errorf("nothing changed here: %s", got)
	}
	edit("after the hub went back", "A=s3cret-4\n", 4)
	h.files = nil
	edit("after the hub lost it", "A=s3cret-5\n", 5)
}

// Nothing is sealed for a key that only the hub names (values.md §3.3, §8).
func TestSealsOnlyForKnownKeys(t *testing.T) {
	h := newHub()
	s, stranger := newServer(t, h, "dev_box"), newServer(t, h, "dev_stranger")
	h.devices = append(h.devices, contract.Device{DeviceID: "dev_older", Kind: contract.DeviceMachine, Name: "older"},
		contract.Device{DeviceID: "dev_gone", Kind: contract.DeviceMachine, SealKey: stranger.PublicKey(), RevokedAt: new(int64)},
		contract.Device{DeviceID: "dev_mac2", Kind: contract.DeviceLaptop, SealKey: s.PublicKey()})
	h.devices[0].DeviceID = "dev_box"
	h.allow("*", "*") // the owner signed a text with each of these keys: the hub wrote it, so it vouches for none
	mac := newLaptop(t, h, "dev_mac")
	mac.write(t, "shop/.env", "A=s3cret-1\n")
	rep := mac.send(t, "shop")
	want := []MachineReport{{"dev_box", "dev_box", KeyUnknown}, {"dev_stranger", "dev_stranger", KeyUnknown}, {"dev_older", "older", KeyNone}}
	if !slices.Equal(rep.Machines, want) || len(rep.Files[0].Outcomes) != 0 || len(h.sealed) != 0 {
		t.Errorf("before any trust: %+v, %d copies", rep, len(h.sealed))
	}
	if len(h.puts) != 1 || h.puts[0].Copies != nil && len(h.puts[0].Copies) != 0 || !slices.Equal(h.puts[0].Names, []string{"A"}) {
		t.Errorf("the names alone: %+v", h.puts)
	}
	mac.send(t, "shop")
	mac.write(t, "shop/.env", "A=s3cret-1\nB=s3cret-2\n")
	mac.send(t, "shop")
	if len(h.puts) != 2 || !slices.Equal(h.puts[1].Names, []string{"A", "B"}) {
		t.Errorf("names go again only when they changed: %+v", h.puts)
	}

	if _, err := mac.Trust(t.Context(), s.PublicKey()); err != nil {
		t.Fatal(err)
	}
	if rep = mac.send(t, "shop"); rep.outcome(t, "dev_box") != Sent || len(h.sealed) != 1 {
		t.Errorf("after the trust: %+v, %d copies", rep, len(h.sealed))
	}

	// The hub names another key for it, as after a new disk, or with somebody in its place.
	h.devices[0].SealKey = stranger.PublicKey()
	mac.write(t, "shop/.env", "A=s3cret-3\n")
	if rep = mac.send(t, "shop"); rep.Machines[0].Key != KeyChanged || len(rep.Files[0].Outcomes) != 0 || h.version("dev_box") != 1 {
		t.Errorf("another key: %+v, version %d", rep, h.version("dev_box"))
	}
	// Trusted again, it gets the next version, whether the hub still names the copy for the old key or dropped it, and
	// though the file is again as this computer remembers it.
	mac.write(t, "shop/.env", "A=s3cret-1\nB=s3cret-2\n")
	h.devices[1].SealKey = "gone"
	if _, err := mac.Trust(t.Context(), stranger.PublicKey()); err != nil {
		t.Fatal(err)
	}
	if rep = mac.send(t, "shop"); rep.outcome(t, "dev_box") != Sent || h.version("dev_box") != 2 {
		t.Errorf("trusted again: %+v, version %d", rep, h.version("dev_box"))
	}
	h.files[0].Copies[0].SealKey = nil
	if rep = mac.send(t, "shop"); rep.outcome(t, "dev_box") != Sent || h.version("dev_box") != 3 {
		t.Errorf("a copy that the hub dropped: %+v, version %d", rep, h.version("dev_box"))
	}

	// A pin of another deployment says nothing here.
	mac.DeploymentID = "dep_other"
	if rep = mac.send(t, "shop"); rep.Machines[0].Key != KeyUnknown || h.version("dev_box") != 3 {
		t.Errorf("another deployment: %+v", rep)
	}
	mac.DeploymentID = trustDep
	if err := os.WriteFile(filepath.Join(mac.Dir, "seal-keys.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := mac.Send(t.Context(), contract.LocalSpace{SpaceID: spc, Path: mac.space}, "shop"); err == nil {
		t.Error("damaged pins were read as none")
	}
	if err := os.Remove(filepath.Join(mac.Dir, "seal-keys.json")); err != nil {
		t.Fatal(err)
	}
}

// The owner removed a server, and later the hub lists it again with its old key: whoever has it, nothing is sealed for it.
func TestARemovedServerIsNotTrustedAgainByItself(t *testing.T) {
	h := newHub()
	s, other := newServer(t, h, "dev_box"), newServer(t, h, "dev_other")
	mac := newLaptop(t, h, "dev_mac", s, other)
	mac.write(t, "shop/.env", "A=s3cret-1\n")
	h.devices[0].RevokedAt = new(int64)
	if rep := mac.send(t, "shop"); len(rep.Machines) != 1 || rep.outcome(t, "dev_other") != Sent {
		t.Errorf("after the removal: %+v", rep)
	}
	h.devices[0].RevokedAt = nil
	rep := mac.send(t, "shop")
	if want := []MachineReport{{"dev_box", "dev_box", KeyUnknown}, {"dev_other", "dev_other", KeyKnown}}; !slices.Equal(rep.Machines, want) || h.version("dev_box") != 0 {
		t.Errorf("listed again: %+v", rep)
	}
}

// A project inside another one: its file never goes out with the outer project, also after a server deleted its .git, and
// also from a computer that never sent it (values.md §4.4).
func TestAnInnerProjectStaysItsOwn(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	mac, other := newLaptop(t, h, "dev_mac", s), newLaptop(t, h, "dev_other", s)
	for _, l := range []*laptop{mac, other} {
		l.write(t, "shop/.env", "A=s3cret-shop\n")
		l.write(t, "shop/bank/.git/HEAD", "x")
		l.write(t, "shop/bank/.env", "A=s3cret-bank\n")
	}
	if rep := mac.send(t, "shop"); len(rep.Files) != 1 || rep.Files[0].Name != ".env" {
		t.Fatalf("the outer project: %+v", rep)
	}
	if rep := mac.send(t, "shop/bank"); rep.Project.Root != "shop/bank" || len(rep.Files) != 1 {
		t.Fatalf("the inner project: %+v", rep)
	}
	for _, l := range []*laptop{mac, other} {
		if err := os.RemoveAll(filepath.Join(l.space, "shop/bank/.git")); err != nil {
			t.Fatal(err)
		}
		rep := l.send(t, "shop/bank") // which is the outer project now
		if rep.Project.Root != "shop" || len(rep.Files) != 1 || !slices.Contains(rep.Left, envfile.Left{Name: "bank/.env", Why: WhyInner}) {
			t.Errorf("%s without the inner .git: %+v", l.DeviceID, rep)
		}
	}
	for _, f := range h.files {
		if f.ValuesFileRef == fileRef("shop", "bank/.env") {
			t.Error("the inner project's file went out with the outer one")
		}
	}
}

// Many machines: at most valueCopiesPerRequestMax copies in one request.
func TestManyMachines(t *testing.T) {
	h := newHub()
	mac := newLaptop(t, h, "dev_mac")
	for i := range contract.ValueCopiesPerRequestMax + 2 {
		_, key, err := contract.NewSealKey()
		if err != nil {
			t.Fatal(err)
		}
		h.devices = append(h.devices, contract.Device{DeviceID: fmt.Sprintf("dev_%02d", i), Kind: contract.DeviceMachine, Name: fmt.Sprint(i), SealKey: key})
		if _, err := mac.Trust(t.Context(), key); err != nil {
			t.Fatal(err)
		}
	}
	mac.write(t, "shop/.env", "A=s3cret-1\n")
	rep := mac.send(t, "shop")
	if len(h.puts) != 2 || len(h.puts[0].Copies) != contract.ValueCopiesPerRequestMax || len(h.puts[1].Copies) != 2 || len(h.sealed) != contract.ValueCopiesPerRequestMax+2 {
		t.Errorf("%d requests, %d copies", len(h.puts), len(h.sealed))
	}
	for id, o := range rep.Files[0].Outcomes {
		if o != Sent {
			t.Errorf("%s: %s", id, o)
		}
	}
}

// The hub goes away after the first of two files: what was sent is remembered, and the next time only the other one goes.
func TestSendGoesOnWhereItStopped(t *testing.T) {
	h := newHub()
	mac := newLaptop(t, h, "dev_mac", newServer(t, h, "dev_box"))
	mac.write(t, "shop/.env", "A=s3cret-1\n")
	mac.write(t, "shop/.env.local", "B=s3cret-2\n")
	h.first = func() { h.first = func() { h.err = contract.NewError(contract.CodeUnavailable, "away") } }
	rep, err := mac.Send(t.Context(), contract.LocalSpace{SpaceID: spc, Path: mac.space}, "shop")
	if !contract.IsCode(err, contract.CodeUnavailable) || len(rep.Files) != 1 || rep.outcome(t, "dev_box") != Sent {
		t.Errorf("it stops after the first file: %+v %v", rep, err)
	}
	h.err = nil
	if rep = mac.send(t, "shop"); rep.outcome(t, "dev_box") != Same || rep.Files[1].Outcomes["dev_box"] != Sent {
		t.Errorf("the next time: %+v", rep)
	}
}

func TestSendSaysWhatIsWrong(t *testing.T) {
	h := newHub()
	mac := newLaptop(t, h, "dev_mac")
	mac.write(t, "shop/.env", "A=s3cret-1\n")
	space := contract.LocalSpace{SpaceID: spc, Path: mac.space}
	h.err = contract.NewError(contract.CodeNotFound, "no route")
	if _, err := mac.Send(t.Context(), space, "shop"); !errors.Is(err, ErrOldHub) {
		t.Errorf("an older hub: %v", err)
	}
	h.err = contract.NewError(contract.CodeUnavailable, "away")
	if _, err := mac.Send(t.Context(), space, "shop"); !contract.IsCode(err, contract.CodeUnavailable) {
		t.Errorf("a hub that is away: %v", err)
	}
	h.err = nil
	if _, err := mac.Send(t.Context(), space, "nowhere"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("no such folder: %v", err)
	}
	mac.write(t, ".gitignore", "shop/\n")
	if _, err := mac.Send(t.Context(), space, "shop"); !errors.Is(err, envfile.ErrLeftOut) || len(h.puts) != 0 {
		t.Errorf("a folder that never syncs: %v", err)
	}
}
