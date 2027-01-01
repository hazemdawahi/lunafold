package sync

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A server gets only the projects that are used on it (contracts/server-projects.md). Each test has a computer, Mac, with
// the whole folder, and a server, Srv, with a list.

func withUsed() deviceOption { return func(c *deviceConfig) { c.onlyUsed = true } }

type usedRig struct {
	t    *testing.T
	c    *cluster
	a, s *device
}

// head is what makes a folder a repository.
const head = "ref: refs/heads/main\n"

// newUsedRig gives the Mac files, sends them, and starts a server without any project. A path that ends with ".git" is a repository.
func newUsedRig(t *testing.T, files ...string) *usedRig { return newUsedRigWith(t, nil, files...) }

// newUsedRigWith is newUsedRig with more options for the server.
func newUsedRigWith(t *testing.T, server []deviceOption, files ...string) *usedRig {
	withoutBook(t, "a server with a list of projects")
	c := newCluster(t)
	r := &usedRig{t: t, c: c, a: c.device("Mac", contract.DeviceLaptop, onlyFlushes)}
	r.put(r.a, files...)
	r.a.flush()
	r.s = c.device("Srv", contract.DeviceMachine, append([]deviceOption{onlyFlushes, withUsed()}, server...)...)
	return r
}

// put writes files with their own path as content. "app/.git" is a repository, "app/" an empty folder.
func (r *usedRig) put(d *device, files ...string) {
	r.t.Helper()
	for _, p := range files {
		switch {
		case strings.HasSuffix(p, "/"):
			d.mkdir(strings.TrimSuffix(p, "/"))
		case baseOf(p) == ".git":
			d.write(p+"/HEAD", head)
		case isRuleFile(p):
			d.write(p, "*.log\n.venv/\n")
		default:
			d.write(p, d.name+" "+p)
		}
	}
}

func (r *usedRig) use(folder string) {
	r.t.Helper()
	if err := r.s.s.Use(testCtx(r.t), testNS, folder); err != nil {
		r.t.Fatalf("Use(%q): %v", folder, err)
	}
}

// ready checks that Use says yes, and that all of the router's folder p is on the server then.
func (r *usedRig) ready(p string) {
	r.t.Helper()
	r.use(p)
	in := contract.NewWithin([]string{p}, true)
	for file, text := range r.c.tree() {
		if got, _ := r.s.read(file); text != "/" && in.Has(file, false) && got != text {
			r.t.Fatalf("Use(%q) says yes, and %s has %q there, not %q", p, file, got, text)
		}
	}
}

func (r *usedRig) useFails(folder string, code contract.ErrorCode) *contract.Error {
	r.t.Helper()
	err := r.s.s.Use(testCtx(r.t), testNS, folder)
	var ce *contract.Error
	if !errors.As(err, &ce) || ce.Code != code {
		r.t.Fatalf("Use(%q): %v, want %s", folder, err, code)
	}
	return ce
}

func (d *device) projects() []string { return d.s.Status()[0].Projects }

func (r *usedRig) wantList(want ...string) {
	r.t.Helper()
	if got := r.s.projects(); got == nil || !slices.Equal(got, want) {
		r.t.Fatalf("the list is %q, want %q", got, want)
	}
}

// contents is a device's folder: the content of each file, "/" for a folder.
func (d *device) contents() map[string]string {
	d.t.Helper()
	out := map[string]string{}
	if err := filepath.WalkDir(d.root, func(p string, en fs.DirEntry, err error) error {
		if err != nil || p == d.root {
			return err
		}
		rel, _ := filepath.Rel(d.root, p)
		if rel = filepath.ToSlash(rel); en.IsDir() {
			out[rel] = "/"
			return nil
		}
		data, err := os.ReadFile(p)
		out[rel] = string(data)
		return err
	}); err != nil {
		d.t.Fatal(err)
	}
	return out
}

// tree is the router's folder.
func (c *cluster) tree() map[string]string {
	c.t.Helper()
	out := map[string]string{}
	for o := (contract.IndexOptions{}); ; {
		page, err := c.base.Index(context.Background(), testNS, o)
		if err != nil {
			c.t.Fatal(err)
		}
		for _, en := range page.Entries {
			if out[en.Path] = "/"; en.Kind != contract.EntryDir {
				out[en.Path] = c.remoteContent(en.Path)
			}
		}
		if page.NextCursor == nil {
			return out
		}
		o.Cursor = *page.NextCursor
	}
}

// differ says how two trees differ, "" when they do not.
func differ(got, want map[string]string) string {
	var out []string
	for p := range got {
		if w, ok := want[p]; !ok {
			out = append(out, "+"+p)
		} else if w != got[p] {
			out = append(out, fmt.Sprintf("%s: %.60q, not %.60q", p, got[p], w))
		}
	}
	for p := range want {
		if _, ok := got[p]; !ok {
			out = append(out, "-"+p)
		}
	}
	slices.Sort(out)
	return strings.Join(out, "\n")
}

func (r *usedRig) wantTree(what string, got, want map[string]string) {
	r.t.Helper()
	if diff := differ(got, want); diff != "" {
		r.t.Fatalf("%s:\n%s", what, diff)
	}
}

// cut is a tree without what is ignored in these tests, and for a list only what belongs to it.
func cut(tree map[string]string, list []string) map[string]string {
	inside := contract.NewWithin(list, true)
	out := maps.Clone(tree)
	maps.DeleteFunc(out, func(p, text string) bool {
		return !inside.Has(p, text == "/") || strings.HasSuffix(p, ".log") || strings.Contains("/"+p+"/", "/.venv/")
	})
	return out
}

