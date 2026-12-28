//go:build !windows

package firstlook

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// projects lists the folder as setup asks for it. The number in setup's line about the folder is the same one.
func (w *world) projects(folder string) (paths []string, out contract.FolderProjects) {
	w.t.Helper()
	w.o.Folder = w.path(folder)
	out, err := Projects(w.t.Context(), w.o)
	if err != nil {
		w.t.Fatal(err)
	}
	for _, p := range out.Projects {
		if p.Path != p.Name && !strings.HasSuffix(p.Path, "/"+p.Name) {
			w.t.Errorf("%s is called %s", p.Path, p.Name)
		}
		paths = append(paths, p.Path)
	}
	if l := w.look(); len(l.Folders) != 1 || l.Folders[0].Projects != len(out.Projects)+out.More && len(out.Projects) > 0 {
		w.t.Errorf("the line about %s says %+v, the list has %d and %d more", folder, l.Folders, len(out.Projects), out.More)
	}
	return paths, out
}

// at gives a folder, and what git has in it, the time of its last change, so many hours before a day that is long over.
func (w *world) at(p string, hours int) {
	w.t.Helper()
	when := time.Unix(1_700_000_000, 0).Add(time.Duration(-hours) * time.Hour)
	for _, name := range []string{"/.git/index", "/.git/logs/HEAD", "/.git", ""} {
		if _, err := os.Lstat(w.path(p) + name); err != nil { // a worktree has a file .git
			continue
		}
		if err := os.Chtimes(w.path(p)+name, when, when); err != nil {
			w.t.Fatal(err)
		}
	}
}

// What goes to the hub is named before it goes: repositories, and plain folders of papers beside them.
func TestProjectsOfAFolder(t *testing.T) {
	w := newWorld(t, "darwin")
	w.make("R ~/dev/old", "RS ~/dev/shop/site", "S ~/dev/notes", "RS ~/dev/ml", "R ~/other", "W ~/dev/shop/fix -> ~/other", "W ~/dev/ml-fix -> ~/dev/ml",
		"F ~/dev/personal/diary.txt", "F ~/dev/taxes-2026/receipts/may/a.pdf", "F ~/dev/clients/readme.txt", "R ~/dev/clients/acme", "F ~/dev/.private/key.txt",
		"L ~/dev/links/other -> ~/other", "F ~/dev/todo.txt", "D ~/dev/empty/in/it", "F ~/dev/junk/.DS_Store", "F ~/dev/packages/node_modules/x/index.js")
	for i, p := range []string{"old", "shop/fix", "personal", "taxes-2026", "clients", "clients/acme", ".private", "links"} {
		w.at("~/dev/"+p, i)
	}
	// The last used comes first: by its sessions, else by its own time.
	want := []string{"ml", "notes", "shop/site", "old", "shop/fix", "personal", "taxes-2026", "clients", "clients/acme", ".private", "links"}
	got, out := w.projects("~/dev")
	if !slices.Equal(got, want) || out.More != 0 || !out.Complete {
		t.Errorf("projects %q, %d more, complete %v, want %q", got, out.More, out.Complete, want)
	}
	if got, _ := w.projects("~/dev/empty"); got != nil {
		t.Errorf("an empty folder: %q", got)
	}
	// What can stay here is only the whole of it, and that is no choice.
	w.make("F ~/dev/ml/data/a.csv", "RS ~/dev/ml/tools/x")
	if got, out := w.projects("~/dev/ml"); got != nil || out.Projects == nil || !out.Complete {
		t.Errorf("a repository: %+v", out)
	}
}

func TestMoreProjectsThanTheListTakes(t *testing.T) {
	w := newWorld(t, "darwin")
	for i := range contract.SetupKeepListMax {
		w.make(fmt.Sprintf("R ~/dev/many/p%02d", i))
	}
	w.make("F ~/dev/a/1", "F ~/dev/b/1", "F ~/dev/c/1")
	for i, p := range []string{"a", "b", "c"} {
		w.at("~/dev/"+p, i)
	}
	got, out := w.projects("~/dev")
	if len(got) != contract.SetupKeepListMax || slices.Contains(got, "a") || out.More != 3 || !out.Complete {
		t.Errorf("%q and %d more, complete %v", got, out.More, out.Complete)
	}
}

// What goes up and has no line that can be picked is a number at least, or a name that the line of the folder does not count.
func TestProjectsThatAreHardToSee(t *testing.T) {
	w := newWorld(t, "darwin")
	w.make("R ~/dev/app", "R ~/dev/.old/x", "R ~/dev/.old/deep/.er/z", "F ~/dev/stores/apart.git/HEAD", "F ~/dev/apart/.git", "F ~/dev/bare.git/config")
	w.file(w.path("~/dev/apart/.git"), "gitdir: ../stores/apart.git\n")
	w.o.Folder = w.path("~/dev")
	out, err := Projects(t.Context(), w.o)
	var got []string
	for _, p := range out.Projects {
		got = append(got, p.Path)
	}
	slices.Sort(got)
	if want := []string{".old/x", "app", "bare.git", "stores"}; err != nil || !slices.Equal(got, want) || out.More != 1 || !out.Complete {
		t.Errorf("%q and %d more, complete %v, %v; want %q and 1 more", got, out.More, out.Complete, err, want)
	}
}

// A look whose time is over names what it has seen, and says that there can be more.
func TestProjectsWhenTheTimeIsOver(t *testing.T) {
	w := newWorld(t, "darwin")
	w.make("F ~/dev/personal/diary.txt")
	w.o.Folder = w.path("~/dev")
	over, stop := context.WithCancel(t.Context())
	stop()
	f := newFinder(w.o)
	f.walk(over, []string{w.o.Folder})
	if out := f.listed(over, w.o.Folder); out.Complete {
		t.Errorf("%+v is said to be all", out)
	}
}
