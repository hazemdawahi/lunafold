package sync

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

const zzEnv = "API_KEY=only-here\nDB=local\n"

// whereIs says where text is on d: on the disk at p, in kept/files, in a commit that a ref has, or only as a loose end of git.
func whereIs(d *device, p, text string) (at []string) {
	d.t.Helper()
	if now, there := d.read(p); there && now == text {
		at = append(at, "disk")
	}
	d.onEngine(func(_ context.Context, e *engine) error {
		if textsIn(d.t.(*testing.T), e.keptFiles.dir)[text] > 0 {
			at = append(at, "kept")
		}
		return nil
	})
	d.write("../zz-text", text)
	id := d.git("hash-object", "--no-filters", "../zz-text")
	if all, _ := d.tryGit("", "rev-list", "--all", "--objects"); strings.Contains(all, id) {
		at = append(at, "commit")
	}
	if _, err := d.tryGit("", "cat-file", "-e", id); err == nil {
		at = append(at, "object")
	}
	return at
}

func (d *device) zzStays(what, p, text string) {
	d.t.Helper()
	now, there := d.read(p)
	at := whereIs(d, p, text)
	d.t.Logf("%s: %s at %s there=%v now=%.60q, the text is in %v, git status %q", what, d.name, p, there, now, at, d.git("status", "--porcelain"))
	if !slices.Contains(at, "disk") {
		if !slices.Contains(at, "kept") && !slices.Contains(at, "commit") {
			d.t.Errorf("LOST %s: %s had %q at %s: now %q, and it is only in %v", what, d.name, text, p, now, at)
		} else {
			d.t.Errorf("GONE %s: %s had %q at %s: now %q (there %v), it is in %v", what, d.name, text, p, now, there, at)
		}
	}
}

func zzRepo(t *testing.T) (r *repo, mac, laptop, server *device) {
	r = newRepo(t, "Mac", "Mac", "Laptop")
	r.devs = append(r.devs, r.c.device("Server", contract.DeviceMachine))
	r.settle()
	return r, r.devs[0], r.devs[1], r.devs[2]
}

// C2: a server that knows the text of .env names it in an index, and then another or none.
func TestZZServerTakesEnv(t *testing.T) {
	for _, how := range []string{"gone", "other"} {
		t.Run(how, func(t *testing.T) {
			r, mac, laptop, server := zzRepo(t)
			mac.write(".env", zzEnv)
			laptop.write(".env", zzEnv)
			r.settle()
			server.write("../env", zzEnv)
			id := server.git("hash-object", "-w", "--no-filters", "../env")
			server.git("update-index", "--add", "--cacheinfo", "100644,"+id+",.env")
			server.git("write-tree")
			r.settle()
			mac.mustRead(".env", zzEnv)
			if how == "gone" {
				server.git("update-index", "--force-remove", ".env")
			} else {
				server.write("../env", "API_KEY=of-somebody-else\n")
				id = server.git("hash-object", "-w", "--no-filters", "../env")
				server.git("update-index", "--cacheinfo", "100644,"+id+",.env")
			}
			server.git("write-tree")
			r.settle()
			mac.zzStays("foreign index "+how, ".env", zzEnv)
			laptop.zzStays("foreign index "+how, ".env", zzEnv)
		})
	}
}

// C1: a commit that a hook stopped leaves an index that looks as if nothing were staged.
func TestZZStoppedCommit(t *testing.T) {
	for _, how := range []string{"hook", "message"} {
		t.Run(how, func(t *testing.T) {
			r, mac, laptop, _ := newListedRepo(t, "Mac")
			laptop.write(npmrc, "staged alone\n")
			laptop.git("add", npmrc)
			if how == "hook" {
				laptop.write("../hooks/pre-commit", "#!/bin/sh\nexit 1\n")
				if err := os.Chmod(laptop.abs("../hooks/pre-commit"), 0o755); err != nil {
					t.Fatal(err)
				}
				if out, err := laptop.tryGit("", "-c", "core.hooksPath="+laptop.abs("../hooks"), "commit", "-m", "x"); err == nil {
					t.Fatal("the hook did not stop it", out)
				}
			} else if out, err := laptop.tryGit("", "commit", "-m", ""); err == nil {
				t.Fatal("no message did not stop it", out)
			}
			mac.commitListed("mac", npmrc)
			mac.flush()
			r.settle()
			laptop.zzStays("stopped commit", npmrc, "staged alone\n")
		})
	}
}

