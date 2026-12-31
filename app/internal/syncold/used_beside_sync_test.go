package sync

import (
	"context"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What a job writes beside its project (contracts/server-projects.md, section 4).

// A job renames its project, takes it out of its folder, clones beside it or starts a new one: each joins the list by itself, whole, and
// what left its old place goes there everywhere.
func TestUsedNewNamesJoin(t *testing.T) {
	for _, c := range []struct {
		name  string
		do    func(r *usedRig)
		list  []string
		there map[string]string
		gone  []string
		moved bool
	}{
		{"mv app app2", func(r *usedRig) { r.rename(r.s, "work/app", "work/app2") },
			[]string{"work/app2"}, map[string]string{"work/app2/src/a.txt": "Mac work/app/src/a.txt"}, []string{"work/app"}, true},
		{"mv work/app .", func(r *usedRig) { r.rename(r.s, "work/app", "app") },
			[]string{"app"}, map[string]string{"app/src/a.txt": "Mac work/app/src/a.txt"}, []string{"work/app"}, true},
		{"git clone beside it", func(r *usedRig) { r.put(r.s, "work/tool/.git", "work/tool/t.txt") },
			[]string{"work/app", "work/tool"}, map[string]string{"work/tool/t.txt": "Srv work/tool/t.txt"}, nil, false},
		{"git init in a folder for more", func(r *usedRig) { r.put(r.s, "new/one/.git", "new/one/o.txt", "new/one/o.log") },
			[]string{"new/one", "work/app"}, map[string]string{"new/one/o.txt": "Srv new/one/o.txt"}, []string{"new/one/o.log"}, false},
		{"mv app app2 && touch app", func(r *usedRig) { r.rename(r.s, "work/app", "work/app2"); r.put(r.s, "work/app") },
			[]string{"work/app", "work/app2"}, map[string]string{"work/app2/src/a.txt": "Mac work/app/src/a.txt", "work/app": "Srv work/app"}, []string{"work/app/src"}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newUsedRig(t, ".gitignore", "work/.gitignore", "work/app/.git", "work/app/src/a.txt", "work/app/b.txt", "work/web/.git", "work/web/w.txt")
			r.use("work/app/src")
			r.settle()
			c.do(r)
			r.settle()
			r.wantList(c.list...)
			r.same()
			r.apart()
			hub := r.c.tree()
			for p, want := range c.there {
				if hub[p] != want {
					t.Errorf("the router has %q in %s, want %q", hub[p], p, want)
				}
			}
			for _, p := range append(c.gone, "") {
				if _, there := hub[p]; there {
					t.Errorf("the router still has %q", p)
				}
			}
			if hub["work/web/w.txt"] != "Mac work/web/w.txt" || hub["work/.gitignore"] == "" {
				t.Error("something beside the project went")
			}
			if moved := slices.ContainsFunc(r.s.st.requests(), func(q contract.CommitRequest) bool {
				return slices.ContainsFunc(q.Changes, func(ch contract.Change) bool { return ch.Op == contract.OpMove || ch.MovedFrom != "" })
			}); moved != c.moved {
				t.Errorf("a move was named: %v, want %v", moved, c.moved)
			}
		})
	}
}

