//go:build darwin || linux

package sync_test

import (
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// tree is all of the space: files with their short text, links with their target, and empty folders.
func (d *hand) tree() map[string]string {
	out := d.files()
	_ = filepath.WalkDir(d.root, func(p string, e fs.DirEntry, err error) error {
		rel, _ := filepath.Rel(d.root, p)
		rel = filepath.ToSlash(rel)
		switch {
		case err != nil:
		case e.Name() == ".git":
			return filepath.SkipDir
		case e.Type()&fs.ModeSymlink != 0:
			to, _ := os.Readlink(p)
			out[rel] = "-> " + to
		case e.IsDir():
			if in, _ := os.ReadDir(p); len(in) == 0 {
				out[rel+"/"] = ""
			}
		}
		return nil
	})
	return out
}

// sameTree wants exactly this tree on every device, so also no copy beside a file.
func (w *town) sameTree(want map[string]string) {
	w.t.Helper()
	for _, d := range w.devs {
		for end := time.Now().Add(20 * time.Second); d.away(want) && time.Now().Before(end); {
			time.Sleep(200 * time.Millisecond) // a change that waits is tried again after gitLockRetryMs
			w.settle()
		}
		got := d.tree()
		for p := range got {
			if p == ".gitignore" || filepath.Base(p) == ".gitignore" {
				delete(got, p)
			}
		}
		if !maps.Equal(got, want) {
			w.t.Errorf("%s has %v\nwant %v", d.id, got, want)
		}
	}
}

// beside waits until every device has a file p, and the computer has text under a name that begins and ends so; then it takes that away.
func (w *town) beside(p, begins, ends, text string) {
	w.t.Helper()
	find := func(d *hand) string {
		for q, is := range d.files() {
			if strings.HasPrefix(q, begins) && strings.HasSuffix(q, ends) && is == text {
				return strings.TrimSuffix(q, ends)
			}
		}
		return ""
	}
	for end := time.Now().Add(30 * time.Second); find(w.devs[0]) == "" && time.Now().Before(end); time.Sleep(300 * time.Millisecond) {
		w.settle()
	}
	at := find(w.devs[0])
	if at == "" {
		w.t.Fatalf("what the computer had at %s is not beside it: %v", p, w.devs[0].tree())
	}
	w.devs[0].remove(at)
	w.settle()
}

// away reports whether a path of want is not here as it says.
func (d *hand) away(want map[string]string) bool {
	got := d.tree()
	for p, is := range want {
		if have, has := got[p]; !has || have != is {
			return true
		}
	}
	return false
}

// Something of another kind stands at the path of a big file, or a big file where a link or a folder was. It travels, with what was
// changed beside it, on the computer and on the server, and after a restart in between.
func TestHandAnotherKindAtItsPath(t *testing.T) {
	kinds := map[string]struct {
		begin func(d *hand)
		play  func(d *hand)
		want  map[string]string
	}{
		"a link": {
			begin: func(d *hand) { d.write("p/w/m.pt", weights("one")) },
			play: func(d *hand) {
				d.write("p/w/v2.pt", weights("two"))
				d.remove("p/w/m.pt")
				ok(d.t, os.Symlink("v2.pt", d.abs("p/w/m.pt")))
			},
			want: map[string]string{"p/w/v2.pt": "two", "p/w/m.pt": "-> v2.pt"},
		},
		"a folder": {
			begin: func(d *hand) { d.write("p/w/m.pt", weights("one")) },
			play:  func(d *hand) { d.remove("p/w/m.pt"); d.write("p/w/m.pt/part.txt", "part") },
			want:  map[string]string{"p/w/m.pt/part.txt": "part"},
		},
		"a folder with a big file": {
			begin: func(d *hand) { d.write("p/w/m.pt", weights("one")) },
			play:  func(d *hand) { d.remove("p/w/m.pt"); d.write("p/w/m.pt/part.pt", weights("part")) },
			want:  map[string]string{"p/w/m.pt/part.pt": "part"},
		},
		"an empty folder": {
			begin: func(d *hand) { d.write("p/w/m.pt", weights("one")) },
			play:  func(d *hand) { d.remove("p/w/m.pt"); ok(d.t, os.Mkdir(d.abs("p/w/m.pt"), 0o755)) },
			want:  map[string]string{"p/w/m.pt/": ""},
		},
		"its folder is a file": {
			begin: func(d *hand) { d.write("p/w/m.pt", weights("one")) },
			play:  func(d *hand) { d.remove("p/w"); d.write("p/w", "a file") },
			want:  map[string]string{"p/w": "a file"},
		},
		"a big file for a folder": {
			begin: func(d *hand) { d.write("p/w/m.pt/part.txt", "part") },
			play:  func(d *hand) { d.remove("p/w/m.pt"); d.write("p/w/m.pt", weights("one")) },
			want:  map[string]string{"p/w/m.pt": "one"},
		},
		"a big file for a link": {
			begin: func(d *hand) { d.write("p/w/a.txt", "a"); ok(d.t, os.Symlink("a.txt", d.abs("p/w/m.pt"))) },
			play:  func(d *hand) { d.remove("p/w/m.pt"); d.write("p/w/m.pt", weights("one")) },
			want:  map[string]string{"p/w/a.txt": "a", "p/w/m.pt": "one"},
		},
	}
	for kind, k := range kinds {
		for _, born := range []string{"big", "ordinary"} {
			for _, at := range []string{"lap", "gpu"} {
				for _, first := range []string{"scan", "restart", "look"} {
					again := first == "restart"
					t.Run(fmt.Sprintf("%s, born %s, on %s, %s", kind, born, at, first), func(t *testing.T) {
						t.Parallel()
						w := newTown(t)
						if at == "lap" {
							w.folderWait = time.Minute // the big file's delete comes, however busy this computer is
						}
						lap, gpu := w.device("lap", contract.DeviceLaptop), w.device("gpu", contract.DeviceMachine)
						w.repo(lap)
						if born == "ordinary" {
							lap.write("p/w/m.pt", "small")
							w.settle()
							lap.remove("p/w/m.pt")
						}
						k.begin(lap)
						w.settle()
						d := map[string]*hand{"lap": lap, "gpu": gpu}[at]
						if again {
							d.stop()
						}
						k.play(d)
						d.write("p/notes.txt", "beside it")
						if again {
							d.start()
						}
						if first == "look" {
							d.look()
						}
						d.scan()
						if e, has := w.st.Entry(handNS, "p/notes.txt"); !has || e.Kind != contract.EntryFile {
							t.Error("the change beside it did not go up with the first scan")
						}
						w.settle()
						want := maps.Clone(k.want)
						want["p/main.py"], want["p/notes.txt"] = "print()", "beside it"
						if kind == "its folder is a file" && at == "gpu" {
							// The delete of a server takes nobody else's copy (data.md, what a change does): it stays, beside the file.
							w.beside("p/w", "p/w (conflict from lap ", "/m.pt", "one")
							w.sameTree(want)
							return
						}
						w.sameTree(want)
						// And it still works there: the next change of each comes to the other.
						lap.write("p/notes.txt", "more")
						gpu.write("p/other.pt", weights("other"))
						w.settle()
						want["p/notes.txt"], want["p/other.pt"] = "more", "other"
						w.sameTree(want)
					})
				}
			}
		}
	}
}

// Two devices replace one big file: the first puts a folder or a link there, and the second makes a small file of it before it hears of
// that. The folder or the link stays, the small file lies beside it, and nothing else of the second one waits, whatever the router says
// of the path.
func TestHandAFolderInItsPlaceIsNoBigFile(t *testing.T) {
	const p = "p/m.pt"
	for kind, c := range map[string]struct {
		play func(d *hand)
		at   string
		want string
	}{
		"a folder": {func(d *hand) { d.remove(p); d.write(p+"/part.txt", "part") }, p + "/part.txt", "part"},
		"a link":   {func(d *hand) { d.remove(p); ok(d.t, os.Symlink("main.py", d.abs(p))) }, p, "-> main.py"},
	} {
		for _, second := range []string{"mac", "gpu"} {
			for _, before := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s, then %s, a router of before %v", kind, second, before), func(t *testing.T) {
					t.Parallel()
					w := newTown(t)
					lap := w.device("lap", contract.DeviceLaptop)
					far := w.device(second, map[string]contract.DeviceKind{"mac": contract.DeviceLaptop, "gpu": contract.DeviceMachine}[second])
					far.st.before = before
					w.repo(lap)
					lap.write(p, weights("one"))
					w.settle()
					w.isData(p)
					far.has(p, "one")
					w.roomBig(int64(len(weights("one"))) * 10)
					far.write(p, "small")
					far.write("p/other.txt", "other")
					far.st.first = func() { c.play(lap); lap.scan() }
					far.scan()
					w.rests()
					w.rests()
					for _, d := range w.devs {
						got := d.tree()
						if got[c.at] != c.want || got["p/other.txt"] != "other" {
							t.Errorf("%s has %v", d.id, got)
						}
						if small := slices.Collect(maps.Values(got)); !slices.Contains(small, "small") {
							t.Errorf("%s has the small file nowhere: %v", d.id, got)
						}
					}
				})
			}
		}
	}
}

