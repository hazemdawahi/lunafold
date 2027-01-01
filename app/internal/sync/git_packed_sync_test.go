package sync

import (
	"cmp"
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	gosync "sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The order in which git writes packed-refs and takes the files of the refs away, a packed-refs that another device deletes, and refs that
// cannot go up (state.md §12.2, §12.3).

// named fails unless every device has the same refs and a whole repository, in which a ref leads to each of ids.
func (r *repo) named(ids ...string) {
	r.t.Helper()
	first := ""
	for _, d := range r.devs {
		refs := d.git("for-each-ref", "--format=%(refname) %(objectname)")
		if first = cmp.Or(first, refs); refs != first {
			r.t.Errorf("%s has other refs:\n%s\nthan %s:\n%s", d.name, refs, r.devs[0].name, first)
		}
		all := d.git("rev-list", "--all")
		for _, id := range ids {
			if !strings.Contains(all, id) {
				r.t.Errorf("%s: no ref leads to %s:\n%s", d.name, id, refs)
			}
		}
		// A log, and git's list of commits in objects/info, may name a commit that git took away. No ref leads there.
		if out, err := d.tryGit("", "-c", "core.commitGraph=false", "fsck", "--no-dangling", "--no-reflogs"); err != nil {
			r.t.Errorf("%s: the repository is not whole: %v\n%s", d.name, err, out)
		}
	}
}

// makes makes a commit on ref, which is not checked out.
func (d *device) makes(ref, what string) string {
	d.t.Helper()
	id := d.git("commit-tree", "-p", "main", "-m", what, "main^{tree}")
	d.git("update-ref", ref, id)
	return id
}

// The hub has room for one of two branches whose names differ only in capitals (state.md §5.3). The other one stays as git has it, under its
// name and once. When git packs it, the others have its commit too. Its person hears of it, and it goes up by itself when the first one goes.
// A disk that takes both for one name, as on a Mac or a PC, never has two such files. There a folder gets the name that the space has.
func TestGitBranchesThatDifferInCapitals(t *testing.T) {
	folds := diskOpens(t, "a", "A")
	for _, names := range [][2]string{{"Fix", "fix"}, {"Feature/a", "feature/b"}} {
		for _, maker := range []string{"Server", "Mac"} { // of the first one
			for _, packed := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s of %s, packed %v", names[0], maker, packed), func(t *testing.T) {
					if folds && maker == "Server" {
						t.Skip("this disk has one place for both")
					}
					r := newRepo(t, "Mac", "Mac", "Server")
					mac, server := r.devs[0], r.devs[1]
					first := map[string]*device{"Mac": mac, "Server": server}[maker]
					one := first.makes("refs/heads/"+names[0], "one")
					first.flush()
					two := server.makes("refs/heads/"+names[1], "two")
					if packed {
						server.git("pack-refs", "--all")
					}
					r.settle()
					refs := server.git("for-each-ref", "--format=%(refname:short)")
					if n := strings.Count(refs, "\n") + 1; !folds && (n != 3 || !strings.Contains(refs, names[1])) {
						t.Errorf("Server has the refs\n%s", refs)
					}
					second := names[1]
					if folds {
						second = strings.Replace(second, "feature/", "Feature/", 1)
					}
					told := server.warnings(contract.WarnInvalidName)
					if second != names[1] {
						if r.named(two); len(told) != 0 {
							t.Errorf("Server says %v", told)
						}
					} else if len(told) != 1 || told[0].Details["path"] != ".git/refs/heads/"+names[1] || told[0].Details["rule"] != "case_conflict" ||
						!strings.HasPrefix(".git/refs/heads/"+names[0], fmt.Sprint(told[0].Details["existing"])) {
						t.Errorf("Server says %v", told)
					}
					if !folds {
						three := server.git("commit-tree", "-p", two, "-m", "three", "main^{tree}")
						server.git("update-ref", "refs/heads/"+names[1], three)
						server.git("pack-refs", "--all")
						r.settle()
						r.named(one, two, three)
						two = three
					}
					mac.git("branch", "-D", names[0])
					r.settle()
					r.named(two)
					// Where both are one name, packed-refs alone can have it: then nothing moved.
					if !(folds && packed) && !r.c.exists(".git/refs/heads/"+names[1]) && !r.c.exists(".git/refs/heads/"+second) {
						t.Error("the second branch does not go up though its place is free")
					}
					if told := server.warnings(contract.WarnInvalidName); len(told) != 0 {
						t.Errorf("Server still says %v", told)
					}
				})
			}
		}
	}
}

