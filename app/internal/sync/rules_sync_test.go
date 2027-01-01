package sync

import (
	"slices"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestSyncIgnoreRulesAndNeverSynced(t *testing.T) { asThePage(t, testSyncIgnoreRulesAndNeverSynced) }

func testSyncIgnoreRulesAndNeverSynced(t *testing.T, web string) {
	agentFilesAwake(t)
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withOverrides(".env"))

	a.write(".gitignore", "build/\nCLAUDE.md\n*.log\n")
	a.write(".lunafoldignore", "private/\n!keep.log\n")
	a.write("build/out.o", "binary")
	a.write("private/notes.txt", "mine")
	a.write("CLAUDE.md", "# instructions")
	a.write("debug.log", "noise")
	a.write("keep.log", "kept")
	a.write("node_modules/x/index.js", "dep")
	a.write(".DS_Store", "junk")
	a.write(".env", "TOKEN=fake")
	a.write("id_rsa", "fake key")
	a.write(".env.example", "TOKEN=")
	a.write("src/app.go", "package app")
	a.flush()
	for _, p := range []string{".gitignore", ".lunafoldignore", "CLAUDE.md", "keep.log", ".env", ".env.example", "src/app.go"} {
		c.mustEntry(p)
	}
	for _, p := range []string{"build", "build/out.o", "private", "debug.log", "node_modules", ".DS_Store", "id_rsa"} {
		c.noEntry(p)
	}
	if !c.mustEntry(".env").NeverSyncOverride {
		t.Fatal(".env was uploaded without neverSyncOverride")
	}

	// Devices joining now take the space's rule files as their own (no review: nothing local to
	// keep). Laptops materialize entries carrying neverSyncOverride; machines do not (§10.3).
	b := c.device("Beta", contract.DeviceLaptop)
	m := c.device("Mach", contract.DeviceMachine, withOverrides(".env"))
	b.apply()
	m.apply()
	if len(b.s.Reviews(testNS)) != 0 {
		t.Fatalf("reviews at the initial materialization: %+v", b.s.Reviews(testNS))
	}
	b.mustRead(".env", "TOKEN=fake")
	if m.exists(".env") {
		t.Fatal("a machine materialized a neverSyncOverride entry")
	}
	b.mustRead("src/app.go", "package app")
	m.mustRead("src/app.go", "package app")

	// A laptop without its own override may update the entry; a machine's local .env stays local
	// (its overrides do not count: they are laptop-only).
	b.write(".env", "TOKEN=fake2")
	b.flush()
	if got := c.remoteContent(".env"); got != "TOKEN=fake2" {
		t.Fatalf("remote .env %q", got)
	}
	m.write(".env", "MACHINE=1")
	m.write("id_rsa", "machine key")
	m.flush()
	if got := c.remoteContent(".env"); got != "TOKEN=fake2" {
		t.Fatalf("a machine uploaded .env: %q", got)
	}
	c.noEntry("id_rsa")

	// Remote entries the local rules exclude are recorded, not materialized.
	c.commitAs(web, "Web", c.fileChange("private/remote.txt", "from the web", contract.BaseAbsent()),
		c.fileChange("build/remote.o", "obj", contract.BaseAbsent()))
	b.apply()
	if b.exists("private/remote.txt") || b.exists("build/remote.o") {
		t.Fatal("an excluded remote entry was materialized")
	}
	// Excluded local files never produce deletes either.
	b.write("build/local.o", "local")
	b.flush()
	c.mustEntry("build/remote.o")
	c.noEntry("build/local.o")
}

func TestSyncProtectedChangesNeedReviewOnLaptops(t *testing.T) {
	asThePage(t, testSyncProtectedChangesNeedReviewOnLaptops)
}

