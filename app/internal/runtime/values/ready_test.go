package values

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
)

// running is a machine whose Run goes, with a clock that only the test moves.
func running(t *testing.T, h *hub) (*server, *fakes.Clock) {
	t.Helper()
	s := newServer(t, h, "dev_box")
	clock := fakes.NewClock(time.Now())
	s.clock = clock
	s.restart(s.d.Dir)
	s.run(t)
	return s, clock
}

func (s *server) run(t *testing.T) {
	t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	var done sync.WaitGroup
	done.Go(func() { s.Run(ctx) })
	t.Cleanup(func() { stop(); done.Wait() })
}

// step is Ready as the start of an agent in the shop's folder calls it; the channel closes when it returned.
func (s *server) step() chan struct{} { return s.stepIn("shop") }

func (s *server) stepIn(cwd string) chan struct{} {
	done := make(chan struct{})
	go func() { defer close(done); s.Ready(context.Background(), spc, cwd) }()
	return done
}

func over(t *testing.T, what string, done chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatalf("%s: still not over", what)
	}
}

func goesOn(t *testing.T, what string, done chan struct{}) {
	t.Helper()
	select {
	case <-done:
		t.Fatalf("%s: over already", what)
	case <-time.After(50 * time.Millisecond):
	}
}

// waitsIn is a step that waits for copies. It returns when the answer that says so is in: from then on the clock may move.
func (s *server) waitsIn(t *testing.T, cwd, what string) chan struct{} {
	t.Helper()
	answers := func() int { s.Machine.mu.Lock(); defer s.Machine.mu.Unlock(); return s.ended }
	before, end := answers(), time.Now().Add(20*time.Second)
	done := s.stepIn(cwd)
	for answers() == before {
		if time.Sleep(time.Millisecond); time.Now().After(end) {
			t.Fatalf("%s: no answer", what)
		}
	}
	goesOn(t, what, done)
	return done
}

func (h *hub) set(edit func()) { h.mu.Lock(); defer h.mu.Unlock(); edit() }

func (h *hub) asksFor(root string, files, names int64) {
	h.set(func() {
		h.mine.Asks = append(h.mine.Asks, contract.ValuesAsk{ValuesProject: contract.ValuesProject{SpaceID: spc, Root: root}, Files: files, Names: names})
	})
}

// waits says for which projects files of an allowed project are still to come, all of them soon or none.
func (h *hub) waits(soon bool, files int64, roots ...string) {
	h.set(func() {
		h.mine.Waiting = nil
		for _, root := range roots {
			h.mine.Waiting = append(h.mine.Waiting, contract.ValuesWait{ValuesProject: contract.ValuesProject{SpaceID: spc, Root: root}, Files: files, Soon: soon})
		}
	})
}

const limit = contract.ValuesReadyWaitMs * time.Millisecond

// values.md §6.5: the file is there when an agent may start, also when its copy is still being sealed; and whatever the
// router does, the step ends in time and says nothing.
func TestReadyBringsTheFileInTime(t *testing.T) {
	h := newHub()
	s, clock := running(t, h)
	h.allow("shop", "dev_box")
	h.seal(t, "dev_box", fileRef("shop", ".env"), "KEY=s3cret-1\n")
	over(t, "nothing waits", s.step())
	s.has(t, "after the step", "shop/.env", "KEY=s3cret-1\n")

	h.waits(true, 1, "shop")
	done := s.step()
	goesOn(t, "a connected computer still seals a file", done)
	h.seal(t, "dev_box", fileRef("shop", "api/.env"), "KEY=s3cret-2\n")
	h.waits(true, 1)
	s.mkdir(t, "shop/api")
	s.Changed()
	over(t, "the copy came", done)
	s.has(t, "the second file", "shop/api/.env", "KEY=s3cret-2\n")

	// It never comes: the wait ends at the limit, and the next start does not wait again before the router says something else.
	h.waits(true, 1, "shop")
	done = s.waitsIn(t, "shop", "a copy that never comes")
	clock.Advance(limit)
	over(t, "at the limit", done)
	over(t, "the next start", s.step())
	s.Welcome(trustDep, "dev_box")
	over(t, "the next start after a welcome", s.step())
	s.Changed()
	over(t, "after values.changed about something else", s.step())
	h.waits(true, 2, "shop")
	done = s.waitsIn(t, "shop", "when another file is to come")
	clock.Advance(limit)
	over(t, "at the limit again", done)
	h.waits(false, 2, "shop")
	over(t, "the computer sleeps", s.step())
	h.waits(true, 2, "shop")
	done = s.waitsIn(t, "shop", "it is awake again")
	clock.Advance(limit)
	over(t, "at the limit once more", done)

	h.set(func() { h.err = errors.New("no way to the router") })
	s.Changed()
	over(t, "the router is away", s.step())

	hang, asked := make(chan struct{}), make(chan struct{}, 9)
	h.set(func() { h.err, h.asked = nil, func() { asked <- struct{}{}; <-hang } })
	defer close(hang)
	done = s.step()
	over(t, "the router is asked", asked)
	goesOn(t, "the router says nothing", done)
	// The look before the agent does not wait for that answer.
	look := make(chan struct{})
	go func() { defer close(look); s.MoreTrust(context.Background(), s.space, filepath.Join(s.space, "shop")) }()
	over(t, "the look at the files", look)
	clock.Advance(limit)
	over(t, "the router says nothing, at the limit", done)
}

