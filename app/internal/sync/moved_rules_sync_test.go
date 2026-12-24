package sync

import (
	"context"
	"strings"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A folder that moves takes its rules along (state.md §4.1 and §10.1).

// The first look at a renamed folder comes while a program saves its rule file. What that file kept here at the old place
// stays here at the new one, as it would without the move.
func TestMovedFolderWhoseRulesAreBeingSaved(t *testing.T) {
	const before = "# mine\nprivate/\n"
	for name, half := range map[string]func(d *device, rule string){
		"gone":    func(d *device, rule string) { d.remove(rule) },
		"empty":   func(d *device, rule string) { d.startSave(rule) },
		"cut off": func(d *device, rule string) { d.startSave(rule)(before[:9]) },
	} {
		for _, rule := range []string{".gitignore", "src/.lunafoldignore", ".git/info/exclude"} {
			t.Run(rule+" "+name, func(t *testing.T) {
				r := newRetryRig(t, contract.DeviceLaptop) // its clock stands still
				private := strings.TrimSuffix(strings.TrimSuffix(rule, baseOf(rule)), ".git/info/") + "private/notes.txt"
				r.d.repo("team/foo")
				r.d.write("team/foo/"+rule, before)
				r.d.write("team/foo/"+private, privateNotes)
				r.d.flush()
				r.d.mv("team/foo", "team/bar")
				half(r.d, "team/bar/"+rule)
				r.d.flush()
				r.d.flush()
				neverUploaded(r.c, privateNotes)
				r.d.remove("team/bar/" + rule)
				r.d.write("team/bar/"+rule, before+"other/\n")
				r.d.flush()
				r.advance(time.Hour, time.Minute)
				r.d.flush()
				neverUploaded(r.c, privateNotes)
				r.c.mustEntry("team/bar/README.md")
				r.c.noEntry("team/foo/README.md")
			})
		}
	}
}

// Two folders swap their places, and a program saves the rules of one of them. Each goes on from its own rules, also when a round looked
// in the middle of it, and when they are back where they were.
func TestSwappedFoldersKeepTheirRules(t *testing.T) {
	swap := [][2]string{{"a", "c"}, {"b", "a"}, {"c", "b"}}
	for name, tc := range map[string]struct {
		moves  [][2]string
		look   int // a round comes before this move
		saving string
	}{
		"in one go":                           {swap, 0, "b"},
		"a look in the middle":                {swap, 2, "b"},
		"a look, and the other one is saved":  {swap, 2, "a"},
		"a look, and back":                    {append(swap[:2:2], [2]string{"a", "b"}, [2]string{"c", "a"}), 2, "a"},
		"a look, and one was outside":         {[][2]string{{"a", "../out"}, {"b", "a"}, {"../out", "b"}}, 2, "b"},
		"a look, and it was outside and back": {[][2]string{{"a", "../out"}, {"b", "a"}, {"a", "b"}, {"../out", "a"}}, 2, "a"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRetryRig(t, contract.DeviceLaptop)
			for dir, rule := range map[string]string{"a": "private/\n", "b": "other/\n"} {
				r.d.write(dir+"/x.txt", "x of "+dir)
				r.d.write(dir+"/.gitignore", rule)
				r.d.write(dir+"/"+rule[:len(rule)-1]+"notes.txt", privateNotes)
			}
			r.d.flush()
			var away atomic.Bool // the router takes no commit, so every look goes by the places of before
			away.Store(true)
			r.d.onCommit(func(contract.CommitRequest) error {
				if away.Load() {
					return routerDown()
				}
				return nil
			})
			for i, mv := range tc.moves {
				if i > 0 && i == tc.look {
					_, _ = r.d.s.Flush(r.ctx, testNS)
				}
				r.d.mv(mv[0], mv[1])
			}
			r.d.startSave(tc.saving + "/.gitignore")
			_, _ = r.d.s.Flush(r.ctx, testNS)
			away.Store(false)
			for range 3 {
				r.d.flush()
			}
			r.advance(5*time.Minute, time.Minute)
			neverUploaded(r.c, privateNotes)
			for _, dir := range []string{"a", "b"} {
				if want, _ := r.d.read(dir + "/x.txt"); r.c.remoteContent(dir+"/x.txt") != want {
					t.Errorf("remote %s/x.txt = %q, want %q", dir, r.c.remoteContent(dir+"/x.txt"), want)
				}
			}
		})
	}
}

// What an edit at the new place lets in goes up by itself once the file stood still there, as at any other place.
func TestRulesOfAMovedFolderCountAloneOnceTheyStandStill(t *testing.T) {
	r := newRetryRig(t, contract.DeviceLaptop)
	r.d.write("a/x.txt", "x")
	r.d.write("a/.gitignore", "private/\n")
	r.d.write("a/private/notes.txt", "not so private")
	r.d.flush()
	r.d.mv("a", "b")
	r.d.write("b/.gitignore", "# nothing\n")
	r.d.flush()
	r.c.noEntry("b/private/notes.txt")
	r.until("b/private/notes.txt to go up", 50*time.Millisecond, 2*time.Minute, func() bool { return r.committed("b/private/notes.txt") })
}

// The owner saves a rule while a project that moved goes up, in several commits that have their order. What the rule
// keeps here is left out of them, and the project arrives with its id.
func TestMovedProjectAndARuleSavedDuringItsUpload(t *testing.T) {
	for _, first := range []string{"", "team/bar/README.md"} {
		t.Run("first "+first, func(t *testing.T) {
			mac, server, h, before := twoProjects(t)
			mac.write("team/foo/later/notes.txt", privateNotes)
			mac.mv("team/foo", "team/bar")
			mac.repo("team/foo") // and another project takes the old place
			var once gosync.Once
			mac.st.onPutBlobs = func(context.Context, []contract.BlobSource) error {
				once.Do(func() { mac.write("team/bar/.gitignore", "later/\n") })
				return nil
			}
			if first != "" {
				if _, err := mac.s.Flush(testCtx(t), testNS, first); err != nil {
					t.Fatal(err)
				}
			}
			mac.flush()
			mac.flush()
			h.want(t, before, []string{"team/bar <- team/foo"}, map[string]string{"team/bar": "team/foo", "team/foo": "", "team/ui": "team/ui"})
			h.c.noEntry("team/bar/later/notes.txt")
			server.apply()
			server.mustRead("team/bar/only.txt", "team/foo")
			server.mustRead("team/bar/.gitignore", "later/\n")
			if _, there := server.read("team/foo/only.txt"); there {
				t.Error("a file of the project that moved is at its old place")
			}
		})
	}
}

// A commit that holds only a repository's .git goes up whole when the owner saves rules for the files beside it, whatever
// names these have.
func TestRuleSavedWhileOnlyGitGoesUp(t *testing.T) {
	r := newRepo(t, "Mac", "Mac", "Server")
	mac, server := r.devs[0], r.devs[1]
	mac.git("commit", "-q", "--allow-empty", "-m", "nothing but git")
	var once gosync.Once
	mac.st.onPutBlobs = func(context.Context, []contract.BlobSource) error {
		once.Do(func() { mac.write(".gitignore", "index\nlogs/\nobjects/\nrefs/\n") })
		return nil
	}
	mac.flush()
	server.apply()
	if got, want := server.git("rev-parse", "HEAD"), mac.git("rev-parse", "HEAD"); got != want {
		t.Errorf("the server is at %s, want %s", got, want)
	}
	if got, want := server.git("reflog"), mac.git("reflog"); got != want {
		t.Errorf("the log of the server says %q, want %q", got, want)
	}
	server.git("fsck", "--strict")
}
