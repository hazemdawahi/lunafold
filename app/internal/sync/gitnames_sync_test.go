package sync

import (
	"bytes"
	"compress/zlib"
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	gosync "sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Files that git tracks although their names are on the never-synced list (state.md §12.4), with the real git on each device.

const (
	npmrc    = ".npmrc"
	keystore = "android/app/debug.keystore"
)

// newListedRepo is a repository with both files, on two computers and a server.
func newListedRepo(t *testing.T, authority string) (r *repo, mac, laptop, server *device) {
	t.Helper()
	r = newRepo(t, authority, "Mac", "Laptop")
	r.devs = append(r.devs, r.c.device("Server", contract.DeviceMachine))
	mac, laptop, server = r.devs[0], r.devs[1], r.devs[2]
	mac.commitListed("one", npmrc, keystore)
	r.settle()
	return r, mac, laptop, server
}

// commitListed commits the files with the text what in each.
func (d *device) commitListed(what string, files ...string) string {
	d.t.Helper()
	for _, p := range files {
		d.write(p, listedText(what, p))
		d.git("add", "-f", p)
	}
	d.git("commit", "-q", "--allow-empty", "-m", what)
	return d.git("rev-parse", "HEAD")
}

func listedText(what, p string) string { return "//registry/" + what + "\n" + p + "\n" }

// listedClean fails unless git has nothing to say on every device, and each of files has the text what there. The files are not at the router.
func (r *repo) listedClean(when, what string, files ...string) {
	r.t.Helper()
	for _, d := range r.devs {
		if out := d.git("status", "--porcelain"); out != "" {
			r.t.Errorf("%s, %s: git status says\n%s", when, d.name, out)
		}
		for _, p := range files {
			if got, _ := d.read(p); got != listedText(what, p) {
				r.t.Errorf("%s, %s: %s has %q, want %q", when, d.name, p, got, listedText(what, p))
			}
		}
	}
	for _, p := range []string{npmrc, keystore} {
		r.c.noEntry(p)
	}
}

// leftToGit are the files that d names with the rule only_git.
func (d *device) leftToGit() (out []string) {
	for _, w := range d.warnings(contract.WarnUnsafePath) {
		if w.Details["rule"] == ruleOnlyGit {
			out = append(out, w.Details["path"].(string))
		}
	}
	slices.Sort(out)
	return out
}

// What git does with such a file on one device is there on all of them: a commit, another text, a branch, a stash, a delete.
func TestGitBringsListedFiles(t *testing.T) {
	r, mac, laptop, server := newListedRepo(t, "Mac")
	r.listedClean("a first commit", "one", npmrc, keystore)

	server.commitListed("two", npmrc)
	r.settle()
	r.listedClean("a server's commit", "two", npmrc)
	r.listedClean("a server's commit", "one", keystore)

	for _, d := range r.devs { // nobody takes out what he never had
		d.write("work-"+d.name, "x")
		d.git("add", "-A")
		d.git("commit", "-q", "-a", "-m", "work of "+d.name)
		r.settle()
		if files := d.git("ls-tree", "-r", "--name-only", "HEAD"); !strings.Contains(files, npmrc) || !strings.Contains(files, keystore) {
			t.Fatalf("the commit of %s took them out:\n%s", d.name, files)
		}
	}

	laptop.git("checkout", "-q", "-b", "side")
	laptop.commitListed("side", npmrc, keystore)
	r.settle()
	r.listedClean("another branch", "side", npmrc, keystore)
	mac.git("gc", "-q") // both texts are in a pack now, one written against the other
	mac.git("checkout", "-q", "main")
	r.settle()
	r.listedClean("the first branch again", "two", npmrc)
	server.git("checkout", "-q", "side")
	r.settle()
	r.listedClean("and back", "side", npmrc, keystore)

	mac.write(npmrc, "not committed\n")
	mac.git("stash", "-q")
	r.settle()
	r.listedClean("a stash", "side", npmrc)
	mac.git("stash", "pop", "-q")
	r.settle()
	mac.mustRead(npmrc, "not committed\n")
	laptop.mustRead(npmrc, listedText("side", npmrc))
	mac.git("checkout", "-q", npmrc)
	r.settle()

	mac.write("deploy.key", "run\n")
	mac.git("add", "deploy.key")
	mac.git("update-index", "--chmod=+x", "deploy.key")
	mac.git("commit", "-q", "-m", "one that runs")
	mac.git("checkout", "-q", "--force", "HEAD")
	if runtime.GOOS != "windows" {
		mac.git("rm", "-q", "--cached", "deploy.key") // git makes the bit with the file
		mac.git("reset", "-q", "--hard")
	}
	r.settle()
	if st, err := os.Stat(laptop.abs("deploy.key")); err != nil || runtime.GOOS != "windows" && st.Mode()&0o100 == 0 {
		t.Errorf("the bit that lets a file run: %v, %v", st, err)
	}

	laptop.git("rm", "-q", "-r", "android", npmrc)
	laptop.git("commit", "-q", "-m", "no keys any more")
	r.settle()
	r.listedClean("a delete", "")
	for _, d := range r.devs {
		for _, p := range []string{npmrc, "android"} {
			if d.exists(p) {
				t.Errorf("%s still has %s", d.name, p)
			}
		}
		for _, code := range []contract.WarningCode{contract.WarnUnsafePath, contract.WarnConflictBranch} {
			if w := d.warnings(code); len(w) != 0 {
				t.Errorf("%s says %v", d.name, w)
			}
		}
	}
}

// A text that is this device's own stays, whatever the index says that comes, and so does a delete.
func TestGitLeavesTheOwnListedFile(t *testing.T) {
	r, mac, laptop, server := newListedRepo(t, "Mac")
	laptop.write(npmrc, "mine\n")
	server.remove(keystore)
	server.write("new.pem", "mine too\n")
	mac.commitListed("two", npmrc, "new.pem")
	mac.commit("something else")
	r.settle()
	laptop.mustRead(npmrc, "mine\n")
	server.mustRead("new.pem", "mine too\n")
	server.mustRead(npmrc, listedText("two", npmrc))
	if server.exists(keystore) {
		t.Error("the server deleted it, and git has the same text for it as before")
	}
	mac.git("rm", "-q", npmrc, "new.pem")
	mac.git("commit", "-q", "-m", "gone")
	r.settle()
	laptop.mustRead(npmrc, "mine\n")
	server.mustRead("new.pem", "mine too\n")
	if server.exists(npmrc) || laptop.exists("new.pem") {
		t.Error("a file as git had it is still here")
	}
	// Where the file is missing, a new text of it comes like any other file that somebody changed elsewhere.
	mac.commitListed("three", keystore)
	r.settle()
	server.mustRead(keystore, listedText("three", keystore))
	r.told()
}

// Both change one of them, and git stops in the merge. The other device has its own side until the merge is through, and then what came out.
func TestGitMergeOfAListedFile(t *testing.T) {
	r, mac, laptop, _ := newListedRepo(t, "Mac")
	mac.git("checkout", "-q", "-b", "side")
	mac.commitListed("side", npmrc)
	mac.git("checkout", "-q", "main")
	mac.commitListed("main", npmrc)
	r.settle()
	if out, err := mac.tryGit("", "merge", "side"); err == nil {
		t.Fatalf("the merge does not stop: %s", out)
	}
	r.settle()
	laptop.mustRead(npmrc, listedText("main", npmrc))
	mac.commitListed("merged", npmrc)
	r.settle()
	r.listedClean("the merge is through", "merged", npmrc)
}

// Two commit at once. The branch of one of them wins with its index, and the files go with it. The other text has a branch of its own.
func TestGitBothCommitAListedFile(t *testing.T) {
	for _, authority := range []string{"Mac", "Laptop"} {
		t.Run(authority, func(t *testing.T) {
			r, mac, laptop, _ := newListedRepo(t, authority)
			mine, theirs := mac.commitListed("mac", npmrc), laptop.commitListed("laptop", npmrc)
			mac.flush()
			laptop.flush()
			r.settle()
			won, lost, id := "mac", "laptop", theirs
			if authority == "Laptop" {
				won, lost, id = "laptop", "mac", mine
			}
			r.listedClean("the winner", won, npmrc)
			for _, d := range r.devs {
				if got := d.git("show", id+":"+npmrc); got+"\n" != listedText(lost, npmrc) {
					t.Errorf("%s: the other text is %q", d.name, got)
				}
			}
		})
	}
}

// What was only staged is in no commit. When the index of another device takes the place of the one that has it, the text lies in kept/files.
func TestGitKeepsAStagedListedText(t *testing.T) {
	r, mac, laptop, _ := newListedRepo(t, "Mac")
	laptop.write(npmrc, "staged alone\n")
	laptop.git("add", npmrc)
	mac.commitListed("mac", npmrc)
	mac.flush()
	r.settle()
	if got, _ := laptop.read(npmrc); got == "staged alone\n" {
		return
	}
	var kept map[string]int
	laptop.onEngine(func(_ context.Context, e *engine) error { kept = textsIn(t, e.keptFiles.dir); return nil })
	if kept["staged alone\n"] == 0 {
		t.Errorf("the text is nowhere: %v", kept)
	}
}

// The program is killed at any step while an index lands. Started again it ends with the same files, and nothing is there twice.
func TestGitListedFilesAndAKill(t *testing.T) {
	skipKills(t)
	c := newCluster(t) // not beside other tests: a kill would meet them too
	r := &repo{t: t, c: c, devs: []*device{c.device("Mac", contract.DeviceLaptop), c.device("Laptop", contract.DeviceLaptop)}}
	mac, laptop := r.devs[0], r.devs[1]
	mac.git("init", "-q", "-b", "main")
	mac.commitListed("one", npmrc, keystore)
	r.settle()
	n := 0
	everyKillOf(t, 12, func(t *testing.T, kill func() (func() bool, func())) bool {
		n++
		what := fmt.Sprint("text ", n)
		mac.commitListed(what, npmrc, keystore)
		if n%2 == 0 {
			mac.git("rm", "-q", "new.pem")
			mac.git("commit", "-q", "-m", "without")
		} else {
			mac.commitListed(what, "new.pem")
		}
		mac.flush()
		mac.stop() // a kill would meet it too
		dead, over := kill()
		_, _ = laptop.s.Apply(testCtx(t), testNS)
		laptop.stop()
		over()
		died := dead()
		mac.start()
		laptop.start()
		r.settle()
		r.listedClean("after the kill", what, npmrc, keystore)
		if laptop.exists("new.pem") != (n%2 == 1) {
			t.Errorf("new.pem is there: %v", laptop.exists("new.pem"))
		}
		if names := laptop.names(""); slices.ContainsFunc(names, func(n string) bool { return strings.Contains(n, "conflict") || isAside(n) || IsTemp(n) }) {
			t.Errorf("something is left: %q", names)
		}
		return died
	})
}

// A git command on the laptop read its index before the one of the Mac landed there, and puts its own in that place a moment later. Then the
// file there has what this index says too, and no text of a commit that is nowhere there.
func TestGitPutsItsOwnIndexOverAnother(t *testing.T) {
	r := newRepo(t, "Mac", "Mac", "Laptop")
	mac, laptop := r.devs[0], r.devs[1]
	mac.commitListed("one", npmrc, keystore, "old.pem")
	r.settle()
	before, _ := laptop.read(".git/index")
	mac.git("rm", "-q", "old.pem")
	mac.commitListed("two", npmrc, "new.pem")
	mac.flush()
	laptop.apply()
	laptop.mustRead(npmrc, listedText("two", npmrc))
	laptop.write(".git/index", before)
	laptop.onEngine(func(_ context.Context, e *engine) error { e.settleGiven(); return nil })
	laptop.mustRead(npmrc, listedText("one", npmrc))
	laptop.mustRead("old.pem", listedText("one", "old.pem"))
	if laptop.exists("new.pem") {
		t.Error("new.pem is in no index there")
	}
	r.settle()
	for _, d := range r.devs {
		for _, p := range []string{npmrc, keystore, "old.pem", "new.pem"} {
			text, own := d.own(p)
			if id, _ := d.tryGit("", "rev-parse", "--verify", "-q", ":"+p); own || id != "" && text == "" {
				t.Errorf("%s has %q at %s, git there says %q", d.name, text, p, id)
			}
		}
	}
}

// A repository that a command on a server cloned comes to two computers whole. One of them has a file of its own in that place.
func TestGitListedFilesOfAClone(t *testing.T) {
	r := newRepo(t, "Mac", "Mac", "Laptop")
	r.devs = append(r.devs, r.c.device("Server", contract.DeviceMachine))
	mac, laptop, server := r.devs[0], r.devs[1], r.devs[2]
	server.mkdir("../src")
	server.gitIn("../src", "init", "-q", "-b", "main")
	for _, p := range []string{npmrc, keystore, "certs/test.pem", "a.txt"} {
		server.write("../src/"+p, listedText("src", p))
	}
	server.gitIn("../src", "add", "-A", "-f")
	server.gitIn("../src", "commit", "-q", "-m", "one")
	laptop.write("proj/certs/test.pem", "mine\n")
	server.gitIn("", "clone", "-q", "--no-hardlinks", "../src", "proj")
	r.settleAll()
	for _, d := range []*device{mac, server} {
		if out := d.gitIn("proj", "status", "--porcelain"); out != "" {
			t.Errorf("%s: git status says\n%s", d.name, out)
		}
	}
	laptop.mustRead("proj/certs/test.pem", "mine\n")
	laptop.mustRead("proj/"+npmrc, listedText("src", npmrc))
	laptop.mustRead("proj/"+keystore, listedText("src", keystore))
}

// The text that nobody gave to git is on its device alone: no piece at the hub has it, also not packed as git packs it.
func TestGitListedFileThatIsNotCommittedStays(t *testing.T) {
	const secret = "_authToken=never-leaves-this-device"
	r, mac, laptop, server := newListedRepo(t, "Mac")
	var mu gosync.Mutex
	var sent []string
	for _, d := range r.devs {
		d.st.mu.Lock()
		d.st.onPutBlobs = func(_ context.Context, blobs []contract.BlobSource) error {
			mu.Lock()
			defer mu.Unlock()
			for _, b := range blobs {
				sent = append(sent, b.SHA256)
			}
			return nil
		}
		d.st.mu.Unlock()
	}
	mac.write(npmrc, secret+"\n")
	laptop.write(keystore, secret+"\n")
	mac.commit("around it")
	r.settle()
	server.commit("and around that")
	r.settle()
	mac.rescan()
	r.settle()
	mac.mustRead(npmrc, secret+"\n")
	server.mustRead(npmrc, listedText("one", npmrc))
	if mu.Lock(); len(sent) == 0 {
		t.Fatal("nothing went up")
	}
	defer mu.Unlock()
	for _, sha := range sent {
		data, _ := r.c.base.Blob(sha)
		if z, err := zlib.NewReader(bytes.NewReader(data)); err == nil {
			plain, _ := io.ReadAll(z)
			data = append(data, plain...)
		}
		if bytes.Contains(data, []byte("never-leaves")) {
			t.Errorf("the hub has the text in %s", sha)
		}
	}
}

// What this device leaves to git is named until git brings it: a file that runs commands, one that a filter writes, a stand-in of Git LFS
// and a text that is not here. What the owner keeps away has its own rule and is not named.
func TestGitListedFilesThatStayWithGit(t *testing.T) {
	r := newRepo(t, "Mac", "Mac", "Laptop")
	mac, laptop := r.devs[0], r.devs[1]
	mac.write(".gitattributes", "*.key filter=secret\nplain.key !filter\n")
	mac.write("sub/.gitattributes", "* filter=other\n")
	mac.write(".lunafoldignore", "local/\nleft.pem\n")
	mac.git("add", "-A")
	mac.git("commit", "-q", "-m", "rules")
	mac.commitListed("one", ".envrc", "a.key", "plain.key", "sub/b.pem", "local/c.pem", "left.pem", "node_modules/x/.npmrc", "ok.pem")
	mac.write("lfs.keystore", "version https://git-lfs.github.com/spec/v1\noid sha256:00\nsize 3\n")
	mac.git("add", "lfs.keystore")
	mac.git("commit", "-q", "-m", "a stand-in")
	r.settle()
	named := (*device).leftToGit
	want := []string{".envrc", "a.key", "lfs.keystore", "sub/b.pem"}
	if got := named(laptop); !slices.Equal(got, want) {
		t.Errorf("named are %q, want %q", got, want)
	}
	for _, p := range append(want, "local/c.pem", "left.pem", "node_modules/x/.npmrc") {
		if laptop.exists(p) {
			t.Errorf("%s is here", p)
		}
	}
	for _, p := range []string{"plain.key", "ok.pem"} {
		laptop.mustRead(p, listedText("one", p))
	}
	laptop.git("checkout", "-q", "--", ".envrc")
	laptop.write("mine.txt", "x")
	laptop.flush()
	if got := named(laptop); !slices.Equal(got, want[1:]) {
		t.Errorf("after git brought one: %q", got)
	}
	laptop.rescan() // the router has none of them, and is not asked
	laptop.mustRead(".envrc", listedText("one", ".envrc"))
	mac.git("rm", "-q", "a.key", "sub/b.pem", "lfs.keystore")
	mac.git("commit", "-q", "-m", "gone")
	r.settle()
	if got := named(laptop); len(got) != 0 {
		t.Errorf("git tracks none of them any more: %q", got)
	}
	if len(named(mac)) != 0 {
		t.Errorf("the Mac made them: %q", named(mac))
	}
}

// Marks in an index are the word of the device that set them: git does not look at such a file there, and this device does nothing.
func TestGitListedFilesWithMarks(t *testing.T) {
	r, mac, laptop, _ := newListedRepo(t, "Mac")
	mac.write("later.pem", "x\n")
	mac.git("add", "-N", "later.pem")
	mac.git("update-index", "--skip-worktree", npmrc)
	mac.write("other.txt", "x")
	mac.git("add", "other.txt")
	r.settle()
	if laptop.exists("later.pem") {
		t.Error("a file without a text yet is here")
	}
	laptop.mustRead(npmrc, listedText("one", npmrc))
	mac.git("reset", "-q", "--hard")
	r.settle()
	r.listedClean("without the marks", "one", keystore)
}

// Every shape of an index that git writes: what can be read counts, and what cannot changes nothing.
func TestGitListedFilesInOtherShapes(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		init  []string
		after [][]string
		reads bool
	}{
		{"version 2", nil, [][]string{{"update-index", "--index-version", "2"}}, true},
		{"version 4", nil, [][]string{{"update-index", "--index-version", "4"}}, true},
		{"SHA-256", []string{"--object-format=sha256"}, nil, true},
		{"packed", nil, [][]string{{"gc", "-q"}}, true},
		{"no checksum", nil, [][]string{{"config", "index.skipHash", "true"}, {"update-index", "--force-write-index"}}, true},
		{"split", nil, [][]string{{"update-index", "--split-index"}}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			clock := &laterClock{Clock: contract.SystemClock}
			r := newRepoWith(t, "Mac", []deviceOption{withClock(clock)}, "Mac", "Laptop")
			mac, laptop := r.devs[0], r.devs[1]
			settle := func() {
				if c.name == "SHA-256" { // such an index lands after gitLockMaxWaitMs, since its objects are not looked up
					for range 4 {
						for _, d := range r.devs {
							d.flush()
							d.apply()
						}
						clock.by.Add(int64(contract.GitLockMaxWaitMs+1) * int64(time.Millisecond))
					}
				}
				r.settle()
			}
			mac.mkdir("p")
			mac.gitIn("p", append([]string{"init", "-q", "-b", "main"}, c.init...)...)
			mac.write("p/"+npmrc, "one\n")
			mac.write("p/dir/long-name.pem", "one\n")
			mac.commitIn("p", "one")
			for _, args := range c.after {
				if out, err := mac.tryGit("p", args...); err != nil {
					t.Skipf("this git cannot do that: %s", out)
				}
			}
			settle()
			if !c.reads {
				if laptop.exists("p/" + npmrc) {
					t.Skip("this git keeps the index in one file")
				}
				return
			}
			laptop.mustRead("p/"+npmrc, "one\n")
			laptop.mustRead("p/dir/long-name.pem", "one\n")
			if out := laptop.gitIn("p", "status", "--porcelain"); out != "" {
				t.Errorf("git status says\n%s", out)
			}
			mac.write("p/"+npmrc, "two\n")
			mac.commitIn("p", "two")
			settle()
			laptop.mustRead("p/"+npmrc, "two\n")
			mac.gitIn("p", "rm", "-q", npmrc)
			mac.gitIn("p", "commit", "-q", "-m", "gone")
			settle()
			if laptop.exists("p/" + npmrc) {
				t.Error("it is still here")
			}
		})
	}
}

