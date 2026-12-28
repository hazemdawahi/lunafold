package values

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/ownertest"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/owner"
)

// ForgetValues is the router's: names and copies go, and the version of a copy goes on without a list naming it.
func (h from) ForgetValues(_ context.Context, spaceID, root, name string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.err != nil {
		return h.err
	}
	h.files = slices.DeleteFunc(h.files, func(f contract.ValuesFile) bool {
		return f.SpaceID == spaceID && f.Root == root && (name == "" || f.Name == name)
	})
	return nil
}

// counted is the hub with a list of what one computer asked it, and the versions that go on after a file was forgotten.
type counted struct {
	from
	calls  []string
	rows   int // that the hub writes for it
	hidden map[copyOf]int64
	before func(call string) error // runs before each one
}

func (c *counted) call(what string) error {
	c.calls = append(c.calls, what)
	if c.before != nil {
		return c.before(what)
	}
	return nil
}

func (c *counted) Devices(ctx context.Context) ([]contract.Device, error) {
	if err := c.call("devices"); err != nil {
		return nil, err
	}
	return c.from.Devices(ctx)
}

func (c *counted) Values(ctx context.Context) (contract.ValuesView, error) {
	if err := c.call("values"); err != nil {
		return contract.ValuesView{}, err
	}
	return c.from.Values(ctx)
}

func (c *counted) MyValuesCopy(ctx context.Context, ref contract.ValuesFileRef) (contract.MyValuesCopy, error) {
	if err := c.call("copy"); err != nil {
		return contract.MyValuesCopy{}, err
	}
	return c.from.MyValuesCopy(ctx, ref)
}

func (c *counted) HaveValues(ctx context.Context, req contract.ValuesHaveRequest) error {
	if err := c.call("have"); err != nil {
		return err
	}
	return c.from.HaveValues(ctx, req)
}

func (c *counted) PutValuesFile(ctx context.Context, req contract.PutValuesFileRequest) (contract.PutValuesFileResponse, error) {
	if err := c.call("put " + req.Root + "/" + req.Name); err != nil {
		return contract.PutValuesFileResponse{}, err
	}
	var stale []contract.CopyResult
	req.Copies = slices.DeleteFunc(slices.Clone(req.Copies), func(s contract.SealedCopy) bool {
		at := c.hidden[copyOf{req.ValuesFileRef, s.To}]
		if s.Replaces != at && at > 0 {
			stale = append(stale, contract.CopyResult{To: s.To, Status: contract.CopyStale, Version: at})
		}
		return s.Replaces != at && at > 0
	})
	if len(stale) > 0 {
		return contract.PutValuesFileResponse{Copies: stale}, nil
	}
	for i, s := range req.Copies {
		if at := (copyOf{req.ValuesFileRef, s.To}); c.hidden[at] > 0 {
			req.Copies[i].Replaces = 0
			delete(c.hidden, at)
		}
	}
	c.rows += 1 + len(req.Copies)
	return c.from.PutValuesFile(ctx, req)
}

func (c *counted) ForgetValues(ctx context.Context, spaceID, root, name string) error {
	if err := c.call("forget " + root + "/" + name); err != nil {
		return err
	}
	for _, f := range c.files {
		for _, v := range f.Copies {
			if f.SpaceID == spaceID && f.Root == root && (name == "" || name == f.Name) {
				if c.hidden == nil {
					c.hidden = map[copyOf]int64{}
				}
				c.hidden[copyOf{f.ValuesFileRef, v.To}] = v.Version
			}
		}
	}
	return c.from.ForgetValues(ctx, spaceID, root, name)
}

// desk is a computer whose daemon runs, on a clock of its own.
type desk struct {
	*laptop
	w        *Watch
	hub      *counted
	clock    *fakes.Clock
	projects []contract.Project
	logs     bytes.Buffer
	secrets  []string
}

func newDesk(t *testing.T, h *hub, id string, trusts ...*server) *desk {
	t.Helper()
	d := &desk{laptop: newLaptop(t, h, id, trusts...), clock: fakes.NewClock(time.Now().Add(time.Hour))}
	d.hub, h.now = &counted{from: from{h, id}}, d.clock.Now
	d.API, d.Now = d.hub, d.clock.Now
	d.Secrets = func(values []string) { d.secrets = values }
	d.projects = []contract.Project{listed("shop")}
	d.restart()
	t.Cleanup(func() {
		if strings.Contains(d.logs.String(), "s3cret") {
			t.Errorf("a value stands in the log:\n%s", &d.logs)
		}
		if t.Failed() {
			t.Logf("%s asked %q and logged:\n%s", id, d.hub.calls, &d.logs)
		}
	})
	return d
}

