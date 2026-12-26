package values

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/ownertest"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/owner"
)

// home is an owner with computers, whose daemons run on one clock.
type home struct {
	*hub
	passkey ownertest.Passkey
	first   *desk
}

func newHome(t *testing.T) *home {
	t.Helper()
	return &home{hub: newHub(), passkey: ownertest.New(t, "psk_1")}
}

// add is a computer that knows the owner's passkey, with the project shop on it and the owner's yes for its key.
func (o *home) add(t *testing.T, id, name string) *desk {
	t.Helper()
	d := newDesk(t, o.hub, id)
	if o.first == nil {
		o.first = d
	}
	d.clock, o.now = o.first.clock, o.first.clock.Now
	d.Now = d.clock.Now
	rec := owner.Open(t.TempDir(), hubURL, "", slog.New(slog.DiscardHandler))
	rec.Apply(trustDep, ownertest.Proof(nil, o.passkey.Public(t)))
	d.Signed = rec.Check
	d.restart()
	key, err := d.PublicKey()
	if err != nil {
		t.Fatal(err)
	}
	o.devices = append(o.devices, contract.Device{DeviceID: id, Kind: contract.DeviceLaptop, Name: name, SealKey: key})
	o.computers = append(o.computers, contract.ValuesComputer{DeviceID: id, SealKey: &key, Yes: o.yes(t, id, key)})
	return d
}

// yes is the owner's yes to values for one computer with this key.
func (o *home) yes(t *testing.T, id, key string) *contract.ComputerYes {
	t.Helper()
	return &contract.ComputerYes{ValuesYes: signed(t, o.passkey, "*", &id, id, key)}
}

// has reports whether the hub knows that a computer has a file.
func (o *home) has(root, name, id string) bool { return onOf(o.file(root, name), id) != nil }

func (o *home) computerOf(id string) *contract.ValuesComputer {
	return &o.computers[slices.IndexFunc(o.computers, func(c contract.ValuesComputer) bool { return c.DeviceID == id })]
}

// settled writes a file that nobody has touched for a while.
func (d *desk) settled(t *testing.T, rel, text string) {
	t.Helper()
	d.write(t, rel, text)
	at := d.clock.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(d.space, rel), at, at); err != nil {
		t.Fatal(err)
	}
}

func (d *desk) has(t *testing.T, what, rel, want string) {
	t.Helper()
	(&server{space: d.space}).has(t, d.DeviceID+": "+what, rel, want)
}

// hasMode checks a file's rights, which Windows does not have.
func hasMode(t *testing.T, file string, want os.FileMode) {
	t.Helper()
	if st, err := os.Stat(file); err != nil {
		t.Error(err)
	} else if runtime.GOOS != "windows" && st.Mode().Perm() != want {
		t.Errorf("%s has mode %v, want %v", filepath.Base(file), st.Mode().Perm(), want)
	}
}

func (d *desk) kept(name string) (out Came) {
	for _, c := range d.Kept(d.w.Spaces()) {
		if c.Name == name {
			out = c
		}
	}
	return out
}

func (h *hub) file(root, name string) contract.ValuesFile {
	for _, f := range h.files {
		if f.ValuesFileRef == fileRef(root, name) {
			return h.shown(f)
		}
	}
	return contract.ValuesFile{}
}