// A sparse checkout has some folders only: what is in the others does not go because the index does not list it one by one.
func TestGitListedFilesBesideASparseIndex(t *testing.T) {
	r := newRepo(t, "Mac", "Mac", "Laptop")
	mac, laptop := r.devs[0], r.devs[1]
	mac.commitListed("one", "in/a.pem", "out/b.pem", npmrc)
	r.settle()
	if out, err := mac.tryGit("", "sparse-checkout", "set", "--cone", "--sparse-index", "in"); err != nil {
		t.Skipf("this git cannot do that: %s", out)
	}
	mac.commitListed("two", "in/a.pem")
	r.settle()
	laptop.mustRead("in/a.pem", listedText("two", "in/a.pem"))
	laptop.mustRead("out/b.pem", listedText("one", "out/b.pem"))
}

// A submodule and a linked worktree have an index of their own, and files in another folder.
func TestGitListedFilesInASubmoduleAndAWorktree(t *testing.T) {
	r := newSubRepo(t, contract.DeviceLaptop, "Mac", "proj/lib/sub", true)
	mac, oth := r.devs[0], r.devs[1]
	for i, in := range []string{"proj", "proj/lib/sub", "wt", "wt/lib/sub"} {
		mac.write(in+"/"+npmrc, fmt.Sprintf("registry %d\n", i))
		mac.commitIn(in, "with a registry")
	}
	r.settle()
	for i, in := range []string{"proj", "proj/lib/sub", "wt", "wt/lib/sub"} {
		oth.mustRead(in+"/"+npmrc, fmt.Sprintf("registry %d\n", i))
		oth.write(in+"/"+npmrc, fmt.Sprintf("better %d\n", i))
		oth.gitIn(in, "commit", "-q", "-m", "better", npmrc)
	}
	r.settle()
	for i, in := range []string{"proj", "proj/lib/sub", "wt", "wt/lib/sub"} {
		mac.mustRead(in+"/"+npmrc, fmt.Sprintf("better %d\n", i))
		mac.gitIn(in, "rm", "-q", npmrc)
		mac.gitIn(in, "commit", "-q", "-m", "gone")
	}
	r.settle()
	for _, in := range []string{"proj", "proj/lib/sub", "wt", "wt/lib/sub"} {
		if oth.exists(in + "/" + npmrc) {
			t.Errorf("%s still has it", in)
		}
	}
}

