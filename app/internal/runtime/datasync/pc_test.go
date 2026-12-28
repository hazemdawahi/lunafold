package datasync

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// A Windows PC, as far as this system can be one (data.md §5.2): the commands of the owner's other computers say when what git
// ignores is opened, a data folder keeps one copy of a file, and the test sees every file and folder that is about to be opened.
type pcPair struct {
	*pair
	pc *device

	mu     sync.Mutex
	jobs   []JobSpan
	opened []string
	said   []string // what the PC told the router: "op path"
}

func newPCPair(t *testing.T) *pcPair {
	k := &pcPair{pair: newPair(t)}
	k.pc = k.air
	k.pc.end()
	k.pc.jobs = func() []JobSpan { k.mu.Lock(); defer k.mu.Unlock(); return slices.Clone(k.jobs) }
	k.trace = func(format string, args ...any) {
		if len(args) > 2 && args[0] == k.pc.name() && strings.HasPrefix(format, "  %s says") {
			k.mu.Lock()
			defer k.mu.Unlock()
			k.said = append(k.said, fmt.Sprint(args[1], " ", args[2]))
		}
	}
	ignored := "data/\nmodels/\nruns/\n"
	k.mac.write(".gitignore", ignored)
	k.pc.write(".gitignore", ignored)
	k.pc.up()
	k.pc.online()
	lfsync.TraceOpens(func(root, rel string) {
		if root == strings.TrimSuffix(k.pc.path(""), "/") {
			k.mu.Lock()
			defer k.mu.Unlock()
			k.opened = append(k.opened, rel)
		}
	})
	t.Cleanup(func() { lfsync.TraceOpens(nil) })
	return k
}

// job is what a command does from now on in the project, "" for no command; began is when it began. One that has ended did now.
func (k *pcPair) job(state string, began time.Time) {
	switch state {
	case "":
		k.now()
	case JobEnded:
		k.now(JobSpan{State: state, Began: began, Ended: time.Now()})
	default:
		k.now(JobSpan{State: state, Began: began})
	}
}

// now are the commands of the workspace from now on.
func (k *pcPair) now(jobs ...JobSpan) {
	k.mu.Lock()
	defer k.mu.Unlock()
	for i := range jobs {
		jobs[i].SpaceID = spaceID
	}
	k.jobs = jobs
}

// ran has a command run that does work, and ends it.
func (k *pcPair) ran(work func()) {
	k.t.Helper()
	time.Sleep(20 * time.Millisecond) // the disk's time is not that of what was there before
	began := time.Now()
	k.job(JobRuns, began)
	time.Sleep(20 * time.Millisecond)
	work()
	k.job(JobEnded, began)
	k.rests()
}

// rests lets the time go on until every file has settled that was written up to now: the time of a change is the disk's.
func (k *pcPair) rests() { k.time.Advance(max(time.Since(k.time.Now()), 0) + settle + time.Second) }

// knows waits until the router knows all that is on a computer. A small file that is new there needs two looks.
func (k *pcPair) knows(d *device) {
	k.t.Helper()
	for range 2 {
		k.rests()
		k.pair.said(d, "")
	}
	k.want(d, "")
}

// opens are the entries that were opened at or below these paths since it was asked last.
func (k *pcPair) opens(paths ...string) (out []string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, rel := range k.opened {
		if slices.ContainsFunc(paths, func(p string) bool { return isUnder(rel, p) }) {
			out = append(out, rel)
		}
	}
	k.opened = nil
	return out
}

// told is what the PC said since it was asked last.
func (k *pcPair) told() []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	out := k.said
	k.said = nil
	slices.Sort(out)
	return out
}

func (k *pcPair) tells(want ...string) {
	k.t.Helper()
	if got := k.told(); !slices.Equal(got, want) {
		k.t.Errorf("the PC said %q, want %q", got, want)
	}
}

// looks waits for looks of the PC that begin from now on.
func (k *pcPair) looks(paths ...string) {
	k.t.Helper()
	seen := func() int { k.pc.loop.mu.Lock(); defer k.pc.loop.mu.Unlock(); return k.pc.loop.spot(spaceID).seen }
	for range 2 { // one can run already
		before := seen()
		k.pc.loop.Changed(spaceID, paths)
		k.until("a look", func() bool { return seen() > before })
	}
}

