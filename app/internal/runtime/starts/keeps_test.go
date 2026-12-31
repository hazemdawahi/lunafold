//go:build !windows

package starts

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// played is a file sync that leaves a project as it is while a command keeps it (contract.SyncerHold). The hub is one file with the
// newest text of each path, and what this device has is on its disk, so what waits is known after a restart too.
type played struct {
	*world
	turn  chan struct{} // one round, or one Hold, at a time; a wait for it lets the time of a bubble go on
	half  func()        // between two files of a round
	lock  bool          // git's lock: nothing can be written
	still map[string]bool
	never []contract.NotHere
	gone  []string // deleted here alone (contract.SyncerDeletes)
	asked int      // Hold
}

func (w *world) plays() *played {
	p := &played{world: w, turn: make(chan struct{}, 1)}
	w.o.Sync = p
	return p
}

func (p *played) hub() string { return filepath.Join(p.root, "hub.json") }

func (p *played) newest() map[string]string {
	all := map[string]string{}
	b, err := os.ReadFile(p.hub())
	if err == nil {
		err = json.Unmarshal(b, &all)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		p.t.Error(err)
	}
	return all
}

// elsewhere is one commit of another computer.
func (p *played) elsewhere(files map[string]string) {
	p.turn <- struct{}{}
	defer func() { <-p.turn }()
	all := p.newest()
	maps.Copy(all, files)
	b, err := json.Marshal(all)
	must(p.t, errors.Join(err, os.WriteFile(p.hub()+".new", b, 0o600), os.Rename(p.hub()+".new", p.hub())))
}

func (p *played) has(path string) string {
	b, _ := os.ReadFile(filepath.Join(p.space, path))
	return string(b)
}

func projectIn(folder string) string { p, _, _ := strings.Cut(folder, "/"); return p }

func (p *played) stands(path string) bool {
	return slices.ContainsFunc(p.s.Held(space), func(f string) bool { return f == "" || projectIn(f) == projectIn(path) })
}

// round lets in what does not wait for a command. The caller holds turn.
func (p *played) round() {
	all, still := p.newest(), map[string]bool{}
	for _, path := range slices.Sorted(maps.Keys(all)) {
		switch {
		case p.has(path) == all[path]:
		case p.stands(path):
			still[path] = true
		case !get(p.world, &p.lock):
			at := filepath.Join(p.space, path)
			must(p.t, errors.Join(os.MkdirAll(filepath.Dir(at), 0o755), os.WriteFile(at, []byte(all[path]), 0o600)))
			if p.half != nil {
				p.half()
			}
		}
	}
	set(p.world, &p.still, still)
}

func (p *played) aRound() {
	p.turn <- struct{}{}
	defer func() { <-p.turn }()
	p.round()
}

func (p *played) Hold(ctx context.Context, _, folder string, upTo int64, begin func()) (int64, error) {
	p.turn <- struct{}{}
	defer func() { <-p.turn }()
	set(p.world, &p.asked, get(p.world, &p.asked)+1)
	if err := ctx.Err(); err != nil {
		return upTo, err
	}
	if all := p.newest(); !p.stands(folder) {
		for path := range all {
			if projectIn(path) == projectIn(folder) && p.has(path) != all[path] {
				p.round()
				return upTo, contract.NewError(contract.CodeUnavailable, "something of the project comes")
			}
		}
	}
	begin()
	return upTo, nil
}

func (p *played) AppliedPast(ns, folder string) (int64, string) {
	seq, holds := p.AppliedIn(ns, folder)
	if get(p.world, &p.lock) {
		for path, text := range p.newest() {
			if projectIn(path) == projectIn(folder) && p.has(path) != text {
				holds = path
			}
		}
	}
	return seq, holds
}

func (p *played) WaitsIn(ns, folder string) string {
	return append(p.WaitingIn(ns, folder), "")[0]
}

func (p *played) WaitingIn(_, folder string) (all []string) {
	for _, path := range slices.Sorted(maps.Keys(get(p.world, &p.still))) {
		if folder == "" || projectIn(path) == projectIn(folder) {
			all = append(all, path)
		}
	}
	return all
}

func (p *played) NotHereIn(string, string) []contract.NotHere { return get(p.world, &p.never) }