// Git on a PC can write such a file with its own ends of lines. It is git's text all the same, and git has nothing to say about the new one.
func TestGitListedFilesOnAPC(t *testing.T) {
	r := newRepoWith(t, "Mac", nil, "Mac")
	pc := r.c.device("PC", contract.DeviceLaptop, onWindowsDisk())
	mac := r.devs[0]
	r.devs = append(r.devs, pc)
	for _, crlf := range []string{"input", "true"} {
		mac.commitListed("one "+crlf, npmrc, "new-"+crlf+".pem")
		r.settle()
		pc.git("config", "core.autocrlf", crlf)
		pc.mustRead(npmrc, listedText("one "+crlf, npmrc))
		if out := pc.git("status", "--porcelain"); out != "" {
			t.Errorf("%s: git status says\n%s", crlf, out)
		}
		pc.remove(npmrc)
		pc.git("checkout", "--", npmrc)
		mac.commitListed("two "+crlf, npmrc)
		r.settle()
		pc.mustRead(npmrc, listedText("two "+crlf, npmrc))
		if out := pc.git("status", "--porcelain"); out != "" {
			t.Errorf("%s, after a change: git status says\n%s", crlf, out)
		}
	}
}

// `lunafold status` names such a file only while it has a text that git does not have.
func TestAtHomeWithoutWhatGitHas(t *testing.T) {
	r, mac, laptop, _ := newListedRepo(t, "Mac")
	mac.write("other.pem", "x")
	mac.commitListed("two", ".envrc")
	r.settle()
	private := func(files ...string) contract.HomeFiles {
		return contract.HomeFiles{Why: contract.HomePrivate, Count: int64(len(files)), Files: files}
	}
	mac.wantHome("", private(".envrc", "other.pem"))
	laptop.wantHome("")
	mac.write(npmrc, "mine\n")
	mac.flush()
	mac.wantHome("", private(".envrc", npmrc, "other.pem"))
	mac.git("commit", "-q", "-m", "mine", npmrc)
	r.settle()
	mac.wantHome("", private(".envrc", "other.pem"))
	mac.wantHome("android")
	laptop.mustRead(npmrc, "mine\n")
	laptop.wantHome("")
}