// A job clones into a folder that is new. That folder is no entry: what stands in it joins on its own, without a question for each, and
// its rule file goes along. So a project that the owner puts there later does not come by itself, and its name is taken.
func TestUsedANewFolderWithRepositories(t *testing.T) {
	r := newUsedRig(t, ".gitignore", "work/api/.git", "work/api/a.txt")
	r.use("work/api")
	r.settle()
	r.put(r.s, "tools/.gitignore", "tools/readme.txt", "tools/run.log", "tools/cloned/.git", "tools/cloned/c.txt", "tools/cloned/sub/.git", "tools/cloned/sub/s.txt",
		"tools/out/one/o.txt", "tools/out/two/o.txt", "tools/more/deep/.git", "tools/more/deep/d.txt", "tools/empty/")
	asks := r.s.st.indexCalls()
	r.settle()
	if asks = r.s.st.indexCalls() - asks; asks > 4 {
		t.Errorf("%d questions for one new folder", asks)
	}
	list := []string{"tools/cloned", "tools/more/deep", "tools/out", "tools/readme.txt", "work/api"}
	r.wantList(list...)
	r.apart()
	r.same()
	hub := r.c.tree()
	for _, p := range []string{"tools/.gitignore", "tools/readme.txt", "tools/cloned/sub/s.txt", "tools/out/two/o.txt", "tools/more/deep/d.txt"} {
		if hub[p] == "" {
			t.Errorf("%s did not come to the router", p)
		}
	}
	if hub["tools/run.log"] != "" {
		t.Error("a file that the new folder ignores went to the router")
	}

	r.put(r.a, "tools/bank/.git", "tools/bank/plan.txt", "tools/plan.txt")
	r.settle()
	r.wantList(list...)
	if got := r.s.names("tools"); slices.Contains(got, "bank") || slices.Contains(got, "plan.txt") {
		t.Fatalf("what no job used came to the server: %q", got)
	}
	r.put(r.s, "tools/bank/mine.txt")
	r.settle()
	r.wantList(list...)
	r.apart("tools/bank taken")
	if r.a.exists("tools/bank/mine.txt") {
		t.Fatal("two projects were mixed")
	}
}

// The same with a name that the owner has and the server cannot see. Whatever he has there, the two are never mixed, nothing of his
// comes, no delete goes up, and the server says what it holds. With another name it joins, and only then the old place goes.
func TestUsedTakenNamesStayOut(t *testing.T) {
	his := map[string][]string{
		"a repository":                   {"app2/.git", "app2/his.txt"},
		"a plain folder":                 {"app2/src/his.txt", "app2/a.txt"},
		"a folder that has repositories": {"app2/one/.git", "app2/one/his.txt", "app2/.gitignore"},
		"a file":                         {"app2"},
	}
	for _, c := range []struct {
		name, app    string
		from         string // where it was a project here
		do           func(r *usedRig)
		left         []string
		joined, gone string
	}{
		{"mv app app2", "app", "app", func(r *usedRig) { r.rename(r.s, "app", "app2") }, []string{"app3"}, "app3/a.txt", "app"},
		{"mv work/app2 .", "work/app2", "work/app2", func(r *usedRig) { r.rename(r.s, "work/app2", "app2") }, []string{"app3"}, "app3/a.txt", "work/app2"},
		{"mv app app2 && touch app", "app", "app", func(r *usedRig) { r.rename(r.s, "app", "app2"); r.put(r.s, "app") }, []string{"app", "app3"}, "app3/a.txt", "app/a.txt"},
		{"git init, or git clone", "app", "", func(r *usedRig) { r.put(r.s, "app2/.git", "app2/a.txt", "app2/mine.txt") }, []string{"app", "app3"}, "app3/mine.txt", ""},
	} {
		for _, name := range slices.Sorted(maps.Keys(his)) {
			t.Run(c.name+" onto "+name, func(t *testing.T) {
				r := newUsedRig(t, append([]string{".gitignore", "work/.gitignore", c.app + "/.git", c.app + "/a.txt", c.app + "/b.txt"}, his[name]...)...)
				r.use(c.app)
				r.settle()
				var gets atomic.Int64
				r.s.onGet(func(string) error { gets.Add(1); return nil })
				before := r.c.tree()
				c.do(r)
				server := r.s.contents()
				for range 3 {
					r.settle()
				}
				r.s.rescan()
				r.wantTree("the router", r.c.tree(), before)
				r.wantTree("the Mac", cut(r.a.contents(), nil), before)
				r.wantTree("the server", r.s.contents(), server)
				r.onlyKnows(r.s.projects())
				r.wantList(c.app)
				if r.apart("app2 taken"); gets.Load() > 0 {
					t.Errorf("%d contents came", gets.Load())
				}
				w := r.s.warnings(contract.WarnStaysOnServer)[0]
				want, details := "Srv has its own app2. That name is taken in your folder, so this one stays on Srv. Give it another name there.", map[string]any{"spaceId": testNS, "path": "app2", "reason": "taken"}
				if c.from != "" {
					want, details["from"] = want+" Until then, "+c.from+" stays as it is in your folder.", c.from
				}
				if w.Message != want || !maps.Equal(w.Details, details) {
					t.Errorf("%q %v\nwant %q %v", w.Message, w.Details, want, details)
				}
				if un := r.s.unsent(); !strings.Contains(un, "app2/a.txt ") || !strings.Contains(un, " held") {
					t.Errorf("unsent: %q", un)
				}
				if st := r.s.s.Status()[0]; st.PendingUploads != 0 || st.LastError != nil || st.State != contract.SyncIdle {
					t.Errorf("status %+v", st)
				}
				if err := r.useFails("app2/src", contract.CodeAlreadyExists); err.Details["path"] != "app2" || err.Details["reason"] != "taken" || err.Message != w.Message {
					t.Errorf("%+v", err)
				}
				r.s.restart()
				r.settle()
				r.wantTree("the router after a restart", r.c.tree(), before)
				r.apart("app2 taken")

				r.rename(r.s, "app2", "app3")
				r.settle()
				r.wantList(c.left...)
				r.same()
				r.apart()
				hub := r.c.tree()
				if _, there := hub[c.joined]; !there {
					t.Errorf("%s did not come to the router", c.joined)
				}
				if _, there := hub[c.gone]; there {
					t.Errorf("%s is still there", c.gone)
				}
				for _, p := range his[name] {
					if p = strings.TrimSuffix(p, "/.git"); hub[p] != before[p] {
						t.Errorf("his %s is %q now", p, hub[p])
					}
				}
			})
		}
	}
}