// notedElsewhere reports what git notes about a worktree that has no folder on d: d records it, and writes none of it (state.md §12.1).
func (d *device) notedElsewhere(p string) (yes bool) {
	if treeEntry(p) != "" {
		d.onEngine(func(ctx context.Context, e *engine) (err error) {
			yes, err = e.leadsAway(ctx, p, nil)
			return err
		})
	}
	return yes
}

// writes is what d writes of the router's tree.
func (d *device) writes(tree map[string]string) map[string]string {
	out := maps.Clone(tree)
	maps.DeleteFunc(out, func(p, _ string) bool { return d.notedElsewhere(p) })
	return out
}

// settle has both devices send and take everything.
func (r *usedRig) settle() {
	r.t.Helper()
	for range 2 {
		r.s.flush()
		r.a.flush()
		r.a.apply()
		r.s.apply()
		r.s.looksAgain()
		r.a.looksAgain()
	}
}

// same checks that the Mac has what the router has, and the server the part of it that its list says, on the disk and in its records.
func (r *usedRig) same() {
	r.t.Helper()
	hub, list := r.c.tree(), r.s.projects()
	r.wantTree("the Mac against the router", cut(r.a.contents(), nil), r.a.writes(hub))
	r.wantTree("the server against the router", cut(r.s.contents(), list), cut(r.s.writes(hub), list))
	r.onlyKnows(list)
}

// onlyKnows checks that the server has no record outside the list.
func (r *usedRig) onlyKnows(list []string) {
	r.t.Helper()
	inside := contract.NewWithin(list, true)
	r.s.onEngine(func(_ context.Context, e *engine) error {
		for p, rec := range e.recs {
			if !inside.Has(p, rec.Kind == contract.EntryDir) {
				r.t.Errorf("the server has a record of %s, its list is %q", p, list)
			}
		}
		return nil
	})
}

// apart checks what stays out on the server: "path reason" each.
func (r *usedRig) apart(want ...string) {
	r.t.Helper()
	var got []string
	for _, w := range r.s.warnings(contract.WarnStaysOnServer) {
		got = append(got, fmt.Sprint(w.Details["path"], " ", w.Details["reason"]))
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		r.t.Fatalf("what stays on the server: %q, want %q", got, want)
	}
}

// deletes are the paths that a device deleted or moved away in all its requests so far.
func (d *device) deletes() (out []string) {
	for _, req := range d.st.requests() {
		for _, ch := range req.Changes {
			switch ch.Op {
			case contract.OpDelete:
				out = append(out, ch.Path)
			case contract.OpMove:
				out = append(out, ch.From)
			}
		}
	}
	return out
}

// rename and rmAll wait for a later time on the disk: what goes in the very moment in which it was written looks, after a restart, like
// a disk that went back (D-712).
func (r *usedRig) rename(d *device, from, to string) {
	r.t.Helper()
	time.Sleep(20 * time.Millisecond)
	if err := renameDir(d.abs(from), d.abs(to)); err != nil {
		r.t.Fatal(err)
	}
}

func (r *usedRig) rmAll(d *device, rel string) {
	r.t.Helper()
	time.Sleep(20 * time.Millisecond)
	if err := os.RemoveAll(d.abs(rel)); err != nil {
		r.t.Fatal(err)
	}
}

func (d *device) onGet(fn func(sha string) error) {
	d.st.mu.Lock()
	d.st.onGetBlob = fn
	d.st.mu.Unlock()
}

func (d *device) onAsk(fn func() error) {
	d.st.mu.Lock()
	d.st.onAsk = fn
	d.st.mu.Unlock()
}

// smallDisk sets the free space of every device.
func smallDisk(t *testing.T, bytes int64) *atomic.Int64 {
	free := &atomic.Int64{}
	free.Store(bytes)
	old := diskFree
	diskFree = func(*localFS) (int64, error) { return free.Load(), nil }
	t.Cleanup(func() { diskFree = old })
	return free
}

// A new server has nothing but the rule files of the linked folder, and a file in a project that it does not have costs it nothing.
func TestUsedNewServerStaysEmpty(t *testing.T) {
	r := newUsedRig(t, ".gitignore", "app/.git", "app/main.go", "work/api/.git", "work/.gitignore", "work/api/a.txt", "todo.txt")
	r.wantList()
	r.wantTree("a new server", r.s.contents(), map[string]string{".gitignore": "*.log\n.venv/\n"})
	var gets, asks atomic.Int64
	r.s.onGet(func(string) error { gets.Add(1); return nil })
	before := r.s.st.indexCalls()
	r.a.write("app/new.txt", "new")
	r.a.remove("todo.txt")
	r.a.flush()
	r.s.onAsk(func() error { asks.Add(1); return nil })
	r.s.s.OnHead(testNS, r.c.base.Head(testNS))
	r.s.apply()
	if gets.Load() != 0 || r.s.st.indexCalls() != before || asks.Load() > 4 {
		t.Fatalf("a file elsewhere cost %d contents, %d index pages and %d questions", gets.Load(), r.s.st.indexCalls()-before, asks.Load())
	}
	if st := r.s.s.Status()[0]; st.AppliedSeq != r.c.base.Head(testNS) || st.PendingDownloads != 0 || st.PendingUploads != 0 || st.State != contract.SyncIdle {
		t.Fatalf("status %+v at head %d", st, r.c.base.Head(testNS))
	}
	r.s.restart()
	r.wantList()
	r.same()
	if len(r.s.deletes()) > 0 {
		t.Fatalf("the server deleted %q", r.s.deletes())
	}
}