// `git pack-refs` writes packed-refs first and takes the files of the branches away after that. A look in between finds both, and packed-refs
// waits all the same, as the branch is not on its way in a file (D-1480).
func TestGitPackedRefsWaitUntilGitIsThrough(t *testing.T) {
	for _, before := range []bool{false, true} {
		for _, prunes := range []bool{false, true} {
			t.Run(fmt.Sprintf("packed before %v, takes the file away %v", before, prunes), func(t *testing.T) {
				r := newRepo(t, "Mac", "Mac", "Server")
				mac := r.devs[0]
				if before {
					mac.git("pack-refs", "--all")
					r.settle()
				}
				id := mac.commit("more")
				mac.git("pack-refs", "--all", "--no-prune")
				mac.onEngine(func(ctx context.Context, e *engine) error {
					return e.scanRound(ctx, false, []string{".git/packed-refs"}, stepBackground)
				})
				if prunes {
					mac.remove(".git/refs/heads/main")
				}
				r.settle()
				r.want(map[string]string{"main": id})
				packed, _ := mac.read(".git/packed-refs")
				eventually(t, 20*time.Second, "packed-refs at the hub", func() bool {
					mac.flush()
					en, there := r.c.entry(".git/packed-refs")
					return there && en.ContentID == digestBytes([]byte(packed)).ContentID
				})
				r.settle()
				r.named(id)
			})
		}
	}
}

// The file of a branch says what packed-refs says, and did not go up yet. git takes that file away with its next pack, also long after the first
// one. So packed-refs waits for the file, and then another device's version of the branch does not count as newer.
func TestGitPackedRefsWaitForAFileThatDidNotGo(t *testing.T) {
	for _, authority := range []string{"Mac", "Server"} {
		for _, anew := range []bool{false, true} {
			t.Run(fmt.Sprintf("the authority is %s, Server begins anew %v", authority, anew), func(t *testing.T) {
				r := newRepo(t, authority, "Mac", "Server")
				mac, server := r.devs[0], r.devs[1]
				mac.git("pack-refs", "--all")
				r.settle()
				if anew {
					server.remove(".git")
					server.git("init", "-q", "-b", "main")
					server.flush()
				}
				atHub := func(rel string) bool {
					text, _ := mac.read(rel)
					en, there := r.c.entry(rel)
					return there && en.ContentID == digestBytes([]byte(text)).ContentID
				}
				var mine, theirs string
				mac.onEngine(func(ctx context.Context, e *engine) error {
					mine = mac.commit("of Mac")
					mac.git("pack-refs", "--all", "--no-prune")
					time.Sleep(gitRetry + 100*time.Millisecond) // git has nothing to do any more
					err := e.scanRound(ctx, false, []string{".git/packed-refs"}, stepBackground)
					if atHub(".git/packed-refs") && !atHub(".git/refs/heads/main") {
						t.Error("packed-refs is at the hub before the branch that moved")
					}
					mac.git("pack-refs", "--all")
					theirs = server.commit("of Server")
					server.flush()
					return err
				})
				r.settle()
				r.named(mine, theirs)
				eventually(t, 20*time.Second, "packed-refs at the hub", func() bool { r.settle(); return atHub(".git/packed-refs") })
			})
		}
	}
}

// Another device deletes packed-refs, in which it had nothing of its own. Here git keeps every branch in that file alone.
func TestGitDeletedPackedRefsTakeNoBranch(t *testing.T) {
	for _, authority := range []string{"Mac", "Server"} {
		t.Run("the authority is "+authority, func(t *testing.T) {
			r := newRepo(t, authority, "Mac", "Server")
			mac, server := r.devs[0], r.devs[1]
			id := mac.makes("refs/heads/fix", "of Mac")
			r.settle()
			mac.git("pack-refs", "--all")
			r.settle()
			if mac.exists(".git/refs/heads/fix") || !server.exists(".git/refs/heads/fix") {
				t.Fatal("the branch is a file on Mac, or none on Server")
			}
			server.remove(".git/packed-refs")
			r.settle()
			r.want(map[string]string{"main": r.base, "fix": id})
			if mac.exists(".git/packed-refs") {
				t.Error("Mac still has packed-refs")
			}
			r.named(id)
		})
	}
}