// keeps reports whether text lies in kept/files of d.
func (d *device) keeps(text string) (kept bool) {
	d.t.Helper()
	d.onEngine(func(_ context.Context, e *engine) error {
		kept = textsIn(d.t.(*testing.T), e.keptFiles.dir)[text] > 0
		return nil
	})
	return kept
}

// acts does one git command after the other on d, with the syncs of all between them, as for a person who types them.
func (r *repo) acts(d *device, acts ...[]string) {
	r.t.Helper()
	for _, a := range acts {
		if a[0] == "ignore" {
			d.write(".gitignore", strings.Join(a[1:], "\n")+"\n")
		} else {
			d.git(a...)
		}
		r.settle()
	}
}

const ownEnv = "API_KEY=only-here\nDB=local\n"

// Somebody takes a file out of git and keeps it: it is still there on his other computer too, whichever of them had it first, and a later
// `git add` takes it in nowhere. A server lets go of an environment file, since an old one would count there before the owner's values.
func TestGitLetsGoOfAListedFileThatSomebodyKeeps(t *testing.T) {
	for from := range 2 {
		for _, typed := range []bool{true, false} {
			t.Run(fmt.Sprint(from, typed), func(t *testing.T) {
				r, _, _, server := newListedRepo(t, "Mac")
				one, other := r.devs[from], r.devs[1-from]
				for _, d := range r.devs[:2] {
					d.write(".env", ownEnv)
				}
				one.write("tls.pem", "a key\n")
				acts := [][]string{{"add", "-f", ".env", "tls.pem"}, {"commit", "-q", "-m", "with secrets"}}
				r.acts(one, acts...)
				other.mustRead("tls.pem", "a key\n")
				server.mustRead(".env", ownEnv)
				acts = [][]string{{"rm", "-q", "--cached", ".env", "tls.pem"}, {"ignore", ".env", "tls.pem"}, {"add", ".gitignore"}, {"commit", "-q", "-m", "out of git"}}
				if typed {
					r.acts(one, acts...)
				} else {
					one.git(acts[0]...)
					one.write(".gitignore", ".env\ntls.pem\n")
					one.git(acts[2]...)
					one.git(acts[3]...)
				}
				r.settle()
				for _, d := range r.devs {
					d.mustRead("tls.pem", "a key\n")
					d.git("add", ".")
					if out := d.git("status", "--porcelain"); out != "" {
						t.Errorf("%s: git status says\n%s", d.name, out)
					}
				}
				one.mustRead(".env", ownEnv)
				other.mustRead(".env", ownEnv)
				if server.exists(".env") || !server.keeps(ownEnv) {
					t.Errorf("the server still has .env: %v, and a copy: %v", server.exists(".env"), server.keeps(ownEnv))
				}
			})
		}
	}
}