// A folder of small files was a pack, and their old entries are still in the index, one of them of a file that syncs no more. Something
// else takes the place of the folder: no entry goes twice in one commit, which the router would refuse with all that is in it.
func TestHandAFileForAFolderOfLines(t *testing.T) {
	w := newTown(t)
	w.pack = 1
	lap, gpu := w.device("lap", contract.DeviceLaptop), w.device("gpu", contract.DeviceMachine)
	w.repo(lap)
	lap.write("p/w/m.pt", "small")
	for _, n := range []string{"a.txt", "b.txt", "c.txt", "d.log"} {
		lap.write("p/data/"+n, n)
	}
	w.settle()
	lap.write("p/w/m.pt", weights("one")) // a marked entry somewhere else
	lap.write("p/.gitignore", "data/\n")
	w.settle()
	if set := w.isData("p/data"); set.Kind != contract.DataPack {
		t.Fatalf("no pack: %+v", set)
	}
	lap.write("p/.gitignore", "*.log\n")
	w.settle()
	lap.remove("p/data")
	lap.write("p/data", "a file")
	lap.write("p/notes.txt", "beside it")
	w.settle()
	for _, d := range []*hand{lap, gpu} {
		d.has("p/notes.txt", "beside it")
		if got := d.texts("p/data"); !slices.Contains(got, "a file") { // under another name: the router has something in the folder
			t.Errorf("%s has the file nowhere: %v", d.id, got)
		}
	}
}