// From one computer to the owner's other one, and nothing readable on the way. Both then have the file, and neither sends it
// again until somebody edits it.
func TestFromAComputerToAnother(t *testing.T) {
	o := newHome(t)
	old := o.add(t, "dev_pro", "MacBook-Pro")
	young := o.add(t, "dev_air", "MacBook-Air")
	const text = "A=s3cret-1\r\nexport B=\"s3cret\r\ntwo lines\"\r\n# mine\r\n"
	old.settled(t, "shop/.env", text)
	old.settled(t, "shop/web/.env.local", "KEY=s3cret-key\n")
	young.write(t, "shop/web/page.ts", "x")
	old.welcome(t)
	if len(o.sealed) != 2 || o.file("shop", ".env").Copies[0].To != "dev_air" {
		t.Fatalf("the hub has %d copies: %+v", len(o.sealed), o.files)
	}
	if all := strings.Join(slices.Collect(func(yield func(string) bool) {
		for _, s := range o.sealed {
			yield(s)
		}
	}), " "); strings.Contains(all, "s3cret") {
		t.Error("the hub can read a value")
	}
	young.welcome(t)
	young.has(t, "after the welcome", "shop/.env", text)
	young.has(t, "after the welcome", "shop/web/.env.local", "KEY=s3cret-key\n")
	hasMode(t, filepath.Join(young.space, "shop/.env"), 0o600)
	if f := o.file("shop", ".env"); !o.has("shop", ".env", "dev_air") || len(f.On) != 2 || waits(f) != 0 || f.By != "dev_pro" {
		t.Errorf("the hub lists %+v", f)
	}
	if !slices.Contains(young.secrets, "s3cret-key") {
		t.Error("a value that came is not kept out of chats")
	}
	puts := len(o.puts)
	for range 3 {
		old.ticks(t, 2)
		young.ticks(t, 2)
		old.welcome(t)
		young.welcome(t)
	}
	if len(o.puts) != puts || o.file("shop", ".env").By != "dev_pro" {
		t.Errorf("%d more were sent, and the names are of %s", len(o.puts)-puts, o.file("shop", ".env").By)
	}
	young.edit(t, "shop/.env", "A=s3cret-2\n")
	young.ticks(t, 3)
	old.welcome(t)
	old.has(t, "after the other one's edit", "shop/.env", text)
	// An edit is one: the next computer gets the text of the one that was edited last.
	third := o.add(t, "dev_mini", "Mac-mini")
	third.write(t, "shop/web/page.ts", "x")
	old.welcome(t)
	young.welcome(t)
	third.welcome(t)
	third.has(t, "the later edit", "shop/.env", "A=s3cret-2\n")
	third.has(t, "a file that nobody edited", "shop/web/.env.local", "KEY=s3cret-key\n")
	round := func() {
		for _, d := range []*desk{old, young, third} {
			d.ticks(t, 1)
			d.welcome(t)
		}
	}
	round()
	round()
	puts = len(o.puts)
	round()
	round()
	if f := o.file("shop", ".env"); len(o.puts) != puts || !slices.Equal(f.Names, []string{"A"}) || f.By != "dev_air" || waits(f) != 0 ||
		!o.has("shop", ".env", "dev_pro") || !o.has("shop", ".env", "dev_mini") {
		t.Errorf("three computers go on sending (%d), and the hub lists %+v", len(o.puts)-puts, f)
	}
	old.has(t, "in the end", "shop/.env", text)
}

// The file that is there keeps every byte and its mode, and gets the names that it lacks.
func TestAFileThatIsThereGetsOnlyWhatItLacks(t *testing.T) {
	o := newHome(t)
	old := o.add(t, "dev_pro", "MacBook-Pro")
	young := o.add(t, "dev_air", "MacBook-Air")
	old.settled(t, "shop/.env", "A=s3cret-old\nEMPTY=s3cret-e\nB=s3cret-b\nSAME=s3cret-same\n")
	young.settled(t, "shop/.env", "# mine\nA=s3cret-new\nEMPTY=\nSAME=s3cret-same")
	p := filepath.Join(young.space, "shop/.env")
	if err := os.Chmod(p, 0o640); err != nil {
		t.Fatal(err)
	}
	old.welcome(t)
	young.welcome(t)
	const want = "# mine\nA=s3cret-new\nEMPTY=\nSAME=s3cret-same\n# From MacBook-Pro (Lunafold)\nB=s3cret-b\n"
	young.has(t, "after the merge", "shop/.env", want)
	hasMode(t, p, 0o640)
	if k := young.kept(".env"); !slices.Equal(k.Differ, []string{"A", "EMPTY"}) || k.From != "MacBook-Pro" || k.Why != "" {
		t.Errorf("kept %+v", k)
	}
	if log := young.logs.String(); strings.Contains(log, "EMPTY") {
		t.Errorf("a name of a value stands in the log:\n%s", log)
	}
	// The merge is no edit: the old computer's file does not become the older one by it.
	by := o.file("shop", ".env").By
	young.ticks(t, 4)
	young.welcome(t)
	if got := o.file("shop", ".env").By; got != by {
		t.Errorf("after the merge the names are of %s, want %s", got, by)
	}
	young.has(t, "later", "shop/.env", want)
}

