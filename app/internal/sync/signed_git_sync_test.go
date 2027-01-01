package sync

import (
	"cmp"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// Git's files under a hub that hides changes, goes back a day or shows old ones (state.md §18.11, §18.15): real repositories, real
// signatures. Every commit that somebody made has a name on every machine at the end, and nothing old comes back.

// again is the commit that puts what a hub had into another one, with the signature of its writer.
func again(it contract.ChangeItem) contract.Change {
	en := it.Entry
	if en == nil {
		c := contract.Delete(it.Path, contract.BaseAny(), false)
		c.Signed = it.Signed
		return c
	}
	size, exec, mtime := en.Size, en.Exec, en.MtimeMs
	c := contract.Change{Op: contract.OpMkdir, Path: en.Path, Base: contract.BaseAny(), MtimeMs: &mtime, Signed: en.Signed}
	if en.Kind != contract.EntryDir {
		c.Op, c.Kind, c.Size, c.Exec, c.Chunks, c.CRC32 = contract.OpPut, en.Kind, &size, &exec, en.Chunks, en.CRC32
		c.ContentID, c.Target, c.NeverSyncOverride, c.BytesFrom = en.ContentID, en.Target, en.NeverSyncOverride, en.BytesFrom
		c.Result, c.Cut, c.Wal = en.Result, en.Cut, en.Wal
	}
	return c
}

// relay gives the hub to what the hub from took after since, whatever to has there. A folder that is gone there comes back with what is
// in it.
func relay(t *testing.T, from, to *fakes.Storage, since int64) {
	t.Helper()
	for _, rec := range from.Records(testNS, since) {
		show := func(it contract.ChangeItem) {
			t.Helper()
			_, err := to.As(rec.DeviceID, rec.DeviceName).Commit(testCtx(t), testNS,
				contract.CommitRequest{IdempotencyKey: contract.NewULID(time.Now()), Changes: []contract.Change{again(it)}})
			if err != nil && it.Entry != nil {
				t.Fatalf("the hub cannot show %s: %v", it.Path, err)
			}
		}
		for _, it := range rec.Items {
			if it.Entry == nil {
				if _, there := to.Entry(testNS, it.Path); there {
					show(it)
				}
				continue
			}
			for i, c := range it.Path {
				if dir, there := from.Entry(testNS, it.Path[:i]); c == '/' && there {
					if _, has := to.Entry(testNS, dir.Path); !has {
						show(contract.ChangeItem{Path: dir.Path, Entry: &dir})
					}
				}
			}
			for _, c := range it.Entry.Chunks {
				data, _ := from.Blob(c.SHA256)
				to.AddBlob(data)
			}
			show(it)
		}
	}
}

// on gives d the hub h, after a restart.
func (d *device) on(h *fakes.Storage) {
	d.t.Helper()
	d.stop()
	d.st.Storage = h.As(d.id, d.name)
	d.start()
}

// hides has the hub hide the changes of each device from the others while do runs, and then show all of them to everybody, those of the
// devices in the order of order. The feed of before is over by then, so everyone lists the index.
func (r *repo) hides(order []int, do func()) {
	r.t.Helper()
	common := r.c.base.Copy()
	var hubs []*fakes.Storage
	for _, d := range r.devs {
		h := common.Copy()
		hubs = append(hubs, h)
		d.on(h)
	}
	do()
	for _, d := range r.devs {
		for range 3 {
			d.flush()
			d.apply()
		}
		d.stop()
	}
	all := common.Copy()
	all.SetUnchecked(true)
	for _, i := range order {
		relay(r.t, hubs[i], all, common.Head(testNS))
	}
	all.SetUnchecked(false)
	r.c.base = all
	for _, d := range r.devs {
		d.on(all)
		d.relists()
	}
	r.settle()
}

// hiddenWork is what the two devices do in the repository proj while the hub hides one from the other: the commits that have to have a
// name at the end, by whose they are.
type hiddenWork struct {
	name   string
	before func(d *device)
	first  func(d *device) []string
	second func(d *device) []string
	in     string // where the commits are looked for; "": in proj
}

func oneCommit(d *device) []string { return []string{d.commitIn("proj", "of-"+d.name)} }

func gitWork(commands ...[]string) func(d *device) {
	return func(d *device) {
		d.t.Helper()
		for _, args := range commands {
			d.gitIn("proj", args...)
		}
	}
}

var hiddenWorks = []hiddenWork{
	{name: "both commit", first: oneCommit, second: oneCommit},
	{name: "one commits twice", first: oneCommit, second: func(d *device) []string {
		one := d.commitIn("proj", "one")
		d.flush()
		return []string{one, d.commitIn("proj", "two")}
	}},
	{name: "one amends", first: oneCommit, second: func(d *device) []string {
		d.commitIn("proj", "one")
		d.flush()
		d.write("proj/more.txt", "more\n")
		gitWork([]string{"add", "-A"}, []string{"commit", "-q", "--amend", "-m", "again"})(d)
		return []string{d.gitIn("proj", "rev-parse", "HEAD")}
	}},
	{name: "one rebases", before: func(d *device) {
		gitWork([]string{"checkout", "-q", "-b", "topic"})(d)
		d.commitIn("proj", "topic")
		gitWork([]string{"checkout", "-q", "main"})(d)
		d.commitIn("proj", "newer")
		gitWork([]string{"checkout", "-q", "topic"})(d)
	}, first: oneCommit, second: func(d *device) []string {
		gitWork([]string{"rebase", "-q", "main"})(d)
		return []string{d.gitIn("proj", "rev-parse", "HEAD")}
	}},
	{name: "both make one branch", first: func(d *device) []string {
		gitWork([]string{"checkout", "-q", "-b", "fix"})(d)
		return oneCommit(d)
	}, second: func(d *device) []string {
		gitWork([]string{"checkout", "-q", "-b", "fix"})(d)
		return oneCommit(d)
	}},
	{name: "one deletes the branch of the other", before: gitWork([]string{"branch", "old"}), first: func(d *device) []string {
		gitWork([]string{"branch", "-D", "old"})(d)
		return nil
	}, second: func(d *device) []string {
		gitWork([]string{"checkout", "-q", "old"})(d)
		return oneCommit(d)
	}},
	{name: "one deletes it after a commit there", before: gitWork([]string{"branch", "old"}), first: func(d *device) []string {
		gitWork([]string{"checkout", "-q", "old"})(d)
		d.commitIn("proj", "thrown-away")
		d.flush()
		gitWork([]string{"checkout", "-q", "main"}, []string{"branch", "-D", "old"})(d)
		return nil
	}, second: func(d *device) []string {
		gitWork([]string{"checkout", "-q", "old"})(d)
		ids := oneCommit(d)
		d.flush()
		gitWork([]string{"checkout", "-q", "main"})(d)
		return ids
	}},
	{name: "both pack", first: func(d *device) []string {
		ids := oneCommit(d)
		gitWork([]string{"gc", "-q"})(d)
		return ids
	}, second: func(d *device) []string {
		ids := oneCommit(d)
		gitWork([]string{"gc", "-q"})(d)
		return ids
	}},
	{name: "one begins anew", first: func(d *device) []string {
		d.rmRepo("proj/.git")
		gitWork([]string{"init", "-q", "-b", "main"})(d)
		return oneCommit(d)
	}, second: oneCommit},
	{name: "one deletes the repository after a commit", first: func(d *device) []string {
		d.commitIn("proj", "thrown-away")
		d.flush()
		d.rmRepo("proj/.git")
		return nil
	}, second: oneCommit},
	{name: "without a branch", before: gitWork([]string{"checkout", "-q", "--detach"}), first: oneCommit, second: oneCommit},
	{name: "in a worktree", before: func(d *device) {
		d.relativePaths("proj")
		gitWork([]string{"worktree", "add", "-q", "-b", "side", "../wt"})(d)
	}, in: "wt", first: func(d *device) []string { return []string{d.commitIn("wt", "of-"+d.name)} },
		second: func(d *device) []string { return []string{d.commitIn("wt", "of-"+d.name)} }},
	{name: "in a submodule", before: func(d *device) {
		d.mkdir("../src")
		d.gitIn("../src", "init", "-q", "-b", "main")
		d.commitIn("../src", "src")
		gitWork([]string{"-c", "protocol.file.allow=always", "submodule", "add", "-q", d.abs("../src"), "lib/sub"})(d)
		d.commitIn("proj", "with a submodule")
	}, in: "proj/lib/sub", first: func(d *device) []string { return []string{d.commitIn("proj/lib/sub", "of-"+d.name)} },
		second: func(d *device) []string { return []string{d.commitIn("proj/lib/sub", "of-"+d.name)} }},
}

// A hub shows two machines only their own changes for a while, and then all of them. It lies, so nothing of it is as usual: what counts
// is that each commit has a name on both, that git finds all behind it, and that both rest.
func TestSignedGitWhatWasHiddenIsKept(t *testing.T) {
	for _, w := range hiddenWorks {
		for name, order := range orders {
			t.Run(w.name+", "+name, func(t *testing.T) {
				r := signedRepo(t)
				if w.before != nil {
					w.before(r.devs[0])
					r.settle()
				}
				made := map[string]string{}
				r.hides(order[:], func() {
					for i, do := range []func(d *device) []string{w.first, w.second} {
						// Two saves of one file in one moment have a stamp ahead of the clock, and what another one saves then is an old
						// value to whoever goes on from there (state.md §18.5, "Known and left").
						time.Sleep(2 * contract.StampPlaces * time.Millisecond)
						for n, id := range do(r.devs[i]) {
							made[r.devs[i].name+" "+string(rune('1'+n))] = id
						}
					}
				})
				r.keptIn(cmp.Or(w.in, "proj"), made)
			})
		}
	}
}

// The two do it at once with an honest hub, and then its storage goes back to the day before. Both times each commit has a name on both,
// and going back changes no ref on any of them.
func TestSignedGitAtOnceAndADayBack(t *testing.T) {
	for _, w := range hiddenWorks {
		t.Run(w.name, func(t *testing.T) {
			r := signedRepo(t)
			if w.before != nil {
				w.before(r.devs[0])
				r.settle()
			}
			yesterday := r.c.base.Copy()
			made := map[string]string{}
			for i, do := range []func(d *device) []string{w.first, w.second} {
				for n, id := range do(r.devs[i]) {
					made[r.devs[i].name+" "+string(rune('1'+n))] = id
				}
			}
			r.settle()
			in := cmp.Or(w.in, "proj")
			r.keptIn(in, made)
			var had []string
			for _, d := range r.devs {
				had = append(had, d.gitIn(in, "for-each-ref")+"\n"+d.gitIn(in, "rev-parse", "HEAD"))
				d.stop()
			}
			if had[0] != had[1] {
				t.Errorf("not the same on both:\n%s\n\n%s", had[0], had[1])
			}

			r.c.base = yesterday
			for _, d := range r.devs {
				d.on(yesterday)
			}
			r.settle()
			r.keptIn(in, made)
			for i, d := range r.devs {
				if got := d.gitIn(in, "for-each-ref") + "\n" + d.gitIn(in, "rev-parse", "HEAD"); got != had[i] {
					t.Errorf("%s had\n%s\n\nand has\n%s", d.name, had[i], got)
				}
			}
		})
	}
}

// A server works on in a computer's repository. What it leaves of a branch has another name, so nothing is kept. A commit that it takes
// the last name away from gets one, the same on every machine (state.md §18.11).
func TestSignedGitAServerWorksOn(t *testing.T) {
	r := signedRepo(t)
	mac, server := r.devs[0], r.c.device("Server", contract.DeviceMachine)
	gitWork([]string{"checkout", "-q", "-b", "fix"})(mac)
	mac.commitIn("proj", "fix")
	gitWork([]string{"checkout", "-q", "main"})(mac)
	r.devs = append(r.devs, server)
	r.settle()
	kept := func() (ids []string) {
		for _, d := range r.devs {
			ids = append(ids, d.gitIn("proj", "for-each-ref", "--format=%(objectname)", "refs/lunafold/conflicts"))
		}
		return ids
	}

	server.commitIn("proj", "on-top")
	r.settle()
	gitWork([]string{"merge", "-q", "--no-edit", "fix"})(server)
	r.settle()
	gitWork([]string{"branch", "-d", "fix"}, []string{"pack-refs", "--all"})(server)
	r.settle()
	if got := kept(); strings.Join(got, "") != "" {
		t.Errorf("kept is %q, and every commit has a name", got)
	}

	lost := mac.commitIn("proj", "of-the-computer")
	r.settle()
	gitWork([]string{"reset", "-q", "--hard", "HEAD~1"})(server)
	server.commitIn("proj", "instead")
	r.settle()
	for i, got := range kept() {
		if got != lost {
			t.Errorf("%s keeps %q, want %s", r.devs[i].name, got, lost)
		}
	}
	r.keptIn("proj", map[string]string{"Mac": lost})
	r.noConflict()
}

// signedRepo is a repository in proj on two computers, with one commit on main.
func signedRepo(t *testing.T) *repo {
	t.Helper()
	t.Parallel()
	c := newCluster(t)
	r := &repo{t: t, c: c, devs: []*device{c.device("Mac", contract.DeviceLaptop), c.device("Other", contract.DeviceLaptop)}}
	mac := r.devs[0]
	mac.mkdir("proj")
	mac.gitIn("proj", "init", "-q", "-b", "main")
	r.base = mac.commitIn("proj", "base")
	r.settle()
	c.mu.Lock()
	c.gitAuth = mac.id
	c.mu.Unlock()
	return r
}

// noConflict fails when a device tells of two that moved a branch.
func (r *repo) noConflict() {
	r.t.Helper()
	for _, d := range r.devs {
		for _, w := range d.warnings(contract.WarnConflictBranch) {
			r.t.Errorf("%s says: %s", d.name, w.Message)
		}
	}
}

// noConflictCopies fails when the hub or the folder of a has one: nobody caused it.
func noConflictCopies(t *testing.T, c *cluster, a *device) {
	t.Helper()
	for _, p := range append(c.remotePaths(""), a.names("")...) {
		if strings.Contains(p, "(conflict from ") {
			t.Errorf("a conflict copy that nobody caused: %s", p)
		}
	}
}

// refs are the refs of proj on d.
func (d *device) refs() map[string]string {
	d.t.Helper()
	refs := map[string]string{}
	for l := range strings.Lines(d.gitIn("proj", "for-each-ref", "--format=%(refname) %(objectname)")) {
		name, id, _ := strings.Cut(strings.TrimSpace(l), " ")
		refs[name] = id
	}
	return refs
}

// The storage of the hub goes back to an earlier day, with an honest hub on it. What was done since goes up again by itself: no commit
// is lost, no branch that was deleted since comes back, no branch stands at an older commit, and nobody is told of a conflict.
func TestSignedGitTheHubWentBackADay(t *testing.T) {
	r := signedRepo(t)
	mac, other := r.devs[0], r.devs[1]
	gitWork([]string{"branch", "old"}, []string{"branch", "packed"}, []string{"tag", "v1"})(mac)
	r.settle()
	yesterday := r.c.base.Copy()

	gitWork([]string{"branch", "-D", "old"}, []string{"checkout", "-q", "-b", "fresh"})(mac)
	mac.commitIn("proj", "fresh")
	gitWork([]string{"checkout", "-q", "main"})(mac)
	r.settle()
	other.commitIn("proj", "one")
	gitWork([]string{"commit", "-q", "--amend", "-m", "amended"}, []string{"pack-refs", "--all"})(other)
	r.settle()
	want, head := mac.refs(), mac.gitIn("proj", "rev-parse", "HEAD")
	if got := other.refs(); !maps.Equal(got, want) {
		t.Fatalf("before: %v and %v", want, got)
	}

	for _, d := range r.devs {
		d.stop()
	}
	r.c.base = yesterday
	for _, d := range r.devs {
		d.on(yesterday)
	}
	r.settle()
	for _, d := range r.devs {
		if got := d.refs(); !maps.Equal(got, want) {
			t.Errorf("%s has the refs\n%v\nwant\n%v", d.name, got, want)
		}
		if got := d.gitIn("proj", "rev-parse", "HEAD"); got != head {
			t.Errorf("%s stands at %s, want %s", d.name, got, head)
		}
		d.gitIn("proj", "fsck", "--strict")
	}
	r.noConflict()
	// Someone who comes now gets all of it. The branch that was deleted is at the hub again, and no machine deletes it there by itself.
	fresh := r.c.device("New", contract.DeviceLaptop)
	r.devs = append(r.devs, fresh)
	r.settle()
	got := fresh.refs()
	delete(got, "refs/heads/old")
	if !maps.Equal(got, want) {
		t.Errorf("a new computer has the refs\n%v\nwant\n%v", got, want)
	}
}

// The hub shows the branch, HEAD and the index of an earlier commit again, a branch that was deleted, and a branch that nobody signed.
// Nothing of it lands, and what the machines have goes up again.
func TestSignedGitAnOldBranchStaysOld(t *testing.T) {
	r := signedRepo(t)
	mac := r.devs[0]
	gitWork([]string{"branch", "old"})(mac)
	r.settle()
	var old []contract.Entry
	for _, p := range []string{"refs/heads/main", "refs/heads/old", "HEAD", "index", "logs/HEAD"} {
		old = append(old, r.c.mustEntry("proj/.git/"+p))
	}
	gitWork([]string{"branch", "-D", "old"})(mac)
	mac.commitIn("proj", "newer")
	gitWork([]string{"checkout", "-q", "-b", "topic"})(mac)
	r.settle()
	want := mac.refs()

	hub := r.c.base
	hub.SetUnchecked(true)
	invented := old[0]
	invented.Path, invented.Signed = "proj/.git/refs/heads/invented", nil
	for _, en := range append(slices.Clone(old), invented) {
		if _, err := hub.As(en.DeviceID, en.DeviceName).Commit(testCtx(t), testNS,
			contract.CommitRequest{IdempotencyKey: contract.NewULID(time.Now()), Changes: []contract.Change{again(contract.ChangeItem{Path: en.Path, Entry: &en})}}); err != nil {
			t.Fatal(err)
		}
	}
	hub.SetUnchecked(false)
	r.settle()
	for _, d := range r.devs {
		if got := d.refs(); !maps.Equal(got, want) {
			t.Errorf("%s has the refs\n%v\nwant\n%v", d.name, got, want)
		}
		if got := d.gitIn("proj", "symbolic-ref", "HEAD"); got != "refs/heads/topic" {
			t.Errorf("%s stands on %s", d.name, got)
		}
		if out := d.gitIn("proj", "status", "--short"); out != "" {
			t.Errorf("%s: git status says\n%s", d.name, out)
		}
	}
	if got := r.c.remoteContent("proj/.git/refs/heads/main"); got != want["refs/heads/main"]+"\n" {
		t.Errorf("the hub has main at %s, want %s", got, want["refs/heads/main"])
	}
}

// A server packs the repository, so each loose object of the computer is on the computer alone. Then the server begins anew and its pack
// goes: what the commit made here meanwhile needs goes up again, from whichever file has it.
func TestSignedGitAServerPacksAndBeginsAnew(t *testing.T) {
	for i, order := range anewOrders {
		t.Run(order.name, func(t *testing.T) {
			r, here, there := anewRepo(t, "Second", 0, contract.DeviceLaptop, contract.DeviceMachine)
			there.gitIn("proj", "gc", "-q")
			r.settle()
			r.anew(here, there, i, anewWorks[0].do, anewWays[0].do)
		})
	}
}

// A server drops a stash and clears away what nothing names any more, so the text of it is in the objects of the computers alone. When one of them uses
// it again, git finds the object there and writes none. It goes up again all the same, and the commit is whole on every machine (D-1670).
func TestSignedGitAnObjectThatIsUsedAgain(t *testing.T) {
	for _, tc := range []struct {
		name, ref string
		uses      func(d *device, was string)
	}{
		{"its text in a new commit", "main", func(d *device, _ string) {
			d.write("proj/base.txt", "stashed\n")
			d.gitIn("proj", "commit", "-q", "-a", "-m", "after all")
		}},
		{"its text, staged alone", "main", func(d *device, _ string) {
			d.write("proj/base.txt", "stashed\n")
			d.gitIn("proj", "add", "base.txt")
		}},
		{"the old commit gets a branch", "back", func(d *device, was string) { d.gitIn("proj", "branch", "back", was) }},
		{"the branch goes there", "main", func(d *device, was string) { d.gitIn("proj", "reset", "-q", "--hard", was) }},
	} {
		for _, packed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, packed %v", tc.name, packed), func(t *testing.T) {
				r := signedRepo(t)
				mac, server := r.devs[0], r.c.device("Server", contract.DeviceMachine)
				r.devs = append(r.devs, server)
				r.settle()
				server.write("proj/base.txt", "stashed\n")
				gitWork([]string{"stash", "push", "-q"})(server)
				was, blob := server.gitIn("proj", "rev-parse", "refs/stash"), server.gitIn("proj", "rev-parse", "refs/stash:base.txt")
				r.settle()
				if packed { // on the server: of a packed-refs that a computer wrote, all that a server takes out of it keeps a name (keepShown)
					gitWork([]string{"gc", "-q"})(server)
					r.settle()
				}
				atHub := r.c.remotePaths("proj/.git/objects/")
				gitWork([]string{"stash", "drop", "-q"}, []string{"reflog", "expire", "--expire=now", "--all"}, []string{"gc", "-q", "--prune=now"})(server)
				r.settle()
				left := func() (paths []string) {
					for _, p := range r.c.remotePaths("proj/.git/objects/") {
						if holdsObjects(p) && slices.Contains(atHub, p) {
							paths = append(paths, p)
						}
					}
					return paths
				}
				for end := time.Now().Add(5 * gitRetry); len(left()) > 0 && time.Now().Before(end); r.settle() { // a pack goes at a second look
					time.Sleep(gitRetry / 4)
				}
				if paths := left(); len(paths) > 0 {
					t.Fatalf("the hub still has %v, so this shows nothing; packs: %v there, %v here", paths, server.names("proj/.git/objects/pack"), mac.names("proj/.git/objects/pack"))
				}
				if out, err := mac.tryGit("proj", "cat-file", "-p", blob); err != nil || out != "stashed" {
					t.Fatalf("the text is not here any more, so this shows nothing: %v %s", err, out)
				}

				tc.uses(mac, was)
				r.settle()
				for _, d := range r.devs {
					if out, err := d.tryGit("proj", "cat-file", "-p", blob); err != nil || out != "stashed" {
						t.Errorf("%s has the text not among its objects: %v %s", d.name, err, out)
					}
				}
				r.whole("proj", tc.ref, mac.history("proj", tc.ref))
				r.noConflict()
			})
		}
	}
}

