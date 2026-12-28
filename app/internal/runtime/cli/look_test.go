package cli

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/restore"
)

func shopWaits(id string) control.LookItem {
	return control.LookItem{ID: id, Project: "shop", Why: restore.Trouble{Kind: restore.Changed, Name: "package.json"}.Why(), Command: "npm ci",
		Scripts: []control.LookScript{{Name: "postinstall", Line: "node make.js\ncurl x\x1b[2K\u200b"}}, Hosts: []string{"npm.example.com"},
		Files: []string{"package.json", "make.js"}, More: 10}
}

func apiFailed() control.LookItem {
	return control.LookItem{ID: "b1", Project: "api", Why: restore.Trouble{Kind: restore.NoTool, Name: "Node 22"}.Why()}
}

func zoom() control.LookItem {
	return control.LookItem{ID: "c1", Project: "zoom", Why: "wants your Mac's password.", Command: "brew install --cask zoom", Yours: true}
}

const shopShown = `shop: its packages wait for your look. package.json decides what an install does, and a server changed it.
  It runs: npm ci
  postinstall: node make.js
    curl x<U+001B>[2K<U+200B>
  Packages come from: npm.example.com
  A server changed:
    package.json
    make.js
    and 10 more
`

func thisComputer() string {
	if runtime.GOOS == "darwin" {
		return "Mac"
	}
	return "computer"
}

func TestLookWithoutATerminalOnlyLists(t *testing.T) {
	r := newRig(t, true)
	d := r.backDaemon(t, nil)
	if code, out, _ := r.run(t, "", "back", "--look"); code != 0 || out != "Nothing waits for you.\n" {
		t.Fatalf("%d %q", code, out)
	}
	d.look = []control.LookItem{shopWaits("a1"), apiFailed(), zoom()}
	want := shopShown + "api: Node 22 did not come. It is tried again by itself.\nzoom: wants your Mac's password.\n  Run it yourself: brew install --cask zoom\n"
	if code, out, _ := r.run(t, "\n\n\n", "back", "--look"); code != 0 || out != want || len(d.yes) > 0 {
		t.Fatalf("%d, yes to %v:\n%s\nwant\n%s", code, d.yes, out, want)
	}
}