// Lunafold reads packed-refs to give a branch its file, and before it writes that file git commits and packs once more, or the repository is
// thrown away: what was read is not written any more.
func TestGitGivesOnlyWhatPackedRefsStillSays(t *testing.T) {
	for _, gone := range []bool{false, true} {
		t.Run(fmt.Sprintf("the repository is gone %v", gone), func(t *testing.T) {
			r := newRepo(t, "Mac", "Mac", "Server")
			mac, last := r.devs[0], ""
			mac.makes("refs/heads/fix", "one")
			mac.git("pack-refs", "--all")
			mac.onEngine(func(_ context.Context, e *engine) error {
				f, err := e.packedRefs(".git")
				if err != nil {
					return err
				}
				if gone {
					mac.rmRepo(".git")
				} else {
					last = mac.makes("refs/heads/fix", "two")
					mac.git("pack-refs", "--all")
				}
				return e.giveFile(".git", "refs/heads/fix", f, nil)
			})
			if gone {
				if mac.exists(".git/refs/heads/fix") {
					t.Error("a branch is back in a repository that was thrown away")
				}
				return
			}
			r.settle()
			r.want(map[string]string{"main": r.base, "fix": last})
		})
	}
}

var oneDownload gosync.Mutex

// Mac's new commit stands in packed-refs alone, and git packs once more in the moment in which Server's version of the branch is written.
func TestGitPacksWhileTheOthersBranchIsWritten(t *testing.T) {
	for _, authority := range []string{"Mac", "Server"} {
		for _, pack := range [][]string{{"pack-refs", "--all"}, {"gc", "-q"}} {
			t.Run(pack[0]+", the authority is "+authority, func(t *testing.T) {
				r := newRepo(t, authority, "Mac", "Server")
				mac, server := r.devs[0], r.devs[1]
				ids := []string{mac.commit("mac " + authority + pack[0]), server.commit("server " + authority + pack[0])}
				mac.git("pack-refs", "--all")
				server.flush()
				content, _ := refFile(ids[1])
				packs := gosync.OnceFunc(func() { _, _ = mac.tryGit("", pack...) })
				hook := downloadHook(func(data []byte) {
					if string(data) == string(content) {
						packs()
					}
				})
				oneDownload.Lock() // the hook sees the downloads of all tests that run now
				onDownload.Store(&hook)
				mac.apply()
				onDownload.Store(nil)
				oneDownload.Unlock()
				r.settle()
				r.named(ids...)
			})
		}
	}
}

// git writes packed-refs again between Lunafold's write of it and the record that this one makes. What git packed there is not agreed on with
// anybody, and goes up as a file.
func TestGitPackedAgainBeforeTheRecord(t *testing.T) {
	for _, authority := range []string{"Mac", "Server"} {
		t.Run("the authority is "+authority, func(t *testing.T) {
			r := newRepo(t, authority, "Mac", "Server")
			mac, server := r.devs[0], r.devs[1]
			mac.git("pack-refs", "--all")
			r.settle()
			var ids []string
			server.onEngine(func(_ context.Context, e *engine) error {
				made := *e.recs[".git/packed-refs"]
				made.Refs = nil // as recordEntry and committed make a new one
				ids = append(ids, server.makes("refs/heads/fix", "of Server"))
				server.git("pack-refs", "--all")
				e.setRec(".git/packed-refs", &made)
				return nil
			})
			ids = append(ids, mac.makes("refs/heads/fix", "of Mac"))
			mac.flush()
			r.settle()
			r.named(ids...)
		})
	}
}

