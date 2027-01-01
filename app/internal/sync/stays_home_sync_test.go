package sync

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// agentsIgnore names the agents' own files in a project, as people do who keep them to themselves.
const agentsIgnore = "CLAUDE.md\nCLAUDE.local.md\n.claude/\n.mcp.json\nAGENTS.md\n.codex/\nGEMINI.md\ndata/\n"

var agentsFiles = []string{"CLAUDE.md", "CLAUDE.local.md", ".claude/commands/x.md", ".mcp.json", "AGENTS.md", ".codex/config.toml", ".codex/hooks.json", "GEMINI.md"}

// What git ignores stays, whatever its name is, in both directions and for everybody who asks the rules (state.md §10.1).
func TestWhatGitIgnoresStaysWithoutAnException(t *testing.T) {
	for _, fold := range []contract.RuleFold{contract.FoldNone, contract.FoldAPFS, contract.FoldWide} {
		f := (&frame{fold: fold}).child([]byte(agentsIgnore), nil, nil, "")
		for _, p := range append([]string{".claude", ".codex"}, agentsFiles...) {
			if strings.Contains(p, "/") {
				continue // the walk does not go into the folder
			}
			if d := newRules(nil, true).decide(f, p, strings.HasPrefix(p, ".c")); d.reason != "gitignore" {
				t.Errorf("fold %v: %s: %+v", fold, p, d)
			}
		}
		if d := newRules(nil, true).decide(f, ".MCP.JSON", false); d.excluded != (fold != contract.FoldNone) {
			t.Errorf("fold %v: .MCP.JSON: %+v", fold, d)
		}
	}
	if !NewFolderRules().In("", []byte(agentsIgnore), nil, nil).LeavesOut(".claude") {
		t.Error("another part of the program goes into .claude")
	}

	c := newCluster(t)
	a := c.device("Mac", contract.DeviceLaptop)
	a.write("shop/.gitignore", agentsIgnore)
	a.write("shop/a.txt", "1")
	a.write("shop/data/x.csv", "1")
	for _, p := range agentsFiles {
		a.write("shop/"+p, "only here")
	}
	a.flush()
	if got := c.remotePaths("shop"); !slices.Equal(got, []string{"shop", "shop/.gitignore", "shop/a.txt"}) {
		t.Errorf("the hub has %q", got)
	}
	if size, err := Measure(testCtx(t), a.root, 1<<30); err != nil || size.Files != 2 {
		t.Errorf("the first look counts %+v, %v", size, err)
	}
	// Each is an ignored file like any other.
	a.wantHome("shop", contract.HomeFiles{Why: contract.HomeIgnored, Count: 8, Files: []string{"shop/.claude/", "shop/.codex/", "shop/.mcp.json"}})

	// One that comes from elsewhere is not written over the one here, nor made where there is none.
	c.commitAs("dev_other", "Other", c.fileChange("shop/.mcp.json", "of another one", contract.BaseAbsent()))
	s := c.device("Box", contract.DeviceMachine)
	a.apply()
	s.apply()
	a.mustRead("shop/.mcp.json", "only here")
	if s.exists("shop/.mcp.json") {
		t.Error("a server got a file that git ignores")
	}
}