// What cannot take a line stays as it is, byte for byte, and the owner's terminal has the reason. None is asked for again.
func TestFilesThatStayAsTheyAre(t *testing.T) {
	o := newHome(t)
	old := o.add(t, "dev_pro", "MacBook-Pro")
	young := o.add(t, "dev_air", "MacBook-Air")
	names := map[string]string{
		".env.open": WhyOpen, ".env.link": envfile.WhyLink, ".env.hard": envfile.WhyLink, ".env.big": envfile.WhyTooLarge, ".env.folder": WhyInTheWay,
		".env.bytes": envfile.WhyNotText, "in/.env": envfile.WhyLink,
	}
	if runtime.GOOS == "windows" {
		names[".env.link"] = WhyInTheWay // a link to a place of this PC alone is no link for the file sync (D-425)
	}
	for name := range names {
		old.settled(t, "shop/"+name, "NEW=s3cret-new\n")
	}
	big := strings.Repeat("# x\n", contract.ValueFileMaxBytes)
	young.settled(t, "shop/.env.open", "A=\"s3cret")
	young.settled(t, "shop/.env.big", big)
	young.settled(t, "shop/.env.bytes", "A=1\x00")
	young.write(t, "shop/.env.folder/x", "x")
	young.settled(t, "target", "T=s3cret-target\n")
	young.settled(t, "twin", "T=s3cret-twin\n")
	young.settled(t, "else/.env", "T=s3cret-else\n")
	if !symlink(t, filepath.Join(young.space, "target"), filepath.Join(young.space, "shop/.env.link")) ||
		!symlink(t, filepath.Join(young.space, "else"), filepath.Join(young.space, "shop/in")) {
		t.Skip("this user may not make links")
	}
	if err := os.Link(filepath.Join(young.space, "twin"), filepath.Join(young.space, "shop/.env.hard")); err != nil {
		t.Fatal(err)
	}
	old.welcome(t)
	young.welcome(t)
	for name, why := range names {
		if k := young.kept(name); k.Why != why || len(k.Differ) != 0 {
			t.Errorf("%s: kept %+v, want %q", name, k, why)
		}
		if !o.has("shop", name, "dev_air") {
			t.Errorf("%s: the hub waits for it: %+v", name, o.file("shop", name))
		}
	}
	for rel, want := range map[string]string{"shop/.env.open": "A=\"s3cret", "shop/.env.big": big, "shop/.env.bytes": "A=1\x00", "target": "T=s3cret-target\n",
		"twin": "T=s3cret-twin\n", "else/.env": "T=s3cret-else\n"} {
		young.has(t, "left alone", rel, want)
	}
}

// What git tracks is not written, and a repository whose .git has not come yet waits for it.
func TestATrackedFileIsNotWritten(t *testing.T) {
	o := newHome(t)
	old := o.add(t, "dev_pro", "MacBook-Pro")
	young := o.add(t, "dev_air", "MacBook-Air")
	old.settled(t, "shop/.env", "NEW=s3cret-new\n")
	old.welcome(t)
	young.remove(t, "shop/.git")
	young.settled(t, "shop/.env", "A=1\n")
	young.welcome(t)
	young.has(t, "without .git", "shop/.env", "A=1\n")
	if k := young.kept(".env"); k.Name != "" {
		t.Errorf("done already: %+v", k)
	}
	young.write(t, "shop/.git/HEAD", "x")
	young.write(t, "shop/.git/index", string(indexWith(".env")))
	young.ticks(t, 1)
	young.has(t, "tracked", "shop/.env", "A=1\n")
	if k := young.kept(".env"); k.Why != envfile.WhyTracked {
		t.Errorf("kept %+v", k)
	}
}

// indexWith is a git index of version 2 with one file.
func indexWith(name string) []byte {
	entry := append(make([]byte, 60), 0, byte(len(name)))
	entry = append(entry, name...)
	entry = append(entry, make([]byte, 8-len(entry)%8)...)
	data := append([]byte("DIRC\x00\x00\x00\x02\x00\x00\x00\x01"), entry...)
	return append(data, make([]byte, 20)...)
}

// A folder that the file sync has not brought is waited for, and none is made.
func TestAFolderThatIsNotThereYet(t *testing.T) {
	o := newHome(t)
	old := o.add(t, "dev_pro", "MacBook-Pro")
	young := o.add(t, "dev_air", "MacBook-Air")
	old.write(t, "blog/.git/HEAD", "x")
	old.settled(t, "blog/.env", "A=s3cret-1\n")
	old.settled(t, "shop/.env", "A=s3cret-2\n")
	old.projects = append(old.projects, listed("blog"))
	young.projects = old.projects
	old.welcome(t)
	young.welcome(t)
	young.has(t, "the project that is here", "shop/.env", "A=s3cret-2\n")
	young.ticks(t, 5)
	if _, err := os.Lstat(filepath.Join(young.space, "blog")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a folder was made: %v", err)
	}
	young.hub.calls = nil
	young.ticks(t, 5)
	young.asked(t, "while it waits")
	young.write(t, "blog/.git/HEAD", "x")
	young.ticks(t, 1)
	young.has(t, "when the folder came", "blog/.env", "A=s3cret-1\n")
}

// What the owner deleted here stays deleted, whatever the hub says later.
func TestADeletedFileStaysDeleted(t *testing.T) {
	o := newHome(t)
	old := o.add(t, "dev_pro", "MacBook-Pro")
	young := o.add(t, "dev_air", "MacBook-Air")
	old.settled(t, "shop/.env", "A=s3cret-1\n")
	old.welcome(t)
	record := o.file("shop", ".env")
	sealed := o.sealed[copyOf{fileRef("shop", ".env"), "dev_air"}]
	young.welcome(t)
	young.has(t, "it came", "shop/.env", "A=s3cret-1\n")
	young.remove(t, "shop/.env")
	young.ticks(t, 4)
	young.welcome(t)
	young.has(t, "after it was deleted", "shop/.env", "-")
	// A hub that sends the old copy again, as if it had never heard that it came.
	o.files = []contract.ValuesFile{record}
	o.sealed[copyOf{fileRef("shop", ".env"), "dev_air"}] = sealed
	young.restart()
	young.welcome(t)
	young.has(t, "after the old copy again", "shop/.env", "-")
	if !o.has("shop", ".env", "dev_air") {
		t.Errorf("the hub still waits: %+v", o.file("shop", ".env"))
	}
	old.edit(t, "shop/.env", "A=s3cret-3\n")
	old.ticks(t, 3)
	young.welcome(t)
	young.has(t, "after an edit elsewhere", "shop/.env", "-")
}