func (p *played) DeletedHere(_, folder string) []string {
	return slices.DeleteFunc(slices.Clone(get(p.world, &p.gone)), func(f string) bool { return folder != "" && projectIn(f) != projectIn(folder) })
}

func (p *played) Flush(ctx context.Context, ns string, first ...string) (int64, error) {
	p.aRound()
	return p.world.Flush(ctx, ns, first...)
}

// inPlay is in with a played file sync.
func inPlay(t *testing.T, change func(*played), test func(*testing.T, *played)) {
	t.Helper()
	var p *played
	in(t, func(w *world) {
		p = w.plays()
		first := ""
		w.first = &first
		if change != nil {
			change(p)
		}
	}, func(t *testing.T, _ *world) { test(t, p) })
}

func (w *world) startsAs(change func(*contract.JobStartMsg)) string {
	w.t.Helper()
	m := w.msg()
	change(m)
	if r := w.ask(m); r.State != contract.JobStartWaits {
		w.t.Fatalf("the answer is %+v", r)
	}
	return m.JobID
}

// takesOlder is a start whose caller takes the older files.
func (w *world) takesOlder(command string) string {
	w.t.Helper()
	return w.startsAs(func(m *contract.JobStartMsg) { m.Command, m.OlderFiles = command, true })
}

// typed is a start of this command.
func (w *world) typed(command string) string {
	w.t.Helper()
	return w.startsAs(func(m *contract.JobStartMsg) { m.Command = command })
}

func (w *world) notesAre(id string, want ...string) {
	w.t.Helper()
	if is, ok := w.s.Of(id); !ok || !slices.Equal(is.Notes, want) {
		w.t.Fatalf("the notes are %v (%v), want %v", is.Notes, ok, want)
	}
}

func (w *world) heldAre(want ...string) {
	w.t.Helper()
	if is := w.s.Held(space); !slices.Equal(is, want) {
		w.t.Fatalf("held are %q, want %q", is, want)
	}
}

// oneRuns: the others ended in this moment.
func (w *world) oneRuns(id string, ended ...string) {
	w.lists(contract.JobEnded, ended...)
	set(w, &w.list, append(get(w, &w.list), contract.Job{JobRecord: contract.JobRecord{JobID: id}, State: contract.JobRunning}))
}

func (w *world) endsSo(id string, how func(*contract.JobEnd)) {
	end := &contract.JobEnd{EndedAt: time.Now().UnixMilli()}
	how(end)
	set(w, &w.list, []contract.Job{{JobRecord: contract.JobRecord{JobID: id}, State: contract.JobEnded, End: end}})
}

const (
	conf  = "search-model/config.yaml"
	looks = contract.RunFollowMs * time.Millisecond
)

// What changes elsewhere while a command runs waits, and comes in after each kind of end. No end needs a call, and none is
// forgotten.
func TestEachEndLetsTheChangesIn(t *testing.T) {
	for name, ends := range map[string]func(p *played, id string){
		"with 0": func(p *played, id string) { p.lists(contract.JobEnded, id) },
		"failed": func(p *played, id string) {
			code := int64(1)
			p.endsSo(id, func(e *contract.JobEnd) { e.ExitCode = &code })
		},
		"stopped": func(p *played, id string) {
			p.endsSo(id, func(e *contract.JobEnd) { e.StoppedBy = contract.JobStopperOwner })
		},
		"its keeper is gone": func(p *played, id string) { p.lists(contract.JobLost, id) },
		"its folder is gone": func(p *played, id string) { p.lists(contract.JobRunning) },
		"it ended while Lunafold was off": func(p *played, id string) {
			p.world.end()
			p.lists(contract.JobEnded, id)
			p.begin()
		},
		"the system started anew": func(p *played, id string) {
			p.world.end()
			p.o.BootID = "boot-2"
			p.lists(contract.JobLost, id)
			p.begin()
		},
	} {
		t.Run(name, func(t *testing.T) {
			inPlay(t, nil, func(t *testing.T, p *played) {
				p.elsewhere(map[string]string{conf: "1"})
				id := p.typed("python train.py")
				p.lists(contract.JobRunning, id)
				after(10 * time.Second)
				p.began(id)
				if p.has(conf) != "1" {
					t.Fatal("it began without a file that was on its way")
				}
				p.heldAre("search-model")
				p.elsewhere(map[string]string{conf: "2", "demo/page.html": "2"})
				p.aRound()
				after(looks)
				p.notesAre(id, "changes")
				p.again()
				p.heldAre("search-model") // before the first round after a restart
				p.aRound()
				after(looks)
				p.notesAre(id, "changes")
				if p.has(conf) != "1" || p.has("demo/page.html") != "2" {
					t.Fatalf("the project has %q, and the other one %q", p.has(conf), p.has("demo/page.html"))
				}
				ends(p, id)
				after(looks + 15*time.Second)
				p.heldAre()
				p.aRound()
				if n := p.note(id); p.has(conf) != "2" || n.EndedAt == 0 {
					t.Fatalf("it has %q after the end: %+v", p.has(conf), n)
				}
				if is, _ := p.s.Of(id); len(is.Notes) != 0 {
					t.Fatalf("the notes after the end are %v", is.Notes)
				}
			})
		})
	}
}

