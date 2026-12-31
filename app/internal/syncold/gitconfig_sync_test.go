package sync

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A repository's config between a PC and the others (D-859, D-868), on a disk that follows the rules of a PC's.

// lf is the line that a PC adds.
const lf = "\tautocrlf = input\n"

// withLF is config with that line right behind its first line, [core].
func withLF(config string) string { return strings.Replace(config, "\n", "\n"+lf, 1) }

// ownKeys are git's three keys of one disk in config, each as "name=value".
func ownKeys(config string) []string {
	own, _ := gitOwnOf([]byte(config))
	return []string{"filemode=" + own.FileMode, "symlinks=" + own.Symlinks, "ignorecase=" + own.IgnoreCase}
}

// canLink: this user may make symlinks, which not every one on a PC may.
func canLink(t *testing.T) bool { return os.Symlink("x", filepath.Join(t.TempDir(), "link")) == nil }

func TestWindowsDiskKeepsItsOwnGitKeys(t *testing.T) {
	c := newCluster(t)
	mac := c.device("Mac", contract.DeviceLaptop, withFiles(map[string]string{"web/.git/config": onMac}))
	mac.flush()
	pc := c.device("PC", contract.DeviceLaptop, onWindowsDisk())
	want := []string{"filemode=false", "symlinks=" + strconv.FormatBool(canLink(t)), "ignorecase=true"}
	here, _ := pc.read("web/.git/config")
	if got := ownKeys(here); !slices.Equal(got, want) || !strings.Contains(here, lf) {
		t.Fatalf("the PC's config: %q", here)
	}
	if got := c.remoteContent("web/.git/config"); got != withLF(onMac) {
		t.Fatalf("the hub has %q", got)
	}
	if up := c.mustEntry("web/.git/config"); up.Size != int64(len(withLF(onMac))) || up.Size != up.Chunks[0].Size {
		t.Fatalf("size %d, chunk %d", up.Size, up.Chunks[0].Size)
	}

	// The owner adds a remote on the PC, before and after a new start: the stored three stay.
	remote := "[remote \"origin\"]\n\turl = https://git.invalid/x.git\n"
	pc.write("web/.git/config", here+remote)
	pc.flush()
	pc.restart()
	pc.write("web/.git/config", here+remote+"[user]\n\tname = Ada\n")
	pc.flush()
	if got := c.remoteContent("web/.git/config"); got != withLF(onMac)+remote+"[user]\n\tname = Ada\n" {
		t.Fatalf("after an edit on the PC the hub has %q", got)
	}

	// Another device changes one of the three for itself. The PC keeps its own and sends the new one back.
	other := strings.Replace(withLF(onMac), "filemode = true", "filemode = false", 1)
	mac.apply()
	mac.write("web/.git/config", other)
	mac.flush()
	pc.apply()
	here, _ = pc.read("web/.git/config")
	if got := ownKeys(here); !slices.Equal(got, want) {
		t.Fatalf("the PC's config: %q", here)
	}
	n := len(pc.st.requests())
	pc.rescan()
	pc.restart()
	pc.setMtime("web/.git/config", time.Now().Add(-time.Hour))
	pc.rescan()
	if got := pc.st.requests()[n:]; len(got) != 0 {
		t.Fatalf("commits for what did not change: %+v", got)
	}
	pc.write("web/.git/config", here+remote)
	pc.flush()
	if got := c.remoteContent("web/.git/config"); got != other+remote {
		t.Fatalf("the hub has %q", got)
	}
	if pc.exists("web/.git/lunafold-conflicts") {
		t.Fatal("a version was put aside")
	}
}