// Two folders with one name are one folder here as long as neither is a repository. What makes one of it is never put together with the
// owner's: not file by file, and not as two copies.
func TestUsedTwoGitFoldersAreNeverMixed(t *testing.T) {
	for _, c := range []struct{ name, his, mine string }{
		{"two repositories", "work/.git/HEAD", "work/.git/HEAD"},
		{"two worktrees", "work/.git", "work/.git"},
		{"a repository and a worktree", "work/.git/HEAD", "work/.git"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newUsedRig(t, "work/api/.git", "work/api/a.txt", "work/his.txt")
			r.use("work/api")
			r.settle()
			r.a.write(c.his, "his") // both make one of the folder above the project
			r.a.flush()
			before := r.c.tree()
			r.s.write(c.mine, "mine")
			r.settle()
			r.s.rescan()
			r.wantList("work/api")
			r.apart("work/.git taken")
			r.wantTree("the router", r.c.tree(), before)
			r.wantTree("the Mac", r.a.contents(), before)
			r.s.mustRead(c.mine, "mine")
		})
	}
}

// An empty folder waits until a file is in it. A loose file joins alone, and one that the owner has too is kept beside his.
func TestUsedEmptyFoldersAndLooseFiles(t *testing.T) {
	r := newUsedRig(t, ".gitignore", "work/api/.git", "work/api/a.txt", "work/notes.txt", "work/Lib/l.txt", "work/Todo.txt")
	r.use("work/api")
	r.put(r.s, "work/results/deep/", "work/.venv/x.txt", "work/out.log")
	r.settle()
	r.wantList("work/api")
	r.apart()
	r.same()
	r.s.write("work/results/deep/one.txt", "an hour later")
	r.settle()
	r.wantList("work/api", "work/results")
	r.same()
	r.put(r.s, "work/loose.txt", "work/notes.txt")
	r.settle()
	hub := r.c.tree()
	copies := r.a.conflictCopies("work", "notes.txt")
	r.apart()
	if len(copies) != 1 || len(r.s.projects()) != 5 || hub["work/loose.txt"] != "Srv work/loose.txt" {
		t.Fatalf("copies %q, the router has %q", copies, slices.Sorted(maps.Keys(hub)))
	}
	if both := []string{hub["work/notes.txt"], hub["work/"+copies[0]]}; !slices.Contains(both, "Mac work/notes.txt") || !slices.Contains(both, "Srv work/notes.txt") {
		t.Fatalf("of the two files the router has %q", both)
	}
	r.settle()
	r.same()

	r.put(r.s, "work/lib/mine.txt") // his Lib is another folder, and the same name
	before := r.c.tree()
	r.settle()
	r.apart("work/lib taken")
	if w := r.s.warnings(contract.WarnStaysOnServer)[0]; w.Message != "Srv has its own work/lib. That name is taken in your folder, so this one stays on Srv. Give it another name there." {
		t.Fatalf("%q", w.Message)
	}
	r.wantTree("the router", r.c.tree(), before)
	r.useFails("work/lib", contract.CodeAlreadyExists)
	r.rename(r.s, "work/lib", "work/mylib")
	r.settle()
	r.apart()
	r.same()

	r.s.write("work/todo.txt", "in another case") // of two files both are kept, as anywhere
	r.settle()
	if got := r.c.remoteContent("work/Todo.txt"); got != "Mac work/Todo.txt" || r.a.exists("work/lib/mine.txt") {
		t.Fatalf("his file is %q", got)
	}
	if text := fmt.Sprint(r.s.contents()); !strings.Contains(text, "in another case") {
		t.Fatal("the server's file went")
	}
}

