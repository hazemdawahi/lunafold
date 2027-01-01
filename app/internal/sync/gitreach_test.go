package sync

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// met are the objects of the repository dir to which something leads there, as hex digits.
func (d *device) met(dir string) (ids []string) {
	d.t.Helper()
	d.onEngine(func(ctx context.Context, e *engine) error {
		w, err := e.walkGit(dir+"/.git", nil)
		defer w.close()
		if err = errors.Join(err, w.from(true, true), w.run(ctx)); err != nil {
			return err
		}
		all := map[string]bool{}
		for id, met := range w.loose {
			if met {
				all[hex.EncodeToString([]byte(id))] = true
			}
		}
		for _, p := range w.packs {
			for i, met := range p.met {
				if met {
					all[hex.EncodeToString(p.idx[gitIdxHeader+i*p.idLen:][:p.idLen])] = true
				}
			}
		}
		ids = slices.Sorted(maps.Keys(all))
		return nil
	})
	return ids
}

// The walk finds what git finds: with loose objects and with packs, in which most objects are written against another one, named by its
// place or by its id, in both kinds of ids, with merges, tags, a stash, a worktree without a branch, something staged and a shallow clone.
func TestGitWalkFindsWhatGitFinds(t *testing.T) {
	t.Parallel()
	d := newCluster(t).device("Mac", contract.DeviceLaptop)
	for _, format := range []string{"sha1", "sha256"} {
		for _, byID := range []bool{false, true} {
			dir := fmt.Sprintf("%s-%v", format, byID)
			d.mkdir(dir)
			d.gitIn(dir, "init", "-q", "-b", "main", "--object-format="+format)
			d.gitIn(dir, "config", "repack.useDeltaBaseOffset", fmt.Sprint(!byID))
			d.gitIn(dir, "config", "maintenance.auto", "false") // git would repack behind the test's back
			text := func(n int) (s string) {
				for i := range 400 {
					s += fmt.Sprintf("line %d of a long file, %d\n", i, max(0, n-i))
				}
				return s
			}
			same := func(when string) {
				t.Helper()
				want := strings.Fields(d.gitIn(dir, "rev-list", "--objects", "--no-object-names", "--all", "--reflog", "--indexed-objects", "HEAD"))
				slices.Sort(want)
				if format == "sha256" { // the index of such a repository is not read (state.md §12)
					want = strings.Fields(d.gitIn(dir, "rev-list", "--objects", "--no-object-names", "--all", "--reflog", "HEAD"))
					slices.Sort(want)
				}
				if got := d.met(dir); !slices.Equal(got, slices.Compact(want)) || len(got) == 0 {
					t.Errorf("%s, %s: the walk met %d objects, git lists %d", dir, when, len(got), len(want))
					for _, id := range want {
						if !slices.Contains(got, id) {
							t.Log("only git:", id, d.gitIn(dir, "cat-file", "-t", id), d.gitIn(dir, "cat-file", "-p", id))
						}
					}
				}
			}
			for i := range 30 {
				folder := fmt.Sprint("deep", i%4)
				if i > 10 && i <= 14 {
					folder = "side" // so that the merge meets no conflict
				}
				d.write(dir+"/folder/"+folder+"/long.txt", text(i))
				d.commitIn(dir, fmt.Sprint("c", i))
				if i == 10 {
					d.gitIn(dir, "checkout", "-q", "-b", "side")
				} else if i == 14 {
					d.gitIn(dir, "checkout", "-q", "main")
				} else if i == 20 {
					d.gitIn(dir, "merge", "-q", "-m", "both", "side")
					d.gitIn(dir, "tag", "-a", "-m", "a tag", "v1")
					d.gitIn(dir, "tag", "-a", "-m", "a tag of a tag", "v2", "v1")
				}
			}
			same("loose")
			d.gitIn(dir, "gc", "-q")
			same("packed")
			d.write(dir+"/c1.txt", "put away\n")
			if out, err := d.tryGit(dir, "stash", "-q"); err != nil && format == "sha1" { // git 2.43 cannot do it with sha256
				t.Fatal(out)
			}
			d.gitIn(dir, "worktree", "add", "-q", "--detach", "../../tree-"+dir, "side")
			if out, err := d.tryGit("../tree-"+dir, "commit", "-q", "--allow-empty", "-m", "without a branch"); err != nil {
				t.Fatal(out)
			}
			d.commitIn(dir, "amended")
			d.gitIn(dir, "commit", "-q", "--amend", "-m", "another one")
			d.write(dir+"/staged.txt", "staged\n")
			d.gitIn(dir, "add", "-A")
			same("both")
			d.gitIn(dir, "repack", "-a", "-d", "-f", "-q", "--depth=50", "--window=50")
			same("packed anew")
			d.gitIn("", "clone", "-q", "--depth=5", "file://"+d.abs(dir), dir+"-shallow")
			dir += "-shallow"
			same("shallow")
		}
	}
}