// Which folder a job brings: the outermost repository around its own folder, with a worktree its repository too, or the folder itself.
func TestUsedBringsTheProject(t *testing.T) {
	files := []string{".lunafoldignore", "app/.git", "app/src/deep/x.txt", "app/sub/s.txt", "app/ext/.git", "app/ext/e.txt",
		"work/.gitignore", "work/api/.git", "work/api/a.txt", "work/web/.git", "work/web/w.txt", "work/fix/f.txt",
		"notes/more/n.txt", "notes/i.txt", "loose.txt"}
	for _, c := range []struct {
		name, folder string
		list         []string
	}{
		{"a subfolder", "app/src/deep", []string{"app"}},
		{"a submodule", "app/sub", []string{"app"}},
		{"a repository in a repository", "app/ext", []string{"app"}},
		{"a worktree beside its repository", "work/fix", []string{"work/api", "work/fix"}},
		{"a folder without git", "notes/more", []string{"notes/more"}},
		{"a folder of projects", "work", []string{"work"}},
		{"the linked folder", "", []string{""}},
		{"the linked folder by its dot", ".", []string{""}},
		{"another spelling", "WORK/Api", []string{"work/api"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newUsedRig(t, files...)
			r.a.write("app/sub/.git", "gitdir: ../.git/modules/sub\n")
			r.a.write("app/.git/modules/sub/HEAD", head)
			r.a.write("work/fix/.git", "gitdir: ../api/.git/worktrees/fix\n")
			r.a.write("work/api/.git/worktrees/fix/HEAD", head)
			r.a.write("work/api/.git/worktrees/fix/gitdir", "../../../../fix/.git\n")
			r.a.flush()
			r.use(c.folder)
			r.wantList(c.list...)
			r.settle()
			r.same()
			if len(r.s.deletes()) > 0 {
				t.Fatalf("the server deleted %q", r.s.deletes())
			}
		})
	}
}

// Use of what is there costs no content, two at once bring a project once, and a folder that nobody has is not found.
func TestUsedTwiceTogetherAndNowhere(t *testing.T) {
	r := newUsedRig(t, ".gitignore", "app/.git", "app/a.txt", "app/b.txt", "web/.git", "web/w.txt")
	var gets atomic.Int64
	r.s.onGet(func(string) error { gets.Add(1); return nil })
	errs := make(chan error, 2)
	for range 2 {
		go func() { errs <- r.s.s.Use(testCtx(t), testNS, "app") }()
	}
	if err := errors.Join(<-errs, <-errs); err != nil {
		t.Fatal(err)
	}
	if n := gets.Load(); n != 3 {
		t.Fatalf("%d contents for three files", n)
	}
	r.use("app")
	r.use("/app/")
	if gets.Load() != 3 {
		t.Fatal("a second Use reads again")
	}
	r.wantList("app")
	if err := r.useFails("gone/away", contract.CodeNotFound); err.Message != "gone/away is not in your folder any more. Was it renamed?" || err.Details["path"] != "gone/away" {
		t.Fatalf("%+v", err)
	}
	r.useFails("app/../../etc", contract.CodeInvalidRequest)
	r.put(r.s, "mine/m.txt") // a job made it here, and the router has not heard of it yet
	r.use("mine")
	r.put(r.s, "app/out.log")
	r.settle()
	r.same()
	r.wantList("app", "mine")
}

// A project that takes too much of the free space does not come: the list and the disk are as before, and the others go on.
func TestUsedTooBig(t *testing.T) {
	r := newUsedRig(t, "app/.git", "app/a.txt", "big/.git", "big/data.bin")
	r.a.write("big/data.bin", strings.Repeat("x", 60_000))
	r.a.flush()
	r.use("app")
	before := r.s.contents()
	free := smallDisk(t, 100_000)
	err := r.useFails("big", contract.CodeInsufficientStorage)
	if want := "big has 60 KB. Srv has 100 KB free and takes at most 40 % of it. Free room outside your folder on Srv, or use another machine."; err.Message != want {
		t.Fatalf("%q\nwant %q", err.Message, want)
	}
	if err.Retryable || err.Details["spaceBytes"] != int64(60_021) || err.Details["freeBytes"] != int64(100_000) || err.Details["limitName"] != "machineSpaceMaxPercent" {
		t.Fatalf("%+v", err)
	}
	r.wantList("app")
	r.wantTree("the disk", r.s.contents(), before)
	r.a.write("app/a.txt", "another text")
	r.settle()
	r.same()
	if st := r.s.s.Status()[0]; st.LastError != nil || st.State != contract.SyncIdle {
		t.Fatalf("status %+v", st)
	}
	free.Store(200_000)
	r.use("big")
	r.settle()
	r.same()
}

// The disk is full in the middle of a project: Use says so and may be asked again, the other project syncs on, and with room the
// rest comes.
func TestUsedDiskFullInTheMiddle(t *testing.T) {
	r := newUsedRig(t, ".gitignore", "app/.git", "app/a.txt", "big/.git", "big/one.txt", "big/two.txt", "big/three.txt")
	r.use("app")
	free := smallDisk(t, 1<<40)
	var n atomic.Int64
	r.s.onGet(func(string) error {
		if n.Add(1) == 3 {
			diskFull.Store(true)
			free.Store(0)
		}
		return nil
	})
	t.Cleanup(func() { diskFull.Store(false) })
	if err := r.useFails("big", contract.CodeInsufficientStorage); !err.Retryable {
		t.Fatalf("%+v", err)
	}
	r.wantList("app", "big")
	r.s.onGet(nil)
	r.s.write("app/out.txt", "a result")
	r.s.write("app/a.txt", "changed on the server")
	r.s.flush()
	if got := r.c.remoteContent("app/a.txt"); got != "changed on the server" {
		t.Fatalf("the other project does not go up: %q", got)
	}
	r.useFails("big", contract.CodeInsufficientStorage)
	r.use("app")
	r.s.restart()
	r.useFails("big", contract.CodeInsufficientStorage)
	diskFull.Store(false)
	free.Store(1 << 40)
	eventually(t, 20*time.Second, "the rest of the project comes", func() bool { return r.s.s.Use(testCtx(t), testNS, "big") == nil })
	r.settle()
	r.same()
	if len(r.s.deletes()) > 0 {
		t.Fatalf("the server deleted %q", r.s.deletes())
	}
}