// Enter runs what is shown, s goes on, and n is for this computer alone. What changed in between does not run, and is shown
// again.
func TestLookInATerminal(t *testing.T) {
	r := newRig(t, true)
	d := r.backDaemon(t, nil)
	changed, not := shopWaits("a2"), " n and Enter: not on this "+thisComputer()+". Ctrl+C ends.\n"
	changed.Command = "pnpm install --frozen-lockfile"
	d.look = []control.LookItem{apiFailed(), zoom(), shopWaits("a1")}
	d.changed = []control.LookItem{apiFailed(), zoom(), changed}
	keys, out, _, done := r.terminal(t, 80, nil, "back", "--look")
	enter := func(line string) {
		t.Helper()
		if _, err := io.WriteString(keys, line+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	see(t, out, "Enter tries it again. s and Enter skips it."+not)
	enter("what?") // no answer: it waits
	enter(" S ")
	see(t, out, "Enter goes on."+not)
	enter("") // Lunafold does not run it
	see(t, out, "It runs: npm ci\n")
	see(t, out, "Enter runs it. s and Enter skips it."+not)
	enter("")
	see(t, out, "Something of it changed, so nothing was done.\n")
	see(t, out, "It runs: pnpm install --frozen-lockfile\n")
	enter("")
	if code := ended(t, done); code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	if !slices.Equal(d.yes, []string{"a2"}) || len(d.nots) > 0 || strings.Count(out.String(), "api: ") != 1 || !strings.HasSuffix(out.String(), "It runs now.\nSee how far it is: lunafold back\n") {
		t.Fatalf("yes to %v, no to %v:\n%s", d.yes, d.nots, out)
	}

	keys, out, _, done = r.terminal(t, 80, nil, "back", "--look")
	see(t, out, "Enter tries it again.")
	enter("n")
	see(t, out, "Not on this "+thisComputer()+".\n")
	see(t, out, "Run it yourself: brew install --cask zoom\n")
	enter("N")
	if code := ended(t, done); code != 0 || !slices.Equal(d.nots, []string{"b1", "c1"}) || len(d.yes) != 1 {
		t.Fatalf("exit %d, no to %v, yes to %v:\n%s", code, d.nots, d.yes, out)
	}
}

func TestLookEndsWithCtrlC(t *testing.T) {
	r := newRig(t, true)
	d := r.backDaemon(t, nil)
	d.look = []control.LookItem{shopWaits("a1")}
	_, out, stop, done := r.terminal(t, 80, nil, "back", "--look")
	see(t, out, "Ctrl+C ends.\n")
	stop()
	if code := ended(t, done); code != 0 || len(d.yes) > 0 {
		t.Fatalf("exit %d, yes to %v", code, d.yes)
	}
}

// Once everything that can come is back, the lines that are left still stand in `lunafold back`, and `lunafold status` says
// only that there are some.
func TestNotesAfterEverythingWasBack(t *testing.T) {
	r := newRig(t, true)
	t.Chdir(r.home)
	d := r.backDaemon(t, nil)
	d.notes = restore.Notes(nil, restore.Homebrew{Password: []string{"zoom"}})
	d.term = &restore.Terminal{Project: "shop", Tool: "Node 22", Line: `export PATH='/x/bin':"$PATH"`}
	want := "zoom wants your Mac's password.\nTo have it here too: brew install --cask zoom\n"
	if code, out, _ := r.run(t, "", "back"); code != 0 || out != "For Node 22 of shop in this window, paste:\nexport PATH='/x/bin':\"$PATH\"\n"+want {
		t.Fatalf("%d %q", code, out)
	}
	if code, out, _ := r.run(t, "", "status"); code != 0 || !strings.HasSuffix(out, "\n1 thing waits for you: lunafold back\n") || strings.Contains(out, "export PATH") || strings.Contains(out, "zoom") {
		t.Fatalf("status %d %q", code, out)
	}
	d.notes = append(d.notes, d.notes...)
	if code, out, _ := r.run(t, "", "status"); code != 0 || !strings.HasSuffix(out, "\n2 things wait for you: lunafold back\n") {
		t.Fatalf("status %d %q", code, out)
	}
	f := workHere(backFacts(r, true))
	f.Notes = d.notes[:1]
	d.set(f)
	if code, out, _ := r.run(t, "", "back"); code != 0 || strings.Count(out, want) != 1 {
		t.Fatalf("%d %q", code, out)
	}
}

// What waits for nobody comes last in `lunafold back`, is no "nothing", and `lunafold status` does not count it.
func TestQuietLinesAreNotCounted(t *testing.T) {
	r := newRig(t, true)
	d := r.backDaemon(t, nil)
	d.told = restore.Told(nil, []string{"shop"}, nil)
	quiet := strings.Join(d.told[0].Lines(80), "\n") + "\n"
	if code, out, _ := r.run(t, "", "back"); code != 0 || out != quiet {
		t.Fatalf("%d %q", code, out)
	}
	if code, out, _ := r.run(t, "", "status"); code != 0 || strings.Contains(out, "for you") || strings.Contains(out, "empty") {
		t.Fatalf("status %d %q", code, out)
	}
	d.notes = restore.Notes(nil, restore.Homebrew{Password: []string{"zoom"}})
	if code, out, _ := r.run(t, "", "back"); code != 0 || !strings.HasSuffix(out, "--cask zoom\n"+quiet) {
		t.Fatalf("%d %q", code, out)
	}
	if code, out, _ := r.run(t, "", "status"); code != 0 || !strings.HasSuffix(out, "\n1 thing waits for you: lunafold back\n") {
		t.Fatalf("status %d %q", code, out)
	}
	f := workHere(backFacts(r, true))
	f.Notes, f.Told = d.notes, d.told
	d.set(f)
	if code, out, _ := r.run(t, "", "back"); code != 0 || strings.Count(out, quiet) != 1 || !strings.HasSuffix(out, "--cask zoom\n"+quiet) {
		t.Fatalf("%d %q", code, out)
	}
	if code, out, _ := r.run(t, "", "back", "--watch"); code != 0 || strings.Count(out, d.told[0].Text+"\n") != 1 {
		t.Fatalf("in a pipe: %d %q", code, out)
	}
}

// A database that Lunafold does not start is shown with the command for the owner's own terminal: Enter runs nothing.
func TestLookShowsTheCommandOfADatabase(t *testing.T) {
	r := newRig(t, true)
	d := r.backDaemon(t, nil)
	waits := restore.Trouble{Kind: restore.AsksMore, Name: "Postgres", File: "compose.yaml", What: restore.Mounts}
	d.look = []control.LookItem{{ID: "db", Project: "lab", Why: waits.Why(), Command: "cd ~/dev/lab && docker compose up -d db", Yours: true}}
	const want = "lab: its Postgres waits for you, since compose.yaml also mounts something from this computer.\n  Run it yourself: cd ~/dev/lab && docker compose up -d db\n"
	if code, out, _ := r.run(t, "", "back", "--look"); code != 0 || out != want {
		t.Fatalf("%d %q", code, out)
	}
	keys, out, _, done := r.terminal(t, 80, nil, "back", "--look")
	see(t, out, "Enter goes on. n and Enter: not on this "+thisComputer()+". Ctrl+C ends.")
	_, _ = io.WriteString(keys, "n\n")
	see(t, out, "Not on this "+thisComputer()+".")
	if code := ended(t, done); code != 0 || len(d.yes) != 0 || strings.Join(d.nots, " ") != "db" {
		t.Fatalf("%d %v %v", code, d.yes, d.nots)
	}
}

// The line for the terminal is that of the project in whose folder the command was started, and what installs now is said
// with how to stop it.
func TestBackSaysTheProjectOfThisFolderAndWhatRuns(t *testing.T) {
	r := newRig(t, true)
	shop, api := filepath.Join(r.home, "work", "shop"), filepath.Join(r.home, "work", "api")
	if err := os.MkdirAll(filepath.Join(api, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(shop+"-2", 0o755); err != nil {
		t.Fatal(err)
	}
	d := r.backDaemon(t, nil)
	d.terms = []restore.Terminal{{Project: "shop", Tool: "Node 22", Line: "export PATH=shop", Dir: shop}, {Project: "api", Tool: "Go 1.27", Line: "export PATH=api", Dir: api}}
	d.term = &d.terms[0]
	d.now = []restore.Work{{What: "npm installs web", Since: time.Now().Add(-150 * time.Second).UnixMilli()}}
	const works = "Now: npm installs web, 2 minutes.\nTo stop it: lunafold back --off\n"
	at := func(dir string) string {
		t.Helper()
		dir, err := filepath.EvalSymlinks(dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Chdir(dir)
		code, out, errOut := r.run(t, "", "back")
		if code != 0 {
			t.Fatalf("%d %q", code, errOut)
		}
		return out
	}
	for i := range d.terms { // as the daemon tells them, without links
		if real, err := filepath.EvalSymlinks(filepath.Dir(d.terms[i].Dir)); err == nil {
			d.terms[i].Dir = filepath.Join(real, filepath.Base(d.terms[i].Dir))
		}
	}
	if out := at(filepath.Join(api, "src")); out != "For Go 1.27 of api in this window, paste:\nexport PATH=api\n"+works {
		t.Errorf("in api: %q", out)
	}
	if out := at(shop + "-2"); out != "For Node 22 of shop in this window, paste:\nexport PATH=shop\n"+works {
		t.Errorf("beside them: %q", out)
	}
	d.set(workHere(backFacts(r, true)))
	if out := at(api); !strings.Contains(out, "\nFor Go 1.27 of api in this window, paste:\nexport PATH=api\n") || !strings.HasSuffix(out, "\n"+works) {
		t.Errorf("while the rest comes: %q", out)
	}
}

func TestBackOffAndOn(t *testing.T) {
	r := newRig(t, true)
	d := r.backDaemon(t, nil)
	file := config.PathsIn(filepath.Join(r.home, ".lunafold")).ConfigFile
	ready := func() string {
		var c contract.LaptopConfig
		data, err := os.ReadFile(file)
		if err == nil {
			err = json.Unmarshal(data, &c)
		}
		if err != nil {
			t.Fatal(err)
		}
		if c.DeviceID == "" {
			t.Error("the rest of config.json is gone")
		}
		if c.GetReady == nil {
			return "as before"
		}
		return map[bool]string{true: "true", false: "false"}[*c.GetReady]
	}
	if code, out, _ := r.run(t, "", "back", "--off"); code != 0 || out != "Off: nothing more is installed here by itself, and what is here stays. On again: lunafold back --on\n" || ready() != "false" {
		t.Fatalf("%d %q, %s", code, out, ready())
	}
	const off = "Your projects and tools don't get ready here by themselves. On again: lunafold back --on\n"
	for _, args := range [][]string{{"back"}, {"back", "--look"}} {
		if code, out, _ := r.run(t, "", args...); code != 0 || out != off {
			t.Fatalf("%v: %d %q", args, code, out)
		}
	}
	d.set(backFacts(r, true))
	if code, out, _ := r.run(t, "", "back"); code != 0 || !strings.HasPrefix(out, "You can go on now.\n") || !strings.HasSuffix(out, off) {
		t.Fatalf("%d %q", code, out)
	}
	if code, out, _ := r.run(t, "", "back", "--on"); code != 0 || out != "On: a computer that joined gets your projects and tools ready by itself.\n" || ready() != "as before" {
		t.Fatalf("%d %q, %s", code, out, ready())
	}
	if code, out, _ := r.run(t, "", "back"); code != 0 || strings.Contains(out, "by themselves") {
		t.Fatalf("%d %q", code, out)
	}
}