// Many folders in a new one are one entry. Many files beside a project have room for a part of them, with one warning, and the next
// project still comes.
func TestUsedManyRunsAndManyFiles(t *testing.T) {
	r := newUsedRig(t, "work/api/.git", "work/api/a.txt", "group-of-the-next-project/next/.git", "group-of-the-next-project/next/n.txt", "group-of-the-next-project/his/.git", "group-of-the-next-project/his/h.txt",
		"a-plain-folder-of-the-owner/his.txt", "a-plain-folder-of-the-owner/both.txt")
	r.use("work/api")
	for i := range 500 {
		r.s.write(fmt.Sprintf("runs/run-%03d/out.txt", i), fmt.Sprint(i))
	}
	r.settle()
	r.wantList("runs", "work/api")
	r.same()
	for i := range 500 {
		r.s.write(fmt.Sprintf("work/result-%03d.txt", i), fmt.Sprint(i))
	}
	asks := r.s.st.indexCalls()
	r.settle()
	r.s.rescan()
	list := r.s.projects()
	if n := contract.WithinChars(slices.DeleteFunc(slices.Clone(list), func(p string) bool { return p == "work/api" })); n > contract.ServerProjectsMaxChars/2 || n < contract.ServerProjectsMaxChars/3 {
		t.Fatalf("a list of %d characters joined by itself", n)
	}
	if asks = r.s.st.indexCalls() - asks; asks > 2*len(list)+20 {
		t.Fatalf("%d questions for %d files that joined", asks, len(list))
	}
	r.same()
	ws := r.s.warnings(contract.WarnStaysOnServer)
	if len(ws) != 1 || ws[0].Details["reason"] != "no_room" || ws[0].Message != "Srv has no room for more files beside its projects, so new ones stay there. Put them into one folder, or into a project." {
		t.Fatalf("%+v", ws)
	}
	files, _ := r.s.s.Unsent(testNS)
	held := 0
	for _, f := range files {
		if f.Held {
			held++
		}
	}
	if held != 500-(len(list)-2) {
		t.Fatalf("%d files are held, %d of 500 joined", held, len(list)-2)
	}
	r.put(r.s, "group-of-the-next-project/of-a-job.txt") // no room for it, and it is not in the way
	r.settle()
	r.apart("group-of-the-next-project no_room")
	r.use("group-of-the-next-project/next")
	if !slices.Contains(r.s.projects(), "group-of-the-next-project/next") || !r.s.exists("group-of-the-next-project/next/n.txt") {
		t.Fatal("the next project has no room")
	}
	r.put(r.s, "group-of-the-next-project/his/mine.txt") // where the project itself would come it is
	r.settle()
	if err := r.useFails("group-of-the-next-project/his", contract.CodeAlreadyExists); err.Details["path"] != "group-of-the-next-project/his" || err.Details["reason"] != "taken" {
		t.Fatalf("%+v", err)
	}
	r.rmAll(r.s, "group-of-the-next-project/his")
	r.put(r.s, "a-plain-folder-of-the-owner/both.txt", "a-plain-folder-of-the-owner/of-a-job.txt") // in the project itself they come along with it
	r.settle()
	r.use("a-plain-folder-of-the-owner")
	r.settle()
	if copies := r.a.conflictCopies("a-plain-folder-of-the-owner", "both.txt"); len(copies) != 1 || !r.s.exists("a-plain-folder-of-the-owner/his.txt") || !r.a.exists("a-plain-folder-of-the-owner/of-a-job.txt") {
		t.Fatalf("the Mac has %q", r.a.names("a-plain-folder-of-the-owner"))
	}
	r.put(r.s, "folder-that-a-job-made/out.txt") // only the server has it
	r.settle()
	if err := r.useFails("folder-that-a-job-made", contract.CodeAlreadyExists); err.Details["reason"] != "no_room" {
		t.Fatalf("%+v", err)
	}
	r.rename(r.s, "folder-that-a-job-made", "group-of-the-next-project/next/made")
	r.rename(r.s, "group-of-the-next-project/of-a-job.txt", "group-of-the-next-project/next/a.txt")
	r.s.mkdir("work/results")
	for i := range 500 {
		if err := os.Rename(r.s.abs(fmt.Sprintf("work/result-%03d.txt", i)), r.s.abs(fmt.Sprintf("work/results/%03d.txt", i))); err != nil {
			t.Fatal(err)
		}
	}
	r.settle()
	r.wantList("a-plain-folder-of-the-owner", "group-of-the-next-project/next", "runs", "work/api", "work/results")
	r.apart()
	r.same()
	if n := len(r.a.names("work/results")); n != 500 {
		t.Fatalf("the Mac has %d of 500 files", n)
	}
}