// Two older computers have two texts of one file: the one that was edited last counts, with what it lacked at its end, and
// each of the two keeps its own value.
func TestTwoOldComputers(t *testing.T) {
	o := newHome(t)
	one, two := o.add(t, "dev_pro", "MacBook-Pro"), o.add(t, "dev_mini", "Mac-mini")
	const newer = "A=s3cret-two\n# From MacBook-Pro (Lunafold)\nONLY=s3cret-only\n"
	one.settled(t, "shop/.env", "A=s3cret-one\nONLY=s3cret-only\n")
	two.settled(t, "shop/.env", "A=s3cret-two\n")
	at := one.clock.Now().Add(-time.Minute)
	if err := os.Chtimes(filepath.Join(two.space, "shop/.env"), at, at); err != nil {
		t.Fatal(err)
	}
	one.welcome(t)
	two.welcome(t)
	one.welcome(t)
	young := o.add(t, "dev_air", "MacBook-Air")
	one.welcome(t)
	two.welcome(t)
	one.welcome(t)
	young.welcome(t)
	young.has(t, "the newer file", "shop/.env", newer)
	two.has(t, "the newer one", "shop/.env", newer)
	one.has(t, "the older one", "shop/.env", "A=s3cret-one\nONLY=s3cret-only\n")
	if k := two.kept(".env"); k.From != "MacBook-Pro" || !slices.Equal(k.Differ, []string{"A"}) {
		t.Errorf("kept %+v", k)
	}
}

// The new computer is off for a week, and the hub keeps what is sealed for it.
func TestAWeekLater(t *testing.T) {
	o := newHome(t)
	old := o.add(t, "dev_pro", "MacBook-Pro")
	young := o.add(t, "dev_air", "MacBook-Air")
	old.settled(t, "shop/.env", "A=s3cret-1\n")
	old.welcome(t)
	o.first.clock.Advance(7 * 24 * time.Hour)
	young.welcome(t)
	young.has(t, "a week later", "shop/.env", "A=s3cret-1\n")
	puts := len(o.puts)
	young.ticks(t, 4)
	if len(o.puts) != puts {
		t.Error("what came went out again")
	}
}

// A clock that is wrong by years on the new computer makes what came no edit, and no older file the latest.
func TestAWrongClock(t *testing.T) {
	for name, off := range map[string]time.Duration{"ahead": 24 * 365 * time.Hour, "behind": -24 * 365 * time.Hour} {
		t.Run(name, func(t *testing.T) {
			o := newHome(t)
			old := o.add(t, "dev_pro", "MacBook-Pro")
			young := o.add(t, "dev_air", "MacBook-Air")
			old.settled(t, "shop/.env", "A=s3cret-1\nB=s3cret-2\n")
			young.settled(t, "shop/.env", "A=s3cret-mine\n")
			if off < 0 {
				at := o.first.clock.Now().Add(2 * off)
				if err := os.Chtimes(filepath.Join(young.space, "shop/.env"), at, at); err != nil {
					t.Fatal(err)
				}
			}
			real := young.clock
			young.Now = func() time.Time { return real.Now().Add(off) }
			young.restart()
			old.welcome(t)
			young.welcome(t)
			young.has(t, "merged", "shop/.env", "A=s3cret-mine\n# From MacBook-Pro (Lunafold)\nB=s3cret-2\n")
			young.ticks(t, 4)
			young.welcome(t)
			if by := o.file("shop", ".env").By; by != "dev_pro" {
				t.Errorf("the names are of %s", by)
			}
		})
	}
}