// Rule A: out of git, and the file stays.
func TestZZOutOfGitAndIgnored(t *testing.T) {
	for _, from := range []int{0, 1} {
		t.Run(fmt.Sprint(from), func(t *testing.T) {
			r, _, _, _ := zzRepo(t)
			one, other := r.devs[from], r.devs[1-from]
			one.write(".env", zzEnv)
			other.write(".env", zzEnv) // there before git knew it, as the values bring it
			one.git("add", "-f", ".env")
			one.git("commit", "-q", "-m", "with a secret")
			r.settle()
			other.zzStays("committed", ".env", zzEnv)
			one.git("rm", "-q", "--cached", ".env")
			one.write(".gitignore", ".env\n")
			one.git("add", ".gitignore")
			one.git("commit", "-q", "-m", "out of git")
			r.settle()
			one.zzStays("rm --cached and .gitignore, here", ".env", zzEnv)
			other.zzStays("rm --cached and .gitignore, there", ".env", zzEnv)
			r.devs[2].zzStays("rm --cached and .gitignore, server", ".env", zzEnv)
		})
	}
}

// N1: a commit that is undone, or only staged and unstaged: the file of the other computer was its own before.
func TestZZUndone(t *testing.T) {
	for how, acts := range map[string][][]string{
		"reset after the commit": {{"add", "."}, {"commit", "-q", "-m", "oops"}, nil, {"reset", "-q", "HEAD~1"}},
		"amend":                  {{"add", "."}, {"commit", "-q", "-m", "oops"}, nil, {"rm", "-q", "--cached", ".env"}, {"commit", "-q", "--amend", "-m", "better"}},
		"add and reset":          {{"add", "."}, nil, {"reset", "-q"}},
		"add and rm --cached":    {{"add", "."}, nil, {"rm", "-q", "--cached", ".env"}},
		"soft, then restore":     {{"add", "."}, {"commit", "-q", "-m", "oops"}, nil, {"reset", "-q", "--soft", "HEAD~1"}, nil, {"restore", "--staged", ".env"}},
	} {
		t.Run(how, func(t *testing.T) {
			r, mac, laptop, _ := zzRepo(t)
			mac.write("work.txt", "work\n")
			mac.write(".env", zzEnv)
			laptop.write(".env", zzEnv)
			r.settle()
			for _, a := range acts {
				if a == nil {
					r.settle()
					continue
				}
				mac.git(a...)
			}
			r.settle()
			mac.zzStays(how, ".env", zzEnv)
			laptop.zzStays(how, ".env", zzEnv)
		})
	}
}

// N2: the person's own git right after an index landed.
func TestZZOwnGitRightAfter(t *testing.T) {
	for how, act := range map[string][]string{
		"reset":       {"reset", "-q", "HEAD~1"},
		"rm --cached": {"rm", "-q", "--cached", npmrc},
		"restore":     {"restore", "--staged", "--source=HEAD~1", npmrc},
	} {
		t.Run(how, func(t *testing.T) {
			r, mac, laptop, _ := newListedRepo(t, "Mac")
			mac.commitListed("two", npmrc)
			mac.flush()
			laptop.apply()
			laptop.mustRead(npmrc, listedText("two", npmrc))
			laptop.git(act...)
			laptop.flush()
			laptop.zzStays("own "+how, npmrc, listedText("two", npmrc))
			r.settle()
			laptop.zzStays("own "+how+", later", npmrc, listedText("two", npmrc))
		})
	}
}