// values.md §6.5: a start waits for the project of its own folder and for no other, also when that project has no folder on
// this machine yet.
func TestAStartWaitsForItsOwnProject(t *testing.T) {
	h := newHub()
	s, clock := running(t, h)
	s.mkdir(t, "shop/.git")
	s.mkdir(t, "shop/web")
	h.waits(true, 1, "shop", "new", "new/app")
	over(t, "a folder of no such project", s.stepIn(""))
	over(t, "another project that has none on this disk", s.stepIn("newer"))
	for _, cwd := range []string{"shop/web", "new", "new/app/src"} {
		done := s.waitsIn(t, cwd, cwd)
		clock.Advance(limit)
		over(t, cwd, done)
	}
	s.Machine.mu.Lock()
	defer s.Machine.mu.Unlock()
	for i, root := range []string{"shop", "new", "new/app"} {
		if len(s.vain) != 3 || s.vain[i].Root != root {
			t.Fatalf("waited in vain for %+v", s.vain)
		}
	}
}

// values.md §6.5: what is still missing when an agent starts is said, for its own project.
func TestWhatAStartSaysIsMissing(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	s.mkdir(t, "shop/.git")
	s.mkdir(t, "shop/web")
	s.mkdir(t, "blog")
	h.allow("*", "*")
	h.seal(t, "dev_box", fileRef("shop", ".env"), "KEY=s3cret-1\n")
	says := func(when, cwd, want string) {
		t.Helper()
		if got := s.Missing(spc, cwd); !strings.Contains(got, want) || want == "" && got != "" {
			t.Errorf("%s: %q, want %q", when, got, want)
		}
	}
	s.ask(t)
	says("all is there", "shop/web", "")
	h.waits(false, 1, "shop")
	s.ask(t)
	says("the computer sleeps, or was removed", "shop/web", "is asleep or away. They come here when a computer that has them is back.")
	says("in another project", "blog", "")
	says("in a folder that is not here", "gone", "")
	h.waits(true, 1, "shop")
	s.ask(t)
	says("the computer is late", "shop", "did not send them in time")
	h.waits(true, 1)
	s.ask(t)
	says("nothing waits any more", "shop/web", "")

	link := filepath.Join(s.space, "shop/.env")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if !symlink(t, "other", link) {
		t.Skip("this user may not make symlinks: the rest is about one")
	}
	h.seal(t, "dev_box", fileRef("shop", ".env"), "KEY=s3cret-2\n")
	s.ask(t)
	says("a link", "shop/web", ".env is a link")
	says("a link in another project", "blog", "")
	if got := s.Warnings(); len(got) != 1 || got[0].Code != contract.WarnValuesNotWritten || got[0].Details["path"] != "shop/.env" ||
		got[0].Details["reason"] != "link" || got[0].Details["spaceId"] != spc {
		t.Errorf("warnings %+v", got)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	s.look(t)
	says("the link is gone", "shop/web", "")
	if got := s.Warnings(); got != nil {
		t.Errorf("warnings %+v", got)
	}
}

// A project that comes to this machine for the first time has no folder at that step: the file is written when the folder is
// listed, before the agent (values.md §6.5).
func TestAFirstSessionHasItsFile(t *testing.T) {
	h := newHub()
	s, _ := running(t, h)
	h.allow("new", "dev_box")
	h.seal(t, "dev_box", fileRef("new", ".env"), "KEY=s3cret-1\n")
	over(t, "the step", s.stepIn("new/src"))
	s.has(t, "before the files came", "new", "-")
	s.mkdir(t, "new/src")
	h.mu.Lock()
	asks := h.asks
	h.mu.Unlock()
	if items := s.MoreTrust(t.Context(), s.space, filepath.Join(s.space, "new", "src")); items != nil {
		t.Errorf("asked for %+v", items)
	}
	s.has(t, "before the agent", "new/.env", "KEY=s3cret-1\n")
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.asks != asks {
		t.Errorf("the look asked the router %d times", h.asks-asks)
	}
}

// values.md §5.6: one item for the project that holds the session's folder, by this machine's own disk.
func TestTheProjectOfASessionIsAskedFor(t *testing.T) {
	h := newHub()
	s, _ := running(t, h)
	for _, d := range []string{"shop/.git", "shop/web/src", "plain/deep"} {
		s.mkdir(t, d)
	}
	list := func(folder string) []contract.TrustItem {
		return s.MoreTrust(t.Context(), s.space, filepath.Join(s.space, filepath.FromSlash(folder)))
	}
	item := func(root, name string) []contract.TrustItem {
		return []contract.TrustItem{{Group: contract.TrustValues, Name: name, Root: &root,
			Digest: contract.TrustDigest(contract.TrustValues, root, "values", []string{spc, "dev_box", s.PublicKey()})}}
	}
	same := func(what, folder string, want []contract.TrustItem) {
		t.Helper()
		if got := list(folder); !slices.EqualFunc(got, want, func(a, b contract.TrustItem) bool {
			return a.Group == b.Group && a.Name == b.Name && a.Digest == b.Digest && *a.Root == *b.Root
		}) {
			t.Errorf("%s: %+v, want %+v", what, got, want)
		}
	}
	over(t, "an older router", s.step())
	same("an older router", "shop", nil)

	h.asksFor("shop", 2, 6)
	h.asksFor("plain", 1, 1)
	h.asksFor("", 1, 3)
	// An item that came between the two looks of a start would end that agent, so only a start itself brings one.
	if err := s.Pass(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	same("an ask that no start made", "shop", nil)
	one, other := s.step(), s.step() // two sessions start at the same moment
	over(t, "one start", one)
	over(t, "the other", other)
	same("the project's folder", "shop", item("shop", "6 values in 2 files"))
	same("a folder in it", "shop/web/src", item("shop", "6 values in 2 files"))
	same("a folder without git", "plain", item("plain", "1 value in 1 file"))
	same("a folder below it is a project of its own", "plain/deep", nil)
	same("the workspace's own folder", "", item("", "3 values in 1 file"))
	same("a folder that is not here", "gone", nil)
	if got := s.MoreTrust(t.Context(), t.TempDir(), "/"); got != nil {
		t.Errorf("a folder in no space: %+v", got)
	}

	// The owner said yes to the shop, on this machine: any look takes the item away.
	h.set(func() { h.mine.Asks = h.mine.Asks[1:] })
	if err := s.Pass(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	same("after the yes", "shop", nil)
	same("the others are still asked for", "", item("", "3 values in 1 file"))

	// With another key, or as another device, it is another question.
	before := list("")[0].Digest
	s.Welcome(trustDep, "dev_again")
	same("before the new device asked", "", nil)
	h.set(func() { h.devices = append(h.devices, contract.Device{DeviceID: "dev_again"}) })
	over(t, "the new device asks", s.step())
	if got := list(""); len(got) != 1 || got[0].Digest == before {
		t.Errorf("a machine that was added again lists %+v", got)
	}
}

// values.md §5.5: the first welcome brings the passkeys after this machine asked for its values. The yes that did not count
// is looked at again then, whichever comes first.
func TestAYesCountsOnceThePasskeysAreHere(t *testing.T) {
	h := newHub()
	s, _ := running(t, h)
	unknown := errors.New("no such passkey")
	s.refuse.Store(&unknown)
	h.allow("shop", "dev_box")
	h.seal(t, "dev_box", fileRef("shop", ".env"), "KEY=s3cret-1\n")
	over(t, "the step", s.step())
	s.has(t, "a yes that nobody could check", "shop/.env", "-")
	s.refuse.Store(nil)
	s.OwnerChanged()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(2 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(s.space, "shop/.env")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no file after the passkeys came")
		}
	}

	// The passkeys come between the answer and the check of its yes.
	s.refuse.Store(&unknown)
	s.Machine.mu.Lock()
	s.refused = false
	s.Machine.mu.Unlock()
	h.set(func() { h.asked = s.OwnerChanged })
	if err := s.fetch(t.Context(), records{filepath.Join(s.d.Dir, trustDep)}, "dev_box", false); err != nil {
		t.Fatal(err)
	}
	h.set(func() { h.asked = nil })
	s.Machine.mu.Lock()
	defer s.Machine.mu.Unlock()
	if !s.refused || !s.Machine.ask && s.begun < 3 {
		t.Errorf("refused %v, asks again %v, %d passes", s.refused, s.Machine.ask, s.begun)
	}
}

// values.md §6.6: the machine's own values go once for each time that the owner asked, but not one that it made for itself.
func TestTheComputersValuesAgain(t *testing.T) {
	h, ref := newHub(), fileRef("shop", ".env")
	s := newServer(t, h, "dev_box")
	h.allow("*", "*")
	h.seal(t, "dev_box", ref, "# shop\nA=s3cret-a\nB=s3cret-b\nPASSWORD=s3cret-p\n")
	s.ask(t)
	made := envfile.Mark + "\nPASSWORD=s3cret-made\n"
	s.put(t, "shop/.env", "# shop\nA=s3cret-wrong\nONLY=s3cret-here\n"+made) // B was taken out
	s.look(t)
	h.again = map[contract.ValuesFileRef]int64{ref: 100}
	s.ask(t)
	want := "# shop\nA=s3cret-a\nB=s3cret-b\n" + made
	s.has(t, "the computer's values", "shop/.env", want)

	s.put(t, "shop/.env", "A=s3cret-mine\nB=s3cret-b\n"+made)
	s.restart(s.d.Dir)
	s.ask(t)
	s.has(t, "the same time once more", "shop/.env", "A=s3cret-mine\nB=s3cret-b\n"+made)
	h.again[ref] = 200
	h.seal(t, "dev_box", ref, "A=s3cret-a2\nB=s3cret-b\nPASSWORD=s3cret-p\n")
	s.ask(t)
	s.has(t, "a later time, with a new text", "shop/.env", "A=s3cret-a2\nB=s3cret-b\n"+made)

	// A yes that ended and came again brings back no old wish.
	s.put(t, "shop/.env", "A=s3cret-a2\nMINE=s3cret-m\n")
	s.look(t)
	h.set(func() { h.yeses = nil })
	s.ask(t)
	s.has(t, "without a yes", "shop/.env", "MINE=s3cret-m\n")
	h.allow("*", "*")
	s.ask(t)
	s.has(t, "with a new yes", "shop/.env", "A=s3cret-a2\nB=s3cret-b\nPASSWORD=s3cret-p\nMINE=s3cret-m\n")
}

// values.md §6.7: what stays out of chats is known before a file has it, and at the next start before anything goes out.
func TestGivenValuesAreKnownFirst(t *testing.T) {
	h, ref := newHub(), fileRef("shop", ".env")
	s := newServer(t, h, "dev_box")
	h.allow("*", "*")
	told := 0
	s.d.Secrets = func(values []string) {
		told++
		s.secrets.Store(&values)
		if data, _ := os.ReadFile(filepath.Join(s.space, "shop/.env")); told == 1 && len(data) > 0 {
			t.Error("the file was written first")
		}
	}
	h.seal(t, "dev_box", ref, "KEY=s3cret-1\nPORT=8080\nDB=postgres\n")
	s.ask(t)
	s.look(t)
	want := []string{"s3cret-1"}
	if got := s.secrets.Load(); told != 1 || got == nil || !slices.Equal(*got, want) {
		t.Errorf("told %d times, last %v", told, got)
	}
	key, _ := s.key()
	s.restart(s.d.Dir)
	if got := s.Given(); !slices.Equal(got, append([]string{key}, want...)) {
		t.Errorf("at the next start %v", got)
	}
	if s.PublicKey(); !slices.Equal(*s.secrets.Load(), []string{key}) {
		t.Errorf("the key that opens them is not kept out: %v", s.secrets.Load())
	}
}

// A machine that was removed while it asked takes nothing any more: its key is gone.
func TestNothingComesAfterTheRemoval(t *testing.T) {
	h, ref := newHub(), fileRef("shop", ".env")
	s := newServer(t, h, "dev_box")
	_, public := s.key()
	if err := s.dropKey(); err != nil {
		t.Fatal(err)
	}
	if took, err := s.accept(records{filepath.Join(s.d.Dir, trustDep)}, contract.MyValuesFile{ValuesFileRef: ref}, "dev_box", public, 1, []byte("A=s3cret-1\n")); took || err != nil {
		t.Errorf("took %v %v", took, err)
	}
	s.look(t)
	s.has(t, "after the removal", "shop/.env", "-")
}