// Values are sealed only for a key that this computer checked itself, whatever the hub lists.
func TestSealsForAComputerOnlyAfterItsOwnCheck(t *testing.T) {
	stranger := ownertest.New(t, "psk_1")
	unknown := ownertest.New(t, "psk_9")
	id := "dev_air"
	again := func(o *home, y contract.ValuesYes) { o.computerOf(id).Yes = &contract.ComputerYes{ValuesYes: y} }
	key := func(o *home) string { return *o.computerOf(id).SealKey }
	joined := func(edit func(s *contract.JoinStatement, y *contract.ComputerYes)) func(t *testing.T, o *home, _ *desk) {
		return func(t *testing.T, o *home, _ *desk) { o.computerOf(id).Yes = joinYes(t, o.passkey, id, key(o), edit) }
	}
	for name, tc := range map[string]struct {
		edit    func(t *testing.T, o *home, old *desk)
		refused bool
	}{
		"no yes":                 {edit: func(t *testing.T, o *home, _ *desk) { o.computerOf(id).Yes = nil }},
		"apart":                  {edit: func(t *testing.T, o *home, _ *desk) { o.computerOf(id).Apart = contract.ValuesShared }},
		"for every machine":      {edit: func(t *testing.T, o *home, _ *desk) { again(o, signed(t, o.passkey, "*", nil, id, key(o))) }},
		"for a project":          {edit: func(t *testing.T, o *home, _ *desk) { again(o, signed(t, o.passkey, "shop", &id, id, key(o))) }},
		"for another key":        {edit: func(t *testing.T, o *home, _ *desk) { again(o, signed(t, o.passkey, "*", &id, id, newKey(t))) }},
		"a stranger's signature": {func(t *testing.T, o *home, _ *desk) { again(o, signed(t, stranger, "*", &id, id, key(o))) }, true},
		"a passkey nobody knows": {func(t *testing.T, o *home, _ *desk) { again(o, signed(t, unknown, "*", &id, id, key(o))) }, true},
		"a join of version 1":    {edit: joined(func(s *contract.JoinStatement, _ *contract.ComputerYes) { s.V, s.SealKey, s.NumberSha256 = 1, "", "" })},
		"another join":           {edit: joined(func(s *contract.JoinStatement, _ *contract.ComputerYes) { s.RequestID = "jrq_mini" })},
		"another number typed":   {edit: joined(func(s *contract.JoinStatement, _ *contract.ComputerYes) { s.Number = "483" })},
		"a join without a claim": {edit: joined(func(_ *contract.JoinStatement, y *contract.ComputerYes) { y.Claim = "" })},
		"a removed computer's id": {edit: func(t *testing.T, o *home, old *desk) {
			old.savePins(pins{Version: 1, DeploymentID: trustDep, Removed: []string{id}})
		}},
		"a server whose key was read": {edit: func(t *testing.T, o *home, old *desk) {
			old.savePins(pins{Version: 1, DeploymentID: trustDep, Keys: []pin{{SealKey: key(o), DeviceID: id}}})
		}},
		"a device that is a server": {edit: func(t *testing.T, o *home, _ *desk) {
			o.devices[slices.IndexFunc(o.devices, func(d contract.Device) bool { return d.DeviceID == id })].Kind = contract.DeviceMachine
		}},
		"a computer that signs nothing": {edit: func(t *testing.T, o *home, old *desk) { old.Signed = nil; old.restart() }},
	} {
		t.Run(name, func(t *testing.T) {
			o := newHome(t)
			old := o.add(t, "dev_pro", "MacBook-Pro")
			o.add(t, id, "MacBook-Air")
			old.settled(t, "shop/.env", "A=s3cret-1\n")
			tc.edit(t, o, old)
			for range 3 {
				old.welcome(t)
			}
			if len(o.sealed) != 0 {
				t.Errorf("%d copies went out", len(o.sealed))
			}
			var want []string
			if tc.refused {
				want = []string{"dev_pro " + id + " " + key(o)}
			}
			if !slices.Equal(o.refusals, want) {
				t.Errorf("refused %q, want %q", o.refusals, want)
			}
		})
	}
}

// joinYes is the owner's yes to the join of the computer id with this key, after edit changed it.
func joinYes(t *testing.T, k ownertest.Passkey, id, key string, edit func(*contract.JoinStatement, *contract.ComputerYes)) *contract.ComputerYes {
	t.Helper()
	sum := func(s string) string { return sumOf([]byte(s)) }
	yes := contract.ComputerYes{Claim: "jcl_1"}
	s := contract.JoinStatement{Lunafold: "join", V: 2, DeploymentID: trustDep, Host: "hub.example.com", RequestID: "jrq_" + strings.TrimPrefix(id, "dev_"),
		ClaimSha256: sum(yes.Claim), NumberSha256: sum(contract.JoinNumberText(yes.Claim, "482")), SealKey: key, Name: "MacBook-Air", Number: "482",
		PasskeyID: k.ID, At: 1, Nonce: strings.Repeat("A", 43)}
	edit(&s, &yes)
	y := k.Yes(t, trustDep, hubURL, 1, func(c *ownertest.Ceremony) { c.Statement = s.Text() })
	yes.ValuesYes = contract.ValuesYes{YesID: "yes_join", Statement: y.Statement, ClientDataJSON: y.ClientDataJSON, AuthenticatorData: y.AuthenticatorData, Signature: y.Signature}
	return &yes
}

