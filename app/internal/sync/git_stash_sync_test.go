package sync

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The stash of git is two files: refs/stash names the newest entry, and logs/refs/stash is the list that `git stash list` shows. Each has a
// winner of its own when two devices stash at once (state.md §12.3).

// stash puts text into a file that git knows on d, stashes that, and returns the commit of the entry.
func (r *repo) stash(d *device, text string) string {
	r.t.Helper()
	d.write("base.txt", text)
	d.git("stash", "push", "-q", "-m", text)
	return d.git("rev-parse", "refs/stash")
}

// stashes are the entries of the stash that git lists on d, the newest one first.
func (d *device) stashes() []string {
	out, err := d.tryGit("", "log", "-g", "--format=%H", "refs/stash", "--")
	if err != nil {
		return nil
	}
	return strings.Fields(out)
}

// noStashLost fails unless each of the entries (name → commit) is in the list on every device, or has a ref of its own there, in which case
// it has one and no more. The lists are the same on all. refs/stash can be left alone, and git lists nothing then: one device took out all
// but one entry, and another one that entry, at the same time. The next stash begins a new list.
func (r *repo) noStashLost(entries map[string]string) {
	r.t.Helper()
	first := r.devs[0].stashes()
	for _, d := range r.devs {
		list := d.stashes()
		if !slices.Equal(list, first) {
			r.t.Errorf("%s lists %v, %s lists %v", d.name, list, r.devs[0].name, first)
		}
		if log, _ := d.read(".git/logs/refs/stash"); strings.Count(log, "\n") != len(list) {
			r.t.Errorf("%s: the log has %d entries, and git lists %d", d.name, strings.Count(log, "\n"), len(list))
		}
		kept := map[string][]string{}
		for _, l := range strings.Split(d.git("for-each-ref", "--format=%(objectname) %(refname)", "refs/lunafold/conflicts"), "\n") {
			if id, ref, ok := strings.Cut(l, " "); ok {
				kept[id] = append(kept[id], ref)
			}
		}
		for name, id := range entries {
			if !slices.Contains(list, id) && len(kept[id]) == 0 {
				r.t.Errorf("%s: the stash %s (%.7s) is in no list and has no ref; the list is %v, kept are %v", d.name, name, id, list, kept)
			}
			if len(kept[id]) > 1 {
				r.t.Errorf("%s: the stash %s is kept %d times: %v", d.name, name, len(kept[id]), kept[id])
			}
		}
		d.git("fsck", "--connectivity-only")
	}
}

// mended waits for a stash that has only its log: git could be at work on the two, so it gets its ref back a while later, by itself.
func (r *repo) mended() {
	r.t.Helper()
	for _, d := range r.devs {
		if log, _ := d.read(".git/logs/refs/stash"); log != "" && len(d.stashes()) == 0 {
			time.Sleep(gitRetry + time.Second)
			r.settle()
			return
		}
	}
}

// git puts the refs into packed-refs now and then, where the file of a ref with the same name hides them. A commit that is kept takes no name
// that another one has there, and each entry of a stash has a name of its own.
func TestGitAKeptNameHidesNothing(t *testing.T) {
	t.Parallel()
	for _, inner := range []string{"refs/stash", "refs/tags/v1", "refs/heads/main"} {
		t.Run(inner, func(t *testing.T) {
			d := newRepo(t, "Mac", "Mac").devs[0]
			at := time.Unix(1_790_000_000, 0)
			commit := func(on, text string) string {
				return d.git("commit-tree", "HEAD^{tree}", "-p", on, "-m", text)
			}
			one, two := commit("HEAD", "one"), commit("HEAD", "two")
			keeps := func(ids ...string) {
				t.Helper()
				for _, id := range ids {
					d.onEngine(func(_ context.Context, e *engine) error { return e.keepCommit(".git/"+inner, id, "Server", at) })
					d.git("pack-refs", "--all")
				}
			}
			keeps(one, two)
			// Somebody goes on with the first one, and it loses once more.
			on := commit(one, "on")
			d.git("update-ref", keptRef(inner, "Server", one, keptDigits, at), on)
			d.git("pack-refs", "--all")
			keeps(one, two)
			has := strings.Fields(d.git("for-each-ref", "--format=%(objectname)"))
			for name, id := range map[string]string{"the first": one, "the second": two, "what came after the first": on} {
				if !slices.Contains(has, id) {
					t.Errorf("%s (%.7s) has no name any more: %s", name, id, d.git("for-each-ref"))
				}
			}
		})
	}
}

// Two devices stash at once, each once. git lists one of the two, and the other one has a ref, whoever wins and wherever the ref of it stands.
func TestGitBothStashOnce(t *testing.T) {
	t.Parallel()
	for name, order := range orders {
		for _, packs := range []string{"", "packs before", "packs after"} {
			t.Run(name+", "+packs, func(t *testing.T) {
				r := newRepo(t, "Mac", "Mac", "Server", "Laptop")
				mac, server := r.devs[0], r.devs[1]
				entries := map[string]string{"Mac": r.stash(mac, "of Mac"), "Server": r.stash(server, "of Server")}
				if packs == "packs before" {
					server.git("pack-refs", "--all")
				}
				for _, i := range order {
					r.devs[i].flush()
				}
				if packs == "packs after" {
					server.git("pack-refs", "--all")
				}
				r.settle()
				r.noStashLost(entries)
				// The next one hides nothing.
				entries["Mac, later"] = r.stash(mac, "later")
				r.settle()
				r.noStashLost(entries)
			})
		}
	}
}

