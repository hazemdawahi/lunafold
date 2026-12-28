package sync

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A program holds a file for a moment, as a scanner does: the change waits and is done. One that keeps it: the change ends as
// locked, names the file, and nothing changed.
func TestWindowsSpaceDirWaitsForAProgram(t *testing.T) {
	for name, change := range map[string]func(d *SpaceDir, own string) error{
		"move in":  func(d *SpaceDir, own string) error { return d.MoveIn(filepath.Join(own, "new"), "a/x", nil) },
		"move out": func(d *SpaceDir, own string) error { return d.MoveOut("a/x", filepath.Join(own, "out"), nil) },
		"remove":   func(d *SpaceDir, _ string) error { return d.Remove("a/x", nil) },
		"rename":   func(d *SpaceDir, _ string) error { return d.Rename("a/x", "a/y") },
	} {
		t.Run(name, func(t *testing.T) {
			d, own := openTestSpace(t)
			putFile(t, filepath.Join(own, "new"), "new")
			if err := d.MoveIn(putFile(t, filepath.Join(own, "old"), "old"), "a/x", nil); err != nil {
				t.Fatal(err)
			}
			at := filepath.Join(d.Root(), "a", "x")
			f := holdOpen(t, at, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE)
			began := time.Now()
			err := change(d, own)
			var why *contract.Error
			if !errors.As(err, &why) || why.Code != contract.CodeLocked || why.Details["path"] != "a/x" {
				t.Errorf("while a program has the file: %v", err)
			}
			if took := time.Since(began); took > 20*time.Second {
				t.Errorf("it waited %s", took)
			}
			if got := content(t, at); got != "old" {
				t.Errorf("the file has %q", got)
			}
			time.AfterFunc(300*time.Millisecond, func() { f.Close() })
			if err := change(d, own); err != nil {
				t.Errorf("after the program let go: %v", err)
			}
		})
	}
}

// Nothing comes in or goes out through a junction, nor under a name that Windows does not take.
func TestWindowsSpaceDirThroughAJunction(t *testing.T) {
	d, own := openTestSpace(t)
	outside := filepath.Join(own, "outside")
	if err := os.Mkdir(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(outside, "victim"), "keep")
	makeJunction(t, outside, filepath.Join(d.Root(), "way"))
	fresh := putFile(t, filepath.Join(own, "fresh"), "x")
	_, stat := d.Stat("way/victim")
	for what, err := range map[string]error{
		"stat":        stat,
		"move in":     d.MoveIn(fresh, "way/new", nil),
		"move out":    d.MoveOut("way/victim", filepath.Join(own, "stolen"), nil),
		"remove":      d.Remove("way/victim", nil),
		"rename to":   d.Rename("way/victim", "x"),
		"over itself": d.MoveIn(fresh, "way", nil),
	} {
		if err == nil {
			t.Errorf("%s through a junction", what)
		}
	}
	_, missing := d.Missing("way/sub/new")
	for what, err := range map[string]error{"stat": stat, "missing": missing} {
		var e *contract.Error
		if !errors.As(err, &e) || e.Code != contract.CodeParentNotDir || e.Details["blockingPath"] != "way" {
			t.Errorf("%s does not name the junction: %v", what, err)
		}
	}
	for _, p := range []string{"con", "a:b", "ends.", "sub/nul.txt", `a\b`} {
		if err := d.MoveIn(fresh, p, nil); err == nil || !d.Refuses(p) {
			t.Errorf("a file went to %q: %v", p, err)
		}
	}
	if got := content(t, filepath.Join(outside, "victim")); got != "keep" || len(listNames(t, outside)) != 1 {
		t.Errorf("outside changed: %q, %v", got, listNames(t, outside))
	}
	if d.Refuses("runs/step 100.ckpt") {
		t.Error("an ordinary name is refused")
	}
}

// A file that comes from the private folder has the access list of the folder it comes to, as one that a program makes there.
func TestWindowsAMovedFileIsLikeItsNeighbours(t *testing.T) {
	d, own := openTestSpace(t)
	private := filepath.Join(own, "private")
	if err := MakePrivateDir(private); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"over", "new"} {
		if name == "over" {
			putFile(t, filepath.Join(d.Root(), name), "old")
		}
		if err := d.MoveIn(putFile(t, filepath.Join(private, "x"), "x"), name, nil); err != nil {
			t.Fatal(err)
		}
	}
	// A whole folder comes with one rename: what is in it too.
	if err := os.MkdirAll(filepath.Join(private, "dir", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(private, "dir", "sub", "x"), "x")
	if err := d.MoveIn(filepath.Join(private, "dir"), "dir", nil); err != nil {
		t.Fatal(err)
	}
	// list is who may do what with p, and whether the folder gave it (ID). Around it a descriptor differs: a list that was set
	// anew has the flag AI, and one that a file was made with has not and comes with the file's owner.
	list := func(p string) string {
		sd, err := windows.GetNamedSecurityInfo(filepath.Join(d.Root(), p), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatal(err)
		}
		_, dacl, _ := strings.Cut(sd.String(), "D:")
		flags, entries, some := strings.Cut(dacl, "(")
		if !some || strings.Contains(flags, "P") {
			t.Errorf("%s takes no list from its folder: %s", p, sd)
		}
		return "(" + entries
	}
	putFile(t, filepath.Join(d.Root(), "neighbour"), "x")
	want := list("neighbour")
	for _, p := range []string{"over", "new", "dir/sub/x"} {
		if got := list(p); got != want {
			t.Errorf("%s has %s, its neighbour %s", p, got, want)
		}
	}
}

// A look sees a file that a program has for itself alone, with its size and time.
func TestWindowsALookWhileAProgramHasTheFile(t *testing.T) {
	d, _ := openTestSpace(t)
	putFile(t, filepath.Join(d.Root(), ".gitignore"), "data/\n")
	if err := os.Mkdir(filepath.Join(d.Root(), "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	at := putFile(t, filepath.Join(d.Root(), "data", "m.pt"), "bytes")
	holdOpen(t, at, windows.GENERIC_READ|windows.GENERIC_WRITE, 0)
	tree, err := OpenDataTree(DataTreeOptions{Root: d.Root()})
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	found := false
	if err := tree.Walk(context.Background(), func(string) bool { return false }, func(e DataEntry) error {
		if e.Path == "data/m.pt" {
			found = !e.Unknown && e.Stat.Size == 5 && e.Stat.MtimeNs != 0
		}
		return nil
	}); err != nil || !found {
		t.Errorf("found %v, %v", found, err)
	}
	if st, err := d.Stat("data/m.pt"); err != nil || st.Size != 5 {
		t.Errorf("%+v, %v", st, err)
	}
}