// A ref names a commit that is nowhere: its repository was thrown away in the middle of something. On another device git gc would fail for it.
// It stays here and its person hears its name. When the commit is there again, it goes up.
func TestGitBranchOfNoCommitStaysHere(t *testing.T) {
	r := newRepo(t, "Mac", "Mac", "Server")
	mac, server := r.devs[0], r.devs[1]
	id, ref := mac.git("commit-tree", "-p", "main", "-m", "lost", "main^{tree}"), ".git/refs/heads/lost"
	mac.mv(objectPath(id), "../kept")
	mac.write(ref, id+"\n")
	r.settle()
	eventually(t, 20*time.Second, "word of the branch", func() bool {
		mac.flush()
		told := mac.warnings(contract.WarnInvalidName)
		return len(told) == 1 && told[0].Details["path"] == ref && told[0].Details["rule"] == "commit_missing"
	})
	r.settle()
	if r.c.exists(ref) {
		t.Error("the branch is at the hub, and nobody has its commit")
	}
	server.git("gc", "-q")
	next := mac.commit("next") // the rest goes on, also the objects that git deletes
	mac.git("reflog", "expire", "--expire=now", "--all")
	r.settle()
	r.devs = r.devs[1:]
	r.want(map[string]string{"main": next})
	r.devs = []*device{mac, server}
	mac.mkdir(filepath.Dir(objectPath(id)))
	mac.mv("../kept", objectPath(id))
	mac.flush()
	r.settle()
	r.named(id, next)
	if told := mac.warnings(contract.WarnInvalidName); len(told) != 0 {
		t.Errorf("Mac still says %v", told)
	}
}

// As TestGitBackAgainTakesTheOthersMove, and git packs the ref then: no file is here, and packed-refs says what the two had before. A tag that
// both made never had a file at the hub. The one from here is kept.
func TestGitBackAgainAndPackedTakesTheOthersMove(t *testing.T) {
	for _, authority := range []string{"Mac", "Server"} {
		for _, pack := range [][]string{{"pack-refs", "--all"}, {"gc", "-q"}} {
			for _, ref := range []string{"refs/heads/main", "refs/tags/v1"} {
				t.Run(fmt.Sprintf("%s, %s, the authority is %s", ref, pack[0], authority), func(t *testing.T) {
					r := newRepo(t, authority, "Mac", "Server")
					mac, server := r.devs[0], r.devs[1]
					ids := []string{server.makes(ref, "of Server")}
					server.flush()
					if of := mac.makes(ref, "of Mac"); ref == "refs/tags/v1" {
						ids = append(ids, of)
					}
					mac.apply()
					if ref == "refs/heads/main" {
						mac.git("update-ref", ref, r.base)
					}
					mac.git(pack...)
					r.settle()
					r.named(ids...)
					if got := mac.git("rev-parse", ref); got != ids[0] {
						t.Errorf("%s is %s, want that of Server, %s", ref, got, ids[0])
					}
				})
			}
		}
	}
}

// git was stopped between the two files of a pack: a .pack lies here without its list, and nobody can read it. Nothing waits for it, though a
// log names a commit that nobody has any more.
func TestGitPackWithoutItsListHoldsNothingUp(t *testing.T) {
	r := newRepo(t, "Mac", "Mac", "Server")
	mac, server := r.devs[0], r.devs[1]
	server.git("gc", "-q")
	packs := server.packs("")
	data, _ := server.read(".git/objects/pack/" + packs[0] + ".pack")
	server.write(".git/objects/pack/pack-"+strings.Repeat("ab", 20)+".pack", data)
	r.settle()
	id := mac.makes("refs/heads/fix", "gone")
	mac.git("update-ref", "refs/heads/fix", r.base)
	mac.remove(objectPath(id))
	next := mac.commit("next")
	r.settle()
	mac.git("-c", "gc.reflogExpire=never", "-c", "gc.reflogExpireUnreachable=never", "repack", "-a", "-d", "-q")
	r.settle()
	r.named(next)
	for _, d := range r.devs {
		if d.exists(objectPath(next)) {
			t.Errorf("%s still has the loose object that git packed", d.name)
		}
	}
}