// endAt ends the server's program at its nth request, or right after the router took a commit: nothing reaches the router any more, and
// the next start finds the sync database as it was then. It is false when step has fewer of them.
func (r *usedRig) endAt(n int64, step func()) bool {
	r.t.Helper()
	state := r.t.TempDir()
	var asked atomic.Int64
	ended := make(chan struct{})
	end := func() error {
		switch at := asked.Add(1); {
		case at < n:
			return nil
		case at == n:
			if err := os.CopyFS(state, os.DirFS(r.s.stateDir)); err != nil {
				r.t.Error(err)
			}
			close(ended)
		default:
			<-ended
		}
		return contract.NewError(contract.CodeUnavailable, "the program ended")
	}
	r.s.st.mu.Lock()
	r.s.st.onAsk, r.s.st.onCommitted = end, func(contract.CommitRequest, contract.CommitResult) { _ = end() }
	r.s.st.mu.Unlock()
	step()
	r.s.stop()
	r.s.st.mu.Lock()
	r.s.st.onAsk, r.s.st.onCommitted = nil, nil
	r.s.st.mu.Unlock()
	if asked.Load() < n {
		return false
	}
	r.s.stateDir = state
	r.s.start()
	return true
}

// The program ends anywhere in Use: the next one goes on, and nothing is deleted anywhere.
func TestUsedEndsAnywhereInUse(t *testing.T) {
	for n := int64(1); ; n++ {
		r := newUsedRig(t, ".gitignore", "work/.gitignore", "work/.lunafoldignore", "work/api/.git", "work/api/a.txt", "work/api/in/b.txt", "work/web/.git", "work/web/w.txt")
		before := r.c.tree()
		more := r.endAt(n, func() { _ = r.s.s.Use(testCtx(t), testNS, "work/api") })
		if !more {
			if n < 8 {
				t.Fatalf("only %d places to end at", n)
			}
			return
		}
		r.use("work/api")
		r.wantList("work/api")
		r.settle()
		r.same()
		r.wantTree(fmt.Sprintf("the router, ended at %d", n), r.c.tree(), before)
		if len(r.s.deletes()) > 0 {
			t.Fatalf("ended at %d: the server deleted %q", n, r.s.deletes())
		}
	}
}

// The program ends anywhere while what a job made joins the list: the next one sends all of it, once and with the rules of its folder.
func TestUsedEndsAnywhereInAJoin(t *testing.T) {
	for n := int64(1); ; n++ {
		r := newUsedRig(t, ".gitignore", "work/.gitignore", "work/web/.git", "work/web/w.txt", "app/.git", "app/a.txt", "app/b.txt")
		r.a.write("work/.gitignore", "secret/\n")
		r.a.flush()
		r.use("app")
		r.rename(r.s, "app", "app2")
		r.put(r.s, "runs/1/r.txt", "runs/2/r.txt", "work/new/n.txt", "work/new/secret/no.txt", "loose.txt")
		more := r.endAt(n, func() { _, _ = r.s.s.Flush(testCtx(t), testNS) })
		if !more {
			if n < 10 {
				t.Fatalf("only %d places to end at", n)
			}
			return
		}
		r.settle()
		r.wantList("app2", "loose.txt", "runs", "work/new")
		hub := r.c.tree()
		for p, want := range map[string]string{"app2/a.txt": "Mac app/a.txt", "app2/.git/HEAD": head, "runs/2/r.txt": "Srv runs/2/r.txt",
			"work/new/n.txt": "Srv work/new/n.txt", "work/web/w.txt": "Mac work/web/w.txt", "work/.gitignore": "secret/\n"} {
			if hub[p] != want {
				t.Fatalf("ended at %d: the router has %q in %s", n, hub[p], p)
			}
		}
		if hub["app/a.txt"] != "" || hub["app"] != "" || hub["work/new/secret"] != "" {
			t.Fatalf("ended at %d: the router has %q", n, slices.Sorted(maps.Keys(hub)))
		}
		if len(r.a.conflictCopies("app2", "a.txt")) > 0 || !strings.Contains(r.a.contents()["work/new/n.txt"], "Srv") {
			t.Fatalf("ended at %d: the Mac has %q", n, slices.Sorted(maps.Keys(r.a.contents())))
		}
	}
}

// The feed ran out while the server was away: it compares with the index of its projects, and knows nothing of the others.
func TestUsedFeedRanOut(t *testing.T) {
	r := newUsedRig(t, ".gitignore", "work/.gitignore", "work/api/.git", "work/api/a.txt", "work/api/b.txt", "app/.git", "app/x.txt")
	r.use("work/api")
	r.s.stop()
	r.a.write("work/api/a.txt", "newer")
	r.a.remove("work/api/b.txt")
	r.a.remove("app/x.txt")
	r.put(r.a, "app/y.txt", "work/api/c.txt", "work/loose.txt")
	r.a.flush()
	r.s.write("work/api/own.txt", "made while it was away")
	r.s.st.FailNext("Changes", contract.NewError(contract.CodeFeedExpired, "the feed begins later"))
	r.s.start()
	r.settle()
	r.wantList("work/api")
	r.same()
	if len(r.s.deletes()) > 0 {
		t.Fatalf("the server deleted %q", r.s.deletes())
	}
	r.c.noEntry("work/api/b.txt")
}