// Nobody knows whether the command began: it keeps nothing. When it turns out to run, it does again.
func TestACommandThatBeginsLateKeepsItsFiles(t *testing.T) {
	var id string
	inPlay(t, func(p *played) {
		id = p.leave()
		at := filepath.Join(p.notes, id+".json")
		b, err := os.ReadFile(at)
		must(t, err)
		must(t, os.WriteFile(at, []byte(strings.Replace(string(b), `"seq":`, `"keeps":true,"seq":`, 1)), 0o600))
	}, func(t *testing.T, p *played) {
		p.heldAre("search-model")
		after(15 * time.Second)
		if n := p.note(id); n.Why != unknown {
			t.Fatalf("it is %+v", n)
		}
		p.heldAre()
		p.lists(contract.JobRunning, id)
		after(looks + time.Second)
		p.began(id)
		p.heldAre("search-model")
	})
}

// A command that has to see each edit keeps nothing, and neither does one of an older release, which was told that it sees them.
func TestWhoKeepsNothing(t *testing.T) {
	inPlay(t, nil, func(t *testing.T, p *played) {
		live := p.startsAs(func(m *contract.JobStartMsg) { m.Command, m.Live = "npm run dev", true })
		p.lists(contract.JobRunning, live)
		after(10 * time.Second)
		p.began(live)
		old := p.typed("python old.py")
		p.lists(contract.JobRunning, live, old)
		after(10 * time.Second)
		p.heldAre("search-model")

		p.world.end()
		at := filepath.Join(p.notes, old+".json")
		b, err := os.ReadFile(at)
		must(t, err)
		without := strings.Replace(string(b), `"keeps":true,`, "", 1)
		if without == string(b) {
			t.Fatalf("the note does not say that its command keeps its files: %s", b)
		}
		must(t, os.WriteFile(at, []byte(without), 0o600))
		p.begin()
		p.heldAre()
		p.elsewhere(map[string]string{conf: "2"})
		p.aRound()
		after(looks)
		p.notesAre(live)
		p.notesAre(old)
		if *p.first != "" || p.has(conf) != "2" {
			t.Fatalf("the first line is %q, the file has %q", *p.first, p.has(conf))
		}
	})
}