// git commits and packs on every device while the syncs run, also in the middle of a look at the disk. In the end the devices agree, and each
// commit that nobody threw away is on a branch of all of them. LUNAFOLD_GIT_TEST_SEEDS=<from>-<to> runs more stories. From 100 on, people also
// throw whole repositories away there, several within a second. Then the devices can wait gitLockMaxWaitMs for a commit that is nowhere any more.
func TestGitWorksBesideTheSyncs(t *testing.T) {
	first, last := uint64(1), uint64(2)
	if v := os.Getenv("LUNAFOLD_GIT_TEST_SEEDS"); v != "" {
		if _, err := fmt.Sscanf(v, "%d-%d", &first, &last); err != nil {
			t.Fatal(err)
		}
	}
	for seed := first; seed <= last; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) { gitLive(t, seed) })
	}
}

func gitLive(t *testing.T, seed uint64) {
	names := []string{"Mac", "Server", "Laptop"}[:2+seed%2]
	w := &gitWorld{repo: newRepo(t, names[seed%uint64(len(names))], names...), rnd: rand.New(rand.NewPCG(seed, 13)),
		made: map[string]string{}, dropped: map[string]string{}, before: map[string]string{}}
	began := time.Now()
	say := func(f string, a ...any) {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.log = append(w.log, fmt.Sprintf("%6.2f ", time.Since(began).Seconds())+fmt.Sprintf(f, a...))
	}
	defer func() {
		if t.Failed() {
			t.Log(strings.Join(w.log, "\n") + "\n" + w.waits())
		}
	}()
	done := make(chan bool)
	for i, d := range w.devs {
		rnd := rand.New(rand.NewPCG(seed, uint64(100+i)))
		go func() {
			defer func() { done <- true }()
			for step := range 40 {
				time.Sleep(time.Duration(rnd.IntN(60)) * time.Millisecond)
				switch k := rnd.IntN(12); {
				case k == 0:
					_, err := d.tryGit("", "pack-refs", "--all")
					say("%s: pack-refs, %v", d.name, err)
				case k == 1:
					out, err := d.tryGit("", "gc", "-q")
					say("%s: gc, %v %.80q", d.name, err, out)
				case k == 2 && step > 5 && rnd.IntN(2) == 0 && seed >= 100:
					say("%s: begins anew: %v", d.name, w.beginsAnew(d))
				default:
					ref := "refs/heads/" + []string{"main", "main", "fix0", "fix1"}[rnd.IntN(4)]
					say("%s: a commit on %s: %s", d.name, ref, w.commitOn(d, ref, step))
				}
			}
		}()
	}
	for left := len(w.devs); left > 0; {
		select {
		case <-done:
			left--
		default:
			d := w.devs[w.pick(len(w.devs))]
			if w.pick(2) == 0 {
				_, _ = d.s.Flush(testCtx(t), testNS)
			} else {
				_, _ = d.s.Apply(testCtx(t), testNS)
			}
			say("%s: a sync ended", d.name)
		}
	}
	w.settle()
	w.joins()
	var ids []string
	for id := range w.made {
		if w.dropped[id] == "" {
			ids = append(ids, id)
		}
	}
	w.named(ids...)
}