// The yes to the join itself is enough.
func TestTheYesToTheJoinCounts(t *testing.T) {
	o := newHome(t)
	old := o.add(t, "dev_pro", "MacBook-Pro")
	young := o.add(t, "dev_air", "MacBook-Air")
	c := o.computerOf("dev_air")
	c.Yes = joinYes(t, o.passkey, "dev_air", *c.SealKey, func(*contract.JoinStatement, *contract.ComputerYes) {})
	old.settled(t, "shop/.env", "A=s3cret-1\n")
	old.welcome(t)
	young.welcome(t)
	young.has(t, "after the join", "shop/.env", "A=s3cret-1\n")
}

// A computer that the owner removed gets nothing any more, also when the hub lists it again: its yes is for the old id alone.
func TestARemovedComputerGetsNothing(t *testing.T) {
	o := newHome(t)
	old := o.add(t, "dev_pro", "MacBook-Pro")
	o.add(t, "dev_air", "MacBook-Air")
	old.settled(t, "shop/.env", "A=s3cret-1\n")
	old.welcome(t)
	i := slices.IndexFunc(o.devices, func(d contract.Device) bool { return d.DeviceID == "dev_air" })
	at := int64(1)
	o.devices[i].RevokedAt = &at
	air := *o.computerOf("dev_air")
	o.computers = slices.DeleteFunc(o.computers, func(c contract.ValuesComputer) bool { return c.DeviceID == "dev_air" })
	old.edit(t, "shop/.env", "A=s3cret-2\n")
	old.ticks(t, 3)
	old.restart()
	for n, id := range []string{"dev_air", "dev_new"} {
		clear(o.sealed)
		o.files = nil
		air.DeviceID, o.devices[i].DeviceID, o.devices[i].RevokedAt = id, id, nil
		o.computers = append(o.computers[:1:1], air)
		old.edit(t, "shop/.env", fmt.Sprintf("A=s3cret-again-%d\n", n))
		old.ticks(t, 3)
		old.welcome(t)
		if len(o.sealed) != 0 {
			t.Errorf("listed again as %s: %d copies for a removed computer", id, len(o.sealed))
		}
	}
	// Joined anew, with his next yes, it is one of his computers again.
	air.Yes = o.yes(t, "dev_new", *air.SealKey)
	o.computers = append(o.computers[:1:1], air)
	old.welcome(t)
	if len(o.sealed) != 1 {
		t.Errorf("after it joined anew: %d copies", len(o.sealed))
	}
}

// The first key of a passkey that this computer checked counts for good.
func TestTheOwnersKey(t *testing.T) {
	o := newHome(t)
	old := o.add(t, "dev_pro", "MacBook-Pro")
	named := func(k ownertest.Passkey, key string) contract.OwnerKey {
		mix := strings.Repeat("B", 43)
		sum := sha256.Sum256([]byte(contract.OwnerKeyText(key, mix)))
		s := contract.OwnerKeyStatement{Lunafold: "owner-key", V: 1, DeploymentID: trustDep, PasskeyID: k.ID, At: 1, Nonce: base64.RawURLEncoding.EncodeToString(sum[:])}
		y := k.Yes(t, trustDep, hubURL, 1, func(c *ownertest.Ceremony) { c.Statement = s.Text() })
		return contract.OwnerKey{PasskeyID: k.ID, SealKey: key, Mix: mix, Statement: y.Statement, ClientDataJSON: y.ClientDataJSON,
			AuthenticatorData: y.AuthenticatorData, Signature: y.Signature}
	}
	old.settled(t, "shop/.env", "A=s3cret-1\n")
	good, other := newKey(t), newKey(t)
	changed := named(o.passkey, good)
	changed.SealKey = other // another key than the one that was signed
	for what, k := range map[string]contract.OwnerKey{"not signed for": changed, "a stranger's": named(ownertest.New(t, "psk_1"), good),
		"an unknown passkey's": named(ownertest.New(t, "psk_9"), good)} {
		o.ownerKeys = []contract.OwnerKey{k}
		old.welcome(t)
		if len(o.sealed) != 0 {
			t.Fatalf("%s: %d copies", what, len(o.sealed))
		}
	}
	o.ownerKeys = []contract.OwnerKey{named(o.passkey, good)}
	old.welcome(t)
	if o.sealed[copyOf{fileRef("shop", ".env"), "psk_1"}] == "" {
		t.Fatal("no copy for the owner's key")
	}
	clear(o.sealed)
	o.ownerKeys = []contract.OwnerKey{named(o.passkey, other)}
	old.edit(t, "shop/.env", "A=s3cret-2\n")
	old.restart()
	old.ticks(t, 3)
	old.welcome(t)
	if len(o.sealed) != 0 {
		t.Error("a second key of the same passkey got a copy")
	}
}