// The half of the list is for what joins by itself. The projects of jobs take nothing from it, also not one that joined by itself before
// a job used it, and neither does what is gone from this disk. All together fit into the whole.
func TestUsedTheHalfIsForWhatJoinsByItself(t *testing.T) {
	long := func(i int) string { return fmt.Sprintf("work/%s-%02d", strings.Repeat("n", 100), i) }
	files := []string{"app/.git", "app/a.txt"}
	for i := range 70 {
		files = append(files, long(i)+"/.git", long(i)+"/a.txt")
	}
	r := newUsedRig(t, files...)
	r.use("app")
	n := 0
	for ; contract.WithinChars(r.s.projects()) <= contract.ServerProjectsMaxChars*3/8; n++ {
		r.use(long(n))
	}
	r.settle()

	// The projects of jobs take nothing of it. What joins by itself fills it, also after a restart.
	r.rename(r.s, "app", "app2")
	r.put(r.s, "runs/one/result.txt")
	r.settle()
	r.apart()
	r.same()
	if list := r.s.projects(); !slices.Contains(list, "app2") || !slices.Contains(list, "runs") || slices.Contains(list, "app") {
		t.Fatalf("with %d projects of jobs the list is %q", n, list)
	}
	big := func(i int) string { return fmt.Sprintf("made/%s-%02d", strings.Repeat("m", 100), i) }
	r.put(r.a, "made/his.txt")
	r.settle()
	made := 0
	for ; made < 60 && len(r.s.warnings(contract.WarnStaysOnServer)) == 0; made++ {
		if r.put(r.s, big(made)+"/m.txt"); made == 20 {
			r.s.restart()
		}
		r.s.flush()
	}
	own := slices.DeleteFunc(slices.Clone(r.s.projects()), func(p string) bool { return strings.HasPrefix(p, "work/") })
	if got := contract.WithinChars(own); got > contract.ServerProjectsMaxChars/2 || got < contract.ServerProjectsMaxChars/2-200 {
		t.Fatalf("%d folders joined by themselves, with %d characters", made-1, got)
	}
	r.apart(big(made-1) + " no_room")

	r.use(big(0)) // a job uses one of them, and there is room for another one
	r.settle()
	r.apart()
	r.same()
	r.rename(r.s, big(1), big(made)) // a new name in place of one that is gone
	r.settle()
	r.apart()
	r.same()
	r.put(r.s, big(1)+"/m.txt")
	r.settle()
	r.apart(big(1) + " no_room")
	r.rmAll(r.s, big(made)) // one of them is deleted
	r.settle()
	r.apart()
	r.same()

	for i := range 4 { // the half has room for some more, and the projects of jobs take all that the list has
		r.rmAll(r.s, big(2+i))
	}
	r.settle()
	for ; ; n++ {
		if err := r.s.s.Use(testCtx(t), testNS, long(n)); err != nil {
			if got := contract.WithinChars(r.s.projects()); !contract.IsCode(err, contract.CodeTooLarge) || got > contract.ServerProjectsMaxChars || got < contract.ServerProjectsMaxChars-200 {
				t.Fatalf("after %d projects, with %d characters: %v", n, got, err)
			}
			break
		}
	}
	last := "made/" + strings.Repeat("x", 200)
	r.put(r.s, last+"/x.txt")
	r.settle()
	r.apart(last + " no_room")
}