func testSyncProtectedChangesNeedReviewOnLaptops(t *testing.T, web string) {
	c := newCluster(t)
	l := c.device("Laptop", contract.DeviceLaptop)
	l2 := c.device("Laptop2", contract.DeviceLaptop)
	m := c.device("Mach", contract.DeviceMachine)

	m.write(".vscode/tasks.json", `{"tasks":[]}`)
	m.write(".claude/settings.json", `{"model":"x"}`)
	m.write(".claude/agent-memory/reviewer/notes.md", "agent memory is not protected")
	m.write("src/a.go", "package a")
	m.flush()
	l.apply()
	l.mustRead("src/a.go", "package a")
	l.mustRead(".claude/agent-memory/reviewer/notes.md", "agent memory is not protected")
	if l.exists(".vscode/tasks.json") || l.exists(".claude/settings.json") {
		t.Fatal("a machine's protected change was materialized without review")
	}
	var paths []string
	for _, r := range l.s.Reviews(testNS) {
		if r.Kind != "protected" || r.Writer != "dev_mach" || r.Entry == nil {
			t.Fatalf("review %+v", r)
		}
		paths = append(paths, r.Path)
	}
	if !slices.Equal(paths, []string{".claude/settings.json", ".vscode/tasks.json"}) {
		t.Fatalf("reviews %v", paths)
	}
	if w := l.warnings(contract.WarnProtectedChangePending); len(w) != 1 {
		t.Fatalf("warnings %+v", l.report().Warnings)
	}
	// A local edit of a held path waits too.
	l.write(".vscode/tasks.json", `{"local":true}`)
	l.flush()
	if got := c.remoteContent(".vscode/tasks.json"); got != `{"tasks":[]}` {
		t.Fatalf("a held path was committed: %q", got)
	}
	// He sees what it does before he says yes: the text here, and the one that waits.
	if ch, err := l.s.ReviewChange(testCtx(t), testNS, ".vscode/tasks.json"); err != nil || string(ch.Old) != `{"local":true}` || string(ch.New) != `{"tasks":[]}` || !ch.Whole ||
		ch.Writer != "dev_mach" || ch.ContentID() != l.s.Reviews(testNS)[1].ContentID() {
		t.Fatalf("the change is shown as %+v, %v", ch, err)
	}
	if ch, err := l.s.ReviewChange(testCtx(t), testNS, ".claude/settings.json"); err != nil || ch.Old != nil || string(ch.New) != `{"model":"x"}` {
		t.Fatalf("the new file is shown as %+v, %v", ch, err)
	}
	if _, err := l.s.ReviewChange(testCtx(t), testNS, "src/a.go"); !contract.IsCode(err, contract.CodeNotFound) {
		t.Fatalf("a file that waits for nothing: %v", err)
	}
	l.remove(".vscode")

	// The person said yes to what he saw, and another change of the same file waits by now.
	seen := l.s.Reviews(testNS)[1]
	m.write(".vscode/tasks.json", `{"tasks":["another"]}`)
	m.flush()
	l.apply()
	if err := l.s.AcceptReviewOf(testCtx(t), seen); !contract.IsCode(err, contract.CodeConflict) || l.exists(".vscode/tasks.json") {
		t.Fatalf("a yes to the change of before: %v", err)
	}
	m.write(".vscode/tasks.json", `{"tasks":[]}`)
	m.flush()
	l.apply()

	if err := l.s.AcceptReviewOf(testCtx(t), l.s.Reviews(testNS)[1]); err != nil {
		t.Fatal(err)
	}
	l.mustRead(".vscode/tasks.json", `{"tasks":[]}`)
	if err := l.s.RejectReview(testCtx(t), testNS, ".claude/settings.json"); err != nil {
		t.Fatal(err)
	}
	c.noEntry(".claude/settings.json")
	if len(l.s.Reviews(testNS)) != 0 || len(l.warnings(contract.WarnProtectedChangePending)) != 0 {
		t.Fatalf("reviews left: %+v", l.s.Reviews(testNS))
	}
	if err := l.s.AcceptReview(testCtx(t), testNS, "nothing"); !contract.IsCode(err, contract.CodeNotFound) {
		t.Fatalf("unknown review: %v", err)
	}

	// Laptop and web (owner) changes to protected paths apply directly; machines apply everything.
	l2.write(".vscode/settings.json", `{"editor":1}`)
	l2.flush()
	c.commitAs(web, "Web", c.fileChange(".envrc.d/README", "x", contract.BaseAbsent()),
		c.fileChange(".idea/workspace.xml", "<x/>", contract.BaseAbsent()))
	l.apply()
	m.apply()
	l.mustRead(".vscode/settings.json", `{"editor":1}`)
	l.mustRead(".idea/workspace.xml", "<x/>")
	m.mustRead(".vscode/settings.json", `{"editor":1}`)
	if len(l.s.Reviews(testNS)) != 0 {
		t.Fatalf("owner changes were held: %+v", l.s.Reviews(testNS))
	}
}