// A file goes, and another one changes, between the index and the feed of the project that comes: both are as the router has them.
func TestUsedDeleteWhileAProjectComes(t *testing.T) {
	r := newUsedRig(t, "app/.git", "app/a.txt", "app/b.txt", "app/c.txt", "app/d/e.txt")
	var once atomic.Bool
	r.s.onGet(func(string) error {
		if !once.Swap(true) {
			r.a.remove("app/c.txt")
			r.rmAll(r.a, "app/d")
			r.a.write("app/b.txt", "newer")
			r.a.flush()
		}
		return nil
	})
	r.use("app")
	r.settle()
	r.same()
	r.c.noEntry("app/c.txt")
	r.c.noEntry("app/d")
	if got := r.c.remoteContent("app/b.txt"); got != "newer" || len(r.s.deletes()) > 0 {
		t.Fatalf("app/b.txt is %q, the server deleted %q", got, r.s.deletes())
	}
}

// A project that goes on the computer goes from the server and from its list. What git ignores there keeps both.
func TestUsedEntriesGoWithTheirProject(t *testing.T) {
	r := newUsedRig(t, ".gitignore", "work/.gitignore", "work/api/.git", "work/api/a.txt", "work/web/.git", "work/web/w.txt", "app/.git", "app/a.txt")
	r.use("work/api")
	r.use("app")
	r.put(r.s, "app/.venv/lib.py")
	r.settle()
	r.rmAll(r.a, "work/api")
	r.rmAll(r.a, "app")
	r.settle()
	r.wantList() // what is ignored is no project
	r.wantTree("the server", r.s.contents(), map[string]string{".gitignore": "*.log\n.venv/\n", "app": "/", "app/.venv": "/", "app/.venv/lib.py": "Srv app/.venv/lib.py"})
	if hub := r.c.tree(); hub["work/.gitignore"] == "" || hub["work/web/w.txt"] == "" {
		t.Fatalf("the router has %q", slices.Sorted(maps.Keys(hub)))
	}
	if len(r.s.deletes()) > 0 {
		t.Fatalf("the server deleted %q", r.s.deletes())
	}
	r.useFails("app", contract.CodeNotFound)
}

// The computer renames or deletes a project, or the folder above it, and makes a new one under the old name, all before the server looks
// again or while it is off. Nothing of the new one comes before a job runs in it, and what git ignored in the old one stays as it is.
func TestUsedANewProjectUnderTheOldName(t *testing.T) {
	for _, c := range []struct {
		name string
		do   func(r *usedRig)
	}{
		{"renamed", func(r *usedRig) { r.rename(r.a, "work/api", "work/server") }},
		{"deleted", func(r *usedRig) { r.rmAll(r.a, "work/api") }},
		{"the folder above renamed", func(r *usedRig) { r.rename(r.a, "work", "jobs") }},
	} {
		for _, off := range []bool{false, true} {
			t.Run(c.name+map[bool]string{true: ", the server is off"}[off], func(t *testing.T) {
				r := newUsedRig(t, ".gitignore", "work/.gitignore", "work/api/.git", "work/api/a.txt", "app/.git", "app/a.txt")
				r.use("work/api")
				r.use("app")
				r.put(r.s, "work/api/.venv/lib.py")
				r.settle()
				if off {
					r.s.stop()
				}
				c.do(r)
				r.a.flush()
				r.put(r.a, "work/api/.git", "work/api/private.txt")
				r.a.flush()
				if off {
					r.s.start()
				}
				r.settle()
				r.wantList("app")
				r.same()
				if got := r.s.names("work/api"); !slices.Equal(got, []string{".venv"}) || len(r.s.deletes()) > 0 {
					t.Fatalf("work/api has %q, the server deleted %q", got, r.s.deletes())
				}
				r.ready("work/api")
				r.settle()
				r.wantList("app", "work/api")
				r.same()
				r.s.mustRead("work/api/.venv/lib.py", "Srv work/api/.venv/lib.py")
			})
		}
	}
}

// What a job made in a project and did not send yet goes up, although the computer renamed the project meanwhile: the entry stays, and
// what git ignores there stays out.
func TestUsedResultsOfAProjectThatIsRenamed(t *testing.T) {
	r := newUsedRig(t, "app/.git", "app/.gitignore", "app/a.txt", "app/b.txt")
	r.use("app")
	r.settle()
	r.put(r.s, "app/out/result.txt", "app/a.txt", "app/.venv/lib.py")
	r.rename(r.a, "app", "shop")
	r.a.flush()
	r.s.apply()
	r.settle()
	r.wantList("app")
	r.same()
	want := cut(r.a.contents(), []string{"app"})
	r.wantTree("the results", want, map[string]string{"app": "/", "app/a.txt": "Srv app/a.txt", "app/out": "/", "app/out/result.txt": "Srv app/out/result.txt"})
	if !r.s.exists("app/.venv/lib.py") || r.s.exists("app/b.txt") {
		t.Fatalf("the server has %q", slices.Sorted(maps.Keys(r.s.contents())))
	}
}