// What was given to git by mistake and taken back is in no commit any more. The other computer has the same file of its own, and keeps it.
func TestGitUndoesACommitWithAListedFile(t *testing.T) {
	for how, acts := range map[string][][]string{
		"reset after the commit": {{"add", "."}, {"commit", "-q", "-m", "oops"}, {"reset", "-q", "HEAD~1"}},
		"amend":                  {{"add", "."}, {"commit", "-q", "-m", "oops"}, {"rm", "-q", "--cached", ".env", "own.pem"}, {"commit", "-q", "--amend", "-m", "better"}},
		"add and reset":          {{"add", "."}, {"reset", "-q"}},
		"add and rm --cached":    {{"add", "."}, {"rm", "-q", "--cached", ".env", "own.pem"}, {"commit", "-q", "-m", "without"}},
		"soft, then restore":     {{"add", "."}, {"commit", "-q", "-m", "oops"}, {"reset", "-q", "--soft", "HEAD~1"}, {"restore", "--staged", ".env", "own.pem"}, {"commit", "-q", "-m", "without"}},
	} {
		t.Run(how, func(t *testing.T) {
			r, mac, laptop, _ := newListedRepo(t, "Mac")
			mac.write("work.txt", "work\n")
			for _, d := range []*device{mac, laptop} {
				d.write(".env", ownEnv)
				d.write("own.pem", "mine\n")
			}
			r.settle()
			r.acts(mac, acts...)
			for _, d := range []*device{mac, laptop} {
				d.mustRead(".env", ownEnv)
				d.mustRead("own.pem", "mine\n")
			}
		})
	}
	t.Run("pushed already", func(t *testing.T) { // the commit is still in origin/main
		r, mac, laptop, _ := newListedRepo(t, "Mac")
		mac.write(".env", ownEnv)
		laptop.write(".env", ownEnv)
		r.acts(mac, []string{"add", "."}, []string{"commit", "-q", "-m", "oops"}, []string{"update-ref", "refs/remotes/origin/main", "HEAD"}, []string{"reset", "-q", "HEAD~1"}, []string{"ignore", ".env"})
		mac.mustRead(".env", ownEnv)
		laptop.mustRead(".env", ownEnv)
	})
}

// Somebody types `git rm` and commits later. The file stays on the others until then, and goes with the commit. So it is there in git's way
// for nothing that comes after it.
func TestGitDeletesAListedFileWithTheCommit(t *testing.T) {
	r, mac, laptop, server := newListedRepo(t, "Mac")
	r.acts(mac, []string{"rm", "-q", npmrc, keystore})
	for _, d := range []*device{laptop, server} {
		d.mustRead(npmrc, listedText("one", npmrc))
	}
	laptop.write(keystore, "mine since now\n")
	r.acts(mac, []string{"commit", "-q", "-m", "gone"})
	for _, d := range []*device{laptop, server} {
		if d.exists(npmrc) || !d.keeps(listedText("one", npmrc)) {
			t.Errorf("%s still has it: %v, and a copy: %v", d.name, d.exists(npmrc), d.keeps(listedText("one", npmrc)))
		}
	}
	laptop.mustRead(keystore, "mine since now\n")
	mac.commitListed("two", npmrc)
	r.acts(mac, []string{"rm", "-q", npmrc})
	mac.git("reset", "-q", "--hard")
	mac.commitListed("three", npmrc)
	r.settle()
	laptop.remove(keystore)
	r.listedClean("another one later", "three", npmrc)
}

// A `git commit` that a hook or an empty message stops leaves an index that looks as if nothing were staged in it.
func TestGitKeepsAListedTextOfACommitThatWasStopped(t *testing.T) {
	for _, how := range []string{"hook", "message"} {
		t.Run(how, func(t *testing.T) {
			r, mac, laptop, _ := newListedRepo(t, "Mac")
			laptop.write(npmrc, "staged alone\n")
			laptop.git("add", npmrc)
			args := []string{"commit", "-m", ""}
			if how == "hook" {
				laptop.write("../hooks/pre-commit", "#!/bin/sh\nexit 1\n")
				if err := os.Chmod(laptop.abs("../hooks/pre-commit"), 0o755); err != nil {
					t.Fatal(err)
				}
				args = []string{"-c", "core.hooksPath=" + filepath.ToSlash(laptop.abs("../hooks")), "commit", "-m", "x"}
			}
			if out, err := laptop.tryGit("", args...); err == nil {
				t.Fatal("the commit went through", out)
			}
			mac.commitListed("mac", npmrc)
			mac.flush()
			r.settle()
			if text, _ := laptop.read(npmrc); text != "staged alone\n" && !laptop.keeps("staged alone\n") {
				t.Errorf("the text is nowhere: %q", text)
			}
		})
	}
}

