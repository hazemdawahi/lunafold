package gitwork

import (
	"context"
	"fmt"
	"io/fs"
	"math/rand"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Random work in a copy, a save, sometimes cut, and a Put elsewhere, sometimes cut: every file must be there. By hand with
// more: FUZZ_FROM=1 FUZZ_N=2000 go test -run '^TestFuzzWork$' ./internal/gitwork
func TestFuzzWork(t *testing.T) {
	skipOnWindows(t)
	number := func(name string, or int) int {
		if n, err := strconv.Atoi(os.Getenv(name)); err == nil {
			return n
		}
		return or
	}
	from := number("FUZZ_FROM", 1)
	for seed := from; seed < from+number("FUZZ_N", 8); seed++ {
		t.Run(strconv.Itoa(seed), func(t *testing.T) { t.Parallel(); fuzzWork(t, int64(seed)) })
	}
}

func fuzzWork(t *testing.T, seed int64) {
	r, rnd := newRig(t), rand.New(rand.NewSource(seed))
	var did []string
	say := func(f string, a ...any) { did = append(did, fmt.Sprintf(f, a...)) }
	defer func() {
		if t.Failed() {
			t.Logf("seed %d: %s", seed, strings.Join(did, "; "))
		}
	}()
	r.write("shop/.gitignore", ".env\nnode_modules/\nbuild/\n*.db\ndata/\n/local/*\n!/local/keep\n")
	r.write("shop/.gitattributes", "*.bat text eol=crlf\n")
	r.write("shop/go.bat", "a\r\nb\r\n")
	r.git(r.root, "clone", "-q", "shop", "lib")
	r.commit("two")
	r.write("outside/c.txt", "outside\n")
	r.begin()

	tracked := []string{"a.txt", "b.txt", "dir/c.txt", "dir/deep/d.txt", "run.sh", "gone.txt", "link", "go.bat"}
	names := append([]string{"new.txt", "dir/new.txt", "x.db", "dir/y.db", "data/users", "data/deep/z", ".env", "local/keep", "local/gone", "notes.db/in/side",
		"node_modules/x/i.js", "web/node_modules/y/j.js", "build/out.o", "sp ace/ü.txt", "-dash.txt", "st*r.txt", "private.pem", "dir/.env.local", "id_rsa", "new\nline.x", "tab\t.txt",
		"dir", "data", "deep.db", "quote\".txt", "new.bat", "large.bin"}, tracked...)
	name := func() string { return names[rnd.Intn(len(names))] }
	clear := func(n string) string { // room for n, whatever is above it or there
		for up := path.Dir(n); up != "."; up = path.Dir(up) {
			if fi, err := os.Lstat(r.at(up)); err == nil && !fi.IsDir() {
				_ = os.Remove(r.at(up))
			}
		}
		_ = os.RemoveAll(r.at(n))
		_ = os.MkdirAll(filepath.Dir(r.at(n)), 0o755)
		return r.at(n)
	}
	in := func(args ...string) bool {
		_, err := r.try(r.copy, args...)
		say("git %q %t", args, err == nil)
		return err == nil
	}
	large := func(_ string, size int64, kind Kind) bool { return kind == Ignored || size > 1<<20 }

	n := 0
	for round := range 1 + rnd.Intn(3) {
		say("round %d", round)
		for range 2 + rnd.Intn(14) {
			n++
			text := fmt.Sprintf("%d of %d\n", n, seed)
			switch rnd.Intn(26) {
			case 0, 1, 2, 3, 4, 5, 6:
				f := name()
				say("write %q", f)
				if strings.HasSuffix(f, ".bat") {
					text = strings.ReplaceAll(text, "\n", "\r\n")
				}
				r.write(clear(f), text)
				if f == "large.bin" && rnd.Intn(2) == 0 {
					_ = os.Truncate(r.at(f), 2<<20)
				}
			case 7, 8:
				f := name()
				say("delete %q", f)
				_ = os.RemoveAll(r.at(f))
			case 9, 10:
				f, mode := name(), []fs.FileMode{0o755, 0o600, 0o644, 0o444}[rnd.Intn(4)]
				if fi, err := os.Lstat(r.at(f)); err == nil && fi.Mode().IsRegular() {
					say("chmod %q %o", f, mode)
					_ = os.Chmod(r.at(f), mode)
				}
			case 11, 12:
				f := name()
				say("link %q", f)
				_ = os.Symlink([]string{"a.txt", "nowhere", "dir", filepath.Join(r.root, "outside")}[rnd.Intn(4)], clear(f))
			case 13:
				in("add", "--", name())
			case 14:
				in("add", "-A")
			case 15:
				in("add", "-f", "--", name())
			case 16:
				in("add", "-N", "--", name())
			case 17:
				in("commit", "-q", "-a", "-m", text)
			case 18:
				in("commit", "-q", "-m", text)
			case 19:
				f := tracked[rnd.Intn(2)]
				say("main changes %q", f)
				r.write("shop/"+f, text)
				r.git(r.main, "commit", "-q", "-am", text)
				in([]string{"merge", "rebase", "cherry-pick"}[rnd.Intn(3)], "main")
			case 20:
				in([]string{"merge", "rebase", "cherry-pick"}[rnd.Intn(3)], "--abort")
			case 21:
				in("update-index", []string{"--assume-unchanged", "--skip-worktree"}[rnd.Intn(2)], "--", tracked[rnd.Intn(len(tracked))])
			case 22:
				in("rm", "-q", "--cached", "--", name())
			case 23:
				f := []string{"inner", "dir/inner", "data/inner", "inner.db", "a.txt"}[rnd.Intn(5)]
				say("clone to %q", f)
				r.git(r.root, "clone", "-q", "lib", clear(f))
			case 24:
				in("reset", "-q", []string{"--soft", "--mixed", "--hard"}[rnd.Intn(3)], "HEAD~1")
			case 25:
				in("checkout", "-q", "--detach")
			}
		}

		outside := fmt.Sprint(r.files(filepath.Join(r.root, "outside")))
		if rnd.Intn(3) == 0 {
			n, calls := 1+rnd.Intn(20), 0
			say("save cut at %d", n)
			before := r.state(r.copy)
			_, _ = r.save(r.cutAt(n, []string{"before", "after", "while"}[rnd.Intn(3)], &calls), SaveOptions{LeaveOut: large})
			r.same("a cut save", before, r.state(r.copy))
			_ = os.Remove(filepath.Join(r.main, ".git", saveRef+".lock"))
		}
		before := r.state(r.copy)
		saved, err := r.save(r.run, SaveOptions{LeaveOut: large})
		if err != nil {
			t.Fatalf("Save: %v", err)
		}
		r.same("Save", before, r.state(r.copy))
		if again, err := r.save(r.run, SaveOptions{LeaveOut: large}); err != nil || again.Changed || again.Commit != saved.Commit {
			t.Fatalf("a second save: %+v, %v", again, err)
		}
		tags := "\x00" + r.git(r.copy, "ls-files", "-z", "-v")
		for _, f := range saved.LeftOut {
			hidden := !strings.Contains(tags, "\x00H "+f+"\x00") && strings.Contains(tags, " "+f+"\x00")
			fi, err := os.Lstat(r.at(f))
			if !hidden && (err != nil || !strings.HasSuffix(f, "/") && !contract.IsNeverSyncedFold(f, contract.FoldWide) && fi.Size() <= 1<<20) {
				t.Errorf("%q is left out", f)
			}
		}
		want := r.work(r.copy, saved.LeftOut)
		// Where the work brings .gitattributes, a file that is the same for git keeps the line ends it has there.
		if !strings.HasPrefix(want["go.bat"], "l") && r.git(r.main, "diff", "--name-only", saved.Head, saved.Commit, "--", ".gitattributes") != "" &&
			r.git(r.main, "diff", "--name-only", saved.Head, saved.Commit, "--", "go.bat") == "" {
			return
		}
		if rnd.Intn(3) == 0 {
			dir, calls := r.other(saved.Head), 0
			part, n := r.gitPart(dir), 1+rnd.Intn(20)
			say("put cut at %d", n)
			_ = Put(context.Background(), r.cutAt(n, []string{"before", "after", "while"}[rnd.Intn(3)], &calls), dir, saved.Commit, nil)
			if err := Put(context.Background(), r.run, dir, saved.Commit, nil); err != nil {
				t.Fatalf("Put after a cut: %v", err)
			}
			r.compare(dir, part, saved, want)
		} else {
			r.putAndCompare(saved, want)
		}
		if now := r.files(filepath.Join(r.root, "outside")); fmt.Sprint(now) != outside {
			t.Errorf("outside changed: %v", now)
		}
		if t.Failed() {
			return
		}
	}
}