// The rule files of a project went with it, and what they left out stays on the server: not one file of it goes up, after a restart
// and in a full look neither. The next job there brings a project with rules of its own.
func TestUsedWhatGitIgnoredStaysBehind(t *testing.T) {
	for _, c := range []struct {
		name   string
		others []string // projects that stay
		do     func(r *usedRig)
		joins  string // where something new comes from then
	}{
		{"renamed", []string{"work/web"}, func(r *usedRig) { r.rename(r.a, "work/api", "work/server") }, "work/api"},
		{"deleted, the only project", nil, func(r *usedRig) { r.rmAll(r.a, "work/api") }, "work/api"},
		{"the folder above renamed", nil, func(r *usedRig) { r.rename(r.a, "work", "jobs") }, "work"},
		{"deleted in two commits, the rule files first", nil, func(r *usedRig) { // as a very big project goes
			for _, p := range []string{"work/api/.gitignore", "work/api/src/.lunafoldignore", "work/api/.git/info/exclude"} {
				r.a.remove(p)
			}
			r.a.flush()
			r.s.apply()
			r.s.flush()
			r.rmAll(r.a, "work/api")
		}, "work/api"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newUsedRig(t, "work/.gitignore", "work/api/.git", "work/api/a.txt", "work/web/.git", "work/web/w.txt")
			r.a.write("work/api/.gitignore", "data/\n")
			r.a.write("work/api/src/.lunafoldignore", "big/\n")
			r.a.write("work/api/.git/info/exclude", "notes/\n")
			r.a.flush()
			for _, p := range append([]string{"work/api"}, c.others...) {
				r.use(p)
			}
			r.settle()
			left := []string{"work/api/.venv/lib.py", "work/api/data/set.bin", "work/api/notes/n.txt", "work/api/src/big/b.txt"}
			r.put(r.s, left...)
			r.settle()
			c.do(r)
			r.settle()
			again := func(what string) {
				t.Helper()
				r.settle()
				r.wantList(c.others...)
				r.wantTree(what, r.c.tree(), cut(r.a.contents(), nil))
				for _, p := range left {
					r.s.mustRead(p, "Srv "+p)
					r.c.noEntry(p)
				}
				if got := r.s.deletes(); len(got) > 0 {
					t.Fatalf("%s: the server deleted %q", what, got)
				}
			}
			again("then")
			r.s.restart()
			again("after a restart")
			r.s.rescan()
			again("after a full look")
			r.put(r.s, "work/api/result.txt") // a job is still at work there
			r.settle()
			r.wantList(append([]string{c.joins}, c.others...)...)
			r.a.mustRead("work/api/result.txt", "Srv work/api/result.txt")
			for _, p := range left {
				r.c.noEntry(p)
			}
		})
	}
}

// Files that git keeps for itself, such as its index, are no results: a project in which only they are left has ended.
func TestUsedGitRanInAProjectThatIsRenamed(t *testing.T) {
	r := newUsedRig(t, ".gitignore", "web/.git", "web/w.txt")
	r.a.mkdir("app")
	r.a.gitIn("app", "init", "-q", "-b", "main")
	r.a.commitIn("app", "one")
	r.a.flush()
	r.use("app")
	r.use("web")
	r.settle()
	r.s.gitIn("app", "status")
	r.s.commitIn("app", "two")
	r.s.gitIn("app", "log", "--oneline")
	r.settle()
	r.a.mustRead("app/two.txt", "two\n")
	r.rename(r.a, "app", "shop")
	r.settle()
	r.wantList("web")
	if got := r.c.remotePaths("app/"); len(got) > 0 {
		t.Fatalf("the router has %q", got)
	}
	r.put(r.a, "app/.git", "app/private.txt")
	r.settle()
	r.wantList("web")
	if r.s.exists("app/private.txt") {
		t.Fatal("a project that no job ran in came to the server")
	}
}

// The computer renames the project between two calls of Use: the old name is gone, the new one comes with the next job.
func TestUsedRenamedOnTheComputerBetweenTwoUses(t *testing.T) {
	r := newUsedRig(t, ".gitignore", "app/.git", "app/a.txt")
	r.use("app")
	r.put(r.s, "app/.venv/lib.py")
	r.settle()
	r.rename(r.a, "app", "shop")
	r.a.flush()
	r.useFails("app", contract.CodeNotFound)
	r.wantList()
	r.use("shop")
	r.wantList("shop")
	r.settle()
	r.wantTree("the router", r.c.tree(), cut(r.a.contents(), nil))
	if got := r.s.names("app"); !slices.Equal(got, []string{".venv"}) || len(r.s.deletes()) > 0 {
		t.Fatalf("app has %q, the server deleted %q", got, r.s.deletes())
	}
}

// A job deletes the only projects of a server, and nothing is left in the linked folder. Nobody can tell that from a disk that lost its
// files, so nothing is deleted anywhere: all of it comes again, for the next job too, and the server does not stop.
func TestUsedNothingIsLeftOnTheServer(t *testing.T) {
	for _, c := range []struct {
		name string
		then func(r *usedRig)
	}{
		{"the next round", func(r *usedRig) { r.s.flush() }},
		{"the round for what the watcher saw", func(r *usedRig) { r.s.touched("app", "web") }},
		{"a restart", func(r *usedRig) { r.s.restart(); r.s.flush() }},
		{"the next job", func(r *usedRig) { r.use("app"); r.s.mustRead("app/src/b.txt", "Mac app/src/b.txt") }},
		{"a job right after it in the other project", func(r *usedRig) { r.use("web") }},
		{"a rescan", func(r *usedRig) { r.s.rescan() }},
		{"a pause", func(r *usedRig) {
			r.s.s.Pause(testNS, "user", time.Time{})
			r.s.touched("app", "web")
			if st := r.s.s.Status()[0]; st.State != contract.SyncPaused || st.PausedReason != "user" || st.PendingUploads > 0 {
				r.t.Fatalf("in the pause the server says %s, %q, with %d to send", st.State, st.PausedReason, st.PendingUploads)
			}
			r.s.s.Resume(testNS)
			r.s.flush()
		}},
	} {
		for _, new := range []bool{false, true} { // new: no look at the whole folder since the projects came
			t.Run(c.name+map[bool]string{true: ", on a new server"}[new], func(t *testing.T) {
				r := newUsedRigWith(t, []deviceOption{func(c *deviceConfig) { c.debounce = time.Millisecond }},
					"app/.git", "app/a.txt", "app/src/b.txt", "web/.git", "web/w.txt")
				r.use("app")
				r.use("web")
				if !new {
					r.settle()
				}
				hub := r.c.tree()
				r.rmAll(r.s, "app")
				r.rmAll(r.s, "web")
				c.then(r)
				if st := r.s.report().State; st == contract.SyncPausedRootMissing {
					t.Fatalf("the server says %s", st)
				}
				r.settle()
				r.wantList("app", "web")
				r.same()
				r.wantTree("the router", r.c.tree(), hub)
				if got := r.s.deletes(); len(got) > 0 {
					t.Fatalf("the server deleted %q", got)
				}
				r.rmAll(r.s, "app") // with another one beside it, that is a delete as any other
				r.settle()
				r.wantList("web")
				r.same()
				r.c.noEntry("app")
			})
		}
	}
}