// What stays out costs no question while a job goes on writing there. A new name beside it does, and the folders above it are asked for
// again: the owner can have made a project of one.
func TestUsedATakenNameIsNotAskedForAgain(t *testing.T) {
	files := []string{"work/api/.git", "work/api/a.txt", "work/web/.git", "work/web/w.txt", "lab/in/one/.git", "lab/in/one/o.txt"}
	for i := range 10 {
		files = append(files, fmt.Sprintf("bench/set/p%d/.git", i), fmt.Sprintf("bench/set/p%d/a.txt", i))
	}
	r := newUsedRig(t, files...)
	r.use("work/api")
	r.put(r.s, "work/web/run.txt", "lab/in/one/run.txt")
	var want []string
	for i := range 10 {
		r.put(r.s, fmt.Sprintf("bench/set/p%d/run.txt", i))
		want = append(want, fmt.Sprintf("bench/set/p%d taken", i))
	}
	want = append(want, "lab/in/one taken", "work/web taken")
	r.settle()
	r.apart(want...)
	asks := func(what string, most int, do func()) {
		t.Helper()
		before := r.s.st.indexCalls()
		do()
		if n := r.s.st.indexCalls() - before; n > most {
			t.Errorf("%s: %d questions, at most %d are needed", what, n, most)
		}
		r.apart(want...)
	}
	asks("a job goes on writing where it stays out", 0, func() {
		for i := range 5 {
			r.s.write("work/web/run.txt", fmt.Sprint("again ", i))
			r.put(r.s, fmt.Sprintf("work/web/new-%d.txt", i), fmt.Sprintf("bench/set/p7/new-%d.txt", i))
			r.s.flush()
		}
	})
	asks("a new name beside them", 8, func() { // two for it, one for each folder above it, and what comes with it
		r.put(r.s, "bench/set/fresh/f.txt")
		r.settle()
	})
	if r.wantList("bench/set/fresh", "work/api"); !r.a.exists("bench/set/fresh/f.txt") {
		t.Fatal("a new name did not join")
	}

	r.put(r.a, "lab/in/.git") // he makes one project of a folder of which the server has nothing
	r.a.flush()
	r.put(r.s, "lab/in/late/l.txt")
	r.settle()
	r.wantList("bench/set/fresh", "work/api")
	r.apart(append(slices.Clone(want[:10]), "lab/in taken", "work/web taken")...)
	if r.a.exists("lab/in/late/l.txt") {
		t.Fatal("a new folder joined in a project of the owner")
	}
}

// The computer gives its own project another name: the one that stayed on the server joins with the next look at the whole folder that is
// due, or as soon as somebody asks. In a folder that both have, each thing goes by its own name.
func TestUsedATakenNameThatIsFreed(t *testing.T) {
	for name, look := range map[string]func(r *usedRig, clock *laterClock){
		"a rescan": func(r *usedRig, _ *laterClock) { r.s.rescan() },
		"a job writes there an hour later": func(r *usedRig, clock *laterClock) {
			clock.by.Add(int64(time.Hour))
			r.put(r.s, "work/api/more.txt")
			r.s.flush()
		},
		"a job starts there": func(r *usedRig, _ *laterClock) { r.use("work/api") },
	} {
		t.Run(name, func(t *testing.T) {
			clock := &laterClock{Clock: contract.SystemClock}
			r := newUsedRigWith(t, []deviceOption{withClock(clock)}, "app/.git", "app/a.txt", "work/api/.git", "work/api/his.txt", "work/his.txt")
			r.use("app")
			r.put(r.s, "work/api/mine.txt", "work/tool/t.txt")
			r.settle()
			r.wantList("app", "work/tool")
			r.apart("work/api taken")
			if r.a.exists("work/api/mine.txt") || !r.a.exists("work/tool/t.txt") {
				t.Fatalf("the Mac has %q", slices.Sorted(maps.Keys(r.a.contents())))
			}
			r.rename(r.a, "work/api", "work/server")
			r.settle()
			look(r, clock)
			r.settle()
			r.wantList("app", "work/api", "work/tool")
			r.apart()
			r.same()
			r.c.mustEntry("work/server/his.txt")
			r.c.noEntry("work/api/his.txt")
		})
	}
}