// A server that somebody took over knows the values of .env. It names their text in an index, also with a commit, and then none or another
// one: on a computer the file stays as it is, also one that an index of this server brought, and the other text is left to git.
func TestGitIndexOfAServerAndTheOwnersEnv(t *testing.T) {
	for _, how := range []string{"gone", "committed and gone", "other", "other, none at the laptop"} {
		t.Run(how, func(t *testing.T) {
			r, mac, laptop, server := newListedRepo(t, "Mac")
			mac.write(".env", ownEnv)
			other := strings.HasPrefix(how, "other")
			if how != "other, none at the laptop" {
				laptop.write(".env", ownEnv)
			}
			r.settle()
			names := func(text string) {
				server.write("../env", text)
				server.git("update-index", "--add", "--cacheinfo", "100644,"+server.git("hash-object", "-w", "--no-filters", "../env")+",.env")
			}
			names(ownEnv)
			if server.git("write-tree"); how == "committed and gone" {
				server.git("commit", "-q", "-m", "x")
			}
			r.settle()
			if other {
				names("API_KEY=of-somebody-else\n")
			} else {
				server.git("update-index", "--force-remove", ".env")
			}
			if server.git("write-tree"); how == "committed and gone" {
				server.git("commit", "-q", "-m", "y")
			}
			r.settle()
			for _, d := range []*device{mac, laptop} {
				if text, _ := d.read(".env"); text != ownEnv {
					t.Errorf("%s has %q, and a copy of its own: %v", d.name, text, d.keeps(ownEnv))
				}
				if named := slices.Contains(d.leftToGit(), ".env"); named != other {
					t.Errorf("%s names it: %v", d.name, named)
				}
			}
		})
	}
}

// An index can name what git itself never tracks: the mark of a kept folder, which would stop the sync of that folder, and a file of a
// repository inside this one.
func TestGitIndexNamesWhatIsNotIts(t *testing.T) {
	r, mac, _, server := newListedRepo(t, "Mac")
	mac.write("sub/a.txt", "a\n")
	mac.write("inner/b.txt", "b\n")
	mac.gitIn("inner", "init", "-q", "-b", "main")
	r.settle()
	server.write("../npmrc", "script-shell=./x\n")
	id := server.git("hash-object", "-w", "--no-filters", "../npmrc")
	names := []string{"sub/.lunafold-keep-here/id", "sub/.Lunafold-Keep-Here/.npmrc", "inner/.npmrc"}
	for _, n := range append(names, "sub/.npmrc") {
		server.git("update-index", "--add", "--cacheinfo", "100644,"+id+","+n)
	}
	server.git("write-tree")
	r.settle()
	mac.mustRead("sub/.npmrc", "script-shell=./x\n")
	for _, n := range names {
		if mac.exists(n) {
			t.Errorf("%s is here", n)
		}
	}
	mac.write("sub/later.txt", "later\n")
	r.settle()
	server.mustRead("sub/later.txt", "later\n")
}

// The person takes a file out of git, or undoes the commit, in the moment after it came. It stays there, also when he commits that.
func TestGitOwnCommandRightAfterAListedFileCame(t *testing.T) {
	for how, act := range map[string][]string{"reset": {"reset", "-q", "HEAD~1"}, "rm --cached": {"rm", "-q", "--cached", "new.pem"}} {
		t.Run(how, func(t *testing.T) {
			r, mac, laptop, _ := newListedRepo(t, "Mac")
			mac.commitListed("two", "new.pem")
			mac.flush()
			laptop.apply()
			laptop.mustRead("new.pem", listedText("two", "new.pem"))
			laptop.git(act...)
			r.settle()
			laptop.mustRead("new.pem", listedText("two", "new.pem"))
			laptop.git("commit", "-q", "--allow-empty", "-m", "without it")
			r.settle()
			laptop.mustRead("new.pem", listedText("two", "new.pem"))
		})
	}
}

// Once git lets go of an environment file, the newest one goes to the servers (values.md §4.4). One that git brought is as old as the one that
// somebody gave to git. Any other file that takes the place of one gets the present time, as in the sync (§5.4).
func TestGitListedFilesHaveTheirTime(t *testing.T) {
	r := newRepo(t, "Mac", "Mac", "Laptop")
	mac, laptop := r.devs[0], r.devs[1]
	hour := func(d *device, p string, h int) {
		at := time.Date(2026, 1, 2, h, 0, 0, 0, time.UTC)
		if err := os.Chtimes(d.abs(p), at, at); err != nil {
			t.Fatal(err)
		}
	}
	for n, what := range []string{"one", "two"} {
		for _, p := range []string{".env", npmrc} {
			mac.write(p, listedText(what, p))
			hour(mac, p, 1+n)
			mac.git("add", "-f", p)
		}
		mac.git("commit", "-q", "-m", what)
		r.settle()
		r.listedClean(what, what, ".env", npmrc)
		for _, p := range []string{".env", npmrc} {
			st, err := os.Stat(laptop.abs(p))
			if err != nil {
				t.Fatal(err)
			}
			if old := st.ModTime().UTC().Hour() == 1+n && st.ModTime().Year() == 2026 && st.ModTime().Month() == 1; old != (p == ".env" || n == 0) {
				t.Errorf("%s %s has the time %v", what, p, st.ModTime())
			}
		}
	}
}

// listedWorld is a repository in which persons change such files at random. It knows what each of them wrote, and what each deleted.
type listedWorld struct {
	*gitWorld
	wrote map[string]map[string]bool // by device and path: the texts, "" for a delete
}

func newListedWorld(t *testing.T, seed uint64) *listedWorld {
	names := []string{"Mac", "Server", "Laptop"}[:2+seed%2]
	w := &listedWorld{&gitWorld{repo: newRepo(t, names[seed%uint64(len(names))], names...), rnd: rand.New(rand.NewPCG(seed, 29)),
		made: map[string]string{}, dropped: map[string]string{}, before: map[string]string{}}, map[string]map[string]bool{}}
	w.devs[0].commitListed("base", npmrc, keystore)
	w.devs[0].commit("beside them")
	w.devs[0].git("config", "maintenance.auto", "false") // else git goes on in the background, and a look at its folders can fail
	w.settle()
	return w
}

func (w *listedWorld) note(d *device, p, text string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	k := d.name + "\x00" + p
	if w.wrote[k] == nil {
		w.wrote[k] = map[string]bool{}
	}
	w.wrote[k][text] = true
}