// waits lists what still waits on each device.
func (w *gitWorld) waits() string {
	var out strings.Builder
	for _, d := range w.devs {
		d.onEngine(func(_ context.Context, e *engine) error {
			fmt.Fprintf(&out, "%s: left %.600v, again %.600v\n", d.name, e.left, e.urgentLater)
			for _, c := range e.pending[:min(len(e.pending), 12)] {
				fmt.Fprintf(&out, "   to send: %s %s\n", c.op, c.path)
			}
			n := 0
			for p, it := range e.deferred {
				if n++; n <= 12 || !gitObject(p) {
					fmt.Fprintf(&out, "   to take: %s %s, version %d, tried %d times in %.1f s\n", it.op, p, it.seq, it.tries, time.Since(it.since).Seconds())
				}
			}
			for repo, m := range e.gitMissing {
				fmt.Fprintf(&out, "   missing in %s: %v\n", repo, m.files)
			}
			for p, came := range e.gitNewer {
				r := e.recs[p]
				k, _ := e.stamps.at(p)
				en, _ := w.c.base.Entry(testNS, p)
				fmt.Fprintf(&out, "   ZZ newer %s: came seq %d %.1f s ago, record %v", p, came.seq, e.clock().Now().Sub(came.at).Seconds(), r != nil)
				if r != nil {
					fmt.Fprintf(&out, " version %d content %.8s local %v", r.Version, r.ContentID, r.observed())
				}
				fmt.Fprintf(&out, "; K stamp %d by %s sum %.8s; hub version %d content %.8s by %s", k.Stamp, k.By, k.Sum, en.Version, en.ContentID, en.DeviceID)
				if en.Signed != nil {
					fmt.Fprintf(&out, " stamp %d before %d", en.Signed.Stamp, en.Signed.Before)
				}
				fmt.Fprintf(&out, "; review %v later %v\n", e.reviewHeld(p), e.comesLater(p))
			}
			for p := range e.refetch {
				fmt.Fprintf(&out, "   ZZ refetch %s names %v\n", p, e.namesObjects(".git", p))
			}
			for p, at := range e.gitWait {
				fmt.Fprintf(&out, "   ZZ gitWait %q %v\n", p, at)
			}
			for p, h := range e.inUse {
				fmt.Fprintf(&out, "   ZZ inUse %s tries %d, next in %.1f s\n", p, h.tries, h.next.Sub(e.clock().Now()).Seconds())
			}
			for _, n := range e.dirNames(".git/objects/pack") {
				p := ".git/objects/pack/" + n
				if e.recs[p] == nil {
					st, err := e.lstatPath(p)
					_, late := e.deferred[p]
					en, known := w.c.base.Entry(testNS, p)
					fmt.Fprintf(&out, "   ZZ pack without record %s kind %v size %d err %v; excluded %v, deferred %v, pending %v, refused %v, held now %v; at the hub %v %d\n", p, st.Kind, st.Size, err,
						e.upRules.decide(p, false).excluded, late, slices.ContainsFunc(e.pending, func(c change) bool { return c.path == p }), e.refused[p].rule, e.heldNow(e.localPath(p)), known, en.Version)
				}
			}
			for k := range e.gitWait {
				ref, ok := strings.CutPrefix(k, "commit\x00")
				if !ok {
					continue
				}
				data, _ := e.fs.readFile(e.localPath(ref), maxRefBytes)
				if id := strings.TrimSpace(string(data)); isObjectID(id) {
					p := objectPath(id)
					st, err := e.lstatPath(p)
					fmt.Fprintf(&out, "   ZZ commit %s of %s: kind %v err %v, record %v, pending %v, hub %v, new pack %v, nowhere %v\n", id, ref, st.Kind, err, e.recs[p] != nil, slices.ContainsFunc(e.pending, func(c change) bool { return c.path == p }),
						e.hubHas(p), e.newPack(".git/objects"), e.nowhere(".git", id))
				}
			}
			for p := range e.unsent {
				fmt.Fprintf(&out, "   ZZ unsent %s\n", p)
			}
			fmt.Fprintf(&out, "   ZZ led %v waits %v all %v goes %d unsettled %v\n", len(e.gitLed), e.gitLed[".git"].waits, e.gitLed[".git"].all, len(e.gitLed[".git"].goes), e.unsettled(".git"))
			return nil
		})
	}
	return out.String()
}