// restart is a new process on the same disk.
func (d *desk) restart() {
	d.Computer = &Computer{API: d.API, Dir: d.Dir, DeploymentID: d.DeploymentID, DeviceID: d.DeviceID, Now: d.Now, Check: d.Check, Signed: d.Signed, Secrets: d.Secrets}
	d.w = NewWatch(d.Computer, func() []contract.LocalSpace { return []contract.LocalSpace{{SpaceID: spc, Path: d.space, Name: "dev"}} },
		d.clock, slog.New(slog.NewTextHandler(&d.logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	d.w.Projects = func(context.Context) ([]contract.Project, error) {
		return slices.Clone(d.projects), d.hub.call("projects")
	}
	d.w.pins = stampOf(filepath.Join(d.Dir, pinsFile)) // as Run does first
}

func listed(root string) contract.Project {
	return contract.Project{SpaceID: spc, Root: root, Kind: contract.ProjectRepository, State: contract.ProjectPresent}
}

// edit writes a file at the clock's time.
func (d *desk) edit(t *testing.T, rel, text string) {
	t.Helper()
	d.write(t, rel, text)
	if err := os.Chtimes(filepath.Join(d.space, rel), d.clock.Now(), d.clock.Now()); err != nil {
		t.Fatal(err)
	}
}

func (d *desk) remove(t *testing.T, rel string) {
	t.Helper()
	if err := os.RemoveAll(filepath.Join(d.space, rel)); err != nil {
		t.Fatal(err)
	}
}

// symlink is os.Symlink, but for a Windows user who may not make links (Developer Mode is off): false, and there is none.
func symlink(t *testing.T, target, link string) bool {
	t.Helper()
	err := os.Symlink(target, link)
	if errors.Is(err, syscall.Errno(1314)) { // ERROR_PRIVILEGE_NOT_HELD
		return false
	}
	if err != nil {
		t.Fatal(err)
	}
	return true
}

// welcome is what the daemon does after one.
func (d *desk) welcome(t *testing.T) {
	d.w.Changed()
	<-d.w.wake
	d.w.failed, d.w.rest, d.w.take = 0, 0, true
	d.w.look(t.Context())
}

// ticks lets the time of n looks at the disk pass.
func (d *desk) ticks(t *testing.T, n int) {
	for range n {
		d.clock.Advance(contract.ValuesLookIntervalMs * time.Millisecond)
		d.w.tick(t.Context())
	}
}

// asked checks what the hub was asked since the last time.
func (d *desk) asked(t *testing.T, what string, want ...string) {
	t.Helper()
	if !slices.Equal(d.hub.calls, want) {
		t.Errorf("%s: the hub was asked %q, want %q", what, d.hub.calls, want)
	}
	d.hub.calls = nil
}

const tenMinutes = 10 * 60 * 1000 / contract.ValuesLookIntervalMs

// Two files that come right after each other can give their folder the same time: Windows counts in 16 ms.
func TestANewFileInTheMomentOfTheLastLook(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	h.allow("*", "*")
	d := newDesk(t, h, "dev_mac", s)
	d.edit(t, "shop/.env", "KEY=s3cret-one\n")
	d.ticks(t, 4)
	d.welcome(t)
	d.asked(t, "the first look", "projects", "values", "devices", "put shop/.env")
	shop := filepath.Join(d.space, "shop")
	before, err := os.Stat(shop)
	if err != nil {
		t.Fatal(err)
	}
	d.edit(t, "shop/.env.local", "C=s3cret-c\n")
	if err := os.Chtimes(shop, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	d.ticks(t, 2)
	d.asked(t, "a file of the same moment", "projects", "values", "devices", "put shop/.env.local")
}

// values.md §4.5: at a welcome, and when a file changed and stands still; and no request without a reason.
func TestAComputerSendsByItself(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	h.allow("*", "*")
	d := newDesk(t, h, "dev_mac", s)
	d.edit(t, "shop/.env", "KEY=s3cret-one\n")
	d.ticks(t, 4)
	d.asked(t, "before any welcome")
	d.welcome(t)
	d.asked(t, "the first look", "projects", "values", "devices", "put shop/.env")
	s.ask(t)
	s.has(t, "after the first look", "shop/.env", "KEY=s3cret-one\n")
	d.ticks(t, tenMinutes)
	d.asked(t, "ten minutes in which nothing happens")
	d.edit(t, "shop/.env", "KEY=s3cret-one\n")
	d.ticks(t, tenMinutes)
	d.asked(t, "the same text written anew")

	d.edit(t, "shop/.env", "KEY=s3cret-two\n")
	d.w.tick(t.Context())
	d.asked(t, "a file that changed just now")
	if !slices.Contains(d.secrets, "s3cret-two") {
		t.Errorf("a new value is kept out of chats before it is sent: %q", d.secrets)
	}
	d.ticks(t, 1)
	d.asked(t, "and stands still", "projects", "values", "devices", "put shop/.env")
	s.ask(t)
	s.has(t, "after an edit", "shop/.env", "KEY=s3cret-two\n")

	d.remove(t, "shop/.env")
	d.ticks(t, 1)
	d.asked(t, "a file that went just now")
	d.ticks(t, tenMinutes)
	d.asked(t, "a file that is gone", "projects", "values", "devices", "put shop/.env")
	if last := h.puts[len(h.puts)-1]; len(last.Names)+len(last.Copies) > 0 {
		t.Errorf("a file that is gone goes with %+v", last)
	}
	s.ask(t)
	s.has(t, "after the file went here", "shop/.env", "KEY=s3cret-two\n")

	// New ones: beside the project's other files, and in a folder that holds one already.
	d.edit(t, "shop/api/.env", "B=s3cret-b\n")
	d.ticks(t, 4)
	d.asked(t, "in a folder that nothing says anything about")
	d.edit(t, "shop/.env.local", "C=s3cret-c\n")
	d.ticks(t, 2)
	d.asked(t, "beside the others", "projects", "values", "devices", "put shop/.env.local", "put shop/api/.env")
	d.edit(t, "shop/api/.dev.vars", "D=s3cret-d\n")
	d.ticks(t, 2)
	d.asked(t, "in a folder with one", "projects", "values", "devices", "put shop/api/.dev.vars")
	d.edit(t, "shop/readme.md", "x")
	d.ticks(t, 4)
	d.asked(t, "another file")
	d.edit(t, "shop/.lunafoldignore", ".env.test\n")
	d.edit(t, "shop/.env.test", "E=s3cret-e\n")
	d.ticks(t, tenMinutes)
	d.asked(t, "a file that the owner leaves out: one look", "projects", "values", "devices")
}

// A computer without environment files asks for its projects alone.
func TestNothingToSend(t *testing.T) {
	d := newDesk(t, newHub(), "dev_mac")
	d.welcome(t)
	d.ticks(t, tenMinutes)
	d.asked(t, "no environment file", "projects")
	d.w.Projects = func(context.Context) ([]contract.Project, error) {
		return nil, errors.Join(d.hub.call("projects"), contract.NewError(contract.CodeNotFound, "no route"))
	}
	d.welcome(t)
	d.ticks(t, tenMinutes)
	d.asked(t, "an older hub", "projects")
}

// A file is empty at first when a program writes it, and has half of its lines for a while.
func TestAFileThatIsBeingWritten(t *testing.T) {
	h := newHub()
	d := newDesk(t, h, "dev_mac", newServer(t, h, "dev_box"))
	d.edit(t, "shop/.env.old", "A=s3cret-old\n")
	d.ticks(t, 2)
	d.edit(t, "shop/.env", "")
	d.welcome(t)
	d.asked(t, "an empty file waits", "projects", "values", "devices", "put shop/.env.old")
	d.ticks(t, 4)
	d.asked(t, "and it is no reason to ask")
	d.edit(t, "shop/.env", "A=s3cret-half\n")
	d.welcome(t)
	d.asked(t, "half a file at a welcome", "projects", "values", "devices")
	for i := range 6 {
		d.clock.Advance(time.Second)
		d.edit(t, "shop/.env", "A=s3cret-half\nB=s3cret-"+fmt.Sprint(i)+"\n")
		d.clock.Advance((contract.ValuesLookIntervalMs - 1000) * time.Millisecond)
		d.w.tick(t.Context())
	}
	d.asked(t, "while it is written")
	d.ticks(t, 2)
	d.asked(t, "when it stands still", "projects", "values", "devices", "put shop/.env")
	d.edit(t, "shop/.env", "")
	d.welcome(t)
	d.ticks(t, 4)
	d.asked(t, "emptied", "projects", "values", "devices")

	// A time ahead of the clock says nothing: then it counts how long the file was seen like that.
	d.edit(t, "shop/.env", "A=s3cret-later\n")
	ahead := d.clock.Now().Add(24 * time.Hour)
	if err := os.Chtimes(filepath.Join(d.space, "shop/.env"), ahead, ahead); err != nil {
		t.Fatal(err)
	}
	d.w.tick(t.Context())
	d.asked(t, "from tomorrow")
	d.ticks(t, 1)
	d.asked(t, "from tomorrow, a look later", "projects", "values", "devices", "put shop/.env")
}

// A file that is replaced while it is read, by one with an older time, goes out with the next look.
func TestAFileThatIsReplacedWhileItIsRead(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	h.allow("*", "*")
	d := newDesk(t, h, "dev_mac", s)
	d.edit(t, "shop/new.txt", "A=s3cret-2\n")
	d.clock.Advance(time.Hour)
	d.edit(t, "shop/.env", "A=s3cret-1\n")
	d.ticks(t, 4)
	ready := d.ready
	d.ready = func(file string, read *envfile.Found) bool { // the look has read it
		_ = os.Rename(filepath.Join(d.space, "shop/new.txt"), file)
		return ready(file, read)
	}
	d.welcome(t)
	d.ticks(t, 4)
	s.ask(t)
	s.has(t, "a minute later", "shop/.env", "A=s3cret-2\n")
}

// The clock was hours ahead during an edit and is put right after it.
func TestAClockThatIsPutBack(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	h.allow("*", "*")
	d := newDesk(t, h, "dev_mac", s)
	d.edit(t, "shop/.env", "A=s3cret-1\n")
	d.ticks(t, 2)
	d.welcome(t)
	d.clock.Advance(3 * time.Hour)
	d.edit(t, "shop/.env", "A=s3cret-2\n")
	d.w.tick(t.Context())
	d.clock.Advance(-3 * time.Hour)
	d.ticks(t, 4)
	s.ask(t)
	s.has(t, "a minute later", "shop/.env", "A=s3cret-2\n")
}

// values.md §4.5: before a session leaves this computer its files go out as they are now, and that ends with its time.
func TestTheFilesGoBeforeASession(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	h.allow("*", "*")
	d := newDesk(t, h, "dev_mac", s)
	d.edit(t, "shop/.env", "A=s3cret-1\n")
	d.ticks(t, 2)
	d.welcome(t)
	d.hub.calls = nil
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { d.w.Run(ctx); close(done) }()
	flush := func(ctx context.Context) []string {
		d.w.Flush(ctx)
		h.mu.Lock()
		defer h.mu.Unlock()
		calls := d.hub.calls
		d.hub.calls = nil
		return calls
	}
	if got := flush(ctx); got != nil {
		t.Errorf("nothing changed, and the hub was asked %q", got)
	}
	d.edit(t, "shop/.env", "A=s3cret-2\n")
	if got := flush(ctx); !slices.Equal(got, []string{"projects", "values", "devices", "put shop/.env"}) {
		t.Errorf("after an edit the hub was asked %q", got)
	}
	s.ask(t)
	s.has(t, "right after the edit", "shop/.env", "A=s3cret-2\n")

	hang := make(chan struct{})
	short, end := context.WithCancel(ctx)
	d.hub.before = func(string) error { end(); <-hang; return nil }
	d.edit(t, "shop/.env", "A=s3cret-3\n")
	d.w.Flush(short)
	d.w.Flush(short) // a look runs, and this one has no time left
	stop()
	close(hang)
	<-done
}

// Two computers with a file each for one project: the one that changed it last wins, and nobody answers that.
func TestTwoComputersDoNotSendInCircles(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	h.allow("*", "*")
	a, b := newDesk(t, h, "dev_a", s), newDesk(t, h, "dev_b", s)
	both := func(f func(*desk)) { f(a); f(b) }
	b.edit(t, "shop/.env", "A=s3cret-b\n")
	b.ticks(t, 4)
	a.edit(t, "shop/.env", "A=s3cret-a\n")
	both(func(d *desk) { d.ticks(t, 2); d.welcome(t) })
	a.asked(t, "the first one", "projects", "values", "devices", "put shop/.env")
	b.asked(t, "the second one", "projects", "values", "devices")
	quiet := func(what string) {
		t.Helper()
		for range tenMinutes {
			both(func(d *desk) { d.ticks(t, 1) })
		}
		both(func(d *desk) { d.asked(t, what) })
	}
	quiet("ten minutes later")
	b.edit(t, "shop/.env", "A=s3cret-b2\n")
	b.ticks(t, 1)
	b.asked(t, "it changed its file", "projects", "values", "devices", "put shop/.env")
	both(func(d *desk) { d.welcome(t) })
	both(func(d *desk) { d.asked(t, "both are told", "projects", "values", "devices") })
	quiet("ten minutes after that")
	s.ask(t)
	s.has(t, "at the end", "shop/.env", "A=s3cret-b2\n")
}

// An edit just before the lid closes goes out once when it opens, whether the network or the look comes first.
func TestAComputerThatSlept(t *testing.T) {
	for _, first := range []string{"the look", "the welcome"} {
		h := newHub()
		d := newDesk(t, h, "dev_mac", newServer(t, h, "dev_box"))
		d.edit(t, "shop/.env", "A=s3cret-1\n")
		d.ticks(t, 2)
		d.welcome(t)
		d.edit(t, "shop/.env", "A=s3cret-2\n")
		d.clock.Advance(8 * time.Hour)
		h.puts = nil
		if first == "the look" {
			d.hub.before = func(string) error { return errors.New("no network yet") }
			d.w.tick(t.Context())
			d.hub.before = nil
		}
		d.welcome(t)
		d.ticks(t, tenMinutes)
		if len(h.puts) != 1 {
			t.Errorf("%s first: sent %d times", first, len(h.puts))
		}
	}
}

// What failed is tried again after a pause that doubles, and at once after a welcome.
func TestAHubThatIsAway(t *testing.T) {
	h := newHub()
	d := newDesk(t, h, "dev_mac", newServer(t, h, "dev_box"))
	d.edit(t, "shop/.env", "A=s3cret-1\n")
	d.ticks(t, 2)
	h.err = contract.NewError(contract.CodeUnavailable, "away")
	d.welcome(t)
	var tries []int
	for i := range 40 {
		n := len(d.hub.calls)
		if d.ticks(t, 1); len(d.hub.calls) > n {
			tries = append(tries, i+1)
		}
	}
	if !slices.Equal(tries, []int{1, 3, 7, 15, 31}) {
		t.Errorf("tried again after %v looks", tries)
	}
	h.err = nil
	d.hub.calls = nil
	d.welcome(t)
	d.asked(t, "it is back", "projects", "values", "devices", "put shop/.env")
	d.ticks(t, tenMinutes)
	d.asked(t, "and all is there")

	// One file that the hub refuses keeps nobody else, and is not tried again for nothing.
	d.edit(t, "shop/.env.a", "A=s3cret-a\n")
	d.edit(t, "shop/.env.b", "A=s3cret-b\n")
	d.hub.before = func(call string) error {
		if call == "put shop/.env.a" {
			return contract.NewError(contract.CodeTooLarge, "too many")
		}
		return nil
	}
	d.ticks(t, tenMinutes)
	d.asked(t, "one is refused", "projects", "values", "devices", "put shop/.env.a", "put shop/.env.b")
}

// Another program keeps an environment file, or a rule file that says which ones may go, from being read. Nothing on the
// disk says when it lets go, so the computer looks again, less and less often, and sends the file then.
func TestAFileThatCannotBeRead(t *testing.T) {
	if os.Geteuid() <= 0 {
		t.Skip("a mode keeps nobody from reading a file here")
	}
	for _, held := range []string{"shop/.env", "shop/.lunafoldignore"} {
		t.Run(held, func(t *testing.T) {
			h := newHub()
			s := newServer(t, h, "dev_box")
			h.allow("*", "*")
			d := newDesk(t, h, "dev_mac", s)
			d.edit(t, "shop/.lunafoldignore", ".env.test\n")
			d.edit(t, "shop/.env", "KEY=s3cret-one\n")
			d.ticks(t, 2)
			d.welcome(t)
			d.edit(t, "shop/.env", "KEY=s3cret-two\n")
			file := filepath.Join(d.space, held)
			if err := os.Chmod(file, 0); err != nil {
				t.Fatal(err)
			}
			d.hub.calls = nil
			d.ticks(t, tenMinutes)
			if slices.Contains(d.hub.calls, "put shop/.env") || len(d.hub.calls) > 8*3 {
				t.Fatalf("while it is held the hub was asked %q", d.hub.calls)
			}
			if err := os.Chmod(file, 0o600); err != nil {
				t.Fatal(err)
			}
			d.ticks(t, 2*tenMinutes)
			s.ask(t)
			s.has(t, "once it is free", "shop/.env", "KEY=s3cret-two\n")
			d.hub.calls = nil
			d.ticks(t, tenMinutes)
			d.asked(t, "and then nothing more")
		})
	}
}

// The process ends after a copy is stored and before its record is: the next one ends with the same text on the server.
func TestAStopInTheMiddleOfASend(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	h.allow("*", "*")
	d := newDesk(t, h, "dev_mac", s)
	d.projects = append(d.projects, listed("blog"))
	d.write(t, "blog/.git/HEAD", "x")
	s.mkdir(t, "blog")
	d.edit(t, "shop/.env", "A=s3cret-shop\n")
	d.edit(t, "blog/.env", "A=s3cret-blog\n")
	d.ticks(t, 2)
	ctx, stop := context.WithCancel(t.Context())
	d.hub.before = func(call string) error {
		if call == "put blog/.env" {
			_, _ = d.hub.from.PutValuesFile(ctx, contract.PutValuesFileRequest{ValuesFileRef: fileRef("blog", ".env"), Names: []string{"A"}})
			stop()
			return ctx.Err()
		}
		return nil
	}
	d.w.look(ctx)
	d.hub.before = nil
	d.hub.calls = nil
	d.restart()
	d.welcome(t)
	d.asked(t, "the next start sends the other one alone", "projects", "values", "devices", "put blog/.env")
	s.ask(t)
	s.has(t, "at the end", "shop/.env", "A=s3cret-shop\n")
	s.has(t, "at the end", "blog/.env", "A=s3cret-blog\n")

	// Its record of a copy is lost: it cannot tell whose that is, and leaves it until a file changes here.
	if err := os.Remove(filepath.Join(d.Dir, "state/values.json")); err != nil {
		t.Fatal(err)
	}
	d.restart()
	d.welcome(t)
	d.welcome(t)
	d.asked(t, "without its record", "projects", "values", "devices", "projects", "values", "devices")
}

// `values send` and the daemon at the same moment, on one state folder: no text of either goes out twice or gets lost.
func TestTheDaemonAndTheCommandTogether(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	h.allow("*", "*")
	d := newDesk(t, h, "dev_mac", s)
	command := *d.Computer
	command.API, command.ready, command.Secrets, command.secrets = from{h, "dev_mac"}, nil, nil, nil
	d.edit(t, "shop/.env", "A=s3cret-0\n")
	for i := range 20 {
		d.edit(t, "shop/.env", fmt.Sprintf("A=s3cret-%d\n", i))
		d.clock.Advance(time.Minute)
		done := make(chan error)
		go func() {
			_, err := command.Send(context.Background(), contract.LocalSpace{SpaceID: spc, Path: d.space}, "shop")
			done <- err
		}()
		d.w.look(t.Context())
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if len(h.puts) != 20 || h.version("dev_box") != 20 {
		t.Errorf("%d requests, version %d, for 20 texts", len(h.puts), h.version("dev_box"))
	}
	s.ask(t)
	s.has(t, "at the end", "shop/.env", "A=s3cret-19\n")
}

// Run is all of it at once: many calls, one look at a time, and an end when it is told.
func TestRunOfTheWatch(t *testing.T) {
	h := newHub()
	d := newDesk(t, h, "dev_mac", newServer(t, h, "dev_box"))
	d.edit(t, "shop/.env", "A=s3cret-1\n")
	d.clock.Advance(time.Minute)
	ctx, stop := context.WithCancel(t.Context())
	busy, looks := false, make(chan bool, 1000)
	d.hub.before = func(call string) error {
		if call == "projects" {
			if busy {
				t.Error("two looks at once")
			}
			busy = true
			time.Sleep(time.Millisecond)
			busy = false
			looks <- true
		}
		return nil
	}
	done := make(chan bool)
	go func() { d.w.Run(ctx); close(done) }()
	for range 100 {
		d.w.Changed()
	}
	<-looks
	stop()
	<-done
	if n := len(looks); n > 3 {
		t.Errorf("100 calls made %d looks", n+1)
	}
}

// What a file must be to go out, and which project it belongs to.
func TestWhatTheDaemonLeavesOut(t *testing.T) {
	h := newHub()
	d := newDesk(t, h, "dev_mac", newServer(t, h, "dev_box"))
	old, long := d.clock.Now().UnixMilli(), d.clock.Now().AddDate(0, 0, -contract.ProjectActiveDays-1).UnixMilli()
	folder := func(root string, used *int64) contract.Project {
		return contract.Project{SpaceID: spc, Root: root, Kind: contract.ProjectFolder, State: contract.ProjectPresent, LastActivityAt: used}
	}
	d.projects = []contract.Project{listed(""), listed("shop"), folder("shop/web", &old), listed("shop/bank"), listed("away"), folder("notes", &old),
		folder("notes/deep", &long), folder("notes/new", &old), listed("gone")}
	d.projects[0].Kind = contract.ProjectWorkspace
	d.projects[8].State = contract.ProjectMissing
	for _, root := range []string{"shop/bank", "gone", "shop"} {
		d.write(t, root+"/.git/HEAD", "x")
	}
	d.remove(t, "shop/.git")
	git := exec.Command("git", "init", "-q", filepath.Join(d.space, "shop"))
	git.Env = []string{"HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH")}
	if out, err := git.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	for _, rel := range []string{"shop/.env.tracked", "shop/.env", "shop/web/.env", "shop/bank/.env", "gone/.env", "notes/.env", "notes/deep/.env", "notes/new/.env", "loose/.env", ".env"} {
		d.edit(t, rel, "A=s3cret-"+strings.ReplaceAll(rel, "/", "-")+"\n")
	}
	git = exec.Command("git", "-C", filepath.Join(d.space, "shop"), "add", "-f", ".env.tracked")
	git.Env = []string{"HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH")}
	if out, err := git.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	d.edit(t, "shop/.env.large", "A=s3cret-"+strings.Repeat("x", contract.ValueFileMaxBytes))
	d.edit(t, "elsewhere", "A=s3cret-elsewhere\n")
	symlink(t, "../elsewhere", filepath.Join(d.space, "shop/.env.link"))
	d.ticks(t, 2)
	d.welcome(t)
	d.ticks(t, tenMinutes)
	want := []string{"put notes/.env", "put notes/deep/.env", "put notes/new/.env", "put shop/.env", "put shop/bank/.env", "put shop/web/.env"}
	got := slices.Sorted(slices.Values(d.hub.calls))
	got = slices.DeleteFunc(got, func(c string) bool { return !strings.HasPrefix(c, "put ") })
	if !slices.Equal(got, want) || len(d.hub.calls) != len(want)+3 {
		t.Errorf("asked %q, want %q", d.hub.calls, want)
	}
	// The link becomes a file, and the file shrinks.
	d.remove(t, "shop/.env.link")
	d.edit(t, "shop/.env.link", "A=s3cret-link\n")
	d.edit(t, "shop/.env.large", "A=s3cret-large\n")
	d.hub.calls = nil
	d.ticks(t, 2)
	d.asked(t, "both can go now", "projects", "values", "devices", "put shop/.env.large", "put shop/.env.link")
}

// A repository that was cloned a moment ago: its first session can need the values before the hub lists it.
func TestARepositoryThatIsNewHere(t *testing.T) {
	h := newHub()
	d := newDesk(t, h, "dev_mac", newServer(t, h, "dev_box"))
	d.welcome(t)
	d.hub.calls = nil
	d.write(t, "blog/.git/HEAD", "x")
	d.ticks(t, 1)
	d.asked(t, "a new repository", "projects")
	d.edit(t, "blog/.env", "A=s3cret-1\n")
	d.ticks(t, 2)
	d.asked(t, "and its file", "projects", "values", "devices", "put blog/.env")
	d.projects = append(d.projects, listed("blog"))
	d.welcome(t)
	d.asked(t, "the hub lists it now", "projects", "values", "devices")
	d.write(t, "plain/readme.md", "x")
	d.ticks(t, tenMinutes)
	d.asked(t, "a new folder that is no repository")
}

// values.md §4.6: only when the hub lists no such project, the space is here and the project's folder is not.
func TestAProjectThatIsGone(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	h.allow("*", "*")
	d := newDesk(t, h, "dev_mac", s)
	d.edit(t, "shop/.env", "A=s3cret-1\n")
	d.ticks(t, 2)
	d.welcome(t)
	d.hub.calls = nil
	aside := d.space + "-aside"
	move := func(from, to string) {
		t.Helper()
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
	}
	move(d.space, aside) // a disk that is not plugged in
	d.projects = nil
	d.welcome(t)
	d.asked(t, "the space is not here", "projects", "values", "devices")
	move(aside, d.space)
	d.welcome(t)
	d.asked(t, "the folder is here", "projects", "values", "devices")

	d.projects = []contract.Project{listed("shop")}
	d.welcome(t)
	d.hub.calls = nil
	d.remove(t, "shop")
	d.ticks(t, 1)
	d.asked(t, "the folder went just now")
	d.ticks(t, 1)
	d.asked(t, "the hub still lists it", "projects", "values", "devices")
	d.projects[0].State = contract.ProjectMissing
	d.welcome(t)
	d.asked(t, "all three, just now", "projects", "values", "devices")
	const day = contract.ValuesForgetAfterMs / contract.ValuesLookIntervalMs
	d.ticks(t, day-1)
	d.asked(t, "a day is not over")
	d.restart()
	d.welcome(t)
	d.hub.calls = nil
	d.ticks(t, 1)
	d.asked(t, "all three for a day", "projects", "values", "devices", "forget shop/.env")
	d.welcome(t)
	d.ticks(t, day)
	d.asked(t, "once", "projects", "values", "devices")

	// It comes back: its next copy goes on above a version that no list names any more.
	d.write(t, "shop/.git/HEAD", "x")
	d.edit(t, "shop/.env", "A=s3cret-2\n")
	d.projects[0].State = contract.ProjectPresent
	d.ticks(t, 2)
	d.asked(t, "it is back", "projects", "values", "devices", "put shop/.env", "values", "put shop/.env")
	if got := h.version("dev_box"); got != 2 {
		t.Errorf("version %d, want 2", got)
	}
	s.ask(t)
	s.has(t, "at the end", "shop/.env", "A=s3cret-2\n")
}

// A router that knows the path for PUT alone answers 405 (values.md §9): the other values of that look are sent.
func TestARouterThatCannotForgetYet(t *testing.T) {
	h := newHub()
	d := newDesk(t, h, "dev_mac", newServer(t, h, "dev_box"))
	d.hub.before = func(call string) error {
		if strings.HasPrefix(call, "forget ") {
			return contract.NewError(contract.CodeMethodNotAllowed, "method not allowed here")
		}
		return nil
	}
	d.edit(t, "shop/.env", "A=s3cret-1\n")
	d.write(t, "blog/.git/HEAD", "x")
	d.clock.Advance(time.Minute)
	d.welcome(t)
	d.remove(t, "shop")
	d.projects = []contract.Project{listed("blog")}
	d.welcome(t)
	d.clock.Advance(contract.ValuesForgetAfterMs * time.Millisecond)
	d.edit(t, "blog/.env", "B=s3cret-2\n")
	d.clock.Advance(time.Minute)
	d.hub.calls = nil
	d.welcome(t)
	d.asked(t, "a day later", "projects", "values", "devices", "forget shop/.env", "put blog/.env")
	if err := d.Forget(t.Context(), contract.ValuesProject{SpaceID: spc, Root: "blog"}); !errors.Is(err, ErrOldHub) {
		t.Errorf("values forget: %v", err)
	}
}

// The file of another computer is not forgotten because this one never had the project.
func TestAnotherComputersFileStays(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	d := newDesk(t, h, "dev_mac", s)
	h.seal(t, "dev_box", fileRef("away", ".env"), "A=s3cret-1\n")
	h.files[0].By = "dev_other"
	d.edit(t, "shop/.env", "A=s3cret-1\n")
	d.ticks(t, 2)
	d.welcome(t)
	d.asked(t, "a project that is not here", "projects", "values", "devices", "put shop/.env")
}

// values.md §4.4: the names of a computer that was removed go over to one that has the file, once. Else the hub waits for ever
// for a computer that never comes, also when that one joined again with a new id.
func TestTheNamesOfARemovedComputer(t *testing.T) {
	h := newHub()
	h.devices = []contract.Device{{DeviceID: "dev_old", Kind: contract.DeviceLaptop}}
	h.files = []contract.ValuesFile{{ValuesFileRef: fileRef("shop", ".env"), Names: []string{"A"}, By: "dev_old"}}
	d := newDesk(t, h, "dev_new")
	d.edit(t, "shop/.env", "A=s3cret-1\n")
	d.ticks(t, 2)
	d.welcome(t)
	d.asked(t, "the other one is there", "projects", "values", "devices")
	at := int64(1)
	h.devices[0].RevokedAt = &at
	d.welcome(t)
	d.asked(t, "it was removed", "projects", "values", "devices", "put shop/.env")
	if f := h.files[0]; f.By != "dev_new" || !slices.Equal(f.Names, []string{"A"}) {
		t.Errorf("the names are of %s: %q", f.By, f.Names)
	}
	d.welcome(t)
	d.asked(t, "after that", "projects", "values", "devices")
}

// `values forget`: a project that was merged into the one around it goes with that one from then on.
func TestForgetAnInnerProject(t *testing.T) {
	h := newHub()
	d := newDesk(t, h, "dev_mac", newServer(t, h, "dev_box"))
	d.write(t, "shop/bank/.git/HEAD", "x")
	d.write(t, "shop/bank/.env", "A=s3cret-bank\n")
	d.send(t, "shop/bank")
	d.remove(t, "shop/bank/.git")
	if rep := d.send(t, "shop"); len(rep.Files) != 0 || !slices.Contains(rep.Left, envfile.Left{Name: "bank/.env", Why: WhyInner}) {
		t.Fatalf("before: %+v", rep)
	}
	d.welcome(t)
	d.welcome(t)
	if n := strings.Count(d.logs.String(), "run `lunafold values forget`"); n != 1 {
		t.Errorf("the daemon says %d times why the file stays here", n)
	}
	if err := d.Forget(t.Context(), contract.ValuesProject{SpaceID: spc, Root: "shop/bank"}); err != nil {
		t.Fatal(err)
	}
	if rep := d.send(t, "shop"); len(rep.Files) != 1 || rep.Files[0].Name != "bank/.env" || rep.Files[0].Outcomes["dev_box"] != Sent {
		t.Errorf("after: %+v", rep)
	}
	h.err = contract.NewError(contract.CodeNotFound, "no route")
	if err := d.Forget(t.Context(), contract.ValuesProject{SpaceID: spc, Root: "shop"}); !errors.Is(err, ErrOldHub) {
		t.Errorf("an older hub: %v", err)
	}
}

// The values stay out of chats from the start on, before the hub answers, and what was one stays in the list.
func TestTheListForChats(t *testing.T) {
	h := newHub()
	d := newDesk(t, h, "dev_mac")
	d.edit(t, "shop/.env", "KEY=s3cret-one\nPORT=3000\n")
	d.ticks(t, 2)
	d.hub.before = func(call string) error {
		if call != "projects" && !slices.Equal(d.secrets, []string{"s3cret-one"}) {
			t.Errorf("at %q the list is %q", call, d.secrets)
		}
		return nil
	}
	d.welcome(t)
	d.edit(t, "shop/.env", "KEY=s3cret-two\n")
	d.hub.before = nil
	d.ticks(t, 2)
	if want := []string{"s3cret-one", "s3cret-two"}; !slices.Equal(d.secrets, want) {
		t.Errorf("after an edit %q, want %q", d.secrets, want)
	}
	d.secrets = nil
	d.restart()
	d.Known(d.w.Spaces())
	if want := []string{"s3cret-two"}; !slices.Equal(d.secrets, want) {
		t.Errorf("at a start %q, want %q", d.secrets, want)
	}
}

// 40 projects and 3 servers on a normal day stay far below the 100,000 requests and rows that a free Cloudflare account has.
func TestADayWith40Projects(t *testing.T) {
	h := newHub()
	d := newDesk(t, h, "dev_mac", newServer(t, h, "dev_1"), newServer(t, h, "dev_2"), newServer(t, h, "dev_3"))
	d.projects = nil
	for i := range 40 {
		root := fmt.Sprintf("p%02d", i)
		d.projects = append(d.projects, listed(root))
		d.write(t, root+"/.git/HEAD", "x")
		d.edit(t, root+"/.env", "A=s3cret-1\n")
	}
	d.ticks(t, 2)
	d.welcome(t)
	if n := len(d.hub.calls); n != 43 || d.hub.rows != 160 {
		t.Errorf("the first look: %d requests, %d rows, want 43 and 160", n, d.hub.rows)
	}
	d.hub.calls, d.hub.rows = nil, 0
	day := 24 * 60 * 60 * 1000 / contract.ValuesLookIntervalMs
	for i := range day {
		if i%(day/10) == 0 { // the lid, the train
			d.welcome(t)
		}
		if i%(day/10) == day/20 {
			d.edit(t, fmt.Sprintf("p%02d/.env", i%40), fmt.Sprintf("A=s3cret-%d\n", i))
		}
		d.ticks(t, 1)
	}
	t.Logf("a day: %d requests, %d rows", len(d.hub.calls), d.hub.rows)
	if n := len(d.hub.calls); n > 73 || d.hub.rows > 40 {
		t.Errorf("a day: %d requests, %d rows, want at most 73 and 40", n, d.hub.rows)
	}
}

const hubURL = "https://hub.example.com"

// signed is a yes of the owner's passkey for a project ("*": all) on a server (nil: all) with this key.
func signed(t *testing.T, k ownertest.Passkey, root string, device *string, id, key string, edits ...func(*ownertest.Ceremony)) contract.ValuesYes {
	t.Helper()
	s := contract.ValuesYesStatement{Lunafold: "values-yes", V: 1, DeploymentID: trustDep, PasskeyID: k.ID, DeviceID: device,
		Keys: []contract.YesKey{{DeviceID: id, SealKey: key}}, At: 1, Nonce: strings.Repeat("A", 43)}
	if root != "*" {
		s.Project = &contract.ValuesProject{SpaceID: spc, Root: root}
	}
	y := k.Yes(t, trustDep, hubURL, 1, append([]func(*ownertest.Ceremony){func(c *ownertest.Ceremony) { c.Statement = s.Text() }}, edits...)...)
	return contract.ValuesYes{YesID: "yes_1", Statement: y.Statement, ClientDataJSON: y.ClientDataJSON, AuthenticatorData: y.AuthenticatorData, Signature: y.Signature}
}

// values.md §3.3: without a pin, the key that a checked yes names counts, for its projects alone.
func TestAYesVouchesForAKey(t *testing.T) {
	mine, other := ownertest.New(t, "psk_1"), ownertest.New(t, "psk_2")
	box := "dev_box"
	for name, tc := range map[string]struct {
		yes  func(key string) contract.ValuesYes
		want []string // the projects that go out
	}{
		"a project on this server": {func(k string) contract.ValuesYes { return signed(t, mine, "shop", &box, box, k) }, []string{"shop"}},
		"every server":             {func(k string) contract.ValuesYes { return signed(t, mine, "shop", nil, box, k) }, []string{"shop"}},
		// The page never asks for one, so its text would be somebody else's.
		"every project": {func(k string) contract.ValuesYes { return signed(t, mine, "*", nil, box, k) }, nil},
		"not signed": {func(k string) contract.ValuesYes {
			y := signed(t, mine, "shop", nil, box, k)
			y.ClientDataJSON, y.AuthenticatorData, y.Signature = "", "", ""
			return y
		}, nil},
		"a passkey this computer does not know": {func(k string) contract.ValuesYes { return signed(t, other, "shop", nil, box, k) }, nil},
		"which says it is the known one": {func(k string) contract.ValuesYes {
			return signed(t, ownertest.Passkey{ID: "psk_1", Key: other.Key}, "shop", nil, box, k)
		}, nil},
		"another hub": {func(k string) contract.ValuesYes {
			return signed(t, mine, "shop", nil, box, k, func(c *ownertest.Ceremony) {
				c.Statement = strings.Replace(c.Statement, trustDep, "dep_01m1kd33y8hkhye7qrcdejqwkt", 1)
			})
		}, nil},
		"another site": {func(k string) contract.ValuesYes {
			return signed(t, mine, "shop", nil, box, k, func(c *ownertest.Ceremony) { c.Origin = "https://other.example.com" })
		}, nil},
		"a passkey of another site": {func(k string) contract.ValuesYes {
			return signed(t, mine, "shop", nil, box, k, func(c *ownertest.Ceremony) { c.RPID = "other.example.com" })
		}, nil},
		"a statement changed later": {func(k string) contract.ValuesYes {
			y := signed(t, mine, "blog", nil, box, k)
			y.Statement = strings.Replace(y.Statement, `"blog"`, `"shop"`, 1)
			return y
		}, nil},
		"one byte of the signature": {func(k string) contract.ValuesYes {
			y := signed(t, mine, "shop", nil, box, k)
			raw, err := base64.RawURLEncoding.DecodeString(y.Signature)
			if err != nil {
				t.Fatal(err)
			}
			raw[len(raw)-1] ^= 1
			y.Signature = base64.RawURLEncoding.EncodeToString(raw)
			return y
		}, nil},
		"another key than the hub's":                 {func(string) contract.ValuesYes { return signed(t, mine, "shop", nil, box, newKey(t)) }, nil},
		"for every server, which does not name this": {func(k string) contract.ValuesYes { return signed(t, mine, "shop", nil, "dev_else", k) }, nil},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHub()
			s := newServer(t, h, box)
			d := newDesk(t, h, "dev_mac")
			rec := owner.Open(t.TempDir(), hubURL, "", slog.New(slog.DiscardHandler))
			rec.Apply(trustDep, ownertest.Proof(nil, mine.Public(t)))
			d.Check = func(y contract.ValuesYes) error {
				s, err := contract.ParseValuesYesStatement(y.Statement)
				if err != nil {
					return err
				}
				return rec.Check(y.Statement, s.PasskeyID, y.ClientDataJSON, y.AuthenticatorData, y.Signature)
			}
			d.projects = append(d.projects, listed("blog"))
			d.write(t, "blog/.git/HEAD", "x")
			d.edit(t, "shop/.env", "A=s3cret-1\n")
			d.edit(t, "blog/.env", "A=s3cret-1\n")
			d.ticks(t, 2)
			h.yeses = []contract.ValuesYes{tc.yes(s.PublicKey())}
			d.welcome(t)
			var got []string
			for at := range h.sealed {
				got = append(got, at.Root)
			}
			if slices.Sort(got); !slices.Equal(got, tc.want) {
				t.Errorf("sealed for %q, want %q", got, tc.want)
			}
			// `lunafold doctor` names a server that a yes alone vouches for.
			var signed []MachineReport
			if tc.want != nil {
				signed = []MachineReport{{box, box, KeySigned}}
			}
			if got, err := d.Doubtful(t.Context()); err != nil || !slices.Equal(got, signed) {
				t.Errorf("doubtful %+v %v, want %+v", got, err, signed)
			}

			// The key that this computer read over SSH is another one: no yes changes that.
			clear(h.sealed)
			h.files = nil
			d.w.Changed()
			if err := d.savePins(pins{Version: 1, DeploymentID: trustDep, Keys: []pin{{SealKey: newKey(t), DeviceID: box, Name: "box"}}}); err != nil {
				t.Fatal(err)
			}
			d.welcome(t)
			d.welcome(t)
			if len(h.sealed) != 0 {
				t.Errorf("sealed %d files for a key that is not the pinned one", len(h.sealed))
			}
			if n := strings.Count(d.logs.String(), "has another key"); n != 1 {
				t.Errorf("said %d times", n)
			}
			if got, err := d.Doubtful(t.Context()); err != nil || !slices.Equal(got, []MachineReport{{box, box, KeyChanged}}) {
				t.Errorf("doubtful %+v %v", got, err)
			}
		})
	}
}

// A key read over SSH while the daemon runs: nobody tells it, so it looks.
func TestAPinWhileTheDaemonRuns(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	d := newDesk(t, h, "dev_mac")
	d.edit(t, "shop/.env", "A=s3cret-1\n")
	d.ticks(t, 2)
	d.welcome(t)
	d.asked(t, "no key is known: the names alone", "projects", "values", "devices", "put shop/.env")
	if len(h.sealed) != 0 {
		t.Error("sealed for a key that only the hub names")
	}
	command := *d.Computer
	if _, err := command.Trust(t.Context(), s.PublicKey()); err != nil {
		t.Fatal(err)
	}
	d.hub.calls = nil
	d.ticks(t, 1)
	d.asked(t, "after the pin", "projects", "values", "devices", "put shop/.env")
	if len(h.sealed) != 1 {
		t.Errorf("%d copies", len(h.sealed))
	}
	d.ticks(t, tenMinutes)
	d.asked(t, "later")
}

// A project's values are kept out before the hub lists the project: with the first text of it that goes up, from any folder in
// it, beside a look that runs, and once.
func TestLearn(t *testing.T) {
	h := newHub()
	d := newDesk(t, h, "dev_mac")
	d.edit(t, "shop/.env", "KEY=s3cret-one\n")
	d.edit(t, "client/api/.env.local", "API_TOKEN=s3cret-deep\n")
	for _, dir := range []string{"shop/.git", "client/api/.git", "client/api/src"} {
		if err := os.MkdirAll(filepath.Join(d.space, filepath.FromSlash(dir)), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	space := contract.LocalSpace{SpaceID: spc, Path: d.space}
	learn := func(folder string) {
		t.Helper()
		if err := d.w.Computer.Learn(t.Context(), space, folder); err != nil {
			t.Fatal(err)
		}
	}
	var beside sync.WaitGroup
	for range 4 {
		beside.Go(func() { learn("client/api/src") })
	}
	d.welcome(t)
	beside.Wait()
	d.asked(t, "learning asks nobody, the look asks as ever", "projects", "values", "devices")
	if !slices.Contains(d.secrets, "s3cret-deep") {
		t.Errorf("the values of the folder's project: %q", d.secrets)
	}
	d.edit(t, "client/api/.env.local", "API_TOKEN=s3cret-other\n")
	learn("client/api")
	if slices.Contains(d.secrets, "s3cret-other") {
		t.Error("the project was read a second time: from here on the looks see its changes")
	}
	if err := d.w.Computer.Learn(t.Context(), space, "gone/for/good"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a folder that is gone: %v", err)
	}
}

// A repository that was cloned a moment ago, beside a project or in the space's own folder, is read before the hub lists it,
// and nobody is asked. What nothing changed in is not listed again.
func TestLearnAround(t *testing.T) {
	d := newDesk(t, newHub(), "dev_mac")
	d.w.Computer.Typed = true
	repo := func(root, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(d.space, filepath.FromSlash(root), ".git"), 0o700); err != nil {
			t.Fatal(err)
		}
		d.edit(t, root+"/.env", text)
	}
	spaces := []contract.LocalSpace{{SpaceID: spc, Path: d.space}}
	around := func(want ...string) {
		t.Helper()
		if err := d.w.Computer.LearnAround(t.Context(), spaces); err != nil {
			t.Fatal(err)
		}
		for _, v := range want {
			if !slices.Contains(d.secrets, v) {
				t.Errorf("%s is not kept out: %q", v, d.secrets)
			}
		}
	}
	repo("shop", "KEY=s3cret-shop-1\n")
	around("s3cret-shop-1")
	if err := d.w.Computer.Learn(t.Context(), spaces[0], "client/api"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	repo("client/api", "KEY=s3cret-api-1\n")
	if err := d.w.Computer.Learn(t.Context(), spaces[0], "client/api"); err != nil {
		t.Fatal(err)
	}
	repo("client/web", "KEY=s3cret-web-1\n")
	around("s3cret-web-1")
	d.asked(t, "learning")

	for _, dir := range []string{"", "shop", "client", "client/api", "client/web"} {
		old := time.Now().Add(-time.Hour)
		if err := os.Chtimes(filepath.Join(d.space, filepath.FromSlash(dir)), old, old); err != nil {
			t.Fatal(err)
		}
	}
	around()
	if n := len(d.w.Computer.readHere().folders); n != 5 {
		t.Errorf("%d folders are known as they are, want 5", n)
	}
	repo("client/app", "KEY=s3cret-app-1\n")
	around("s3cret-app-1")
}

// The files that a conversation names are read as they are now: also in a project that was read before, and one that goes to
// no server. A link that leads out of the space opens nothing.
func TestLearnHere(t *testing.T) {
	d := newDesk(t, newHub(), "dev_mac")
	space := contract.LocalSpace{SpaceID: spc, Path: d.space}
	d.edit(t, "shop/.git/HEAD", "ref: refs/heads/main\n")
	if err := d.w.Computer.Learn(t.Context(), space, "shop"); err != nil {
		t.Fatal(err)
	}
	d.edit(t, "shop/.lunafoldignore", ".env.old\n")
	d.edit(t, "shop/.env", "KEY=s3cret-young\n")
	d.edit(t, "shop/.env.old", "KEY=s3cret-ignored\n")
	d.edit(t, "shop/notes.txt", "KEY=s3cret-notes\n")
	here := func(folder string) {
		t.Helper()
		if err := d.w.Computer.LearnHere(t.Context(), space, folder); err != nil {
			t.Fatal(err)
		}
	}
	here("shop")
	d.edit(t, ".env", "KEY=s3cret-top-1\n")
	here("")
	here("gone/for/good")
	if want := []string{"s3cret-ignored", "s3cret-top-1", "s3cret-young"}; !slices.Equal(d.secrets, want) {
		t.Errorf("kept out are %q, want %q", d.secrets, want)
	}

	out := t.TempDir()
	if err := os.WriteFile(filepath.Join(out, ".env"), []byte("KEY=s3cret-outside\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(out, filepath.Join(d.space, "link")); err != nil {
		t.Skip("this user may not make links")
	}
	here("link")
	if slices.Contains(d.secrets, "s3cret-outside") {
		t.Error("a file outside of the space was read")
	}
}