// does is one thing that the person at d does, and says it.
func (w *listedWorld) does(d *device, rnd *rand.Rand, n int) {
	p := []string{npmrc, npmrc, keystore}[rnd.IntN(3)]
	text := fmt.Sprintf("%s wrote %d\n", d.name, n)
	var out string
	var err error
	what := rnd.IntN(12)
	switch what {
	case 0, 1, 2, 3, 4:
		w.note(d, p, text)
		d.write(p, text)
		out, err = d.tryGit("", "commit", "-q", "-m", text, p)
	case 5: // not committed
		w.note(d, p, text)
		d.write(p, text)
	case 6:
		w.note(d, p, "")
		if out, err = d.tryGit("", "rm", "-q", "--ignore-unmatch", p); err == nil {
			out, err = d.tryGit("", "commit", "-q", "-m", "without "+p)
		}
	case 7:
		if out, err = d.tryGit("", "checkout", "-q", "side"); err != nil {
			out, err = d.tryGit("", "checkout", "-q", "-b", "side")
		}
	case 8:
		out, err = d.tryGit("", "checkout", "-q", "main")
	case 9:
		if out, err = d.tryGit("", "merge", "-q", "-m", "both", []string{"main", "side"}[rnd.IntN(2)]); err != nil {
			_, _ = d.tryGit("", "merge", "--abort")
		}
	case 10:
		if out, err = d.tryGit("", "stash", "-q"); err == nil {
			out, err = d.tryGit("", "stash", "pop", "-q")
		}
	case 11:
		out, err = d.tryGit("", "gc", "-q")
	}
	if what == 9 || what == 10 {
		// Between the branch and the index of another device git takes the text here for the person's change, and brings it back after it
		// (a merge that fails does it too). Where it cannot, it writes both texts into the file.
		for _, p := range []string{npmrc, keystore} {
			if text, own := d.own(p); own {
				w.note(d, p, text)
			}
		}
	}
	head, _ := d.tryGit("", "log", "-1", "--format=%h %D")
	w.mu.Lock()
	defer w.mu.Unlock()
	w.log = append(w.log, fmt.Sprintf("%s: act %d on %s, text %d: %v %.80q, now %s", d.name, what, p, n, err, out, head))
}

// own is what d has at p when it is another text than git's there: a person's, that nobody may touch.
func (d *device) own(p string) (text string, own bool) {
	text, there := d.read(p)
	if !there {
		return "", false
	}
	id, err := d.tryGit("", "rev-parse", "--verify", "-q", ":"+p)
	mine, herr := d.tryGit("", "hash-object", "--no-filters", p)
	return text, herr == nil && (err != nil || id != mine)
}

// ends fails unless each device has for both files what git has there, or something that its own person did. It counts the first ones. beside:
// a sync can come between a delete in git and its commit. Then a text that somebody gave to git may stay where git does not track it (§12, 4.),
// and always while the index does not say that nothing is staged: `git stash pop` leaves one like that.
func (w *listedWorld) ends(beside bool) (asGit int) {
	w.t.Helper()
	for _, d := range w.devs {
		index, _ := d.read(".git/index")
		waits := beside || !listGitIndex([]byte(index)).whole
		for _, p := range []string{npmrc, keystore} {
			text, there := d.read(p)
			_, own := d.own(p)
			id, _ := d.tryGit("", "rev-parse", "--verify", "-q", ":"+p)
			switch {
			case there && !own, !there && id == "":
				asGit++
			case id == "" && d.git("ls-files", "-u", "--", p) != "": // a merge that is not finished, of whoever began it
			case waits && there && id == "" && (text == listedText("base", p) || slices.ContainsFunc(w.devs, func(by *device) bool { return w.wrote[by.name+"\x00"+p][text] })):
			case !w.wrote[d.name+"\x00"+p][text]:
				w.t.Errorf("%s has %q at %s, git there says %q, and nobody there did that\n%s", d.name, text, p, id, d.git("status", "--short"))
			}
		}
	}
	return asGit
}

// Whatever people do with such files on two or three devices, and wherever a sync is cut: no text that git does not have is ever touched, and
// in the end each device has what git has there, or what its own person wrote. LUNAFOLD_GIT_TEST_SEEDS=<from>-<to> runs more stories.
func TestGitListedFilesInAnyOrder(t *testing.T) {
	t.Parallel()
	listedSeeds(t, func(t *testing.T, seed uint64) {
		w := newListedWorld(t, seed)
		defer func() {
			if t.Failed() {
				t.Log(strings.Join(w.log, "\n"))
			}
		}()
		rnd := rand.New(rand.NewPCG(seed, 31))
		for n := range 30 {
			d := w.devs[w.pick(len(w.devs))]
			if w.pick(2) == 0 {
				w.does(d, rnd, n)
				continue
			}
			before := map[string]string{}
			for _, p := range []string{npmrc, keystore} {
				if text, own := d.own(p); own {
					before[p] = text
				}
			}
			w.syncListed(d)
			for p, text := range before {
				if now, _ := d.read(p); now != text && !d.keeps(text) {
					t.Fatalf("%s had %q at %s, which git does not have, and now %q", d.name, text, p, now)
				}
			}
		}
		w.settle()
		w.named()
		w.ends(false)
	})
}