// Something comes in the moment after a job deleted all that was there, and the folder is not empty any more at the next look. Still nothing
// was deleted anywhere.
func TestUsedNothingIsLeftAndSomethingComes(t *testing.T) {
	for _, c := range []struct {
		name string
		come func(r *usedRig)
	}{
		{"the next project", func(r *usedRig) { r.use("web") }},
		{"what the owner wrote", func(r *usedRig) { r.a.write("app/a.txt", "the owner's"); r.a.flush() }},
		{"a new file of the owner", func(r *usedRig) { r.a.write("app/src/new.txt", "the owner's"); r.a.flush(); r.s.apply() }},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newUsedRig(t, "app/.git", "app/a.txt", "app/src/b.txt", "web/.git", "web/w.txt")
			r.use("app")
			r.settle()
			r.rmAll(r.s, "app")
			c.come(r)
			hub := r.c.tree()
			r.settle()
			r.wantTree("the router", r.c.tree(), hub)
			r.same()
			if got := r.s.deletes(); len(got) > 0 {
				t.Fatalf("the server deleted %q", got)
			}
		})
	}
}

// The program ends anywhere while an emptied folder fills again: what is not there yet was not deleted.
func TestUsedEndsAnywhereWhileItFillsAgain(t *testing.T) {
	for n := int64(1); ; n++ {
		r := newUsedRig(t, "app/.git", "app/a.txt", "app/src/b.txt", "web/.git", "web/w.txt")
		r.use("app")
		r.use("web")
		r.settle()
		hub := r.c.tree()
		r.rmAll(r.s, "app")
		r.rmAll(r.s, "web")
		if !r.endAt(n, func() { _, _ = r.s.s.Flush(testCtx(t), testNS) }) {
			if n < 4 {
				t.Fatalf("only %d places to end at", n)
			}
			return
		}
		r.settle()
		r.same()
		r.wantTree(fmt.Sprintf("the router, ended at %d", n), r.c.tree(), hub)
	}
}

// The guard goes by the files of the whole workspace, not by those of the few projects that a server has (state.md §9): a job that deletes
// an old run waits for the owner only when it would on a computer too.
func TestUsedTheGuardCountsTheWholeWorkspace(t *testing.T) {
	for _, others := range []int{0, 100} {
		t.Run(fmt.Sprintf("%d files in other projects", others), func(t *testing.T) {
			withoutBook(t, "the hub's own guard, for a server with a list of projects; a machine that signs counts its own files (TestManyDeletesOfAServer)")
			c := newCluster(t)
			r := &usedRig{t: t, c: c, a: c.device("Mac", contract.DeviceLaptop, onlyFlushes)}
			for i := range 100 {
				r.put(r.a, fmt.Sprintf("app/src/%03d.txt", i))
			}
			for i := range 60 {
				r.put(r.a, fmt.Sprintf("app/runs/old/%03d.txt", i))
			}
			for i := range others {
				r.put(r.a, fmt.Sprintf("other/%03d.txt", i))
			}
			r.a.flush()
			r.s = c.device("Srv", contract.DeviceMachine, onlyFlushes, withUsed())
			w, _ := r.s.router.Welcome()
			w.ServerTime++
			w.Spaces[0].TrackedFiles = int64(160 + others)
			r.s.router.SetWelcome(w)
			r.use("app")
			r.settle()
			r.rmAll(r.s, "app/runs/old")
			r.s.flush()
			r.a.apply()
			held := others == 0
			if n := len(c.base.Guards()); (n == 1) != held || r.a.exists("app/runs/old/001.txt") != held {
				t.Fatalf("%d questions for the owner, and the old run is on the Mac: %v", n, r.a.exists("app/runs/old/001.txt"))
			}
		})
	}
}

// The computer renames the only project of a server. The linked folder is empty then, and that is no reason to stop either.
func TestUsedTheOnlyProjectIsRenamed(t *testing.T) {
	r := newUsedRig(t, "app/.git", "app/a.txt")
	r.use("app")
	r.settle()
	r.rename(r.a, "app", "shop")
	r.settle()
	r.wantList()
	if st := r.s.report().State; st != contract.SyncIdle || len(r.s.names("")) > 0 {
		t.Fatalf("the server says %s and has %q", st, r.s.names(""))
	}
	r.use("shop")
	r.settle()
	r.wantList("shop")
	r.same()
}

