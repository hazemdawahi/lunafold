package sync

import (
	"slices"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const (
	computersConfig = "[core]\n\tbare = false\n[remote \"origin\"]\n\turl = https://example.com/shop.git\n"
	serversConfig   = computersConfig + "[branch \"main\"]\n\tremote = origin\n"
)

// toReview are the protected paths that wait for the owner's review on d.
func (d *device) toReview() (paths []string) {
	for _, r := range d.s.Reviews(testNS) {
		if r.Kind == reviewProtected {
			paths = append(paths, r.Path)
		}
	}
	return paths
}

// A new computer has what a computer wrote last of a protected file, and the server's version waits (state.md §10.4,
// D-879). It then stands as the computer that had the file all the time: accept and reject work.
func TestSyncANewComputerStartsWithAComputersProtectedFile(t *testing.T) {
	for _, accept := range []bool{true, false} {
		c := newCluster(t)
		l := c.device("Old", contract.DeviceLaptop)
		l.gitRepo(objectID("x"))
		l.write(".git/config", "[core]\n\tbare = false\n")
		l.flush()
		l.write(".git/config", computersConfig)
		l.flush()
		c.mu.Lock()
		c.kinds["dev_mach"] = contract.DeviceMachine
		c.mu.Unlock()
		for range 3 {
			c.commitAs("dev_mach", "Mach", c.fileChange(".git/config", serversConfig+"\n", contract.BaseAny()))
		}
		c.commitAs("dev_mach", "Mach", c.fileChange(".git/config", serversConfig, contract.BaseAny()))
		l.apply()
		n := c.device("New", contract.DeviceLaptop)
		n.mustRead(".git/config", computersConfig)
		for _, d := range []*device{l, n} {
			if got := d.toReview(); !slices.Equal(got, []string{".git/config"}) {
				t.Fatalf("%s: waits %q", d.name, got)
			}
		}
		n.restart()
		n.flush()
		n.mustRead(".git/config", computersConfig)
		if got := c.remoteContent(".git/config"); got != serversConfig {
			t.Fatalf("the new computer sent its copy over the server's: %q", got)
		}
		if got := n.toReview(); len(got) != 1 {
			t.Fatalf("after a restart waits %q", got)
		}
		want := computersConfig
		if accept {
			want = serversConfig
			if err := n.s.AcceptReview(testCtx(t), testNS, ".git/config"); err != nil {
				t.Fatal(err)
			}
		} else if err := n.s.RejectReview(testCtx(t), testNS, ".git/config"); err != nil {
			t.Fatal(err)
		}
		n.flush()
		n.mustRead(".git/config", want)
		if got := c.remoteContent(".git/config"); got != want || len(n.toReview()) != 0 {
			t.Fatalf("accept %v: stored %q, waits %q", accept, got, n.toReview())
		}
	}
}

// Without a version of a computer the file waits as before, and the router is asked once. A computer that wrote last, or
// said yes and then wrote, needs no review anywhere; one that deleted the file brings no older version back.
func TestSyncANewComputerWithoutAComputersVersion(t *testing.T) {
	c := newCluster(t)
	m := c.device("Mach", contract.DeviceMachine)
	l := c.device("Old", contract.DeviceLaptop)
	l.write("app/.mcp.json", `{"mcpServers":{}}`)
	l.write("both/.mcp.json", `{"a":1}`)
	l.flush()
	m.write("server/.mcp.json", `{"s":1}`)
	c.commitAs(m.id, m.name, c.fileChange("both/.mcp.json", `{"a":2}`, contract.BaseAny()))
	m.apply()
	m.flush()
	l.remove("app/.mcp.json")
	l.flush()
	c.commitAs(m.id, m.name, c.fileChange("app/.mcp.json", `{"back":1}`, contract.BaseAny()))
	c.commitAs(l.id, l.name, c.fileChange("both/.mcp.json", `{"a":3}`, contract.BaseAny()))

	n := c.device("New", contract.DeviceLaptop)
	n.mustRead("both/.mcp.json", `{"a":3}`)
	got := n.toReview()
	slices.Sort(got)
	if !slices.Equal(got, []string{"app/.mcp.json", "server/.mcp.json"}) || n.exists("app/.mcp.json") || n.exists("server/.mcp.json") {
		t.Fatalf("waits %q", got)
	}
	n.st.mu.Lock()
	n.st.olderReads = 0
	n.st.mu.Unlock()
	n.rescan()
	if n.st.entriesAt() != 0 || len(n.toReview()) != 2 {
		t.Fatalf("asked %d times again, waits %q", n.st.entriesAt(), n.toReview())
	}
}

// A computer that has the file, and one that deleted it, are as before.
func TestSyncAComputerWithTheProtectedFileKeepsIt(t *testing.T) {
	c := newCluster(t)
	l := c.device("Old", contract.DeviceLaptop)
	l.write("app/.mcp.json", `{"a":1}`)
	l.flush()
	n := c.device("New", contract.DeviceLaptop)
	n.mustRead("app/.mcp.json", `{"a":1}`)
	n.stop()
	n.remove("app/.mcp.json")
	c.mu.Lock()
	c.kinds["dev_mach"] = contract.DeviceMachine
	c.mu.Unlock()
	c.commitAs("dev_mach", "Mach", c.fileChange("app/.mcp.json", `{"m":1}`, contract.BaseAny()))
	n.start()
	n.flush()
	if n.exists("app/.mcp.json") || len(n.toReview()) != 1 || n.st.entriesAt() != 0 {
		t.Fatalf("exists %v, waits %q", n.exists("app/.mcp.json"), n.toReview())
	}
}

// What is back is counted by project, and only once the router's list was read (state.md §13.8).
func TestSyncCountsWhatIsBack(t *testing.T) {
	c := newCluster(t)
	l := c.device("Old", contract.DeviceLaptop)
	files := map[string]string{"shop/a.txt": "aaaa", "shop/.git/HEAD": "ref: refs/heads/main\n", "notes.txt": "n", "site/x/b.txt": "bb",
		"tree/.git": "gitdir: /somewhere/else/.git/worktrees/tree\n", "tree/c.txt": "c"} // the .git file never comes
	for p, s := range files {
		l.write(p, s)
	}
	long := time.Now().AddDate(0, 0, -40)
	l.setMtime("shop/a.txt", long) // git writes in its own folder all the time, also right after a first copy
	l.flush()
	n := c.device("New", contract.DeviceLaptop)
	var got []contract.ProjectRestore
	eventually(t, 10*time.Second, "a whole count", func() bool {
		projects, listed := n.s.RestoreProjects()
		got = projects
		return listed && len(projects) == 4 && !slices.ContainsFunc(projects, func(p contract.ProjectRestore) bool { return p.Here != p.Files })
	})
	want := map[string]int64{"": 1, "shop": 2, "site": 1, "tree": 1}
	for _, p := range got {
		if p.SpaceID != testNS || p.Files != want[p.Path] || p.Left != 0 || p.Used == 0 {
			t.Errorf("%+v of %q", p, c.remotePaths(""))
		}
		if p.Path == "shop" && p.Used != long.UnixMilli() {
			t.Errorf("shop was used %v, not %v", time.UnixMilli(p.Used), long)
		}
	}
}