// syncListed is a sync of d that can be cut, or in which the answer is lost.
func (w *listedWorld) syncListed(d *device) {
	kind, at := w.pick(5), w.pick(3)
	d.onCommit(func(req contract.CommitRequest) error {
		if at--; at == -1 && kind == 0 {
			if _, err := d.st.Storage.Commit(testCtx(w.t), testNS, req); err == nil {
				return contract.NewError(contract.CodeUnavailable, "the answer was lost")
			}
		}
		return nil
	})
	_, err := d.s.Flush(testCtx(w.t), testNS)
	d.onCommit(nil)
	if kind == 1 {
		d.restart()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.log = append(w.log, fmt.Sprintf("%s: sync, kind %d: %v", d.name, kind, err))
}

// The same while the syncs run, with git at work in the middle of every look and every write.
func TestGitListedFilesBesideTheSyncs(t *testing.T) {
	listedSeeds(t, func(t *testing.T, seed uint64) {
		w := newListedWorld(t, seed)
		defer func() {
			if t.Failed() {
				t.Log(strings.Join(w.log, "\n") + "\n" + w.waits())
			}
		}()
		done := make(chan bool)
		for i, d := range w.devs {
			rnd := rand.New(rand.NewPCG(seed, uint64(200+i)))
			go func() {
				defer func() { done <- true }()
				for n := range 15 {
					time.Sleep(time.Duration(rnd.IntN(80)) * time.Millisecond)
					w.does(d, rnd, n)
				}
			}()
		}
		for left := len(w.devs); left > 0; {
			select {
			case <-done:
				left--
			default:
				if d := w.devs[w.pick(len(w.devs))]; w.pick(2) == 0 {
					_, _ = d.s.Flush(testCtx(t), testNS)
				} else {
					_, _ = d.s.Apply(testCtx(t), testNS)
				}
			}
		}
		w.settle()
		w.named()
		w.ends(true)
	})
}

// The same with what people do who gave such a file to git by mistake: a reset, an amend, a commit that a hook stops, a .gitignore. What
// somebody wrote at a device is there, in kept/files or in a commit that a ref has. And an environment file never goes on a computer.
func TestGitListedTextsAreNeverLost(t *testing.T) {
	t.Parallel()
	files := []string{npmrc, ".env"}
	listedSeeds(t, func(t *testing.T, seed uint64) {
		w := newListedWorld(t, seed)
		defer func() {
			if t.Failed() {
				t.Log(strings.Join(w.log, "\n"))
			}
		}()
		for _, d := range w.devs {
			d.git("config", "gc.auto", "0")
			d.write(".env", ownEnv)
			w.note(d, ".env", ownEnv)
			d.write("../hooks/pre-commit", "#!/bin/sh\nexit 1\n")
			if err := os.Chmod(d.abs("../hooks/pre-commit"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		rnd := rand.New(rand.NewPCG(seed, 77))
		kept := func(sync func()) {
			had := map[*device]map[string]string{}
			for _, d := range w.devs {
				had[d] = map[string]string{}
				for _, p := range files {
					if text, there := d.read(p); there && w.wrote[d.name+"\x00"+p][text] {
						had[d][p] = text
					}
				}
			}
			sync()
			for _, d := range w.devs {
				for p, text := range had[d] {
					now, there := d.read(p)
					if !there && p == ".env" && d.name != "Server" {
						t.Fatalf("%s has no .env any more, it was %q", d.name, text)
					}
					if there && now == text || d.keeps(text) {
						continue
					}
					d.write("../text", text)
					if all := d.git("rev-list", "--all", "--objects"); !strings.Contains(all, d.git("hash-object", "--no-filters", "../text")) {
						t.Fatalf("%s wrote %q at %s, now there is %q, and that text is nowhere", d.name, text, p, now)
					}
				}
			}
		}
		for n := range 30 {
			d := w.devs[w.pick(len(w.devs))]
			if w.pick(2) == 0 {
				kept(func() { w.syncListed(d) })
				continue
			}
			p, text := files[rnd.IntN(2)], fmt.Sprintf("%s wrote %d\n", d.name, n)
			what := rnd.IntN(14)
			if what < 4 || what == 11 {
				w.note(d, p, text)
				d.write(p, text)
			}
			if what == 8 {
				d.write(".gitignore", p+"\n")
			}
			said := ""
			for _, act := range [][][]string{
				0: nil, 1: {{"add", "-f", p}, {"commit", "-q", "-m", text}}, 2: {{"add", "-f", p}, {"commit", "-q", "-m", text}}, 3: {{"add", "-f", p}},
				4: {{"add", "-A"}, {"commit", "-q", "-m", "all"}}, 5: {{"reset", "-q"}}, 6: {{"reset", "-q", "HEAD~1"}},
				7:  {{"rm", "-q", "--cached", p}, {"commit", "-q", "-m", "out"}},
				8:  {{"rm", "-q", "--cached", p}, {"add", ".gitignore"}, {"commit", "-q", "-m", "out and ignored"}},
				9:  {{"rm", "-q", p}, {"commit", "-q", "-m", "gone"}},
				10: {{"commit", "-q", "--amend", "-a", "-m", "amended"}},
				11: {{"add", "-f", p}, {"-c", "core.hooksPath=" + filepath.ToSlash(d.abs("../hooks")), "commit", "-q", "-m", "stopped"}},
				12: {{"checkout", "-q", "-B", "side"}}, 13: {{"checkout", "-q", "main"}},
			}[what] {
				if out, err := d.tryGit("", act...); err != nil {
					said = fmt.Sprintf("%v: %v %.60q", act, err, out)
					break
				}
			}
			w.log = append(w.log, fmt.Sprintf("%s: act %d on %s, text %d %s", d.name, what, p, n, said))
		}
		kept(w.settle)
	})
}

func listedSeeds(t *testing.T, story func(t *testing.T, seed uint64)) {
	first, last := uint64(1), uint64(2)
	if v := os.Getenv("LUNAFOLD_GIT_TEST_SEEDS"); v != "" {
		if _, err := fmt.Sscanf(v, "%d-%d", &first, &last); err != nil {
			t.Fatal(err)
		}
	}
	for seed := first; seed <= last; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) { story(t, seed) })
	}
}

// The reader of texts: loose and packed, as deltas too, and never one with another name than asked for.
func TestGitTextOfAnObject(t *testing.T) {
	r := newRepo(t, "Mac", "Mac")
	mac := r.devs[0]
	long := strings.Repeat("a line that stays the same\n", 400)
	ids := map[string]string{}
	for i := range 6 {
		text := fmt.Sprintf("%s%d\n", long, i)
		mac.write("big.pem", text)
		mac.git("add", "big.pem")
		mac.git("commit", "-q", "-m", "x")
		ids[mac.git("rev-parse", "HEAD:big.pem")] = text
	}
	check := func(when string) {
		t.Helper()
		mac.onEngine(func(_ context.Context, e *engine) error {
			w, err := e.walkGit(".git", nil)
			defer w.close()
			for id, text := range ids {
				if got, terr := w.text(unhex(id)); err != nil || terr != nil || string(got) != text {
					t.Errorf("%s: %s: %v, %v, %d bytes", when, id, err, terr, len(got))
				}
			}
			if _, err := w.text(unhex(mac.git("rev-parse", "HEAD"))); err == nil {
				t.Errorf("%s: a commit counts as a file", when)
			}
			if _, err := w.text(unhex(strings.Repeat("12", 20))); err == nil {
				t.Errorf("%s: a text that is nowhere", when)
			}
			return nil
		})
	}
	check("loose")
	mac.git("repack", "-q", "-a", "-d", "-f")
	check("packed")
	mac.write("one.pem", "right\n")
	mac.write("two.pem", "wrong\n")
	mac.git("add", "-A")
	right, wrong := mac.git("rev-parse", ":one.pem"), mac.git("rev-parse", ":two.pem")
	file := func(id string) string { return filepath.Join(mac.root, ".git/objects", id[:2], id[2:]) }
	data, err := os.ReadFile(file(wrong))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(file(right)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file(right), data, 0o444); err != nil {
		t.Fatal(err)
	}
	mac.onEngine(func(_ context.Context, e *engine) error {
		w, _ := e.walkGit(".git", nil)
		defer w.close()
		if got, err := w.text(unhex(right)); err == nil {
			t.Errorf("another text under that name: %q", got)
		}
		return nil
	})
}