// The answer to a stash is lost after each of its commits in turn, and another device stashes, or stashes and takes it back, before the rest
// comes.
func TestGitAStashThatComesInPieces(t *testing.T) {
	t.Parallel()
	for _, back := range []bool{false, true} {
		for at := range 4 {
			t.Run(fmt.Sprintf("commit %d, taken back %v", at, back), func(t *testing.T) {
				r := newRepo(t, "Mac", "Mac", "Server")
				mac, server := r.devs[0], r.devs[1]
				entries := map[string]string{"one": r.stash(server, "one"), "two": r.stash(server, "two")}
				left := at
				server.onCommit(func(req contract.CommitRequest) error {
					if left--; left >= 0 {
						return nil
					}
					return contract.NewError(contract.CodeUnavailable, "the line is cut")
				})
				_, _ = server.s.Flush(testCtx(t), testNS)
				server.onCommit(nil)
				mac.apply()
				mine := r.stash(mac, "of Mac")
				if back {
					mac.git("stash", "pop", "-q")
					mac.git("checkout", "-q", "--", "base.txt")
				} else {
					entries["of Mac"] = mine
				}
				mac.flush()
				r.settle()
				r.noStashLost(entries)
			})
		}
	}
}

// One device takes an entry out of the middle of the list, and another one takes all of them: whichever comes first, git shows what is left.
func TestGitAStashIsTakenOnBoth(t *testing.T) {
	t.Parallel()
	for name, order := range orders {
		t.Run(name, func(t *testing.T) {
			r := newRepo(t, "Mac", "Mac", "Server")
			mac, server := r.devs[0], r.devs[1]
			r.stash(mac, "one")
			two := r.stash(mac, "two")
			r.settle()
			server.git("stash", "drop", "-q", "stash@{1}")
			mac.git("stash", "clear")
			for _, i := range order {
				r.devs[i].flush()
			}
			r.settle()
			r.mended()
			if list := mac.stashes(); len(list) > 0 && !slices.Equal(list, []string{two}) {
				t.Errorf("the list is %v, want %s or nothing", list, two)
			}
			r.noStashLost(nil)
		})
	}
}

// Devices stash, take entries back, pack and commit in any order, while answers get lost and devices start again. No entry goes that nobody
// took out, git lists the same on all, and none is kept twice. STASH_SEEDS=<from>-<to>.
func TestGitStashesInAnyOrder(t *testing.T) {
	t.Parallel()
	first, last := uint64(1), uint64(12)
	if v := os.Getenv("STASH_SEEDS"); v != "" {
		if _, err := fmt.Sscanf(v, "%d-%d", &first, &last); err != nil {
			t.Fatal(err)
		}
	}
	for seed := first; seed <= last; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			rnd := rand.New(rand.NewPCG(seed, 23))
			r := newRepo(t, "Mac", []string{"Mac", "Server", "Laptop"}[:2+seed%2]...)
			entries, names := map[string]string{}, map[string]string{}
			var log []string
			defer func() {
				if t.Failed() {
					t.Log(strings.Join(log, "\n"))
					for _, d := range r.devs {
						t.Logf("%s: waits %v", d.name, d.s.PendingPaths(testNS))
					}
				}
			}()
			say := func(d *device, f string, a ...any) { log = append(log, d.name+" "+fmt.Sprintf(f, a...)) }
			for n := range 30 {
				d := r.devs[rnd.IntN(len(r.devs))]
				switch k := rnd.IntN(12); {
				case k < 3:
					name := fmt.Sprintf("%d of %s", n, d.name)
					entries[name] = r.stash(d, name)
					names[entries[name]] = name
					say(d, "stashes %d: %.7s", n, entries[name])
				case k < 5:
					had := d.stashes()
					if len(had) == 0 {
						continue
					}
					at := rnd.IntN(len(had))
					if k == 3 {
						at = 0
					}
					d.git("stash", "drop", "-q", fmt.Sprintf("stash@{%d}", at))
					delete(entries, names[had[at]])
					say(d, "drops %s", names[had[at]])
				case k == 5:
					d.git("pack-refs", "--all")
					say(d, "packs")
				case k == 6:
					d.commit(fmt.Sprint("c", n))
					say(d, "commits")
				case k == 7:
					left := rnd.IntN(3)
					keep := rnd.IntN(2) == 0
					d.onCommit(func(req contract.CommitRequest) error {
						if left--; left >= 0 {
							return nil
						}
						if keep {
							_, _ = d.st.Storage.Commit(testCtx(t), testNS, req)
						}
						return contract.NewError(contract.CodeUnavailable, "the line is cut")
					})
					_, err := d.s.Flush(testCtx(t), testNS)
					d.onCommit(nil)
					say(d, "is cut off after some commits, the last one stored %v: %v", keep, err)
				case k == 8:
					d.restart()
					say(d, "starts again")
				case k == 9:
					d.st.FailNext("Changes", contract.NewError(contract.CodeFeedExpired, "too old"))
					_, err := d.s.Apply(testCtx(t), testNS)
					say(d, "reads all again: %v", err)
				case k == 10:
					d.apply()
					say(d, "applies")
				default:
					d.flush()
					say(d, "flushes")
				}
				if rnd.IntN(8) == 0 {
					time.Sleep(20 * time.Millisecond)
				}
			}
			r.settle()
			r.mended()
			r.noStashLost(entries)
		})
	}
}