func (k *pcPair) holds(d *device, path string) bool {
	k.t.Helper()
	set, ok := k.hub.Hub.Get(spaceID, path)
	return ok && set.DeletedAt == nil && k.hub.Hub.Holders(spaceID, path)[d.id] == set.Version
}

// both puts a data set on both computers: the PC gets it from the other one.
func (k *pcPair) both(set string, files map[string]string) {
	k.t.Helper()
	for p, text := range files {
		k.mac.write(p, text)
	}
	k.knows(k.mac)
	k.bring(set, k.mac, k.pc)
	k.until("the router knows it", func() bool { return k.holds(k.pc, set) })
	k.told()
	k.opens()
}

// goes has a version go from one computer to the other until its transfer has ended and fn says so. One that ended before is
// ordered again.
func (k *pcPair) goes(set contract.DataSet, from, to *device, what string, fn func() bool) {
	k.t.Helper()
	id := k.order(set, from, to)
	k.until(what, func() bool {
		if !to.ended(id) {
			return false
		}
		if fn() {
			return true
		}
		id = k.order(set, from, to)
		return false
	})
}

// unsaid asks the PC while it cannot say.
func (k *pcPair) unsaid() {
	k.t.Helper()
	ctx, cancel := context.WithTimeout(k.t.Context(), time.Minute)
	defer cancel()
	if files, err := k.pc.loop.Said(ctx, spaceID, ""); !contract.IsCode(err, contract.CodeUnavailable) {
		k.t.Errorf("Said while a command runs: %v, %v", files, err)
	}
}

func many(folder string, n int) map[string]string {
	out := map[string]string{}
	for i := range n {
		out[fmt.Sprintf("%s/%04d.txt", folder, i)] = fmt.Sprintf("example %d", i)
	}
	return out
}