// A stop between any two steps: the next start ends the same, and what was written once is no edit.
func TestAStopWhileValuesCome(t *testing.T) {
	stop := errors.New("stopped")
	for name, cut := range map[string]func(young *desk, dir string) (undo func()){
		"before the text is fetched": func(young *desk, _ string) func() {
			young.hub.before = func(call string) error {
				if call == "copy" {
					return stop
				}
				return nil
			}
			return func() { young.hub.before = nil }
		},
		"before the hub hears of it": func(young *desk, _ string) func() {
			young.hub.before = func(call string) error {
				if call == "have" {
					return stop
				}
				return nil
			}
			return func() { young.hub.before = nil }
		},
	} {
		t.Run(name, func(t *testing.T) {
			o := newHome(t)
			old := o.add(t, "dev_pro", "MacBook-Pro")
			young := o.add(t, "dev_air", "MacBook-Air")
			old.settled(t, "shop/.env", "A=s3cret-1\nB=s3cret-2\n")
			young.settled(t, "shop/.env", "A=s3cret-1\n")
			old.welcome(t)
			undo := cut(young, young.Dir)
			young.welcome(t)
			undo()
			young.restart()
			young.welcome(t)
			young.has(t, "after the stop", "shop/.env", "A=s3cret-1\n# From MacBook-Pro (Lunafold)\nB=s3cret-2\n")
			young.ticks(t, 4)
			if f := o.file("shop", ".env"); f.By != "dev_pro" || !o.has("shop", ".env", "dev_air") {
				t.Errorf("the hub lists %+v", f)
			}
		})
	}

	// The states of the disk between the steps: values.json knows the text before the file has it, and the file has it before
	// values-here.json says so.
	for name, back := range map[string][]string{
		"before the rename":              {"shop/.env", "state/" + hereFile},
		"between the rename and its end": {"state/" + hereFile},
	} {
		t.Run(name, func(t *testing.T) {
			o := newHome(t)
			old := o.add(t, "dev_pro", "MacBook-Pro")
			young := o.add(t, "dev_air", "MacBook-Air")
			old.settled(t, "shop/.env", "A=s3cret-1\nB=s3cret-2\n")
			young.settled(t, "shop/.env", "A=s3cret-1\n")
			env := filepath.Join(young.space, "shop/.env")
			if err := os.Chmod(env, 0o640); err != nil {
				t.Fatal(err)
			}
			old.welcome(t)
			copies, sealed := o.file("shop", ".env"), o.sealed[copyOf{fileRef("shop", ".env"), "dev_air"}]
			was, err := os.ReadFile(env)
			if err != nil {
				t.Fatal(err)
			}
			var knew []byte // of the text, as it was saved before the file got it
			young.hub.before = func(call string) (err error) {
				if call == "have" {
					knew, err = os.ReadFile(young.seenFile())
				}
				return err
			}
			took, err := young.Take(t.Context(), young.projects, young.w.Spaces())
			if young.hub.before = nil; err != nil || len(took) != 1 {
				t.Fatalf("took %+v %v", took, err)
			}
			if slices.Contains(back, "shop/.env") {
				err = errors.Join(os.WriteFile(env, was, 0o640), os.WriteFile(filepath.Join(young.space, "shop/.lunafold-tmp-1"), []byte("half"), 0o600))
				at := young.clock.Now().Add(-time.Hour)
				err = errors.Join(err, os.Chtimes(env, at, at))
			} else {
				err = os.Chmod(env, 0o600) // the mode is put back last
			}
			if err = errors.Join(err, os.Remove(filepath.Join(young.Dir, "state", hereFile)), os.WriteFile(young.seenFile(), knew, 0o600)); err != nil {
				t.Fatal(err)
			}
			o.files, o.sealed[copyOf{fileRef("shop", ".env"), "dev_air"}] = []contract.ValuesFile{copies}, sealed
			young.restart()
			young.welcome(t)
			young.has(t, "after the stop", "shop/.env", "A=s3cret-1\n# From MacBook-Pro (Lunafold)\nB=s3cret-2\n")
			hasMode(t, env, 0o640)
			young.ticks(t, 4)
			if by := o.file("shop", ".env").By; by != "dev_pro" {
				t.Errorf("what was written looks like an edit: the names are of %s", by)
			}
		})
	}
}