// An earlier version brought such files along. Nothing deletes them: not at the hub, and on no machine. What happens to them here is
// nobody else's from now on.
func TestIgnoredFilesOfAnEarlierVersionStayEverywhere(t *testing.T) {
	agentFilesAwake(t)
	c := newCluster(t)
	a, b, s := c.device("Mac", contract.DeviceLaptop), c.device("Air", contract.DeviceLaptop), c.device("Box", contract.DeviceMachine)
	a.write("beside.txt", "so that the space is never empty")
	a.write("shop/.gitignore", agentsIgnore)
	at := map[string]int64{}
	for _, p := range agentsFiles {
		a.write("shop/"+p, "text of "+p)
	}
	a.flush()
	for _, p := range agentsFiles {
		at[p] = c.mustEntry("shop/" + p).Version
	}
	b.apply()
	s.apply()

	contract.IgnoredAgentFiles = false
	all := []*device{a, b, s}
	for _, d := range all {
		d.restart()
	}
	a.write("shop/.mcp.json", "a new key")
	a.remove("shop/CLAUDE.md")
	b.write("shop/b.txt", "goes on")
	if err := os.RemoveAll(s.abs("shop/.codex")); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		for _, d := range all {
			d.flush()
			d.rescan()
			d.apply()
		}
	}
	for _, p := range agentsFiles {
		if v := c.mustEntry("shop/" + p).Version; v != at[p] {
			t.Errorf("%s has version %d at the hub, not %d", p, v, at[p])
		}
		b.mustRead("shop/"+p, "text of "+p)
		if !strings.HasPrefix(p, ".codex/") {
			s.mustRead("shop/"+p, "text of "+p)
		}
		if p != "CLAUDE.md" && p != ".mcp.json" {
			a.mustRead("shop/"+p, "text of "+p)
		}
	}
	a.mustRead("shop/.mcp.json", "a new key")
	a.mustRead("shop/b.txt", "goes on")
	for _, d := range all {
		if held := d.heldDeletes(); len(held) != 0 {
			t.Errorf("%s asks about %+v", d.name, held)
		}
	}
	// The project is deleted on one computer. The others keep what is theirs alone now.
	if err := os.RemoveAll(b.abs("shop")); err != nil {
		t.Fatal(err)
	}
	t.Logf("before: hub %q, Mac %q", c.remotePaths("shop"), a.names("shop"))
	b.flush()
	t.Logf("deleted: hub %q", c.remotePaths("shop"))
	a.apply()
	s.apply()
	if !slices.ContainsFunc(a.names("shop"), func(n string) bool { text, _ := a.read("shop/" + n); return text == "a new key" }) {
		t.Error("the text that was only on the Mac is gone")
	}
	a.mustRead("shop/.codex/config.toml", "text of .codex/config.toml")
	for range 2 {
		for _, d := range all {
			d.flush()
			d.rescan()
			d.apply()
		}
	}
	t.Logf("after: hub %q, Mac %q, Air %q, Box %q", c.remotePaths("shop"), a.names("shop"), b.names("shop"), s.names("shop"))
	s.mustRead("shop/CLAUDE.local.md", "text of CLAUDE.local.md")
}

// The keys in files that go along are named for as long as they go, also after a restart, and on the machine that sent them.
func TestAKeyThatGoesIsNamedAfterARestart(t *testing.T) {
	c := newCluster(t)
	a := c.device("Mac", contract.DeviceLaptop)
	const with, without = `{"mcpServers":{"gh":{"env":{"GITHUB_TOKEN":"fake-token"}}}}`, `{"mcpServers":{"gh":{"env":{"GITHUB_TOKEN":"${GITHUB_TOKEN}"}}}}`
	a.write("shop/.mcp.json", with)
	a.write("web/.mcp.json", with)
	a.write("old/.mcp.json", with)
	a.flush()
	b := c.device("Air", contract.DeviceLaptop)
	b.apply()
	b.restart()
	named := func(d *device, want ...string) {
		t.Helper()
		var got []string
		for _, w := range d.warnings(contract.WarnProjectFileSecret) {
			got = append(got, w.Details["path"].(string)+w.Details["keyPath"].(string))
		}
		slices.Sort(got)
		for i := range want {
			want[i] += "/.mcp.json/mcpServers/gh/env/GITHUB_TOKEN"
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s names %q, want %q", d.name, got, want)
		}
	}
	named(a, "old", "shop", "web")
	named(b)
	a.restart()
	named(a, "old", "shop", "web")

	a.write("shop/.mcp.json", without)
	a.write("old/.gitignore", ".mcp.json\n")
	a.flush()
	named(a, "web")
	b.apply()
	b.write("web/.mcp.json", without)
	b.flush()
	a.apply()
	a.rescan()
	named(a)
	a.restart()
	named(a)
}

// Most files of a folder with repositories lie in a .git, and no question counts those: not among the deletes, nor in what the share is of.
func TestManyDeletesBesideGit(t *testing.T) {
	for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		t.Run(string(kind), func(t *testing.T) {
			c := newCluster(t)
			a := c.device("Mac", contract.DeviceLaptop)
			names := bulk(a, "work/shop", 400)
			bulk(a, "work/other", 600)
			for i := range 3000 {
				a.write("work/other/"+objectPath(objectID(strings.Repeat("o", i))), "zlib")
			}
			a.flush()
			d := a
			if kind == contract.DeviceMachine {
				d = c.device("Box", kind)
				d.apply()
			}
			if err := os.RemoveAll(d.abs("work/shop")); err != nil {
				t.Fatal(err)
			}
			d.flush()
			if held := d.heldDeletes(); len(held) != 1 || held[0].Text.Count != 400 {
				t.Errorf("held: %+v", held)
			}
			c.mustEntry(names[0])
		})
	}
}