// The second command in a project starts at once with the files that are there. When newer ones wait, its caller took the older ones, and it
// says so in its first line and after its end.
func TestTheSecondCommand(t *testing.T) {
	const line = "[Lunafold: this runs without the changes that wait here until python train.py ends.]"
	inPlay(t, nil, func(t *testing.T, p *played) {
		p.elsewhere(map[string]string{conf: "1"})
		a := p.typed("python train.py")
		p.lists(contract.JobRunning, a)
		after(5 * time.Second)
		if p.began(a); *p.first != "" {
			t.Fatalf("the first one begins with %q", *p.first)
		}

		// Nothing waits yet: the second one has all there is. What comes later waits for both.
		b := p.typed("python eval.py")
		p.lists(contract.JobRunning, a, b)
		after(5 * time.Second)
		if p.began(b); *p.first != "" {
			t.Fatalf("the second one begins with %q, and nothing waits", *p.first)
		}
		live := p.startsAs(func(m *contract.JobStartMsg) { m.Command, m.Live = "npm run dev", true })
		p.lists(contract.JobRunning, a, b, live)
		after(5 * time.Second)
		if p.began(live); *p.first != line {
			t.Fatalf("the live one begins with %q", *p.first)
		}
		if name, job := p.s.Keeper("", space, conf); name != "python train.py" || job != a {
			t.Fatalf("the files are kept by %q, %q", name, job)
		}
		if name, job := p.s.Keeper("", space, "blog/.mcp.json"); job != "" {
			t.Fatalf("another project is kept by %q, %q", name, job)
		}
		p.elsewhere(map[string]string{conf: "2", "search-model/new-model/run.py": "2"})
		p.aRound()

		*p.first = ""
		c := p.takesOlder("python test.py")
		p.lists(contract.JobRunning, a, b, live, c)
		after(5 * time.Second)
		if p.began(c); *p.first != line {
			t.Fatalf("one that begins without the changes says %q", *p.first)
		}
		p.notesAre(c, "changes")

		// In a folder that waits there is nothing to start.
		d := p.startsAs(func(m *contract.JobStartMsg) { m.Cwd = "search-model/new-model" })
		after(5 * time.Second)
		if said, _ := p.s.Said(context.Background(), d, 0); said != "The folder new-model is not on gpu-box. Changes wait there until python train.py ends." {
			t.Fatalf("a missing folder says %q", said)
		}

		// The first two end, and the third one still keeps its files. Its note stays after its end, and theirs does not.
		p.oneRuns(c, a, b, live)
		after(looks + time.Second)
		p.aRound()
		if p.heldAre("search-model"); p.has(conf) != "1" {
			t.Fatal("the changes came in under the last command")
		}
		p.lists(contract.JobEnded, a, b, live, c)
		after(looks + time.Second)
		if p.has(conf) != "2" {
			t.Fatal("the changes did not come after the last end")
		}
		for _, id := range []string{a, b, live} {
			p.notesAre(id)
		}
		p.notesAre(c, "changes")
		p.again()
		p.notesAre(c, "changes")
	})
}

// What came after a command began waits for that command itself, and its own start never says that it runs without something. The
// one that ended is not named any more.
func TestAChangeThatComesWithTheStart(t *testing.T) {
	inPlay(t, nil, func(t *testing.T, p *played) {
		p.o.At = nil
		p.elsewhere(map[string]string{conf: "1"})
		var once sync.Once
		p.s.o.At = func(_, step string) {
			if step == "held" {
				once.Do(func() { p.elsewhere(map[string]string{conf: "2"}); p.aRound() })
			}
		}
		id := p.typed("python train.py")
		p.lists(contract.JobRunning, id)
		after(10 * time.Second)
		if p.began(id); *p.first != "" || p.has(conf) != "1" {
			t.Fatalf("it begins with %q and has %q", *p.first, p.has(conf))
		}
		p.notesAre(id, "changes")
		p.lists(contract.JobEnded, id)
		after(looks + time.Second)
		if p.notesAre(id); p.has(conf) != "2" {
			t.Fatal("the change did not come")
		}
	})
}

// The job of a command was lost while an edit waited for it. The next one begins at once, and reads the new text; also when the
// results of the first one are being sent right then.
func TestTheNextCommandReadsWhatWaited(t *testing.T) {
	for name, state := range map[string]contract.JobState{"lost": contract.JobLost, "its results are being sent": contract.JobEnded} {
		t.Run(name, func(t *testing.T) {
			inPlay(t, nil, func(t *testing.T, p *played) {
				p.elsewhere(map[string]string{conf: "1"})
				a := p.typed("python train.py")
				p.lists(contract.JobRunning, a)
				after(5 * time.Second)
				p.elsewhere(map[string]string{conf: "2"})
				p.aRound()
				p.turn <- struct{}{} // a round of another project takes its time
				p.lists(state, a)
				after(looks + time.Second)
				read := ""
				p.s.o.At = func(_, step string) {
					if step == launching {
						read = p.has(conf)
					}
				}
				b := p.typed("python train.py --again")
				after(10 * time.Second)
				p.waits(b, setup, "waiting for other files that come to gpu-box now", true)
				<-p.turn
				p.lists(contract.JobRunning, b)
				after(5 * time.Second)
				p.began(b)
				if read != "2" || *p.first != "" {
					t.Fatalf("it read %q, and begins with %q", read, *p.first)
				}
			})
		})
	}
}