// commitOn makes a commit on ref with git's own check that nobody else moved it in between, and gives its id or what git said.
func (w *gitWorld) commitOn(d *device, ref string, step int) string {
	old, _ := d.tryGit("", "rev-parse", "--verify", "-q", ref)
	tree, err := d.tryGit("", "mktree")
	if err != nil {
		return tree
	}
	args, before := []string{"commit-tree", "-m", fmt.Sprintf("%d of %s", step, d.name), tree}, ""
	if isObjectID(old) {
		args, before = append(args, "-p", old), old
	} else {
		old = strings.Repeat("0", 40)
	}
	id, err := d.tryGit("", args...)
	if err != nil {
		return id
	}
	if out, err := d.tryGit("", "update-ref", "--create-reflog", ref, id, old); err != nil {
		return out
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.made[id], w.before[id] = d.name, before
	return id + " after " + old
}

// beginsAnew throws the repository of d away at once, with all that a ref or a log in it named and all that d made, and begins another. A
// branch that came is thrown away with all before it, also when a commit of it was still on its way and git stops there.
func (w *gitWorld) beginsAnew(d *device) error {
	aside := fmt.Sprintf("%s-gone-%d", d.root, time.Now().UnixNano())
	if err := os.Rename(d.abs(".git"), aside); err != nil {
		return err
	}
	was, _ := d.tryGit("", "--git-dir="+aside, "--work-tree=.", "rev-list", "--ignore-missing", "--all", "--reflog")
	refs, _ := d.tryGit("", "--git-dir="+aside, "--work-tree=.", "for-each-ref", "--format=%(objectname)")
	w.mu.Lock()
	for _, id := range strings.Fields(was + " " + refs) {
		for ; id != ""; id = w.before[id] {
			w.dropped[id] = d.name
		}
	}
	for id, by := range w.made {
		if by == d.name {
			w.dropped[id] = by
		}
	}
	w.mu.Unlock()
	_, err := d.tryGit("", "init", "-q", "-b", "main")
	return err
}

// afterPacked has the file of a ref with the commit id land on d only after its packed-refs did.
func afterPacked(d *device, packed, id string) {
	wait := downloadHook(func(data []byte) {
		for n := 0; string(data) == id+"\n" && !d.exists(packed) && n < 500; n++ {
			time.Sleep(10 * time.Millisecond)
		}
	})
	onDownload.Store(&wait)
	d.t.Cleanup(func() { onDownload.Store(nil) })
}

// git packed a branch, and then came more commits. Another device gets both in one pull, packed-refs first: that one names the older commit, and
// it is no work of this device.
func TestGitABranchThatWasPackedAndWentOnComesInOnePull(t *testing.T) {
	c := newCluster(t)
	r := &repo{t: t, c: c, devs: []*device{c.device("Mac", contract.DeviceLaptop), c.device("Desk", contract.DeviceLaptop)}}
	mac, desk := r.devs[0], r.devs[1]
	mac.git("init", "-q", "-b", "main")
	base := mac.commit("base")
	r.settle()
	desk.stop()
	mac.git("checkout", "-q", "-b", "feature/x")
	mac.commit("one")
	mac.flush()
	mac.git("pack-refs", "--all")
	mac.flush()
	mac.commit("two")
	three := mac.commit("three")
	mac.flush()
	afterPacked(desk, ".git/packed-refs", three)
	desk.start()
	r.settle()
	r.want(map[string]string{"main": base, "feature/x": three})
	r.told()
	for _, d := range r.devs {
		if got := d.git("status", "--porcelain"); got != "" {
			t.Errorf("%s: git status says %q", d.name, got)
		}
	}
}

// The same with the branch of a linked worktree: its HEAD came in that pull too, so nobody works there on this device.
func TestGitAWorktreeWhoseBranchWasPackedComesInOnePull(t *testing.T) {
	c := newCluster(t)
	r := &repo{t: t, c: c, devs: []*device{c.device("Mac", contract.DeviceLaptop)}}
	mac := r.devs[0]
	mac.mkdir("proj")
	mac.gitIn("proj", "init", "-q", "-b", "main")
	mac.commitIn("proj", "base")
	mac.relativePaths("proj")
	mac.gitIn("proj", "worktree", "add", "-q", "-b", "feature/y", "../proj-tree")
	mac.commitIn("proj-tree", "one")
	mac.gitIn("proj", "pack-refs", "--all")
	two := mac.commitIn("proj-tree", "two")
	r.settle()
	refs := mac.gitIn("proj", "for-each-ref")
	desk := c.device("Desk", contract.DeviceLaptop, func(cfg *deviceConfig) {
		cfg.before = func(d *device) { afterPacked(d, "proj/.git/packed-refs", two) }
	})
	r.devs = append(r.devs, desk)
	r.settle()
	r.told()
	for _, d := range r.devs {
		if got := d.gitIn("proj", "for-each-ref"); got != refs {
			t.Errorf("%s has the refs\n%s\nwant\n%s", d.name, got, refs)
		}
		if got := d.gitIn("proj-tree", "symbolic-ref", "HEAD") + d.gitIn("proj-tree", "status", "--porcelain"); got != "refs/heads/feature/y" {
			t.Errorf("%s: the worktree stands on %q", d.name, got)
		}
	}
}