// A repository that began on the PC is stored without the three, and one with a line of its own for line ends keeps it.
func TestWindowsDiskSendsNoGitKeysOfItsOwn(t *testing.T) {
	c := newCluster(t)
	crlf := "[core]\n\tautocrlf = true\n\tfilemode = false\n"
	pc := c.device("PC", contract.DeviceLaptop, onWindowsDisk(), withFiles(map[string]string{"new/.git/config": onPC, "old/.git/config": crlf,
		"odd/.git/config": "[core\n\tfilemode = false\n", "new/.git/refs/heads/config": "3f786850e387550fdab836ed7e6dc881de23001b\n",
		"new/.git/objects/3f/786850e387550fdab836ed7e6dc881de23001b": "its commit"}))
	pc.flush()
	want := withLF("[core]\n\trepositoryformatversion = 0\n\tbare = false\n\tlogallrefupdates = true\n")
	if got := c.remoteContent("new/.git/config"); got != want {
		t.Fatalf("the hub has %q", got)
	}
	pc.mustRead("new/.git/config", withLF(onPC))
	if got := c.remoteContent("old/.git/config"); got != "[core]\n\tautocrlf = true\n" {
		t.Fatalf("the hub has %q", got)
	}
	pc.mustRead("old/.git/config", crlf)
	for _, p := range []string{"odd/.git/config", "new/.git/refs/heads/config"} { // these say nothing that a PC may touch
		here, _ := pc.read(p)
		if got := c.remoteContent(p); got != here {
			t.Fatalf("%s: %q here, %q in the hub", p, here, got)
		}
	}
	mac := c.device("Mac", contract.DeviceLaptop)
	mac.mustRead("new/.git/config", want)
}

// The folder is linked on a PC that has the same repository already. Where more than its own keys differ, its config stays
// and goes up, as from any other device, with the three that the hub has.
func TestWindowsDiskMeetsAStoredGitConfig(t *testing.T) {
	stored := onMac + "[remote \"origin\"]\n\turl = https://git.invalid/x.git\n"
	links := canLink(t)
	pcs := string(withGitOwn([]byte(stored), gitOwnOnWindows(links)))
	ada := "[user]\n\tname = Ada\n"
	for _, tc := range []struct{ name, here, after, hub string }{
		{"the same", pcs, string(withGitOwn([]byte(withLF(stored)), gitOwnOnWindows(links))), withLF(stored)},
		{"the same with the line", string(withGitOwn([]byte(withLF(stored)), gitOwnOnWindows(links))), string(withGitOwn([]byte(withLF(stored)), gitOwnOnWindows(links))), withLF(stored)},
		{"another one", onPC + ada, withLF(onPC) + ada, string(withGitOwn([]byte(withLF(onPC)+ada), gitOwn{FileMode: "true", IgnoreCase: "true"}))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCluster(t)
			c.device("Mac", contract.DeviceLaptop, withFiles(map[string]string{"web/.git/config": stored})).flush()
			pc := c.device("PC", contract.DeviceLaptop, onWindowsDisk(), withFiles(map[string]string{"web/.git/config": tc.here}))
			pc.flush()
			pc.flush()
			if got := c.remoteContent("web/.git/config"); got != tc.hub {
				t.Fatalf("the hub has %q", got)
			}
			if here, _ := pc.read("web/.git/config"); here != tc.after {
				t.Fatalf("the PC has %q", here)
			}
			if pc.exists("web/.git/lunafold-conflicts") {
				t.Fatal("a version was put aside")
			}
		})
	}
}