// What the computer does to the only project of a server, and to the folder above it, comes as a delete there: a new place is not on
// the list. The linked folder may be empty then, and syncs on.
func TestUsedTheComputerMovesThings(t *testing.T) {
	for _, c := range []struct {
		name string
		do   func(r *usedRig)
		next string
	}{
		{"renames the project", func(r *usedRig) { r.rename(r.a, "work/api", "work/server") }, "work/server"},
		{"moves the whole group", func(r *usedRig) { r.rename(r.a, "work", "jobs") }, "jobs/api"},
		{"renames and deletes it", func(r *usedRig) {
			r.rename(r.a, "work/api", "work/server")
			r.a.flush()
			r.rmAll(r.a, "work/server")
		}, "work/web"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newUsedRig(t, "work/.gitignore", "work/api/.git", "work/api/a.txt", "work/api/b/c.txt", "work/web/.git", "work/web/w.txt")
			r.use("work/api")
			r.settle()
			c.do(r)
			r.settle()
			r.wantList()
			r.same()
			r.wantTree("the server", r.s.contents(), map[string]string{})
			if st := r.s.s.Status()[0]; st.State != contract.SyncIdle || st.LastError != nil {
				t.Fatalf("status %+v", st)
			}
			r.s.restart()
			r.use(c.next)
			r.settle()
			r.same()
			r.wantList(c.next)
			if len(r.s.deletes()) > 0 {
				t.Fatalf("the server deleted %q", r.s.deletes())
			}
		})
	}
}

// The computer puts a file in the place of the folder above a project of the server: the file comes nowhere near, and the server
// deletes nothing.
func TestUsedAFileInThePlaceOfTheFolderAbove(t *testing.T) {
	r := newUsedRig(t, "work/.gitignore", "work/api/.git", "work/api/a.txt")
	r.use("work/api")
	r.settle()
	r.rmAll(r.a, "work")
	r.a.write("work", "a file now")
	r.settle()
	r.wantList()
	r.same()
	r.wantTree("the server", r.s.contents(), map[string]string{})
	if got := r.c.remoteContent("work"); got != "a file now" || len(r.s.deletes()) > 0 {
		t.Fatalf("work is %q, the server deleted %q", got, r.s.deletes())
	}
}

// A router that does not know within sends everything: the disk and the records of the server are the same.
func TestUsedRouterThatSendsEverything(t *testing.T) {
	r := newUsedRig(t, ".gitignore", "work/.gitignore", "work/api/.git", "work/api/a.txt", "work/web/.git", "work/web/w.txt", "app/.git", "app/a.txt", "todo.txt")
	r.s.stop()
	r.s.stateDir = t.TempDir()
	r.s.st.whole = true
	r.s.start()
	r.wantList()
	r.same()
	r.a.write("app/big.bin", strings.Repeat("x", 60_000))
	r.a.flush()
	smallDisk(t, 100_000) // what does not belong to the project is not counted
	r.use("work/api")
	r.wantList("work/api")
	r.a.write("app/a.txt", "newer")
	r.a.write("work/web/w.txt", "newer")
	r.a.write("work/api/a.txt", "newer")
	r.a.remove("todo.txt")
	r.settle()
	r.same()
	r.rename(r.s, "work/api", "app2")
	r.put(r.s, "runs/1.txt")
	r.settle()
	r.wantList("app2", "runs")
	r.same()
	r.s.st.FailNext("Changes", contract.NewError(contract.CodeFeedExpired, "the feed begins later"))
	r.settle()
	r.same()
	r.useFails("gone", contract.CodeNotFound)
	if hub := r.c.tree(); hub["work/web/w.txt"] != "newer" || hub["app/a.txt"] != "newer" || hub["work/.gitignore"] == "" {
		t.Fatalf("the router has %q", hub)
	}
}

// A server that has the whole folder and no list yet takes the linked folder as its list, and loses nothing. With sessions of
// Lunafold's own the list goes, and the rest of the folder comes.
func TestUsedFromTheWholeFolderAndBack(t *testing.T) {
	r := newUsedRig(t, ".gitignore", "app/.git", "app/a.txt", "web/w.txt")
	all := r.c.device("Old", contract.DeviceMachine, onlyFlushes)
	all.apply()
	if all.projects() != nil {
		t.Fatalf("a device with the whole folder says %q", all.projects())
	}
	all.stop()
	r.s.stop()
	all.remove("web/w.txt") // while it is off
	all.cfg.onlyUsed = true
	all.start()
	r.s = all
	r.wantList("")
	r.settle()
	r.same()
	r.c.noEntry("web/w.txt")
	r.c.mustEntry("app/a.txt")
	r.put(r.s, "new/n.txt")
	r.settle()
	r.wantList("")
	r.same()

	few := r.c.device("Few", contract.DeviceMachine, onlyFlushes, withUsed())
	r.s = few
	r.use("app")
	r.wantList("app")
	few.stop()
	few.cfg.onlyUsed = false
	few.start()
	few.apply()
	if few.projects() != nil || !few.exists("new/n.txt") || len(few.deletes()) > 0 {
		t.Fatalf("with sessions it says %q, has %q and deleted %q", few.projects(), slices.Sorted(maps.Keys(few.contents())), few.deletes())
	}
	r.wantTree("the whole folder", few.contents(), r.c.tree())
	few.stop()
	few.cfg.onlyUsed = true
	few.start()
	r.wantList("")
}

// A computer has everything, whatever it is told, and Use asks nothing of it.
func TestUsedIsNothingToAComputer(t *testing.T) {
	r := newUsedRig(t, "app/.git", "app/a.txt")
	b := r.c.device("Air", contract.DeviceLaptop, onlyFlushes, withUsed())
	b.apply()
	asks := b.st.indexCalls()
	if err := b.s.Use(testCtx(t), testNS, "gone"); err != nil || b.projects() != nil || b.st.indexCalls() != asks {
		t.Fatalf("Use: %v, projects %q", err, b.projects())
	}
	r.wantTree("a computer", b.contents(), r.c.tree())
	if b.s.Elsewhere(testNS, "app/a.txt", false) || !r.s.s.Elsewhere(testNS, "app/a.txt", false) || r.s.s.Elsewhere(testNS, ".gitignore", false) {
		t.Fatal("Elsewhere")
	}
}