// git packs the refs while somebody looks: the file of a tag goes, and packed-refs has a line for it. The walk finds the tag in one of the two,
// whenever that happens. Nothing else names its commit, a log neither.
func TestGitWalkWhileGitPacksTheRefs(t *testing.T) {
	needsGit(t)
	t.Parallel()
	d := newCluster(t).device("Mac", contract.DeviceLaptop)
	d.mkdir("proj")
	d.gitIn("proj", "init", "-q", "-b", "main")
	d.commitIn("proj", "one")
	for at, last := 0, false; !last; at++ {
		tag := fmt.Sprint("v", at)
		id := d.gitIn("proj", "commit-tree", "-p", "main", "-m", tag, "main^{tree}")
		d.gitIn("proj", "tag", tag, id)
		reads := 0
		d.onEngine(func(ctx context.Context, e *engine) error {
			w, err := e.walkGit("proj/.git", nil)
			defer w.close()
			if err != nil {
				return err
			}
			if err = w.sources(true, func(name string) error {
				data, err := w.read(name)
				w.names(name, data)
				if reads++; reads == at {
					d.gitIn("proj", "pack-refs", "--all")
				}
				return err
			}); err == nil {
				err = w.run(ctx)
			}
			if !w.loose[unhex(id)] {
				t.Errorf("git packed the refs after %d of the files that name commits were read, and the walk does not find what %s names", at, tag)
			}
			return err
		})
		last = at > reads
	}
}

// Somebody commits, and git packs the refs, in the middle of the look at what another device's deletes would take: it looks again, and what it did
// not see the first time stays. While git never rests, the deletes wait.
func TestGitLooksAgainWhenARefMovedUnderIt(t *testing.T) {
	needsGit(t)
	t.Parallel()
	d := newCluster(t).device("Mac", contract.DeviceLaptop)
	d.mkdir("proj")
	d.gitIn("proj", "init", "-q", "-b", "main")
	d.commitIn("proj", "one")
	id := d.gitIn("proj", "commit-tree", "-p", "main", "-m", "lost and found", "main^{tree}")
	file := "proj/" + objectPath(id)
	n := 0
	names := func() { // what git does under the look
		n++
		d.gitIn("proj", "tag", fmt.Sprint("t", n), id)
	}
	for _, moves := range []int{0, 1, 3, 1000} {
		looks := 0
		d.onEngine(func(ctx context.Context, e *engine) error {
			clear(e.gitLooks)
			led, err := e.whatStays("proj/.git", ledTo{goes: map[string]bool{file: true}}, func() (map[string]bool, error) {
				files, err := e.lookWhatLeads(ctx, "proj/.git", ledTo{goes: map[string]bool{file: true}})
				if looks++; looks <= moves {
					names()
				}
				return files, err
			})
			switch {
			case err != nil:
				return err
			case looks != min(moves, maxGitLooks-1)+1:
				t.Errorf("a ref moved under %d looks: it looked %d times", moves, looks)
			case led.waits != (moves > maxGitLooks):
				t.Errorf("a ref moved under %d looks: the deletes wait %v", moves, led.waits)
			case !led.waits && led.stays(file) != (n > 0):
				t.Errorf("a ref moved under %d looks: the commit stays %v", moves, led.stays(file))
			}
			return nil
		})
	}
}