// The three that the hub has stay when the PC gives the repository's folder another name, and when it is set up again and
// knows nothing any more while git wrote into its config.
func TestWindowsDiskFindsTheStoredGitKeysAgain(t *testing.T) {
	owners := strings.Replace(onMac, "filemode = true", "filemode = false", 1) // his own choice there
	branch := "[branch \"next\"]\n\tremote = origin\n\tmerge = refs/heads/next\n"
	for _, tc := range []struct {
		name, at, more string
		does           func(pc *device)
	}{
		{"another name", "site", "", func(pc *device) {
			if err := renameDir(pc.abs("web"), pc.abs("site")); err != nil {
				t.Fatal(err)
			}
			pc.rescan()
		}},
		{"set up again", "web", branch, func(pc *device) {
			pc.stop()
			if err := errors.Join(os.RemoveAll(pc.stateDir), os.MkdirAll(pc.stateDir, 0o700)); err != nil {
				t.Fatal(err)
			}
			here, _ := pc.read("web/.git/config")
			pc.write("web/.git/config", here+branch)
			pc.start()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCluster(t)
			c.gitAuth = "dev_pc"
			mac := c.device("Mac", contract.DeviceLaptop, withFiles(map[string]string{"web/.git/config": owners, "web/a.txt": "a"}))
			mac.flush()
			pc := c.device("PC", contract.DeviceLaptop, onWindowsDisk())
			pc.flush()
			tc.does(pc)
			pc.flush()
			pc.flush()
			mac.apply()
			mac.mustRead(tc.at+"/.git/config", withLF(owners)+tc.more)
			if here, _ := pc.read(tc.at + "/.git/config"); !strings.Contains(here, "symlinks") || !strings.HasSuffix(here, tc.more) {
				t.Fatalf("the PC has %q", here)
			}
			// They stand in its record from now on.
			pc.restart()
			here, _ := pc.read(tc.at + "/.git/config")
			pc.write(tc.at+"/.git/config", here+"[user]\n\tname = Ada\n")
			pc.flush()
			if got := c.remoteContent(tc.at + "/.git/config"); got != withLF(owners)+tc.more+"[user]\n\tname = Ada\n" {
				t.Fatalf("the hub has %q", got)
			}
		})
	}
}

// While git holds the config's lock, the PC writes nothing into it, and it goes up as it is.
func TestWindowsDiskLeavesALockedGitConfig(t *testing.T) {
	c := newCluster(t)
	pc := c.device("PC", contract.DeviceLaptop, onWindowsDisk(), withFiles(map[string]string{"web/.git/config": onPC, "web/.git/config.lock": ""}))
	pc.flush()
	pc.mustRead("web/.git/config", onPC)
	if got := c.remoteContent("web/.git/config"); strings.Contains(got, "autocrlf") || strings.Contains(got, "filemode") {
		t.Fatalf("the hub has %q", got)
	}
	pc.remove("web/.git/config.lock")
	pc.write("web/.git/config", onPC+"[user]\n\tname = Ada\n") // git's write
	pc.flush()
	pc.mustRead("web/.git/config", withLF(onPC)+"[user]\n\tname = Ada\n")
	if pc.exists("web/.git/config.lock") {
		t.Fatal("the lock stays")
	}
}

