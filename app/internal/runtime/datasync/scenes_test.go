//go:build darwin || linux

package datasync

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/data/inuse"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/datapipe"
)

// A laptop and a server on this computer with everything real between them but the router: the layer, the disk, the pipe, the
// server's socket, and a stand-in `ssh` first on PATH, which is this test binary, so the real ssh never runs. The clock of the
// loops, the records and the router is the test's: a day is over in a moment.

const standInDir = "LUNAFOLD_TEST_DATASYNC_DIR" // the folder of the server's socket: this binary is ssh then

func TestMain(m *testing.M) {
	if dir := os.Getenv(standInDir); dir != "" {
		if err := datapipe.Relay(context.Background(), dir, os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type scene struct {
	*world
	t        *testing.T
	time     *fakes.Clock
	mac, gpu *device
}

func newScene(t *testing.T) *scene {
	t.Helper()
	clock := fakes.NewClock(time.Now().Truncate(time.Second))
	s := &scene{world: newWorld(t, clock), t: t, time: clock}
	dir, err := os.MkdirTemp("", "lfd") // a socket's path must be short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "ssh"), fmt.Appendf(nil, "#!/bin/sh\n%s='%s' exec '%s'\n", standInDir, dir, self), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))

	t.Cleanup(s.runHub())
	s.mac, s.gpu = s.device(macID, contract.DeviceLaptop, t.TempDir(), gpuID), s.device(gpuID, contract.DeviceMachine, t.TempDir())
	s.gpu.listen = func() (net.Listener, error) {
		l, err := datapipe.Listen(dir)
		return tracked{l, s.world}, err
	}
	return s
}

// start starts both programs, which the test's end stops.
func (s *scene) start() {
	s.t.Helper()
	for _, d := range []*device{s.gpu, s.mac} {
		d.up()
		s.t.Cleanup(func() { d.end() })
		d.online()
	}
}

// tracked lets the world cut the lines of a real socket.
type tracked struct {
	net.Listener
	w *world
}

func (l tracked) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		l.w.mu.Lock()
		l.w.lines = append(l.w.lines, c)
		l.w.mu.Unlock()
	}
	return c, err
}

// until lets the time go on until fn says so. A busy computer has two minutes for it.
func (s *scene) until(what string, fn func() bool) {
	s.t.Helper()
	for end := time.Now().Add(2 * time.Minute); !fn(); time.Sleep(time.Millisecond) {
		if s.t.Failed() || time.Now().After(end) {
			s.t.Fatalf("it never happened: %s\n%s", what, s.settled(s.mac, s.gpu))
		}
		s.time.Advance(250 * time.Millisecond)
	}
}

// pass lets d go by, slowly enough for the loops to do what falls into it.
func (s *scene) pass(d time.Duration) {
	for step := d / 200; d > 0; d -= step {
		s.time.Advance(step)
		time.Sleep(5 * time.Millisecond)
	}
}

func (s *scene) holds(d *device, path string, version int64) func() bool {
	return func() bool { return s.hub.Hub.Holders(spaceID, path)[d.id] == version }
}

// noise is a text of its own for each seed, which no disk makes smaller.
func blocks(t *testing.T, name string) int64 {
	t.Helper()
	var st syscall.Stat_t
	if err := syscall.Stat(name, &st); err != nil {
		t.Fatal(err)
	}
	return st.Blocks * 512
}

// sparse writes a file of size that is a hole but for the pieces, which stand at their offsets.
func (d *device) sparse(rel string, size int64, pieces map[int64]string) {
	t := d.w.t
	t.Helper()
	p := d.path(rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	for at, b := range pieces {
		if _, err := f.WriteAt([]byte(b), at); err != nil {
			t.Fatal(err)
		}
	}
	then := d.w.clock.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(p, then, then); err != nil {
		t.Fatal(err)
	}
	if n := blocks(t, p); n > 128*mib {
		t.Skipf("this disk does not keep holes: %d MB", n/1e6)
	}
}

// A dataset of 40 GB (nearly all of it a hole, so it takes no room here) goes to the server by itself. The line is cut after each
// piece, and both programs start anew once. It is in the project as a whole or not at all, and no piece that came is asked for
// again.
func TestABigFileThroughCutsAndRestarts(t *testing.T) {
	s := newScene(t)
	const size = 40 * gib
	pieces := map[int64]string{0: noise(1, 4*mib), 20 * gib: noise(2, 4*mib), 30 * gib: noise(3, 4*mib), size - 5: "end!\n"} // far apart, or the disk fills the holes
	s.mac.sparse("data/train.bin", size, pieces)
	var came atomic.Int64
	var again sync.WaitGroup
	s.gpu.taken = func() {
		if _, err := os.Lstat(s.gpu.path("data")); err == nil {
			t.Error("a part of it is in the project")
		}
		if came.Add(1) != 2 {
			go s.cut()
			return
		}
		again.Go(func() {
			for _, d := range []*device{s.gpu, s.mac} {
				d.end()
				d.up()
				d.online()
			}
		})
	}
	s.start()
	s.until("the server has it", s.holds(s.gpu, "data/train.bin", 1))
	again.Wait()
	if n := came.Load(); n != int64(len(pieces)) {
		t.Errorf("%d pieces came, want each of the %d once", n, len(pieces))
	}
	name := s.gpu.path("data/train.bin")
	if st, err := os.Stat(name); err != nil || st.Size() != size {
		t.Fatalf("it arrived as %v, %v", st, err)
	}
	if n := blocks(t, name); n > 128*mib {
		t.Errorf("the holes are filled: %d MB", n/1e6)
	}
	f, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for at, want := range pieces {
		b := make([]byte, len(want))
		if _, err := f.ReadAt(b, at); err != nil || string(b) != want {
			t.Errorf("the piece at %d is another one (%v)", at, err)
		}
	}
}

// A training on the server writes its checkpoint anew: each comes home by itself, and the one before waits in the laptop's trash.
func TestACheckpointComesHome(t *testing.T) {
	s := newScene(t)
	s.start()
	first, second := noise(1, 5*mib), noise(2, 5*mib)
	s.gpu.write("runs/last.pt", first)
	s.gpu.loop.Changed(spaceID, nil)
	s.until("the first comes home", func() bool { return s.mac.read("runs/last.pt") == first })
	s.pass(24 * time.Hour)
	s.gpu.write("runs/last.pt", second)
	s.gpu.loop.Changed(spaceID, nil)
	s.until("the second comes home", s.holds(s.mac, "runs/last.pt", 2))
	if s.mac.read("runs/last.pt") != second {
		t.Error("another one is in place")
	}
	if !s.mac.kept()[first] {
		t.Error("the first is not in the trash")
	}
	s.until("all is as the router has it", func() bool { return s.settled(s.mac, s.gpu) == "" })

	// That trash gives way to what comes, so the next result is not refused for it. What the laptop's own user replaced does not.
	yields := func() (trash, gives int64) {
		disks, err := RealStore{s.mac.store}.Disks([]string{spaceID})
		if err != nil || len(disks) != 1 {
			t.Fatalf("%+v, %v", disks, err)
		}
		return disks[0].Trash, disks[0].Yields
	}
	if one, two := Free(s.mac.path("")), Free(s.mac.path(""), s.mac.path("not here"), s.gpu.path("")); one <= 0 || two <= one {
		t.Errorf("the disk has %d free bytes, and counted twice %d", one, two)
	}
	if trash, gives := yields(); trash < 5*mib || gives != trash {
		t.Errorf("%d of %d bytes give way", gives, trash)
	}
	s.mac.write("runs/own.bin", "his own\n"+first)
	s.mac.loop.Changed(spaceID, nil)
	s.until("the router has it", s.holds(s.mac, "runs/own.bin", 1))
	s.pass(24 * time.Hour)
	s.mac.write("runs/own.bin", "his next\n"+first)
	s.mac.loop.Changed(spaceID, nil)
	s.until("the router has the next", s.holds(s.mac, "runs/own.bin", 2))
	if trash, gives := yields(); trash < 10*mib || gives > 6*mib {
		t.Errorf("%d of %d bytes give way", gives, trash)
	}
}

// The router's storage goes back to an older state. What the devices have stays under the numbers that it got, and two files that
// got one number never become one.
func TestAnOlderStateOfTheRouter(t *testing.T) {
	s := newScene(t)
	settled := func() bool { return s.settled(s.mac, s.gpu) == "" }
	change := func(d *device, rel, text string) {
		d.write(rel, text)
		d.loop.Changed(spaceID, nil)
	}
	s.mac.write("data/a.bin", "the first\n")
	s.start()
	s.until("the server has the first", s.holds(s.gpu, "data/a.bin", 1))
	restore := s.hub.Saved()
	change(s.mac, "data/a.bin", "the second\n")
	change(s.mac, "data/b.bin", "new since\n")
	s.until("the server has both", func() bool {
		return s.holds(s.gpu, "data/a.bin", 2)() && s.holds(s.gpu, "data/b.bin", 1)() && settled()
	})
	s.mac.offline()
	s.gpu.offline()
	restore()
	s.gpu.online() // it knows more than the router now
	s.mac.online()
	s.until("the router has what they have", func() bool {
		return s.holds(s.mac, "data/a.bin", 2)() && s.holds(s.gpu, "data/a.bin", 2)() && s.holds(s.mac, "data/b.bin", 1)() && settled()
	})

	s.gpu.offline()
	restore = s.hub.Saved()
	change(s.mac, "data/c.bin", "of the laptop\n")
	s.until("the router has the laptop's", s.holds(s.mac, "data/c.bin", 1))
	s.mac.offline()
	restore()
	s.gpu.online()
	change(s.gpu, "data/c.bin", "of the server\n")
	s.until("the router has the server's", s.holds(s.gpu, "data/c.bin", 1))
	s.mac.online()
	s.until("both have the server's", func() bool { return s.holds(s.mac, "data/c.bin", 2)() && s.mac.read("data/c.bin") == "of the server\n" })
	if !s.mac.kept()["of the laptop\n"] {
		t.Error("the laptop's own is not in its trash")
	}
}

// The router has a version of the laptop's file that is not there: the word of it was on its way when a step moved that file aside, and
// the step ended half way. The laptop says what it has once it is asked for that version, so nobody waits until its next connection.
func TestTheRouterThinksThatItIsHere(t *testing.T) {
	s := newScene(t)
	settled := func() bool { return s.settled(s.mac, s.gpu) == "" }
	s.mac.write("data/a.bin", "the first\n")
	s.start()
	s.until("the server has it", func() bool { return s.holds(s.gpu, "data/a.bin", 1)() && settled() })
	size, files := int64(10), int64(1)
	if _, err := s.hub.Hub.Say(macID, contract.DeviceLaptop, contract.DataChange{SpaceID: spaceID, Path: "data/a.bin", Kind: contract.DataFileSet,
		Op: contract.DataPut, Base: 1, ManifestID: contract.SHA256Hex([]byte("of no file")), Size: &size, Files: &files}); err != nil {
		t.Fatal(err)
	}
	s.until("all have one version again", func() bool {
		set, _ := s.hub.Hub.Get(spaceID, "data/a.bin")
		return set.Version == 3 && settled()
	})
	if s.mac.read("data/a.bin") != "the first\n" || s.gpu.read("data/a.bin") != "the first\n" {
		t.Errorf("another file took its place: %q on the laptop, %q on the server", s.mac.texts(), s.gpu.texts())
	}
}

// A server with a new container has none of its copies. What a program writes there before the router heard of that is a file of
// its own (data.md §4.3), and nobody loses the one that he put there.
func TestAServerIsMadeAnew(t *testing.T) {
	s := newScene(t)
	settled := func() bool { return s.settled(s.mac, s.gpu) == "" }
	s.mac.write("data/a.bin", "his own\n")
	s.start()
	s.until("the server has it", func() bool { return s.holds(s.gpu, "data/a.bin", 1)() && settled() })

	s.gpu.end()
	if err := errors.Join(os.Rename(s.gpu.path(""), s.gpu.dir+"/old"), os.MkdirAll(s.gpu.path(""), 0o755)); err != nil {
		t.Fatal(err)
	}
	s.gpu.write(".gitignore", "data/\nruns/\n")
	s.gpu.up() // the router is away
	s.pass(time.Minute)
	s.gpu.write("data/a.bin", "of a program\n")
	s.gpu.loop.Changed(spaceID, nil)
	s.pass(5 * time.Minute)
	s.gpu.online()
	s.until("the server has it again", func() bool { return s.holds(s.gpu, "data/a.bin", 1)() && settled() })
	if s.mac.read("data/a.bin") != "his own\n" || s.gpu.read("data/a.bin") != "his own\n" {
		t.Errorf("another file took its place: %q on the laptop, %q on the server", s.mac.texts(), s.gpu.texts())
	}
	if !slices.Contains(slices.Collect(maps.Values(s.gpu.texts())), "of a program\n") {
		t.Errorf("the program's file is gone: %q", s.gpu.texts())
	}
}

// A person puts the workspace's folder back from a backup while the program runs. The router counts today's version as here, and it is
// not any more: it comes again, and the older file stays beside it.
func TestAFolderFromABackup(t *testing.T) {
	s := newScene(t)
	settled := func() bool { return s.settled(s.mac, s.gpu) == "" }
	s.mac.write("data/a.bin", "of the backup\n")
	s.start()
	s.until("the server has it", func() bool { return s.holds(s.gpu, "data/a.bin", 1)() && settled() })
	s.mac.write("data/a.bin", "of today\n")
	s.mac.loop.Changed(spaceID, nil)
	s.until("the server has today's", func() bool { return s.holds(s.gpu, "data/a.bin", 2)() && settled() })

	if err := errors.Join(os.Rename(s.mac.path(""), s.mac.dir+"/old"), os.MkdirAll(s.mac.path(""), 0o755)); err != nil {
		t.Fatal(err)
	}
	s.mac.write(".gitignore", "data/\nruns/\n")
	s.mac.write("data/a.bin", "of the backup\n")
	s.mac.loop.Changed(spaceID, nil)
	s.until("today's is here again", func() bool { return s.mac.read("data/a.bin") == "of today\n" && settled() })
	if !slices.Contains(slices.Collect(maps.Values(s.mac.texts())), "of the backup\n") {
		t.Errorf("the file from the backup is gone: %q", s.mac.texts())
	}
}

// An input folder is of use only as a whole: a pack of small files and three big ones appear on the server at once.
func TestAnInputFolderAppearsAtOnce(t *testing.T) {
	s := newScene(t)
	s.pack = 3
	for i := range 5 {
		s.mac.writeAt(fmt.Sprintf("data/labels/%d.txt", i), fmt.Sprintf("label %d\n", i), s.time.Now().Add(-48*time.Hour))
	}
	for i := range 3 {
		s.mac.sparse(fmt.Sprintf("data/%d.bin", i), contract.DataMinBytes, map[int64]string{0: noise(uint64(i), mib)})
	}
	files := slices.Sorted(func(yield func(string) bool) {
		for p := range s.mac.texts() {
			if !yield(p) {
				return
			}
		}
	})
	stop, watched := make(chan struct{}), make(chan struct{})
	go func() { // what a program sees that looks all the time
		defer close(watched)
		for {
			select {
			case <-stop:
				return
			default:
			}
			if _, err := os.Lstat(s.gpu.path("data")); err != nil {
				time.Sleep(50 * time.Microsecond)
				continue
			}
			for _, p := range files {
				if _, err := os.Lstat(s.gpu.path(p)); err != nil {
					t.Errorf("the folder is there without %s", p)
				}
			}
			return
		}
	}()
	s.start()
	for _, p := range []string{"data", "data/0.bin", "data/1.bin", "data/2.bin"} {
		s.until("the server has "+p, s.holds(s.gpu, p, 1))
	}
	close(stop)
	<-watched
	if want, got := s.mac.texts(), s.gpu.texts(); len(want) != 8 || fmt.Sprint(want) != fmt.Sprint(got) {
		t.Errorf("the server has %d files, and the laptop %d", len(got), len(want))
	}
}

// The files of a folder wait on the server for a program that has an older one open, and the laptop deletes one of them meanwhile:
// the other comes when the program ended.
func TestAFolderThatWaitsBecomesAnotherOne(t *testing.T) {
	s := newScene(t)
	s.mac.write("data/a.txt", "the first a\n")
	s.start()
	s.until("the server has the first", s.holds(s.gpu, "data/a.txt", 1))
	s.gpu.mu.Lock()
	s.gpu.open = []contract.DataOpen{{Path: s.gpu.path("data/a.txt")}}
	s.gpu.mu.Unlock()
	if err := errors.Join(os.Mkdir(s.mac.path("runs"), 0o755), os.Rename(s.mac.path("data/a.txt"), s.mac.path("runs/a.txt"))); err != nil {
		t.Fatal(err)
	}
	s.mac.loop.Changed(spaceID, nil)
	s.until("the router knows of the move", s.holds(s.mac, "runs/a.txt", 2))
	s.mac.write("data/a.txt", "the second a\n")
	s.mac.write("data/b.txt", "b\n")
	s.mac.loop.Changed(spaceID, nil)
	s.until("the folder waits on the server", func() bool {
		s.gpu.loop.mu.Lock()
		defer s.gpu.loop.mu.Unlock()
		n := 0
		for _, j := range s.gpu.loop.jobs {
			if f := j.together(); f != nil && f.Count == 2 && j.move.state == contract.DataLater {
				n++
			}
		}
		return n == 2
	})
	if err := os.Remove(s.mac.path("data/b.txt")); err != nil {
		t.Fatal(err)
	}
	s.mac.loop.Changed(spaceID, nil)
	s.until("the router knows of the delete", func() bool {
		set, _ := s.hub.Hub.Get(spaceID, "data/b.txt")
		return set.DeletedAt != nil
	})
	s.gpu.mu.Lock()
	s.gpu.open = nil
	s.gpu.mu.Unlock()
	s.until("the server has all that the laptop has", func() bool { return s.settled(s.mac, s.gpu) == "" })
	if want, got := s.mac.texts(), s.gpu.texts(); len(want) != 2 || !maps.Equal(want, got) {
		t.Errorf("the server has %q, and the laptop %q", got, want)
	}
}

// A program that runs on the server keeps the file that it has open, and the new version comes when the program ended.
func TestAProgramKeepsItsFile(t *testing.T) {
	s := newScene(t)
	s.gpu.use = inuse.Look(-1, -1)
	first, second := noise(1, mib), noise(2, mib)
	s.mac.write("data/model.bin", first)
	s.start()
	s.until("the server has the first", s.holds(s.gpu, "data/model.bin", 1))

	in, err := os.Open(s.gpu.path("data/model.bin"))
	if err != nil {
		t.Fatal(err)
	}
	program := exec.Command("sleep", "600")
	program.Stdin = in
	if err := program.Start(); err != nil {
		t.Fatal(err)
	}
	end := sync.OnceFunc(func() { _ = program.Process.Kill(); _ = program.Wait() })
	defer end()
	in.Close()

	s.time.Advance(24 * time.Hour)
	s.mac.write("data/model.bin", second)
	s.mac.loop.Changed(spaceID, nil)
	s.until("the second waits on the server", func() bool {
		s.gpu.loop.mu.Lock()
		defer s.gpu.loop.mu.Unlock()
		for _, j := range s.gpu.loop.jobs {
			if j.code == contract.CodeLocked {
				return true
			}
		}
		return false
	})
	s.pass(3 * time.Hour)
	if s.gpu.read("data/model.bin") != first {
		t.Error("the file changed while the program had it open")
	}
	end()
	s.until("the server has the second", s.holds(s.gpu, "data/model.bin", 2))
	if s.gpu.read("data/model.bin") != second {
		t.Error("another one is in place")
	}
}

// The laptop's lid closes in the middle of a transfer, and the server keeps the dead line. After the wake it goes on at once.
func TestASleepInTheMiddle(t *testing.T) {
	s := newScene(t)
	want := noise(1, 20*mib)
	s.mac.write("data/a.bin", want)
	var came atomic.Int64
	asleep, awake := make(chan struct{}), make(chan struct{})
	s.gpu.taken = func() {
		if came.Add(1) == 2 {
			close(asleep)
			<-awake // nothing comes over the line, and nobody closed it
		}
	}
	s.start()
	s.until("it is on its way", func() bool {
		select {
		case <-asleep:
			return true
		default:
			return false
		}
	})
	s.mac.loop.Sleeping()
	s.mac.offline()
	s.pass(2 * time.Hour)
	if _, err := os.Lstat(s.gpu.path("data")); err == nil || came.Load() != 2 {
		t.Errorf("%d pieces came, and the folder is there: %v", came.Load(), err == nil)
	}
	s.mac.loop.Woke()
	s.mac.online()
	close(awake)
	s.until("the server has it", s.holds(s.gpu, "data/a.bin", 1))
	if s.gpu.read("data/a.bin") != want {
		t.Error("it is another file")
	}
	var pieces int64
	for contract.DataPieceSize(int64(len(want)), pieces) > 0 {
		pieces++
	}
	if came.Load() != pieces {
		t.Errorf("%d pieces came, want each of the %d once", came.Load(), pieces)
	}
}

// Both work for a day without the router. Nothing of it is lost, and nothing is read again when it is back.
func TestADayWithoutTheRouter(t *testing.T) {
	s := newScene(t)
	s.mac.write("data/old.bin", "both have it\n")
	s.mac.write("data/gone.bin", "deleted on the laptop\n")
	s.start()
	s.until("the server has both", func() bool { return s.holds(s.gpu, "data/old.bin", 1)() && s.holds(s.gpu, "data/gone.bin", 1)() })
	s.until("all is as the router has it", func() bool { return s.settled(s.mac, s.gpu) == "" })

	s.mac.offline()
	s.gpu.offline()
	s.pass(time.Hour)
	if err := os.Remove(s.mac.path("data/gone.bin")); err != nil {
		t.Fatal(err)
	}
	s.mac.write("data/new.bin", "new on the laptop\n")
	s.gpu.write("runs/last.pt", "from the training\n")
	s.mac.loop.Changed(spaceID, nil)
	s.gpu.loop.Changed(spaceID, nil)
	reads := func() string {
		out := ""
		for _, d := range []*device{s.mac, s.gpu} {
			d.mu.Lock()
			out += fmt.Sprintln(d.name(), d.reads)
			d.mu.Unlock()
		}
		return out
	}
	s.until("both read what is new", func() bool {
		return strings.Contains(reads(), "data/new.bin:1") && strings.Contains(reads(), "runs/last.pt:1")
	})
	s.pass(24 * time.Hour)
	before := reads()
	s.mac.online()
	s.gpu.online()
	s.until("all is as the router has it", func() bool {
		return s.holds(s.gpu, "data/new.bin", 1)() && s.holds(s.mac, "runs/last.pt", 1)() && s.settled(s.mac, s.gpu) == ""
	})
	s.pass(3 * time.Hour)
	if after := reads(); after != before {
		t.Errorf("read again:\n%sbefore:\n%s", after, before)
	}
	if s.gpu.read("data/gone.bin") != "" || !s.gpu.kept()["deleted on the laptop\n"] {
		t.Error("the delete did not come, or not into the trash")
	}
}