// A commit in the middle of a branch is not here just now, as while git moves it into a pack. Nobody knows what lies behind it, so all that another
// device deletes stays. In a partial clone something is always missing, and a log names commits that git took away long ago.
func TestGitKeepsWhatMayLieBehindAMissingObject(t *testing.T) {
	needsGit(t)
	t.Parallel()
	d := newCluster(t).device("Mac", contract.DeviceLaptop)
	d.mkdir("proj")
	d.gitIn("proj", "init", "-q", "-b", "main")
	d.gitIn("proj", "config", "core.logAllRefUpdates", "false") // a log would name the first commit too
	for _, name := range []string{"one", "two", "three"} {
		d.commitIn("proj", name)
	}
	first, middle := "proj/"+objectPath(d.gitIn("proj", "rev-parse", "main~2")), "proj/"+objectPath(d.gitIn("proj", "rev-parse", "main~1"))
	look := func(when string, stays, unknown bool) {
		t.Helper()
		d.onEngine(func(ctx context.Context, e *engine) error {
			clear(e.gitLooks)
			led := ledTo{goes: map[string]bool{first: true}}
			got, err := e.whatStays("proj/.git", led, func() (map[string]bool, error) { return e.lookWhatLeads(ctx, "proj/.git", led) })
			if (err != nil) != unknown || got.stays(first) != stays || got.waits {
				t.Errorf("%s: the first commit stays %v, it waits %v, error %v", when, got.stays(first), got.waits, err)
			}
			return nil
		})
	}
	look("all is here", true, false)
	d.mv(middle, "aside")
	look("the second commit is missing", false, true)
	d.write("proj/.git/logs/HEAD", strings.Repeat("0", 40)+" "+strings.Repeat("a", 40)+" A <a@b.c> 1 +0000\tgone\n")
	d.mv("aside", middle)
	look("a log names what is nowhere", true, false)
	d.mv(middle, "aside")
	d.gitIn("proj", "config", "remote.origin.promisor", "true")
	look("a partial clone", false, false)
}

// What a pack says of itself can be wrong: the walk says so, and ends.
func TestGitWalkOfABrokenPack(t *testing.T) {
	t.Parallel()
	d := newCluster(t).device("Mac", contract.DeviceLaptop)
	d.mkdir("proj")
	d.gitIn("proj", "init", "-q", "-b", "main")
	for i := range 12 {
		d.write("proj/long.txt", strings.Repeat(fmt.Sprintln("a line", i/6), 200)+fmt.Sprint(i))
		d.commitIn("proj", fmt.Sprint(i))
	}
	d.gitIn("proj", "gc", "-q")
	whole := d.met("proj")
	pack := ""
	for _, n := range d.names("proj/.git/objects/pack") {
		if strings.HasSuffix(n, ".pack") {
			pack = d.abs("proj/.git/objects/pack/" + n)
		}
	}
	data, err := os.ReadFile(pack)
	if err != nil {
		t.Fatal(err)
	}
	walk := func(name string) (n int, err error) {
		d.onEngine(func(ctx context.Context, e *engine) error {
			w, werr := e.walkGit("proj/.git", nil)
			defer w.close()
			err = errors.Join(werr, w.from(true, true), w.run(ctx))
			for _, p := range w.packs {
				for _, met := range p.met {
					if met {
						n++
					}
				}
			}
			return nil
		})
		return n, err
	}
	broke := 0
	for at := 12; at < len(data); at += 7 {
		bad := slices.Clone(data)
		bad[at] ^= 0xff
		if err := errors.Join(os.Chmod(pack, 0o644), os.WriteFile(pack, bad, 0o644)); err != nil {
			t.Fatal(err)
		}
		if n, err := walk(pack); err != nil {
			broke++
		} else if n > len(whole) {
			t.Errorf("byte %d: %d objects, more than the %d there are", at, n, len(whole))
		}
	}
	if broke == 0 {
		t.Error("no broken pack was noticed")
	}
	for _, cut := range []int{0, 12, 100, len(data) / 2} {
		if err := os.WriteFile(pack, data[:cut], 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := walk(pack); err == nil {
			t.Errorf("a pack cut off at %d bytes is read as whole", cut)
		}
	}
}