func TestNothingOpensWhatGitIgnoresWithoutAJob(t *testing.T) {
	k := newPCPair(t)
	k.both("runs/best.pt", map[string]string{"runs/best.pt": noise(1, 2*mib)})
	k.ran(func() { k.pc.writeAt("runs/best.pt", noise(2, 2*mib), time.Now()) }) // it is a file of an earlier command too
	k.want(k.pc, "")
	k.tells("put runs/best.pt")
	k.job("", time.Time{})
	k.looks()
	k.opens()

	ctx, stop := context.WithCancel(t.Context())
	text := []byte(noise(3, 2*mib))
	var saves sync.WaitGroup
	saves.Go(func() {
		for i := 0; ctx.Err() == nil; i++ {
			text[i]++
			for _, p := range []string{"runs/best.pt", "runs/deep/other.pt", "data/one.bin"} {
				tmp := k.pc.path(p + ".tmp")
				if err := errors.Join(os.MkdirAll(filepath.Dir(tmp), 0o755), os.WriteFile(tmp, text, 0o644), os.Rename(tmp, k.pc.path(p))); err != nil {
					t.Error(err)
					return
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
	for range 3 {
		k.looks()
		k.looks("runs/best.pt", "runs/deep/other.pt", "data", "runs")
		k.rests()
	}
	stop()
	saves.Wait()
	if err := os.RemoveAll(k.pc.path("runs")); err != nil { // and a folder that is gone is none of its business
		t.Fatal(err)
	}
	k.looks()
	k.looks("runs", "runs/best.pt")
	if opened := k.opens("data", "models", "runs"); len(opened) > 0 {
		t.Errorf("without a command it opened %q", opened)
	}
	k.tells()
	if here, ok := k.pc.layer.Here(spaceID, "runs/best.pt"); !ok || here.Version != 2 {
		t.Errorf("the record is another one: %+v", here)
	}
}

// Files that both computers had before they had Lunafold, and an old checkpoint.
func TestAStartTakesWhatBothComputersHave(t *testing.T) {
	k := newPCPair(t)
	files := many("data/small", 1000)
	files["data/train.bin"], files["models/base.pt"] = noise(1, 20*mib), noise(2, 2*mib)
	for p, text := range files {
		k.mac.write(p, text)
		k.pc.write(p, text)
	}
	k.pc.write("runs/old.pt", noise(3, 2*mib))
	k.knows(k.mac)
	before := k.hub.Hub.All(spaceID)
	k.pc.mu.Lock()
	k.pc.free = contract.DiskReserve(1024*gib) + mib
	k.pc.mu.Unlock()

	k.job(JobWaits, time.Time{})
	k.opens()
	began := k.time.Now()
	k.want(k.pc, "")
	if d := k.time.Now().Sub(began); d > settle/2 {
		t.Errorf("the start waited %v", d)
	}
	if after := k.hub.Hub.All(spaceID); !slices.EqualFunc(before, after, func(a, b contract.DataSet) bool {
		return a.Path == b.Path && a.Version == b.Version && a.ManifestID == b.ManifestID
	}) {
		t.Errorf("the router has other versions: %+v, before %+v", after, before)
	}
	for _, set := range before {
		if !k.holds(k.pc, set.Path) {
			t.Errorf("the router does not know that the PC has %s", set.Path)
		}
	}
	if n := len(k.hub.Transfers()); n > 0 {
		t.Errorf("%d transfers", n)
	}
	if opened := k.opens("runs"); len(opened) > 0 {
		t.Errorf("it opened %q", opened)
	}
	k.told()

	// Nor is the old checkpoint a result.
	k.ran(func() {})
	k.want(k.pc, "")
	if opened := k.opens("runs/old.pt"); len(opened) > 1 { // when it changed on the disk is asked once
		t.Errorf("it opened %q", opened)
	}
	k.tells()
	if n := k.pc.reads["runs/old.pt"]; n > 0 {
		t.Error("the old checkpoint was read")
	}
}

// He made room on the PC weeks ago: that deletes nothing anywhere, and the files come again.
func TestAStartBringsBackWhatIsGoneFromThePC(t *testing.T) {
	for name, gone := range map[string][]string{"whole": {"data", "models"}, "a part": {"data/small/0003.txt", "models/base.pt"}} {
		t.Run(name, func(t *testing.T) {
			k := newPCPair(t)
			files := many("data/small", 30)
			k.both("data", files)
			k.both("models/base.pt", map[string]string{"models/base.pt": noise(2, 2*mib)})
			for _, p := range gone {
				if err := os.RemoveAll(k.pc.path(p)); err != nil {
					t.Fatal(err)
				}
			}
			k.looks()
			k.rests()
			k.looks()
			k.tells()
			if opened := k.opens("data", "models", "runs"); len(opened) > 0 {
				t.Errorf("without a command it opened %q", opened)
			}
			before := k.hub.Hub.All(spaceID)

			k.pc.end()
			k.pc.up()
			k.pc.loop.o.Hub = slowHold{k.pc.loop.o.Hub} // the start hears nothing before the router knows what is gone
			k.pc.online()
			k.job(JobWaits, time.Time{})
			k.want(k.pc, "")
			for _, p := range []string{"data", "models/base.pt"} {
				if k.holds(k.pc, p) || !k.holds(k.mac, p) {
					t.Errorf("the router does not know who has %s: %v", p, k.hub.Hub.Holders(spaceID, p))
				}
			}
			k.pc.end() // the rest of the pack is no data set of its own, whatever happens
			k.pc.up()
			k.pc.online()
			k.looks()
			k.rests()
			k.want(k.pc, "")
			k.bring("data", k.mac, k.pc)
			k.bring("models/base.pt", k.mac, k.pc)
			files["models/base.pt"] = noise(2, 2*mib)
			for _, d := range []*device{k.mac, k.pc} {
				for p, text := range files {
					if d.read(p) != text {
						t.Errorf("%s is not on %s", p, d.name())
					}
				}
			}
			k.ran(func() {})
			k.want(k.pc, "")
			if after := k.hub.Hub.All(spaceID); !slices.EqualFunc(before, after, func(a, b contract.DataSet) bool {
				return a.Path == b.Path && a.Version == b.Version && b.DeletedAt == nil
			}) {
				t.Errorf("the router has %+v, and had %+v", after, before)
			}
			k.tells()
		})
	}
}

// slowHold is a router that takes a while to hear what a device holds.
type slowHold struct{ Hub }

func (h slowHold) Hold(ctx context.Context, p contract.DataHold) (contract.DataHoldResult, error) {
	time.Sleep(200 * time.Millisecond)
	return h.Hub.Hold(ctx, p)
}

// What a command writes, changes and deletes is its result, and nothing else is.
func TestTheResultsOfACommandAreSaid(t *testing.T) {
	k := newPCPair(t)
	k.both("runs/last.pt", map[string]string{"runs/last.pt": noise(1, 2*mib)})
	k.both("runs/gone.pt", map[string]string{"runs/gone.pt": noise(2, 2*mib)})
	k.both("data/train.bin", map[string]string{"data/train.bin": noise(3, 2*mib)})
	k.pc.write("runs/by-hand.pt", noise(4, 2*mib))
	k.pc.write("runs/notes/by-hand.txt", "an old one")
	k.job(JobWaits, time.Time{})
	k.want(k.pc, "")
	k.opens()
	k.ran(func() {
		k.pc.writeAt("runs/last.pt", noise(5, 2*mib), time.Now())
		k.pc.writeAt("runs/new.pt", noise(6, 2*mib), time.Now())
		k.pc.writeAt("runs/old-time.pt", noise(7, 2*mib), time.Now().Add(-90*24*time.Hour)) // out of an archive
		if err := os.Remove(k.pc.path("runs/gone.pt")); err != nil {
			t.Fatal(err)
		}
		k.looks()
		k.looks("runs/last.pt", "runs")
		k.unsaid()
		if opened := k.opens(""); len(opened) > 0 {
			t.Errorf("while the command ran it opened %q", opened)
		}
	})
	k.want(k.pc, "")
	k.tells("delete runs/gone.pt", "put runs/last.pt", "put runs/new.pt", "put runs/old-time.pt")
	k.job("", time.Time{})
	k.looks()
	k.tells()
}

// A file that git does not ignore and that the hub has no room for goes as on every computer, with or without a command, but not
// while one runs.
func TestAFileThatGitDoesNotIgnoreGoesWithoutACommand(t *testing.T) {
	k := newPCPair(t)
	k.pc.write("film.mov", noise(1, 70*mib))
	k.rests()
	k.want(k.pc, "")
	k.tells("put film.mov")
	k.bring("film.mov", k.pc, k.mac)
	if k.mac.read("film.mov") != noise(1, 70*mib) {
		t.Error("the other computer has another file")
	}
	k.job(JobRuns, time.Now())
	k.pc.writeAt("film.mov", noise(2, 70*mib), time.Now())
	k.rests()
	k.opens()
	k.looks("film.mov")
	if opened := k.opens(""); len(opened) > 0 {
		t.Errorf("while a command ran it opened %q", opened)
	}
	k.tells()
	k.job("", time.Time{})
	k.want(k.pc, "")
	k.tells("put film.mov")
}

func TestTwoCommandsInOneProject(t *testing.T) {
	k := newPCPair(t)
	k.both("runs/last.pt", map[string]string{"runs/last.pt": noise(1, 2*mib)})
	time.Sleep(20 * time.Millisecond)
	first := time.Now()
	time.Sleep(20 * time.Millisecond)
	k.pc.writeAt("runs/one.pt", noise(2, 2*mib), time.Now())
	time.Sleep(20 * time.Millisecond)
	second := time.Now()
	time.Sleep(20 * time.Millisecond)
	k.pc.writeAt("runs/two.pt", noise(3, 2*mib), time.Now())
	k.rests()
	k.now(JobSpan{State: JobWaits}, JobSpan{State: JobEnded, Began: first, Ended: second}, JobSpan{State: JobRuns, Began: second})
	k.looks()
	k.unsaid()
	if opened := k.opens(""); len(opened) > 0 {
		t.Errorf("before both had ended it opened %q", opened)
	}
	k.now(JobSpan{State: JobWaits}, JobSpan{State: JobEnded, Began: second, Ended: time.Now()}, JobSpan{State: JobEnded, Began: first, Ended: second})
	k.want(k.pc, "")
	k.tells("put runs/one.pt", "put runs/two.pt")
}

func TestACommandThatBeginsEndsATransfer(t *testing.T) {
	k := newPCPair(t)
	k.ran(func() { k.pc.writeAt("runs/last.pt", noise(1, 40*mib), time.Now()) })
	k.want(k.pc, "")
	k.job("", time.Time{})
	k.looks()
	k.opens()
	k.told()
	set, _ := k.hub.Hub.Get(spaceID, "runs/last.pt")
	k.pc.gave = sync.OnceFunc(func() { k.job(JobRuns, time.Now()); k.opens() })
	k.goes(set, k.pc, k.mac, "a piece went and the transfer ended", func() bool { return k.pc.jobs() != nil })
	if opened := k.opens("runs"); len(opened) > 0 {
		t.Errorf("after the command began it opened %q", opened)
	}
	k.tells()
	k.job(JobEnded, time.Now())
	k.want(k.pc, "")
	k.bring("runs/last.pt", k.pc, k.mac) // it goes on
	if k.mac.read("runs/last.pt") != noise(1, 40*mib) {
		t.Error("the file is another one")
	}
	k.tells()
}

func TestACommandThatBeginsEndsALook(t *testing.T) {
	k := newPCPair(t)
	k.pc.write("data/train.bin", noise(1, 40*mib))
	k.rests()
	k.job(JobWaits, time.Time{})
	k.pc.end()
	k.pc.pieceRead = func(int64) {
		if k.pc.jobs()[0].State == JobWaits {
			k.job(JobRuns, time.Now())
			k.opens()
		}
	}
	k.pc.up()
	k.pc.online()
	k.until("a look began to read", func() bool { return k.pc.jobs()[0].State == JobRuns })
	k.unsaid()
	k.looks()
	if opened := k.opens(""); len(opened) > 0 {
		t.Errorf("after the command began it opened %q", opened)
	}
	k.tells()
	k.job(JobWaits, time.Time{})
	k.pc.end()
	k.pc.pieceRead = nil
	k.pc.up()
	k.pc.online()
	k.want(k.pc, "")
	if !k.holds(k.pc, "data/train.bin") {
		t.Error("the file was not said")
	}
}

// A program that he starts by hand saves over a result that is still to go: the version is not here any more, and only that is said.
func TestAVersionThatIsAnotherOneByNow(t *testing.T) {
	k := newPCPair(t)
	k.ran(func() { k.pc.writeAt("runs/last.pt", noise(1, 20*mib), time.Now()) })
	k.want(k.pc, "")
	k.job("", time.Time{})
	k.told()
	k.pc.gave = sync.OnceFunc(func() { k.pc.writeAt("runs/last.pt", noise(2, 20*mib), time.Now()) })
	set, _ := k.hub.Hub.Get(spaceID, "runs/last.pt")
	k.goes(set, k.pc, k.mac, "the router knows that the PC has it no more", func() bool { return !k.holds(k.pc, "runs/last.pt") })
	k.pc.offline()
	k.pc.online()
	k.looks()
	k.rests()
	k.looks()
	if k.holds(k.pc, "runs/last.pt") {
		t.Error("the PC says again that it has it")
	}
	k.tells("drop runs/last.pt")
	k.ran(func() { k.pc.writeAt("runs/last.pt", noise(3, 20*mib), time.Now()) }) // and the next result has its name
	k.want(k.pc, "")
	k.bring("runs/last.pt", k.pc, k.mac)
	if k.mac.read("runs/last.pt") != noise(3, 20*mib) {
		t.Error("the other computer has another version")
	}
}

// The program of the PC ends between each two steps of what a start and a command have it do.
func TestThePCStopsAtEachStep(t *testing.T) {
	steps := stopsAt(t, 1<<30) // it does not end
	if steps < 20 {
		t.Fatalf("only %d steps", steps)
	}
	for n := 1; n <= steps; n++ {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			t.Parallel()
			stopsAt(t, n)
		})
	}
}

// halting is the router for a program that ends at a step: from then on nothing of it goes out or changes the disk.
type halting struct {
	Hub
	step func() error
}

func (h halting) Say(ctx context.Context, c []contract.DataChange) (a []contract.DataAnswer, err error) {
	if err = h.step(); err == nil {
		a, err = h.Hub.Say(ctx, c)
		err = cmp.Or(err, h.step())
	}
	return a, err
}

func (h halting) Hold(ctx context.Context, p contract.DataHold) (r contract.DataHoldResult, err error) {
	if err = h.step(); err == nil {
		r, err = h.Hub.Hold(ctx, p)
		err = cmp.Or(err, h.step())
	}
	return r, err
}

// stopsAt has the program end at its step number last, and returns how many there were.
func stopsAt(t *testing.T, last int) int {
	k := newPCPair(t)
	files := many("data/small", 25)
	k.both("data", files)
	k.both("runs/gone.pt", map[string]string{"runs/gone.pt": noise(2, 2*mib)})
	if err := errors.Join(os.Remove(k.pc.path("data/small/0003.txt")), os.WriteFile(k.pc.path("runs/by-hand.pt"), []byte(noise(8, 2*mib)), 0o644)); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	steps := 0 // no result with a name: that would be read after the lock is given back, and a last step can come then
	dead := make(chan struct{})
	step := func() error {
		mu.Lock()
		defer mu.Unlock()
		if steps++; steps == last {
			close(dead)
		}
		if steps >= last {
			return errors.New("the program ended")
		}
		return nil
	}
	restart := func(first bool) {
		k.pc.end()
		if k.pc.crash = nil; first {
			k.pc.crash = func(string, string) error { return step() }
		}
		k.pc.up()
		if first {
			k.pc.loop.o.Hub = halting{k.pc.loop.o.Hub, step}
		}
		k.pc.online()
	}
	restart(true)
	stopped := func() bool {
		select {
		case <-dead:
			return true
		default:
			return false
		}
	}
	// said waits until the PC has said all, over a restart when its program ends.
	said := func() {
		for {
			got := make(chan error, 1)
			ctx, cancel := context.WithCancel(t.Context())
			loop := k.pc.loop
			go func() { _, err := loop.Said(ctx, spaceID, ""); got <- err }()
			var err error
			ended := false
			k.until("the PC said all", func() bool {
				select {
				case err = <-got:
					return true
				default:
					if stopped() && k.pc.crash != nil {
						ended = true
					}
					return ended
				}
			})
			cancel()
			if ended {
				restart(false)
				continue
			}
			if err == nil {
				return
			}
			k.time.Advance(time.Second)
		}
	}
	k.job(JobWaits, time.Time{})
	said()
	if k.holds(k.pc, "data") || !k.holds(k.mac, "data") {
		t.Fatalf("the router does not know who has data: %v", k.hub.Hub.Holders(spaceID, "data"))
	}
	// The router orders it again until it is there.
	for !k.holds(k.pc, "data") {
		if stopped() && k.pc.crash != nil {
			restart(false)
		}
		set, _ := k.hub.Hub.Get(spaceID, "data")
		id := k.order(set, k.mac, k.pc)
		k.until("the transfer ended", func() bool { return k.pc.ended(id) || stopped() && k.pc.crash != nil })
		k.until("the router heard", func() bool { return true })
	}
	said()
	k.ran(func() {
		k.pc.writeAt("runs/new.pt", noise(6, 2*mib), time.Now())
		if err := os.Remove(k.pc.path("runs/gone.pt")); err != nil {
			t.Fatal(err)
		}
	})
	said()
	if set, _ := k.hub.Hub.Get(spaceID, "runs/gone.pt"); set.DeletedAt == nil {
		t.Error("what the command deleted is still there")
	}
	if _, ok := k.hub.Hub.Get(spaceID, "runs/by-hand.pt"); ok {
		t.Error("an old file became a result")
	}
	if !k.holds(k.pc, "runs/new.pt") || !k.holds(k.pc, "data") || !k.holds(k.mac, "data") {
		t.Errorf("the router has %+v", k.hub.Hub.All(spaceID))
	}
	for p, text := range files {
		if k.pc.read(p) != text || k.mac.read(p) != text {
			t.Errorf("%s is another one", p)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	return steps
}