// hubOfBigFiles stands for a data layer whose router has no big file yet.
type hubOfBigFiles struct{}

func (hubOfBigFiles) On() (on, known bool)                        { return true, true }
func (hubOfBigFiles) Has(string, string) (contract.DataSet, bool) { return contract.DataSet{}, false }
func (hubOfBigFiles) Release(context.Context, string, string, int64) (contract.DataStat, error) {
	return contract.DataStat{}, nil
}
func (hubOfBigFiles) Scanned(string)           {}
func (hubOfBigFiles) Changed(string, []string) {}

// The owner gives a project another name on the computer while a job still writes into it. The project's rule files are gone from the
// server's disk, and what they left out is no big file for the owner now either.
func TestUsedRuleFilesThatWentCountForBigFiles(t *testing.T) {
	r := newUsedRig(t, "app/.git", "app/a.txt")
	r.a.write("app/.lunafoldignore", "scratch/\n")
	r.a.write("app/src/.gitignore", "cache/\n")
	r.a.flush()
	r.s.onEngine(func(_ context.Context, e *engine) error {
		e.s.deps.Data = hubOfBigFiles{}
		return nil
	})
	r.use("app")
	r.settle()
	huge := func(p string) {
		r.s.write(p, "x")
		if err := os.Truncate(r.s.abs(p), contract.DataMinBytes+1); err != nil {
			t.Fatal(err)
		}
	}
	huge("app/scratch/tmp.bin")
	huge("app/src/cache/c.bin")
	says := func() (big []string) {
		t.Helper()
		tree, err := OpenDataTree(DataTreeOptions{Root: r.s.root, Strict: true, CaseInsensitive: true,
			OwnRule:   func(p string) ([]byte, bool) { return r.s.s.OwnRule(testNS, p) },
			Leaves:    func(_ string, size int64) bool { return size >= contract.DataMinBytes }, // the router has no room for them
			Elsewhere: func(p string, dir bool) bool { return r.s.s.Elsewhere(testNS, p, dir) }})
		if err != nil {
			t.Fatal(err)
		}
		defer tree.Close()
		if err := tree.Walk(context.Background(), func(string) bool { return false }, func(e DataEntry) error {
			if !e.Unknown {
				big = append(big, e.Path)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return big
	}
	if got := says(); len(got) > 0 {
		t.Fatalf("with the rule files here the big files are %q", got)
	}
	r.rename(r.a, "app", "shop")
	r.settle()
	r.put(r.s, "app/result.txt") // the job goes on
	huge("app/found.bin")
	r.settle()
	r.wantList("app")
	r.a.mustRead("app/result.txt", "Srv app/result.txt")
	if got := says(); !slices.Equal(got, []string{"app/found.bin"}) {
		t.Fatalf("without them the big files are %q", got)
	}
	r.s.write("app/.lunafoldignore", "found.bin\n") // a new rule file has the say again, and at once
	r.s.onEngine(func(_ context.Context, e *engine) error {
		if text, left := e.leftRule("app/.lunafoldignore"); left {
			t.Errorf("beside a new rule file the old text %q counts", text)
		}
		return nil
	})
	r.settle()
	if got := says(); !slices.Equal(got, []string{"app/scratch/tmp.bin"}) {
		t.Fatalf("with a new rule file the big files are %q", got)
	}
}