// A commit or a merge that the agent makes on a server is ordinary work: nothing of it waits for the owner (state.md §10.4).
func TestSyncACommitOnAServerNeedsNoReview(t *testing.T) {
	c := newCluster(t)
	l := c.device("Laptop", contract.DeviceLaptop)
	m := c.device("Mach", contract.DeviceMachine)
	l.gitRepo(objectID("one"))
	l.write(".git/COMMIT_EDITMSG", "one\n")
	l.flush()
	m.apply()
	id := objectID("two")
	m.writeObject(id)
	m.write(".git/index", string(gitIndexFile(map[string]string{"a.txt": id}, nil)))
	m.write(".git/refs/heads/main", id+"\n")
	m.write(".git/logs/HEAD", "one two\n")
	m.write(".git/COMMIT_EDITMSG", "two\n")
	m.flush()
	l.apply()
	l.mustRead(".git/refs/heads/main", id+"\n")
	l.mustRead(".git/COMMIT_EDITMSG", "two\n")
	// A merge that stopped at a conflict, and a commit picked from another branch.
	for name, text := range map[string]string{"MERGE_HEAD": id, "MERGE_MODE": "", "MERGE_MSG": "Merge branch 'two'", "AUTO_MERGE": id,
		"CHERRY_PICK_HEAD": id, "SQUASH_MSG": "two", "REBASE_HEAD": id, "REVERT_HEAD": id} {
		m.write(".git/"+name, text+"\n")
	}
	m.flush()
	l.apply()
	l.mustRead(".git/MERGE_MSG", "Merge branch 'two'\n")
	if r := l.s.Reviews(testNS); len(r) != 0 || len(l.warnings(contract.WarnProtectedChangePending)) != 0 {
		t.Fatalf("a commit or a merge waits for the owner: %+v", r)
	}
}

func TestSyncRuleFilesFromOthersNeedReviewForUploads(t *testing.T) {
	c := newCluster(t)
	l := c.device("Laptop", contract.DeviceLaptop)
	m := c.device("Mach", contract.DeviceMachine)
	l.write(".gitignore", "*.tmp\n")
	l.flush()
	m.apply()
	m.write(".gitignore", "*.tmp\nsecret-dir/\n")
	m.flush()
	l.apply()
	l.mustRead(".gitignore", "*.tmp\nsecret-dir/\n")
	rs := l.s.Reviews(testNS)
	if len(rs) != 1 || rs[0].Kind != "rules" || rs[0].Path != ".gitignore" {
		t.Fatalf("reviews %+v", rs)
	}
	// Downloads use the new rules at once: the machine's secret-dir content is not materialized.
	m.write("secret-dir/m.txt", "machine")
	m.flush() // the machine's own rules exclude it
	c.noEntry("secret-dir/m.txt")
	// Uploads keep the laptop's own copy until the review is accepted.
	l.write("secret-dir/a.txt", "uploaded under the laptop's own rules")
	l.flush()
	c.mustEntry("secret-dir/a.txt")
	if err := l.s.AcceptReview(testCtx(t), testNS, ".gitignore"); err != nil {
		t.Fatal(err)
	}
	l.write("secret-dir/b.txt", "now ignored")
	l.flush()
	c.noEntry("secret-dir/b.txt")
	c.mustEntry("secret-dir/a.txt") // newly excluded paths are not deleted remotely

	// Rejecting puts the laptop's own copy back and commits it.
	m.apply()
	m.write(".gitignore", "*.tmp\nsecret-dir/\n*.go\n")
	m.flush()
	l.apply()
	l.mustRead(".gitignore", "*.tmp\nsecret-dir/\n*.go\n")
	if err := l.s.RejectReview(testCtx(t), testNS, ".gitignore"); err != nil {
		t.Fatal(err)
	}
	l.mustRead(".gitignore", "*.tmp\nsecret-dir/\n")
	if got := c.remoteContent(".gitignore"); got != "*.tmp\nsecret-dir/\n" {
		t.Fatalf("remote .gitignore %q", got)
	}
}

func TestSyncSecretsInProjectFiles(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.write(".claude/settings.json", `{"env":{"ANTHROPIC_API_KEY":"fake-key-for-tests","DEBUG":"1"}}`)
	a.write(".mcp.json", `{"mcpServers":{"gh":{"env":{"GITHUB_TOKEN":"fake-token"}}}}`)
	a.flush()
	c.noEntry(".claude/settings.json")
	c.mustEntry(".mcp.json")
	w := a.warnings(contract.WarnSettingsContainsSecret)
	if len(w) != 1 || w[0].Details["keyPath"] != "/env/ANTHROPIC_API_KEY" || w[0].Details["path"] != ".claude/settings.json" {
		t.Fatalf("settings warnings %+v", w)
	}
	w = a.warnings(contract.WarnProjectFileSecret)
	if len(w) != 1 || w[0].Details["keyPath"] != "/mcpServers/gh/env/GITHUB_TOKEN" {
		t.Fatalf("project file warnings %+v", w)
	}
	for _, w := range a.report().Warnings {
		for _, v := range w.Details {
			if s, ok := v.(string); ok && (s == "fake-key-for-tests" || s == "fake-token") {
				t.Fatal("a warning carries a secret value")
			}
		}
	}
	a.write(".claude/settings.json", `{"env":{"DEBUG":"1"}}`)
	a.flush()
	c.mustEntry(".claude/settings.json")
	if len(a.warnings(contract.WarnSettingsContainsSecret)) != 0 {
		t.Fatal("warning not cleared")
	}
}