// A command begins only on whole files: while something cannot be written the start says which file, and ends like any other start.
func TestAFileThatHoldsTheBeginning(t *testing.T) {
	inPlay(t, func(p *played) { p.lock = true }, func(t *testing.T, p *played) {
		p.elsewhere(map[string]string{conf: "1"})
		id := p.starts()
		after(20 * time.Second)
		p.waits(id, files, "config.yaml cannot be written in search-model on gpu-box now.", false)
		p.heldAre()
		if n := get(p.world, &p.asked); n > 1 { // each try would be a pull
			t.Fatalf("Hold was asked %d times", n)
		}
		after(contract.GitLockMaxWaitMs * time.Millisecond)
		p.notStarted(id, files, "config.yaml cannot be written in search-model on gpu-box now.")
		p.heldAre()

		id = p.starts()
		after(20 * time.Second)
		set(p.world, &p.lock, false)
		after(5 * time.Second)
		p.began(id)
		if p.has(conf) != "1" {
			t.Fatal("it began without the file")
		}
	})
}

type noHold struct{ *played }

func (n noHold) Hold(_ context.Context, _, _ string, upTo int64, _ func()) (int64, error) {
	return upTo, contract.NewError(contract.CodeUnavailable, "never")
}

// A file sync that never says yes: nothing moves, so the start ends after a day. It is no other start each second.
func TestTheClockWhileNothingCanBeHeld(t *testing.T) {
	inPlay(t, func(p *played) { p.o.Sync = noHold{p} }, func(t *testing.T, p *played) {
		id := p.starts()
		after(time.Hour)
		p.waits(id, setup, "waiting for other files that come to gpu-box now", true)
		p.heldAre()
		after(contract.RunWaitMaxMs * time.Millisecond)
		p.notStarted(id, setup, "Nothing moved for 24 hours. It was waiting for other files that come to gpu-box now.")
	})
}

// busyHold is a file sync that has news of another project at each question: it says yes once it has read what was at the hub at the first one.
type busyHold struct {
	*played
	head  int64
	upTos []int64
}

func (b *busyHold) Hold(ctx context.Context, ns, folder string, upTo int64, begin func()) (int64, error) {
	read := b.head
	b.head++
	if b.upTos = append(b.upTos, upTo); upTo == 0 {
		upTo = b.head
	}
	if read < upTo {
		return upTo, contract.NewError(contract.CodeUnavailable, "not read yet")
	}
	return b.played.Hold(ctx, ns, folder, upTo, begin)
}

// A start keeps what the file sync said at its first question, so another project that syncs all day holds it up for one round only.
func TestAStartBesideAProjectThatSyncsAllDay(t *testing.T) {
	var b *busyHold
	inPlay(t, func(p *played) { b = &busyHold{played: p, head: 7}; p.o.Sync = b }, func(t *testing.T, p *played) {
		id := p.starts()
		after(5 * time.Second)
		p.began(id)
		if !slices.Equal(b.upTos, []int64{0, 8}) {
			t.Fatalf("Hold was asked for %v", b.upTos)
		}
	})
}

type lateHold struct {
	*played
	begin func()
}

func (l *lateHold) Hold(ctx context.Context, _, _ string, upTo int64, begin func()) (int64, error) {
	l.begin = begin
	<-ctx.Done()
	return upTo, ctx.Err()
}

// The start was stopped while it waited for the file sync, and that comes to it later.
func TestACallerThatLeft(t *testing.T) {
	var l *lateHold
	inPlay(t, func(p *played) { l = &lateHold{played: p}; p.o.Sync = l }, func(t *testing.T, p *played) {
		id := p.starts()
		after(5 * time.Second)
		if ok, err := p.s.Cancel(context.Background(), id, contract.JobStopperOwner); !ok || err != nil {
			t.Fatal(ok, err)
		}
		l.begin()
		p.heldAre()
		id = p.starts()
		after(5 * time.Second)
		p.world.end() // Lunafold ends, and the start waits for the next one
		l.begin()
		p.heldAre()
		if n := p.note(id); n.State != waits {
			t.Fatalf("it is %s", n.State)
		}
	})
}