// The file at the place of a folder with a big file is a log that grows. It waits for the big file once, not again with every version.
func TestHandAFileForAFolderGrows(t *testing.T) {
	t.Parallel()
	w, lap, gpu := pair(t)
	w.repo(lap)
	lap.write("p/w/m.pt", weights("one"))
	w.settle()
	gpu.remove("p/w")
	for n := 0; lap.read("p/w") == "(none)"; n++ {
		if n == 60 {
			t.Fatal("it does not come while it grows")
		}
		gpu.write("p/w", strings.Repeat("a line\n", n+1))
		for _, d := range w.devs {
			d.scan()
			d.look()
			d.takes()
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// The folder of a big file moves away and a link stands in its place. Nobody can say then that the file was deleted
// (data-moves.md, a path through a link), so the other device keeps its own copy, and what else changed arrives.
func TestHandItsFolderIsALink(t *testing.T) {
	for _, at := range []string{"lap", "gpu"} {
		t.Run(at, func(t *testing.T) {
			t.Parallel()
			w, lap, gpu := pair(t)
			w.repo(lap)
			lap.write("p/w/m.pt", weights("one"))
			w.settle()
			d := map[string]*hand{"lap": lap, "gpu": gpu}[at]
			d.rename("p/w", "p/v")
			ok(t, os.Symlink("v", d.abs("p/w")))
			d.write("p/notes.txt", "beside it")
			w.settle()
			for _, o := range w.devs {
				if got := o.tree(); got["p/w"] != "-> v" || got["p/v/m.pt"] != "one" || got["p/notes.txt"] != "beside it" {
					t.Errorf("%s has %v", o.id, got)
				}
			}
		})
	}
}

// A big file was deleted, and its old entry is still in the index. A device that is new, was off, or has a new disk makes a file
// there: it reaches everybody, first a big one and then a small one.
func TestHandMadeAgainWhereOneWasDeleted(t *testing.T) {
	for who, prepare := range map[string]func(w *town, gpu *hand) *hand{
		"a new server":   func(w *town, _ *hand) *hand { return w.device("gpu2", contract.DeviceMachine) },
		"a new computer": func(w *town, _ *hand) *hand { return w.device("lap2", contract.DeviceLaptop) },
		"one that was off": func(w *town, gpu *hand) *hand {
			gpu.start()
			return gpu
		},
		"a new disk": func(w *town, gpu *hand) *hand {
			for _, dir := range []string{filepath.Join(gpu.dir, "state"), gpu.root} {
				ok(w.t, os.RemoveAll(dir))
			}
			ok(w.t, os.MkdirAll(gpu.root, 0o755))
			gpu.start()
			return gpu
		},
	} {
		t.Run(who, func(t *testing.T) {
			t.Parallel()
			w, lap, gpu := pair(t)
			w.repo(lap)
			lap.write("p/x.pt", "small")
			w.settle()
			lap.write("p/x.pt", weights("X"))
			w.settle()
			gpu.has("p/x.pt", "X")
			gpu.stop()
			lap.remove("p/x.pt")
			w.settle()
			if !strings.HasPrefix(who, "a new disk") && who != "one that was off" {
				gpu.start()
			}
			d := prepare(w, gpu)
			w.settle()
			for _, text := range []string{weights("N"), "small N"} {
				d.write("p/x.pt", text)
				w.settle()
				w.same()
				for _, o := range w.devs {
					o.has("p/x.pt", short(text))
				}
			}
		})
	}
}

// Both write a big file where the same small one was: one of them is a conflict copy, on every device.
func TestHandTwoEditsOfOneEntry(t *testing.T) {
	w, lap, gpu := pair(t)
	w.repo(lap)
	lap.write("p/x.csv", "small")
	w.settle()
	lap.write("p/x.csv", weights("of the computer"))
	gpu.write("p/x.csv", weights("of the server"))
	w.settle()
	w.same()
	for _, text := range []string{"of the computer", "of the server"} {
		if at := w.where(text); len(slices.DeleteFunc(at, func(s string) bool { return strings.Contains(s, ":trash ") })) != 2 {
			t.Errorf("%s is at %q", text, at)
		}
	}
}

// A project that is renamed keeps its id: its new folder names the old one, also with a big file in it that was small once.
func TestHandARenamedProjectIsTheSame(t *testing.T) {
	for _, born := range []string{"big", "ordinary"} {
		t.Run(born, func(t *testing.T) {
			w, lap, gpu := pair(t)
			w.repo(lap)
			if born == "ordinary" {
				lap.write("p/w/m.pt", "small")
				w.settle()
			}
			lap.write("p/w/m.pt", weights("one"))
			w.settle()
			lap.st.sent()
			lap.rename("p", "q")
			w.settle()
			w.same()
			gpu.has("q/w/m.pt", "one")
			if !slices.ContainsFunc(lap.st.sent(), func(c contract.Change) bool {
				return c.Op == contract.OpMkdir && c.Path == "q" && c.MovedFrom == "p"
			}) {
				t.Error("the router makes another project of it")
			}
		})
	}
}

// What a database keeps beside itself is a part of it: while the database is with the data layer it stays on its device, and
// nobody deletes it anywhere; beside an ordinary database it goes along as before.
func TestHandADatabaseHasItsParts(t *testing.T) {
	w, lap, gpu := pair(t)
	w.repo(lap)
	lap.write("p/app.db", "small db")
	lap.write("p/app.db-wal", "small wal")
	lap.write("p/alone-wal", "no database beside it")
	w.settle()
	gpu.has("p/app.db-wal", "small wal")
	big := "db" + strings.Repeat("\x00", contract.DataMinBytes)
	lap.write("p/app.db", big)
	lap.write("p/app.db-wal", "wal of a big one")
	lap.st.sent()
	w.settle()
	for _, c := range lap.st.sent() {
		if strings.HasPrefix(c.Path, "p/app.db") {
			t.Errorf("it said %s %s", c.Op, c.Path)
		}
	}
	lap.has("p/app.db-wal", "wal of a big one")
	gpu.has("p/app.db-wal", "small wal")
	gpu.has("p/alone-wal", "no database beside it")
	gpu.has("p/app.db", "small db")
	if left, _ := lap.s.Unsent(handNS); !slices.ContainsFunc(left, func(f contract.UnsentFile) bool { return f.Path == "p/app.db" }) {
		t.Errorf("the database is only here, and Stop does not hear of it: %+v", left)
	}
	third := w.device("lap2", contract.DeviceLaptop)
	w.settle()
	third.has("p/app.db", "small db")
	third.has("p/app.db-wal", "small wal") // the two that belong together
	for _, end := range []string{"empty", "gone"} {
		if big += end; end == "gone" {
			lap.remove("p/app.db-wal")
		} else {
			lap.write("p/app.db-wal", "")
		}
		lap.write("p/app.db", big)
		w.settle()
		for _, d := range w.devs {
			d.has("p/app.db", big)
			wal := "(none)"
			if d == lap && end == "empty" {
				wal = "" // a program here can have it open
			}
			d.has("p/app.db-wal", wal)
		}
	}
}

// One change whose conflict nobody can handle waits alone: what else changed goes up.
func TestHandOneConflictHoldsNothingElse(t *testing.T) {
	w, lap, gpu := pair(t)
	w.repo(lap)
	lap.st.refuse = "p/stuck.txt"
	lap.write("p/stuck.txt", "stuck")
	lap.write("p/a.txt", "a")
	lap.write("p/z.txt", "z")
	w.settle()
	gpu.has("p/a.txt", "a")
	gpu.has("p/z.txt", "z")
	if left := lap.s.PendingPaths(handNS); !slices.Contains(left, "p/stuck.txt") {
		t.Errorf("the one that waits is not named: %q", left)
	}
	lap.st.refuse = ""
	lap.write("p/stuck.txt", "stuck 2")
	w.settle()
	gpu.has("p/stuck.txt", "stuck 2")
}

// Stop asks for what is only here: a big file is on the list with its size until the router has heard of it.
func TestHandUnsentForStop(t *testing.T) {
	w, lap, _ := pair(t)
	w.repo(lap)
	lap.write("p/m.pt", weights("one"))
	lap.scan()
	files, _ := lap.s.Unsent(handNS)
	if i := slices.IndexFunc(files, func(f contract.UnsentFile) bool { return f.Path == "p/m.pt" }); i < 0 || files[i].Bytes != int64(len(weights("one"))) {
		t.Errorf("before the look: %+v", files)
	}
	w.settle()
	if files, _ := lap.s.Unsent(handNS); len(files) != 0 {
		t.Errorf("the router heard of it, and still: %+v", files)
	}
}

// A zip from a Mac leaves names with their dots as letters of their own. On a disk that tells them from the usual spelling no big
// file can have such a name, so the file goes through the router, whatever its room is.
func TestHandANameInAnotherSpelling(t *testing.T) {
	w, lap, gpu := pair(t)
	w.repo(lap)
	gpu.write("p/Mu\u0308ller.pt", weights("U"))
	if gpu.read("p/M\u00fcller.pt") != "(none)" {
		t.Skip("this disk takes both spellings for one name")
	}
	gpu.write("p/Mu\u0308nchen/clip.pt", weights("V"))
	w.settle()
	lap.has("p/M\u00fcller.pt", "U")
	lap.has("p/M\u00fcnchen/clip.pt", "V")
	gpu.write("p/Mu\u0308ller.pt", weights("U2"))
	w.settle()
	lap.has("p/M\u00fcller.pt", "U2")
	gpu.noCopies()
}

// Two names that differ only in their case: the big file that is there keeps its name, and the newcomer gets another. And a folder
// with a big file that is renamed in that way is one folder afterwards. The test needs a disk that tells the two apart.
func TestHandNamesThatDifferInCase(t *testing.T) {
	w, lap, gpu := pair(t)
	w.repo(lap)
	lap.write("p/Model.pt", weights("A"))
	lap.write("p/w/x.pt", weights("X"))
	w.settle()
	if gpu.read("p/model.pt") != "(none)" {
		t.Skip("this disk takes both for one name")
	}
	gpu.write("p/model.pt", "small")
	w.settle()
	for _, d := range w.devs {
		d.has("p/Model.pt", "A")
		if n := len(d.files()); n != 4 {
			t.Errorf("%s has %v", d.id, d.files())
		}
	}
	lap.rename("p/w", "p/W")
	w.settle()
	gpu.write("p/W/x.pt", weights("X2"))
	w.settle()
	for _, d := range w.devs {
		d.has("p/W/x.pt", "X2")
		if n := len(d.files()); n != 4 {
			t.Errorf("after the rename %s has %v", d.id, d.files())
		}
	}
}
