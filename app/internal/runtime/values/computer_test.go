package values

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
)

// laptop is a computer with its own copy of the space, and the project shop in it.
type laptop struct {
	*Computer
	space string
}

// newLaptop is a computer of the list. The owner lets the servers have the values of every project.
func newLaptop(t *testing.T, h *hub, id string, servers ...*server) *laptop {
	t.Helper()
	space, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	l := &laptop{&Computer{API: from{h, id}, Book: book{h, id}, Dir: t.TempDir(), DeploymentID: trustDep, DeviceID: id, Now: time.Now}, space}
	l.write(t, "shop/.git/HEAD", "x")
	key, err := l.PublicKey()
	if err != nil {
		t.Fatal(err)
	}
	h.joined(id)
	h.mu.Lock()
	h.devices[slices.IndexFunc(h.devices, func(d contract.Device) bool { return d.DeviceID == id })].SealKey = key
	h.mu.Unlock()
	for _, s := range servers {
		h.allow("*", s.id)
	}
	t.Cleanup(func() { // no value is in its files
		for _, f := range []string{"state/values.json", "state/values-here.json"} {
			if data, err := os.ReadFile(filepath.Join(l.Dir, f)); err == nil && strings.Contains(string(data), "s3cret") {
				t.Errorf("a value stands in %s", f)
			}
			if st, err := os.Stat(filepath.Join(l.Dir, f)); err == nil && st.Mode().Perm() != 0o600 && runtime.GOOS != "windows" { // there the folder's rights count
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

// edited writes the .env of the project shop as an edit of a while ago.
func (l *laptop) edited(t *testing.T, ago time.Duration, text string) {
	t.Helper()
	l.write(t, "shop/.env", text)
	at := time.Now().Add(-ago)
	if err := os.Chtimes(filepath.Join(l.space, "shop/.env"), at, at); err != nil {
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

// version is how many copies of the .env of shop the hub took for a machine.
func (h *hub) version(to string) int64 { return int64(h.took[copyOf{fileRef("shop", ".env"), to}]) }

// held is what the hub has of a file for a machine.
func (h *hub) held(ref contract.ValuesFileRef, to string) *contract.ValuesCopy {
	for _, f := range h.files {
		for i, c := range f.Copies {
			if f.ValuesFileRef == ref && c.To == to {
				return &f.Copies[i]
			}
		}
	}
	return nil
}

// sealedFor are the machines for which the hub has bytes, each once.
func (h *hub) sealedFor() (to []string) {
	for at := range h.sealed {
		to = append(to, at.to)
	}
	slices.Sort(to)
	return slices.Compact(to)
}

// From a computer through the hub into the project's file on a server, and nothing readable on the way.
func TestFromAComputerToAServer(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	s.mkdir(t, "shop/apps/web")
	mac := newLaptop(t, h, "dev_mac")
	mac.write(t, "shop/.env", "DATABASE_URL=s3cret-db\nx.y=s3cret-odd\n")
	mac.write(t, "shop/apps/web/.env.local", "KEY=\"s3cret\ntwo lines\"\n")
	mac.write(t, "shop/.env.example", "DATABASE_URL=\n")
	rep := mac.send(t, "shop/apps") // any folder of the project
	if rep.Project.Root != "shop" || len(rep.Files) != 2 || rep.Files[0].Values != 2 || rep.outcome(t, contract.ToRecovery) != Sent || rep.outcome(t, "dev_box") != "" {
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
	if rep = mac.send(t, "shop"); rep.outcome(t, "dev_box") != Sent {
		t.Fatalf("report after the yes %+v", rep)
	}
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

// A folder without git where nobody worked yet is in no list of the router. Its values reach a server that gets the yes later,
// from the computer that sent them and from one that they came to.
func TestAFolderThatNoListNames(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	s.mkdir(t, "notes")
	mac := newLaptop(t, h, "dev_mac")
	spaces := []contract.LocalSpace{{SpaceID: spc, Path: mac.space, Name: "dev"}}
	mac.write(t, "notes/.env", "KEY=s3cret-notes\n")
	mac.send(t, "notes")
	h.allow("notes", "dev_box")
	if _, err := mac.SendAll(t.Context(), nil, spaces); err != nil {
		t.Fatal(err)
	}
	s.ask(t)
	s.has(t, "after the yes", "notes/.env", "KEY=s3cret-notes\n")

	if err := os.RemoveAll(filepath.Join(mac.space, "notes")); err != nil {
		t.Fatal(err)
	}
	if reports, err := mac.SendAll(t.Context(), nil, spaces); err != nil || len(reports) > 0 {
		t.Errorf("a folder that is gone: %+v %v", reports, err)
	}
}

// A workspace can be one project: its own folder is the root, written as "".
func TestTheWorkspaceIsAProject(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	s.mkdir(t, "web")
	takeBack := h.allow("", "dev_box")
	mac := newLaptop(t, h, "dev_mac")
	mac.write(t, ".git/HEAD", "x")
	mac.write(t, ".env", "A=s3cret-1\n")
	mac.write(t, "web/.env", "B=s3cret-2\n")
	mac.write(t, "shop/.env", "C=s3cret-3\n") // a project of its own, which this yes does not cover
	if rep := mac.send(t, "web"); rep.Project != (contract.ValuesProject{SpaceID: spc}) || len(rep.Files) != 2 || rep.outcome(t, "dev_box") != Sent {
		t.Fatalf("report %+v", rep)
	}
	mac.send(t, "shop")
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
	a.edited(t, 60*time.Minute, "V=s3cret-a1\n")
	step("nothing is there", a.send(t, "shop").outcome(t, "dev_box"), Sent, 1, "V=s3cret-a1\n")
	step("again", a.send(t, "shop").outcome(t, "dev_box"), Same, 1, "V=s3cret-a1\n")

	b.write(t, "shop/.env", "V=s3cret-b1\n")
	step("another computer looks for the first time", b.send(t, "shop").outcome(t, "dev_box"), Other, 1, "V=s3cret-a1\n")
	step("and again", b.send(t, "shop").outcome(t, "dev_box"), Other, 1, "V=s3cret-a1\n")
	b.edited(t, 50*time.Minute, "V=s3cret-b2\n")
	step("it changes its file", b.send(t, "shop").outcome(t, "dev_box"), Sent, 2, "V=s3cret-b2\n")
	step("the first one looks", a.send(t, "shop").outcome(t, "dev_box"), Other, 2, "V=s3cret-b2\n")
	a.edited(t, 40*time.Minute, "V=s3cret-a2\n")
	step("the first one changes its file", a.send(t, "shop").outcome(t, "dev_box"), Sent, 3, "V=s3cret-a2\n")

	if err := os.Remove(filepath.Join(a.Dir, "state/values.json")); err != nil {
		t.Fatal(err)
	}
	step("its record is lost: it cannot tell whose copy it is", a.send(t, "shop").outcome(t, "dev_box"), Other, 3, "V=s3cret-a2\n")
	a.edited(t, 30*time.Minute, "V=s3cret-a2b\n")
	step("and it changes its file", a.send(t, "shop").outcome(t, "dev_box"), Sent, 4, "V=s3cret-a2b\n")
	if err := os.WriteFile(filepath.Join(b.Dir, "state/values.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	step("another one's copy, and the record is damaged", b.send(t, "shop").outcome(t, "dev_box"), Other, 4, "V=s3cret-a2b\n")

	// Another copy, of an older edit, comes between the look and the sending: it asks and decides again, once.
	a.edited(t, 20*time.Minute, "V=s3cret-a3\n")
	older := int64(1)
	h.first = func() { h.sealOf(t, "dev_box", fileRef("shop", ".env"), "V=s3cret-c1\n", &older) }
	step("one came first", a.send(t, "shop").outcome(t, "dev_box"), Sent, 6, "V=s3cret-a3\n")
	a.edited(t, 10*time.Minute, "V=s3cret-a4\n")
	h.first = func() {
		h.sealOf(t, "dev_box", fileRef("shop", ".env"), "V=s3cret-c2\n", &older)
		h.first = func() { h.sealOf(t, "dev_box", fileRef("shop", ".env"), "V=s3cret-c3\n", &older) }
	}
	step("one came first twice", a.send(t, "shop").outcome(t, "dev_box"), Refused, 8, "V=s3cret-a3\n") // the older edit goes over nothing
	// A number is the clock's (values.md §12.2), and the made-up hub gave the two copies the next ones: the clock has to be past them.
	time.Sleep(5 * time.Millisecond)
	step("the next time", a.send(t, "shop").outcome(t, "dev_box"), Sent, 9, "V=s3cret-a4\n")

	// A file that is gone here deletes nothing.
	if err := os.Remove(filepath.Join(a.space, "shop/.env")); err != nil {
		t.Fatal(err)
	}
	a.send(t, "shop")
	s.ask(t)
	s.has(t, "the file is gone on the computer", "shop/.env", "V=s3cret-a4\n")
}

// After a recovery a computer has the id of the one that was first (auth.md §6). What that one sent is not its own.
func TestARecoveryMakesNoOlderFileTheLatest(t *testing.T) {
	for _, c := range []struct {
		name   string
		joined bool
	}{{"on a computer that had joined, with an older file", true}, {"on a new one, with a file made from .env.example", false}} {
		t.Run(c.name, func(t *testing.T) {
			h := newHub()
			s := newServer(t, h, "dev_box")
			h.allow("*", "*")
			step := func(what string, l *laptop, want Outcome, text string) {
				t.Helper()
				if got := l.send(t, "shop").outcome(t, "dev_box"); got != want {
					t.Errorf("%s: %s, want %s", what, got, want)
				}
				s.ask(t)
				s.has(t, what, "shop/.env", text)
			}
			mac, pc := newLaptop(t, h, "dev_mac", s), newLaptop(t, h, "dev_pc", s)
			if c.joined {
				pc.edited(t, 3*time.Hour, "A=s3cret-old\n")
				step("the PC is first", pc, Sent, "A=s3cret-old\n")
			}
			mac.edited(t, 2*time.Hour, "A=s3cret-0\n")
			mac.send(t, "shop")
			mac.edited(t, time.Hour, "A=s3cret-new\n")
			step("the Mac has the latest edit", mac, Sent, "A=s3cret-new\n")
			if c.joined {
				step("the PC looks", pc, Other, "A=s3cret-new\n")
			} else {
				pc.write(t, "shop/.env", "A=s3cret-example\n")
			}

			pc.API, pc.Book, pc.DeviceID = from{h, "dev_mac"}, book{h, "dev_mac"}, "dev_mac"
			step("the PC after its recovery", pc, Other, "A=s3cret-new\n")
			step("and again", pc, Other, "A=s3cret-new\n")
			pc.write(t, "shop/.env", "A=s3cret-newest\n")
			step("the PC changes its file", pc, Sent, "A=s3cret-newest\n")
			step("which is its own now", pc, Same, "A=s3cret-newest\n")
		})
	}
}

// slowLaptop is the router for a computer on a slow line: its answer comes after five seconds, and what the computer does
// with it takes ten more.
type slowLaptop struct {
	from
	clock *fakes.Clock
}

func (s slowLaptop) Values(ctx context.Context) (contract.ValuesView, error) {
	defer s.clock.Advance(5 * time.Second)
	return s.from.Values(ctx)
}

// An edit has the time that the disk says, by the computer's own clock, whatever the router's clock says and however long its
// answer takes (values.md §12.2). The same edit is no later one when the record of it is lost.
func TestTheRoutersClockMovesNoEdit(t *testing.T) {
	h := newHub()
	mac := newLaptop(t, h, "dev_mac", newServer(t, h, "dev_box"))
	clock := fakes.NewClock(time.Now().Truncate(time.Millisecond))
	h.now, mac.Now = clock.Now, func() time.Time { return clock.Now().Add(-time.Hour) } // its own clock is an hour behind that of the router
	mac.API = slowLaptop{from{h, "dev_mac"}, clock}
	mac.edited(t, 2*time.Hour, "A=s3cret-1\n")
	st, err := os.Stat(filepath.Join(mac.space, "shop/.env"))
	if err != nil {
		t.Fatal(err)
	}
	want := st.ModTime().UnixMilli()
	got := mac.send(t, "shop").outcome(t, "dev_box")
	if signed := textOf(ptr(h.texts[copyOf{fileRef("shop", ".env"), "dev_box"}])); got != Sent || signed.Edited != want || h.edited[fileRef("shop", ".env")] != want {
		t.Fatalf("%s, signed %d, told %d, want %d", got, signed.Edited, h.edited[fileRef("shop", ".env")], want)
	}
	if err := os.Remove(filepath.Join(mac.Dir, "state/values.json")); err != nil {
		t.Fatal(err)
	}
	mac.API = from{h, "dev_mac"}
	if got := mac.send(t, "shop").outcome(t, "dev_box"); got != Other || h.version("dev_box") != 1 {
		t.Fatalf("the same edit again: %s with version %d", got, h.version("dev_box"))
	}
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
	h.held(fileRef("shop", ".env"), "dev_box").Version = 1
	if got := mac.send(t, "shop").outcome(t, "dev_box"); got != Sent || h.version("dev_box") != 4 {
		t.Errorf("nothing changed here, and the hub has an old copy: %s with version %d", got, h.version("dev_box"))
	}
	if got := mac.send(t, "shop").outcome(t, "dev_box"); got != Same {
		t.Errorf("the hub has it again: %s", got)
	}
	edit("after the hub went back", "A=s3cret-4\n", 5)
	h.files = nil
	edit("after the hub lost it", "A=s3cret-5\n", 6)
}

// values.md §4.4: the later edit wins, whichever computer looks first or was away in between.
func TestTheLaterEditWins(t *testing.T) {
	hour := func(ago int) time.Time { return time.Now().Add(-time.Duration(ago) * time.Hour) }
	start := func(t *testing.T) (h *hub, s *server, mac, pc *laptop) {
		h = newHub()
		s = newServer(t, h, "dev_box")
		h.allow("*", "*")
		return h, s, newLaptop(t, h, "dev_mac", s), newLaptop(t, h, "dev_pc", s)
	}
	at := func(t *testing.T, l *laptop, text string, when time.Time) {
		t.Helper()
		l.write(t, "shop/.env", text)
		if err := os.Chtimes(filepath.Join(l.space, "shop/.env"), when, when); err != nil {
			t.Fatal(err)
		}
	}
	has := func(t *testing.T, s *server, l *laptop, what string, want Outcome, text string) {
		t.Helper()
		if got := l.send(t, "shop").outcome(t, s.id); got != want {
			t.Errorf("%s: %s, want %s", what, got, want)
		}
		s.ask(t)
		s.has(t, what, "shop/.env", text)
	}

	t.Run("a new server", func(t *testing.T) {
		h, s, mac, pc := start(t)
		at(t, mac, "A=s3cret-today\n", hour(1))
		at(t, pc, "A=s3cret-last-year\n", hour(24*365))
		has(t, s, mac, "the Mac's", Sent, "A=s3cret-today\n")
		has(t, s, pc, "the PC finds an older file", Other, "A=s3cret-today\n")
		// Another server: the PC looks first.
		s2 := newServer(t, h, "dev_gpu")
		has(t, s2, pc, "the PC looks first", Sent, "A=s3cret-last-year\n")
		has(t, s2, mac, "the Mac looks", Sent, "A=s3cret-today\n")
		has(t, s2, pc, "the PC looks again", Other, "A=s3cret-today\n")
	})
	t.Run("an edit on a computer that slept since", func(t *testing.T) {
		_, s, mac, pc := start(t)
		at(t, pc, "A=s3cret-1\n", hour(300))
		has(t, s, pc, "the PC's", Sent, "A=s3cret-1\n")
		at(t, mac, "A=s3cret-1\n", hour(290))
		has(t, s, mac, "the same text here", Sent, "A=s3cret-1\n")
		at(t, pc, "A=s3cret-old-edit\n", hour(200)) // and the lid closes
		at(t, mac, "A=s3cret-new-edit\n", hour(20))
		has(t, s, mac, "the Mac's edit", Sent, "A=s3cret-new-edit\n")
		has(t, s, pc, "the PC wakes", Other, "A=s3cret-new-edit\n")
		has(t, s, mac, "nobody answers that", Same, "A=s3cret-new-edit\n")
		at(t, pc, "A=s3cret-at-last\n", hour(0))
		has(t, s, pc, "the PC's next edit", Sent, "A=s3cret-at-last\n")
	})
	t.Run("a new laptop with the example", func(t *testing.T) {
		_, s, mac, pc := start(t)
		at(t, mac, "A=s3cret-real\n", hour(100))
		has(t, s, mac, "the Mac's", Sent, "A=s3cret-real\n")
		pc.write(t, "shop/.env", "A=s3cret-changeme\n")
		has(t, s, pc, "its first look", Other, "A=s3cret-real\n")
		s2 := newServer(t, s.hub, "dev_gpu")
		has(t, s2, pc, "another server, and it looks first", Sent, "A=s3cret-changeme\n")
		has(t, s2, mac, "the Mac looks", Sent, "A=s3cret-real\n")
		pc.write(t, "shop/.env", "A=s3cret-filled-in\n")
		has(t, s, pc, "it is filled in", Sent, "A=s3cret-filled-in\n")
	})
	t.Run("another file moved here", func(t *testing.T) {
		_, s, mac, pc := start(t)
		at(t, mac, "A=s3cret-1\n", hour(10))
		has(t, s, mac, "the first text", Sent, "A=s3cret-1\n")
		at(t, pc, "A=s3cret-2\n", hour(5))
		pc.send(t, "shop")
		at(t, mac, "A=s3cret-3\n", hour(100)) // mv .env.new .env keeps the time of the new file
		has(t, s, mac, "a text with an older time", Sent, "A=s3cret-3\n")
	})
	t.Run("a clock that is wrong", func(t *testing.T) {
		_, s, mac, pc := start(t)
		mac.Now = func() time.Time { return time.Now().Add(3 * time.Hour) }
		at(t, mac, "A=s3cret-1\n", hour(-2)) // an hour ago, by the right time
		has(t, s, mac, "the first text", Sent, "A=s3cret-1\n")
		at(t, pc, "A=s3cret-1\n", hour(2))
		has(t, s, pc, "an older edit", Other, "A=s3cret-1\n")
		takes := func(l *laptop) { // as each look does first: so a computer knows the versions of a clock that is ahead
			t.Helper()
			if _, err := l.Take(t.Context(), []contract.Project{listed("shop")}, []contract.LocalSpace{{SpaceID: spc, Path: l.space}}); err != nil {
				t.Fatal(err)
			}
		}
		takes(pc)
		at(t, pc, "A=s3cret-2\n", hour(0))
		has(t, s, pc, "a later edit", Sent, "A=s3cret-2\n")
		// Its file is of a time that is still to come. Nobody but the router could say that, and its word counts for nothing here.
		has(t, s, mac, "the wrong clock wins", Sent, "A=s3cret-1\n")
		mac.Now = time.Now
		takes(pc)
		has(t, s, mac, "its clock is right again", Same, "A=s3cret-1\n")
		at(t, pc, "A=s3cret-3\n", hour(0).Add(time.Second))
		pc.Now = func() time.Time { return time.Now().Add(time.Minute) }
		has(t, s, pc, "the next edit", Refused, "A=s3cret-1\n") // no copy came here, so its version is not known: the watch asks again
		pc.Now = func() time.Time { return time.Now().Add(3*time.Hour + time.Minute) }
		has(t, s, pc, "when its clock is there too", Sent, "A=s3cret-3\n")
		has(t, s, mac, "and the wrong clock is over", Other, "A=s3cret-3\n")
	})
}

// values.md §4.4: a file that is gone or left out by now is no question any more, and deletes nothing on a server.
func TestAFileThatIsGoneHere(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	h.allow("*", "*")
	mac := newLaptop(t, h, "dev_mac", s)
	mac.write(t, "shop/.env", "A=s3cret-1\n")
	mac.write(t, "shop/api/.env", "B=s3cret-2\n")
	mac.write(t, "shop/.env.test", "C=s3cret-3\n")
	mac.write(t, "blog/.git/HEAD", "x")
	mac.write(t, "blog/.env", "D=s3cret-4\n")
	mac.send(t, "blog")
	mac.send(t, "shop")
	s.mkdir(t, "shop/api")
	s.ask(t)
	h.puts = nil
	for _, f := range []string{"shop/.env", "blog/.env"} { // nobody looks at the blog
		if err := os.Remove(filepath.Join(mac.space, f)); err != nil {
			t.Fatal(err)
		}
	}
	mac.write(t, "shop/api/.git/HEAD", "x")             // a project of its own now
	mac.write(t, "shop/.lunafoldignore", ".env.test\n") // left out by the owner
	for range 2 {
		mac.send(t, "shop")
	}
	var told []string
	for _, p := range h.puts {
		if told = append(told, p.Root+"/"+p.Name); len(p.Names)+len(p.Copies) > 0 {
			t.Errorf("%s goes with %+v", p.Name, p)
		}
	}
	if slices.Sort(told); !slices.Equal(told, []string{"shop/.env", "shop/.env.test", "shop/api/.env"}) {
		t.Errorf("told the hub of %q", told)
	}
	s.ask(t)
	s.has(t, "what the server has", "shop/.env", "A=s3cret-1\n")
	s.has(t, "what the server has", "shop/api/.env", "B=s3cret-2\n")

	mac.write(t, "shop/.env", "A=s3cret-1\n")
	h.puts = nil
	if rep := mac.send(t, "shop"); rep.outcome(t, "dev_box") != Same || len(h.puts) != 1 || !slices.Equal(h.puts[0].Names, []string{"A"}) {
		t.Errorf("it is back: %+v, %d requests", rep, len(h.puts))
	}
}

// Whom a computer seals for, and with which key, the list says alone (values.md §12.2): never the router's devices.
func TestSealsForTheListAlone(t *testing.T) {
	h := newHub()
	newServer(t, h, "dev_box")
	newServer(t, h, "dev_stranger")
	h.computers = []contract.ValuesComputer{{DeviceID: "dev_mac"}, {DeviceID: "dev_ghost", SealKey: &h.devices[1].SealKey}} // which the router made up
	mac := newLaptop(t, h, "dev_mac")
	mac.write(t, "shop/.env", "A=s3cret-1\n")
	rep := mac.send(t, "shop")
	want := []MachineReport{{"dev_box", "dev_box", false}, {"dev_stranger", "dev_stranger", false}}
	if !slices.Equal(rep.Machines, want) || len(rep.Computers) != 0 || !slices.Equal(h.sealedFor(), []string{contract.ToRecovery}) {
		t.Errorf("before any yes: %+v, copies for %q", rep, h.sealedFor())
	}
	if len(h.puts) != 1 || !slices.Equal(h.puts[0].Names, []string{"A"}) {
		t.Errorf("sent %+v", h.puts)
	}
	mac.send(t, "shop")
	if len(h.puts) != 1 {
		t.Errorf("sent again: %+v", h.puts[1:])
	}
	takeBack := h.allow("shop", "dev_box")
	rep = mac.send(t, "shop")
	if want[0].May = true; !slices.Equal(rep.Machines, want) || rep.outcome(t, "dev_box") != Sent || !slices.Equal(h.sealedFor(), []string{"dev_box", contract.ToRecovery}) {
		t.Errorf("after the yes: %+v, copies for %q", rep, h.sealedFor())
	}
	takeBack()
	mac.write(t, "shop/.env", "A=s3cret-2\n")
	if rep = mac.send(t, "shop"); rep.Machines[0].May || h.version("dev_box") != 1 || h.version(contract.ToRecovery) != 2 {
		t.Errorf("after it was taken back: %+v, version %d", rep, h.version("dev_box"))
	}
	h.allow("blog", "dev_box")
	if rep = mac.send(t, "shop"); rep.Machines[0].May || h.version("dev_box") != 1 {
		t.Errorf("a yes for another project: %+v", rep)
	}
	at := int64(1)
	h.devices[1].RevokedAt = &at
	h.allow("*", "dev_stranger")
	if rep = mac.send(t, "shop"); len(rep.Machines) != 1 || h.version("dev_stranger") != 0 {
		t.Errorf("a server that was removed: %+v", rep)
	}
	// A new recovery code: the old copy opens with the old one alone, so each file is sealed again.
	private, public, err := contract.NewSealKey()
	if err != nil {
		t.Fatal(err)
	}
	h.code = [2]string{private, public}
	if rep = mac.send(t, "shop"); rep.outcome(t, contract.ToRecovery) != Sent {
		t.Errorf("after a new code: %+v", rep)
	}
	if rep = mac.send(t, "shop"); rep.outcome(t, contract.ToRecovery) != Same {
		t.Errorf("after that: %+v", rep)
	}
	// Off the list it sends nothing.
	h.devices[2].RevokedAt = &at
	h.puts = nil
	if _, err := mac.Send(t.Context(), contract.LocalSpace{SpaceID: spc, Path: mac.space}, "shop"); !errors.Is(err, ErrNoList) || len(h.puts) != 0 {
		t.Errorf("a computer that is on no list: %v, %d requests", err, len(h.puts))
	}
}

// What a removed computer signed counts for nothing. Each other one that has the file seals it for the machines again, also when its
// edit is the older one. The copy for the code stays: it can be the only one with the later edit (values.md §12.6).
func TestTheCopiesOfARemovedComputer(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	mac, pc := newLaptop(t, h, "dev_mac", s), newLaptop(t, h, "dev_pc")
	mac.edited(t, 2*time.Hour, "A=s3cret-mac\n")
	pc.edited(t, time.Hour, "A=s3cret-pc\n")
	mac.send(t, "shop")
	pc.send(t, "shop")
	if rep := mac.send(t, "shop"); rep.outcome(t, "dev_box") != Other || rep.outcome(t, contract.ToRecovery) != Other {
		t.Fatalf("the later edit is there: %+v", rep)
	}
	at := int64(1)
	h.devices[2].RevokedAt = &at
	if rep := mac.send(t, "shop"); rep.outcome(t, "dev_box") != Sent || rep.outcome(t, contract.ToRecovery) != Held {
		t.Errorf("after its removal: %+v", rep)
	}
	s.ask(t)
	s.has(t, "from the one that is left", "shop/.env", "A=s3cret-mac\n")
}

// The router's number never makes a version: it could use them up. What this computer took or sent does, and its clock.
func TestVersionsAreLikeStamps(t *testing.T) {
	h := newHub()
	mac := newLaptop(t, h, "dev_mac", newServer(t, h, "dev_box"))
	now := time.UnixMilli(1798600000000)
	h.now, mac.Now = func() time.Time { return now }, func() time.Time { return now }
	ref := fileRef("shop", ".env")
	version := func(what, text string, want int64) {
		t.Helper()
		mac.write(t, "shop/.env", text)
		mac.send(t, "shop")
		if got := textOf(ptr(h.texts[copyOf{ref, "dev_box"}])).Version; got != want {
			t.Errorf("%s: version %d, want %d", what, got, want)
		}
	}
	version("the clock", "A=s3cret-1\n", 1798600000000)
	version("the same moment", "A=s3cret-2\n", 1798600000001)
	now = now.Add(-time.Hour)
	version("the clock was put back", "A=s3cret-3\n", 1798600000002)
	now = now.Add(2 * time.Hour)
	version("later", "A=s3cret-4\n", 1798603600000)
	if err := mac.saveHere(here{Version: 1, DeviceID: "dev_mac", Files: []Came{{ValuesFileRef: ref, Taken: 1798700000000}}}); err != nil {
		t.Fatal(err)
	}
	version("a copy of a clock that is ahead", "A=s3cret-5\n", 1798700000001)
	h.held(ref, "dev_box").Version = 1 << 52 // the router says so, and takes nothing from here on
	mac.write(t, "shop/.env", "A=s3cret-6\n")
	h.puts = nil
	if rep := mac.send(t, "shop"); rep.outcome(t, "dev_box") != Refused {
		t.Errorf("a router that uses up the numbers: %+v", rep)
	}
	for _, p := range h.puts {
		for _, c := range p.Copies {
			if c.To == "dev_box" && c.Version > 1798700000009 {
				t.Errorf("the router's number went into version %d", c.Version)
			}
		}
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
	}
	h.allow("*", "*")
	mac.write(t, "shop/.env", "A=s3cret-1\n")
	rep := mac.send(t, "shop")
	if len(h.puts) != 2 || len(h.puts[0].Copies) != contract.ValueCopiesPerRequestMax || len(h.puts[1].Copies) != 3 || h.puts[0].Copies[0].To != contract.ToRecovery || len(h.sealed) != contract.ValueCopiesPerRequestMax+3 {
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
