package sync

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A repository on a disk that went back (state.md §9 and §12.3): after a power cut its newest files are missing, are
// older or have no text. The router has what was sent of it, so that state comes back, on no machine a branch goes back
// with the disk, and what was done here and never sent stays.

// goBack stops d, puts its folder back to the copy then, and tells its records that the disk forgot the file lost.
func (d *device) goBack(then, lost string) {
	d.t.Helper()
	d.stop()
	names, err := os.ReadDir(d.root)
	for _, n := range names {
		err = errors.Join(err, os.RemoveAll(filepath.Join(d.root, n.Name())))
	}
	if err := errors.Join(err, os.CopyFS(d.root, os.DirFS(then))); err != nil {
		d.t.Fatal(err)
	}
	d.editRecords(func(_ *treeID, recs map[string]*record) {
		recs[lost].Local.CtimeNs = time.Now().Add(time.Hour).UnixNano()
	})
}

// copied is a copy of the folder of d.
func (d *device) copied() string {
	d.t.Helper()
	to := filepath.Join(d.t.TempDir(), "copy")
	if err := os.CopyFS(to, os.DirFS(d.root)); err != nil {
		d.t.Fatal(err)
	}
	return to
}

// clean fails unless every device has branch checked out, with its files, nothing staged and a log that ends there.
func (r *repo) clean(branch string) {
	r.t.Helper()
	for _, d := range r.devs {
		if got := d.git("rev-parse", "--abbrev-ref", "HEAD"); got != branch {
			r.t.Errorf("%s has %s checked out, want %s", d.name, got, branch)
		}
		if got := d.git("status", "--short"); got != "" {
			r.t.Errorf("%s: git status says\n%s", d.name, got)
		}
		if got := d.git("reflog", "-1", "--format=%H"); got != d.git("rev-parse", "HEAD") {
			r.t.Errorf("%s: the log of HEAD ends at %s", d.name, got)
		}
	}
}

func TestGitWentBack(t *testing.T) {
	t.Parallel()
	for _, authority := range []string{"Mac", "Server"} {
		for who, i := range map[string]int{"its own commit": 0, "a commit of the other one": 1} {
			for name, packed := range map[string]bool{"": false, ", the branch was packed": true} {
				t.Run(authority+" is the authority, the disk forgot "+who+name, func(t *testing.T) {
					r := newRepo(t, authority, "Mac", "Server")
					mac := r.devs[0]
					if packed {
						mac.git("pack-refs", "--all")
						r.settle()
					}
					then := mac.copied()
					id := r.devs[i].commit("later")
					r.settle()
					mac.goBack(then, "later.txt")
					mac.start()
					r.settle()
					r.want(map[string]string{"main": id})
					r.told()
					r.clean("main")
				})
			}
		}
		t.Run(authority+" is the authority, the disk forgot a branch and its checkout", func(t *testing.T) {
			r := newRepo(t, authority, "Mac", "Server")
			mac := r.devs[0]
			then := mac.copied()
			mac.git("checkout", "-q", "-b", "fix")
			id := mac.commit("later")
			r.settle()
			mac.goBack(then, "later.txt")
			mac.start()
			r.settle()
			r.want(map[string]string{"main": r.base, "fix": id})
			r.told()
			r.clean("fix")
		})
		// A person goes on with the older state before Lunafold starts: that is a branch of its own, as with a backup.
		t.Run(authority+" is the authority, and a commit on the older state", func(t *testing.T) {
			r := newRepo(t, authority, "Mac", "Server")
			mac := r.devs[0]
			then := mac.copied()
			id := mac.commit("later")
			r.settle()
			mac.goBack(then, "later.txt")
			next := mac.commit("next")
			mac.start()
			r.settle()
			r.want(map[string]string{"main": next, from("main", "Mac", id): id})
			if got := mac.git("status", "--short"); got != "?? later.txt" {
				t.Errorf("git status says\n%s", got)
			}
		})
		// The branch is newer than its log here: the commit it names is not in the router's.
		t.Run(authority+" is the authority, and the disk forgot the log of a commit", func(t *testing.T) {
			r := newRepo(t, authority, "Mac", "Server")
			mac := r.devs[0]
			then := mac.copied()
			mac.commit("later")
			r.settle()
			mac.goBack(then, "later.txt")
			logs, _ := mac.read(".git/logs/refs/heads/main")
			head, _ := mac.read(".git/logs/HEAD")
			next := mac.commit("next")
			mac.write(".git/logs/refs/heads/main", logs)
			mac.write(".git/logs/HEAD", head)
			mac.start()
			r.settle()
			for _, d := range r.devs {
				if got := d.git("branch", "--contains", next); got == "" {
					t.Errorf("%s: no branch has the commit that was never sent", d.name)
				}
			}
		})
	}
}

// The disk has the name of a file and not its text.
func TestGitWentBackWithoutItsText(t *testing.T) {
	t.Parallel()
	for _, authority := range []string{"Mac", "Server"} {
		for _, file := range []string{"HEAD", "config", "index", "logs/HEAD", "logs/refs/heads/main", "packed-refs", "refs/heads/main", "the object"} {
			t.Run(file+", "+authority+" is the authority", func(t *testing.T) {
				r := newRepo(t, authority, "Mac", "Server")
				mac := r.devs[0]
				mac.git("tag", "v1")
				mac.git("pack-refs", "--no-all")
				id := mac.commit("later")
				r.settle()
				mac.stop()
				p := ".git/" + file
				if file == "the object" {
					p = objectPath(id)
					mac.remove(p) // git made it read-only
				}
				text := r.c.remoteContent(p)
				mac.write(p, "")
				mac.editRecords(func(_ *treeID, recs map[string]*record) {
					recs[p].Local.CtimeNs = changed(t, mac.abs(p))
				})
				mac.start()
				r.settle()
				for _, d := range r.devs {
					d.mustRead(p, text)
				}
				r.want(map[string]string{"main": id})
				r.told()
				r.clean("main")
			})
		}
	}
}

// A power cut can also take the text of a file that git had just written, so its record is older than the file. git
// leaves none of these without text, and nobody can work in the repository then: the empty file goes to no other
// machine, and the router's version comes back.
func TestGitFileWithoutItsTextGoesNowhere(t *testing.T) {
	t.Parallel()
	for _, authority := range []string{"Mac", "Server"} {
		for _, file := range []string{"HEAD", "config", "index", "packed-refs", "refs/heads/main"} {
			t.Run(file+", "+authority+" is the authority", func(t *testing.T) {
				r := newRepo(t, authority, "Mac", "Server")
				mac := r.devs[0]
				mac.git("tag", "v1")
				mac.git("pack-refs", "--no-all")
				id := mac.commit("later")
				r.settle()
				p := ".git/" + file
				text := r.c.remoteContent(p)
				mac.write(p, "")
				r.settle()
				for _, d := range r.devs {
					d.mustRead(p, text)
				}
				r.want(map[string]string{"main": id})
				r.told()
				r.clean("main")
			})
		}
	}
}