// The disk did not take the note that says `launching`: the start waits again, and keeps nothing meanwhile.
func TestAStartThatWaitsAgainKeepsNothing(t *testing.T) {
	inPlay(t, nil, func(t *testing.T, p *played) {
		p.elsewhere(map[string]string{conf: "1"})
		a := p.typed("python train.py")
		p.lists(contract.JobRunning, a)
		after(5 * time.Second)
		p.elsewhere(map[string]string{conf: "2"})
		p.aRound()
		writes, id := func() {}, ""
		var once sync.Once
		p.s.o.At = func(of, step string) {
			if step == launching {
				once.Do(func() { writes = noNoteIsWritten(p.world, of) })
			}
		}
		id = p.takesOlder("python eval.py")
		after(3 * time.Second)
		p.heldAre("search-model") // of the first one alone
		if n := p.note(id); n.State != waits || len(n.Notes["begin"]) != 0 {
			t.Fatalf("it is %s with %v", n.State, n.Notes)
		}
		writes()
		p.oneRuns(id, a)
		after(contract.RunRetryMaxMs*time.Millisecond + 5*time.Second)
		p.began(id)
		if p.notesAre(id); p.has(conf) != "2" {
			t.Fatal("it runs with the files of before")
		}
	})
}

// A result that also changed elsewhere holds the end of its job back for as long as another command keeps the folder, a database
// too, and is no file that stays here for good.
func TestAResultThatBothChanged(t *testing.T) {
	for name, f := range map[string]contract.UnsentFile{
		"a file":     {Path: "search-model/metrics.json", Command: true},
		"a database": {Path: "search-model/runs.db", Command: true, Database: true},
	} {
		t.Run(name, func(t *testing.T) {
			inPlay(t, nil, func(t *testing.T, p *played) {
				a, b := p.typed("python train.py"), p.typed("python eval.py")
				p.lists(contract.JobRunning, a, b)
				after(5 * time.Second)
				must(t, os.WriteFile(filepath.Join(p.space, f.Path), []byte("mine"), 0o600))
				now := time.Now()
				must(t, os.Chtimes(filepath.Join(p.space, f.Path), now, now))
				set(p.world, &p.unsent, []contract.UnsentFile{f})
				after(time.Minute)
				p.oneRuns(b, a)
				after(3 * time.Hour)
				if n := p.note(a); n.EndedAt == 0 || n.EndSeq != 0 || n.Databases != nil {
					t.Fatalf("its results are not all sent: %+v", n)
				}
				p.lists(contract.JobEnded, a, b)
				set(p.world, &p.unsent, nil)
				after(time.Hour)
				if n := p.note(a); n.EndSeq != 9 {
					t.Fatalf("no proof of its end: %+v", n)
				}
				p.notesAre(a)
			})
		})
	}
}

// Which folder stands still, as the file sync works it out too (state.md §8.4): only then the first line names the right command.
func TestTheFolderAround(t *testing.T) {
	w := newWorld(t)
	s, err := New(w.o)
	must(t, err)
	for _, dir := range []string{"site/lib/ui/.git", "site/.git", "clients/shop/.git", "analysis/src", "notes"} {
		must(t, os.MkdirAll(filepath.Join(w.space, dir), 0o755))
	}
	for cwd, want := range map[string]string{"": "", "site/lib/ui/src": "site", "site": "site", "clients/shop/api": "clients/shop", "clients": "clients",
		"analysis/src": "analysis", "analysis/gone/deep": "analysis"} {
		if is := s.around(space, cwd); is != want {
			t.Errorf("around %q is %q, want %q", cwd, is, want)
		}
	}
	must(t, os.MkdirAll(filepath.Join(w.space, ".git"), 0o755))
	for cwd, want := range map[string]string{"notes": "", "site/lib": "site"} {
		if is := s.around(space, cwd); is != want {
			t.Errorf("in a linked folder with a .git, around %q is %q, want %q", cwd, is, want)
		}
	}
}