// A copy that is no environment file, or a place outside the linked folder, writes nothing, and keeps no other file.
func TestAHubThatLies(t *testing.T) {
	o := newHome(t)
	old := o.add(t, "dev_pro", "MacBook-Pro")
	young := o.add(t, "dev_air", "MacBook-Air")
	key := *o.computerOf("dev_air").SealKey
	put := func(ref contract.ValuesFileRef, text []byte, version int64) {
		sealed, err := contract.Seal(key, contract.EnvSealContext(trustDep, "dev_air", ref, 1), text)
		if err != nil {
			t.Fatal(err)
		}
		o.files = append(o.files, contract.ValuesFile{ValuesFileRef: ref, Names: []string{"A"}, By: "dev_pro",
			Copies: []contract.ValuesCopy{{To: "dev_air", Version: version, SealKey: &key, By: "dev_pro", At: 1}}})
		o.sealed[copyOf{ref, "dev_air"}] = sealed
	}
	old.settled(t, "shop/.env", "A=s3cret-1\n")
	put(fileRef("..", ".env"), []byte("A=s3cret-out\n"), 1)
	put(fileRef("shop", "../../.env"), []byte("A=s3cret-out\n"), 1)
	put(fileRef("shop", "main.go"), []byte("A=s3cret-out\n"), 1)
	put(fileRef("shop", ".git/config.env"), []byte("A=s3cret-out\n"), 1)
	put(fileRef("shop", ".env.older"), []byte("A=s3cret-old\n"), 2) // sealed as version 1
	put(fileRef("shop", ".env.large"), bytes.Repeat([]byte("# x\n"), contract.ValueFileMaxBytes), 1)
	put(fileRef("shop", ".env.zero"), []byte("A=\x00"), 1)
	old.welcome(t)
	young.welcome(t)
	young.has(t, "the honest file", "shop/.env", "A=s3cret-1\n")
	for _, rel := range []string{"../.env", ".env", "shop/main.go", "shop/.git/config.env", "shop/.env.older", "shop/.env.large", "shop/.env.zero"} {
		young.has(t, "a lie", rel, "-")
	}
}

// Where others can read what comes, nothing is asked for. The owner's word in the terminal ends it for good.
func TestApartUntilTheOwnersWord(t *testing.T) {
	o := newHome(t)
	old := o.add(t, "dev_pro", "MacBook-Pro")
	young := o.add(t, "dev_air", "MacBook-Air")
	old.settled(t, "shop/.env", "A=s3cret-1\n")
	old.welcome(t) // sealed before the other one said what it is
	hellos := 0
	system := func() {
		young.w.System = func(context.Context) contract.ValuesApart { return contract.ValuesManaged }
		young.w.Reconnect = func() { hellos++ }
	}
	system()
	if why := young.w.Apart(t.Context()); why != contract.ValuesManaged {
		t.Fatalf("the hello says %q", why)
	}
	young.welcome(t)
	young.ticks(t, 3)
	young.has(t, "a managed computer", "shop/.env", "-")
	if hellos != 0 {
		t.Errorf("%d more hellos", hellos)
	}
	command := *young.Computer // another process
	if err := command.Want(t.Context()); err != nil {
		t.Fatal(err)
	}
	young.ticks(t, 3)
	if hellos != 1 {
		t.Errorf("%d more hellos after the owner's word, want 1", hellos)
	}
	if why := young.w.Apart(t.Context()); why != "" {
		t.Errorf("the next hello says %q", why)
	}
	young.welcome(t)
	young.has(t, "after the owner's word", "shop/.env", "A=s3cret-1\n")
	young.restart()
	system()
	if why := young.w.Apart(t.Context()); why != "" {
		t.Errorf("after a restart the hello says %q", why)
	}
}

// A program that writes the file just now is not disturbed: it is tried again.
func TestAFileThatChangesJustNow(t *testing.T) {
	o := newHome(t)
	old := o.add(t, "dev_pro", "MacBook-Pro")
	young := o.add(t, "dev_air", "MacBook-Air")
	old.settled(t, "shop/.env", "A=s3cret-1\nB=s3cret-2\n")
	old.welcome(t)
	young.edit(t, "shop/.env", "A=s3cret-1\n")
	young.welcome(t)
	young.has(t, "written just now", "shop/.env", "A=s3cret-1\n")
	young.ticks(t, 4)
	young.has(t, "a minute later", "shop/.env", "A=s3cret-1\n# From MacBook-Pro (Lunafold)\nB=s3cret-2\n")
}

// The file changes on the other computer between the list and the copy: that one is not the copy that the list named, and it
// comes with the next look.
func TestANewerCopyMeanwhile(t *testing.T) {
	o := newHome(t)
	old := o.add(t, "dev_pro", "MacBook-Pro")
	young := o.add(t, "dev_air", "MacBook-Air")
	old.settled(t, "shop/.env", "A=s3cret-1\n")
	old.welcome(t)
	young.hub.before = func(call string) error {
		if call == "copy" {
			young.hub.before = nil
			old.edit(t, "shop/.env", "A=s3cret-2\n")
			old.ticks(t, 4)
		}
		return nil
	}
	young.welcome(t)
	young.has(t, "at first", "shop/.env", "-")
	young.ticks(t, 4)
	young.has(t, "with the next look", "shop/.env", "A=s3cret-2\n")
}