// C4, N6 and a link: where a foreign index can write.
func TestZZWhereAnIndexWrites(t *testing.T) {
	r, mac, _, server := zzRepo(t)
	mac.write("sub/a.txt", "a\n")
	mac.write("inner/b.txt", "b\n")
	mac.gitIn("inner", "init", "-q", "-b", "main")
	mac.write("../outside/x.txt", "x\n")
	link := mac.mustLink("way", mac.abs("../outside"))
	r.settle()
	server.write("../npmrc", "script-shell=./x\n")
	id := server.git("hash-object", "-w", "--no-filters", "../npmrc")
	names := []string{"sub/.lunafold-keep-here/.npmrc", "inner/.npmrc", "way/.npmrc", "SUB/.netrc", ".vscode/.npmrc", ".ENVRC", ".ssh/config", "deep/er/.aws/credentials"}
	for _, n := range names {
		if out, err := server.tryGit("", "update-index", "--add", "--cacheinfo", "100644,"+id+","+n); err != nil {
			t.Log(n, err, out)
		}
	}
	server.git("write-tree")
	r.settle()
	for _, n := range names {
		text, there := mac.read(n)
		t.Logf("%-40s there=%v %q", n, there, text)
	}
	if mac.exists("sub/.lunafold-keep-here") {
		t.Error("the mark of a kept folder is there")
	}
	if mac.exists("../outside/.npmrc") {
		t.Error("written outside", link)
	}
	t.Log(mac.names("sub"), mac.names(""), mac.warnings(contract.WarnUnsafePath))
	mac.write("sub/later.txt", "later\n")
	r.settle()
	if _, ok := server.read("sub/later.txt"); !ok {
		t.Error("the folder sub does not sync any more")
	}
}

// N5: another mode alone.
func TestZZModeAlone(t *testing.T) {
	r, mac, _, _ := newListedRepo(t, "Mac")
	if err := os.Chmod(mac.abs(npmrc), 0o755); err != nil {
		t.Fatal(err)
	}
	mac.git("commit", "-q", "-a", "-m", "mode")
	r.settle()
	r.listedClean("mode", "one", npmrc)
}

// N4: no room is asked for. Not parallel: diskFree is one for all.
func TestZZRoom(t *testing.T) {
	r, mac, _, server := zzRepo(t)
	big := strings.Repeat("\x00", 3<<20)
	was := diskFree
	diskFree = func(l *localFS) (int64, error) { return 1 << 20, nil }
	defer func() { diskFree = was }()
	server.write("plain.bin", big)
	server.commitListed("x", npmrc)
	server.write("big.pem", big)
	server.git("add", "-f", "big.pem")
	server.git("commit", "-q", "-m", "big")
	for range 4 {
		_, _ = server.s.Flush(testCtx(t), testNS)
		_, _ = mac.s.Apply(testCtx(t), testNS)
	}
	t.Logf("with 1 MB free: plain.bin there=%v, big.pem there=%v", mac.exists("plain.bin"), mac.exists("big.pem"))
	if mac.exists("big.pem") && !mac.exists("plain.bin") {
		t.Error("the listed file came although there is no room for it")
	}
	_ = r
}

// A file that one computer lets sync (neverSyncOverrides) meets the same name in an index.
func TestZZOverride(t *testing.T) {
	r := newRepo(t, "Mac", "Mac", "Laptop")
	mac, laptop := r.devs[0], r.devs[1]
	mac.cfg.overrides = []string{npmrc}
	mac.restart()
	mac.commitListed("one", npmrc)
	mac.write(npmrc, "mine, not committed\n")
	r.settle()
	mac.zzStays("override", npmrc, "mine, not committed\n")
	t.Logf("laptop: %q", laptop.names(""))
	laptop.zzStays("override", npmrc, "mine, not committed\n")
	laptop.git("checkout", "-q", "-b", "side")
	laptop.git("rm", "-q", "--cached", npmrc)
	laptop.git("commit", "-q", "-m", "side without")
	r.settle()
	t.Logf("later: mac %q laptop %q", mac.names(""), laptop.names(""))
	mac.zzStays("override, later", npmrc, "mine, not committed\n")
	laptop.zzStays("override, later", npmrc, "mine, not committed\n")
}

// A commit-everything recipe: git rm -r --cached . and git add . again, seen in between.
func TestZZAddAllAgain(t *testing.T) {
	r, mac, laptop, server := newListedRepo(t, "Mac")
	laptop.write(keystore, "mine\n")
	mac.git("rm", "-r", "-q", "--cached", ".")
	mac.flush()
	laptop.apply()
	t.Logf("in between: laptop %q %v", laptop.names(""), laptop.exists(npmrc))
	time.Sleep(10 * time.Millisecond)
	mac.git("add", "-f", ".")
	mac.git("commit", "-q", "--allow-empty", "-m", "again")
	r.settle()
	for _, d := range []*device{mac, laptop, server} {
		d.zzStays("again", npmrc, listedText("one", npmrc))
	}
	laptop.zzStays("again", keystore, "mine\n")
}