// A server that deletes a repository whose branches a computer moved last takes nothing: it stays as a whole, on the server too.
func TestSignedGitAServerDeletesARepository(t *testing.T) {
	for _, packed := range []bool{false, true} {
		t.Run(fmt.Sprintf("packed %v", packed), func(t *testing.T) {
			r := signedRepo(t)
			mac, server := r.devs[0], r.c.device("Server", contract.DeviceMachine)
			r.devs = append(r.devs, server)
			mac.write("other.txt", "stays\n")
			id := mac.commitIn("proj", "of-the-computer")
			if packed {
				gitWork([]string{"gc", "-q"})(mac)
			}
			r.settle()
			want := mac.history("proj", id)
			server.rmRepo("proj")
			r.settle()
			r.saysYes()
			r.whole("proj", "main", want)
			r.noConflict()
		})
	}
}

// A server that deletes a repository whose branches it moved last deletes it everywhere, but no commit of a computer is gone for good:
// the objects of those are in kept/files.
func TestSignedGitAServerDeletesItsRepository(t *testing.T) {
	for _, packed := range []bool{false, true} {
		t.Run(fmt.Sprintf("packed %v", packed), func(t *testing.T) {
			r := signedRepo(t)
			mac, server := r.devs[0], r.c.device("Server", contract.DeviceMachine)
			r.devs = append(r.devs, server)
			mac.write("other.txt", "stays\n")
			id := mac.commitIn("proj", "of-the-computer")
			r.settle()
			want := mac.history("proj", id)
			server.commitIn("proj", "of-the-server")
			server.gitIn("proj", "checkout", "-q", "-b", "topic")
			if packed {
				gitWork([]string{"gc", "-q"})(server)
			}
			r.settle()
			server.rmRepo("proj")
			r.settle()
			r.saysYes()
			for _, d := range r.devs[:2] {
				if d.exists("proj/.git") { // git's own hooks of the computer that made it never sync, and stay there
					if has := d.names("proj/.git"); !slices.Equal(has, []string{"hooks"}) {
						t.Errorf("%s still has the repository: %q", d.name, has)
					}
				}
				if err := os.MkdirAll(filepath.Join(d.root, "back"), 0o755); err != nil {
					t.Fatal(err)
				}
				d.gitIn("back", "init", "-q", "-b", "main")
				files, err := filepath.Glob(filepath.Join(filepath.Dir(d.stateDir), "kept/files/*/proj/.git/objects/*/*"))
				if err != nil || len(files) == 0 {
					t.Fatalf("%s kept no object: %v", d.name, err)
				}
				for _, f := range files {
					data, err := os.ReadFile(f)
					if err != nil {
						t.Fatal(err)
					}
					d.write("back/.git/objects/"+filepath.Base(filepath.Dir(f))+"/"+filepath.Base(f), string(data))
				}
				if got := d.history("back", id); got != want {
					t.Errorf("%s: what was kept has the history\n%s\nwant\n%s", d.name, got, want)
				}
				if out, err := d.fsck(d.abs("back")); err != nil {
					t.Errorf("%s: what was kept is not whole: %v\n%s", d.name, err, out)
				}
			}
		})
	}
}

// saysYes accepts every change of a server that waits for the person, such as the delete of .git/config, on each device.
func (r *repo) saysYes() {
	r.t.Helper()
	for _, d := range r.devs {
		for _, held := range d.s.Reviews(testNS) {
			if err := d.s.AcceptReview(testCtx(r.t), testNS, held.Path); err != nil {
				r.t.Fatal(err)
			}
		}
	}
	r.settle()
}