// Git for Windows' own settings (core.autocrlf=true) write CRLF. With the line of a PC the stored repository is clean on
// another system, and its executable bits and links are there.
func TestWindowsDiskSendsACleanRepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir, cmd.Env = dir, append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=Ada", "GIT_AUTHOR_EMAIL=ada@example.invalid",
			"GIT_COMMITTER_NAME=Ada", "GIT_COMMITTER_EMAIL=ada@example.invalid")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	from := t.TempDir()
	git(from, "init", "-q")
	for name, text := range map[string]string{"run.sh": "#!/bin/sh\necho hi\n", "a.txt": "one\ntwo\n", "CLAUDE.md": "AGENTS.md"} {
		if err := os.WriteFile(filepath.Join(from, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	link := strings.TrimSpace(git(from, "hash-object", "-w", "--no-filters", "CLAUDE.md"))
	git(from, "add", ".")
	git(from, "update-index", "--chmod=+x", "run.sh")
	git(from, "update-index", "--cacheinfo", "120000,"+link+",CLAUDE.md")
	git(from, "commit", "-qm", "first")

	c := newCluster(t)
	pc := c.device("PC", contract.DeviceLaptop, onWindowsDisk())
	pcSettings := []string{"-c", "core.autocrlf=true", "-c", "core.symlinks=false", "-c", "core.filemode=false"}
	git(pc.root, append(pcSettings, "clone", "-q", from, "web")...)
	git(pc.abs("web"), "config", "core.filemode", "false")
	git(pc.abs("web"), "config", "core.symlinks", "false")
	if here, _ := pc.read("web/run.sh"); !strings.Contains(here, "\r\n") {
		t.Fatalf("the clone has %q", here)
	}
	pc.flush()
	pc.flush()
	if out := git(pc.abs("web"), "-c", "core.autocrlf=true", "status", "--porcelain"); out != "" {
		t.Fatalf("on the PC: %q", out)
	}
	mac := c.device("Mac", contract.DeviceLaptop)
	there := []string{"status", "--porcelain"}
	if runtime.GOOS == "windows" { // no disk here has an executable bit; windows.yml opens such a repository on Linux too
		there = append([]string{"-c", "core.filemode=false"}, there...)
	}
	if out := git(mac.abs("web"), there...); out != "" {
		t.Fatalf("on the other system: %q", out)
	}
	if e := c.mustEntry("web/run.sh"); !e.Exec || c.remoteLink("web/CLAUDE.md") != "AGENTS.md" {
		t.Fatalf("the executable bit or the link is lost: %+v", e)
	}
}

// brokenWatch is a watch that ended by itself.
type brokenWatch struct{ closed int }

func (w *brokenWatch) Close() error { w.closed++; return nil }
func (w *brokenWatch) ended() bool  { return true }

func TestAWatchThatEndedStartsAgain(t *testing.T) {
	c := newCluster(t)
	r := newRetryRigIn(t, c, "PC", contract.DeviceLaptop, onWindowsDisk(), withWatcher(20*time.Millisecond))
	w := &brokenWatch{}
	if err := r.e.call(t.Context(), func(context.Context) error {
		r.e.watch.Close()
		r.e.watch = w
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	r.d.write("meanwhile.txt", "x") // nobody tells of it
	r.e.signal()
	r.until("the full scan", 100*time.Millisecond, 10*time.Second, func() bool { _, ok := c.entry("meanwhile.txt"); return ok })
	r.d.write("after.txt", "x")
	eventually(t, 30*time.Second, "the new watch", func() bool { // the system tells of a change when it likes
		r.advance(100*time.Millisecond, 100*time.Millisecond)
		return r.committed("after.txt")
	})
	if w.closed != 1 {
		t.Fatalf("closed %d times", w.closed)
	}
}

// A line with ! in .lunafoldignore brings back what is in a folder that the watcher leaves out.
func TestWindowsWatchHearsWhatARuleBringsBack(t *testing.T) {
	c := newCluster(t)
	pc := c.device("PC", contract.DeviceLaptop, onWindowsDisk(), withFiles(map[string]string{".lunafoldignore": "dist\n!node_modules\n", "a.txt": "a"}))
	pc.flush()
	e := pc.s.engine(testNS)
	if !e.takesIn.Load() {
		t.Fatal("the watcher still leaves folders out")
	}
	if runtime.GOOS == "windows" {
		return // no disk here is another system's
	}
	mac := c.device("Mac", contract.DeviceLaptop)
	mac.flush()
	if mac.s.engine(testNS).takesIn.Load() {
		t.Fatal("another system watches ignored folders now")
	}
}

func TestScriptsWithCRLF(t *testing.T) {
	c := newCluster(t)
	d := c.device("Mac", contract.DeviceLaptop, withFiles(map[string]string{"web/run.sh": "#!/bin/sh\r\necho hi\r\n", "web/ok.sh": "#!/bin/sh\necho hi\r\n",
		"web/notes.txt": "#!/bin/sh\r\n", "web/lib.sh": "echo hi\r\n", "web/.git/hooks.sh": "#!/bin/sh\r\n", "web/empty.sh": ""}))
	d.flush()
	if got := d.s.ScriptsWithCRLF(t.Context(), testNS); !slices.Equal(got, []string{"web/run.sh"}) {
		t.Fatalf("%q", got)
	}
	if got := d.s.ScriptsWithCRLF(t.Context(), "spc_other"); got != nil {
		t.Fatalf("%q", got)
	}
}
