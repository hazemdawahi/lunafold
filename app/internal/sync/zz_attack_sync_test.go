package sync

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const zzWith = `{"mcpServers":{"gh":{"env":{"GITHUB_TOKEN":"fake-token"}}}}`

func zzKeys(d *device) (got []string) {
	for _, w := range d.warnings(contract.WarnProjectFileSecret) {
		got = append(got, fmt.Sprint(w.Details["path"], w.Details["keyPath"]))
	}
	slices.Sort(got)
	return got
}

// C1: the delete of an older version reaches a machine before its first look after the upgrade.
func TestZzDeleteBeforeTheFirstLook(t *testing.T) {
	for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		for _, what := range []string{"delete", "edit", "project"} {
			t.Run(string(kind)+"/"+what, func(t *testing.T) {
				agentFilesAwake(t)
				c := newCluster(t)
				a := c.device("Mac", contract.DeviceLaptop)
				a.write("beside.txt", "x")
				a.write("shop/.gitignore", agentsIgnore)
				a.write("shop/a.txt", "1")
				a.write("shop/CLAUDE.md", "notes")
				a.write("shop/.mcp.json", "{}")
				a.flush()
				b := c.device("Dev", kind)
				b.apply()
				b.mustRead("shop/CLAUDE.md", "notes")
				b.stop()
				switch what {
				case "delete":
					a.remove("shop/CLAUDE.md")
					a.remove("shop/.mcp.json")
				case "edit":
					a.write("shop/CLAUDE.md", "other notes")
					a.write("shop/.mcp.json", "[]")
				case "project":
					if err := os.RemoveAll(a.abs("shop")); err != nil {
						t.Fatal(err)
					}
				}
				a.flush()
				a.stop()
				contract.IgnoredAgentFiles = false
				w, _ := b.router.Welcome()
				w.Heads = contract.SeqMap{testNS: c.base.Head(testNS)}
				b.router.SetWelcome(w)
				b.begin()
				b.apply()
				b.rescan()
				b.flush()
				for p, want := range map[string]string{"shop/CLAUDE.md": "notes", "shop/.mcp.json": "{}"} {
					if got, ok := b.read(p); !ok || got != want {
						t.Errorf("FINDING %s: there %v, %q", p, ok, got)
					}
					if slices.Contains(b.st.committedPaths(), p) {
						t.Errorf("FINDING %s went up", p)
					}
				}
			})
		}
	}
}

// C2: no key path has a value.
func TestZzNoValueInAKeyPath(t *testing.T) {
	for _, x := range []struct{ file, text, secret string }{
		{"a/.codex/config.toml", "[mcp_servers.a]\nurl = \"https://a.invalid\"\nargs = [\n  \"--header\",\n  \"Authorization: Basic ZmFrZTpmYWtl==\",\n]\nbroken = \"\n", "zmfrztpmywtl"},
		{"a/.codex/config.toml", "[mcp_servers.a]\nargs = [\n  \"https://x-access-token:fakepass@git.invalid/?a=b\",\n]\nbroken = \"\n", "fakepass"},
		{"a/.codex/config.toml", "[mcp_servers.\"https://ada:fakepass@a.invalid/\".env]\nAPI_KEY = \"x\"\n", "fakepass"},
		{"a/.mcp.json", `{"mcpServers":{"https://ada:fakepass@a.invalid/":{"headers":{"Authorization":"x"}}}}`, "fakepass"},
		{"a/.git/config", "[http \"https://ada:fakepass@a.invalid/\"]\n\textraheader = x\n", "fakepass"},
		{"a/.git/config", "[remote \"origin\"]\n\turl = https://ada:fakepass@a.invalid/x?y=z\n", "fakepass"},
	} {
		got := projectSecretScanner(x.file)([]byte(x.text))
		t.Logf("%s: %q", x.file, got)
		if strings.Contains(strings.ToLower(fmt.Sprint(got)), x.secret) {
			t.Errorf("FINDING a value in a key path of %s: %q", x.file, got)
		}
	}
}

// What the scanner sees and does not see: only logged.
func TestZzScannerSees(t *testing.T) {
	gh := "ghp_" + strings.Repeat("a1", 18)
	for _, x := range [][2]string{
		{"a/.codex/config.toml", "[mcp_servers.a]\nurl = \"https://a.invalid\"\nbearer_token_env_var = \"" + gh + "\"\n"},
		{"a/.codex/config.toml", "cli_auth_credentials_store = \"keyring\"\n"},
		{"a/.mcp.json", `{"mcpServers":{"a":{"env":{"MAX_MCP_OUTPUT_TOKENS":"25000"}}}}`},
		{"a/.mcp.json", `{"mcpServers":{"a":{"args":["--api-key","abcdefgh12345678"]}}}`},
		{"a/.mcp.json", `{"mcpServers":{"a":{"args":["--api-key=abcdefgh12345678"]}}}`},
		{"a/.mcp.json", `{"mcpServers":{"a":{"env":{"GITHUB_TOKEN":"` + gh + `"}}}}`},
		{"a/.mcp.json", `{"mcpServers":{"a":{"env":{"GITHUB_TOKEN":"${input:gh}"}}}}`},
		{"a/.mcp.json", `{"mcpServers":{"a":{"env":{"A_TOKEN":"$A_TOKEN","B_TOKEN":"${env:B}"}}}}`},
		{"a/.git/config", "[sendemail]\n\tsmtpPass = fake\n"},
		{"a/.git/config", "[http]\n\tcookieFile = ~/.gitcookies\n\tsslCertPasswordProtected = true\n"},
		{"a/.git/config", "[remote \"origin\"] url = https://ada:fakepass@a.invalid/x\n"},
		{"a/.git/config", "[remote \"origin\"]\n\turl = https://fakeusertoken@a.invalid/x\n"},
		{"a/.mcp (conflict from Air 2026-12-31 100000).json", zzWith},
		{"a/.mcp.json.bak", zzWith},
		{"a/.cursor/mcp.json", zzWith}, {"a/.vscode/mcp.json", zzWith}, {"a/.gemini/settings.json", zzWith}, {"a/.npmrc", "//x/:_authToken=fake"},
	} {
		scan := projectSecretScanner(x[0])
		if scan == nil {
			t.Logf("%s: not looked through", x[0])
			continue
		}
		t.Logf("%s %q: %q", x[0], x[1], scan([]byte(x[1])))
	}
}

// C4: ignored for a while, then let in again with the same text.
func TestZzLetInAgainIsNamed(t *testing.T) {
	c := newCluster(t)
	a := c.device("Mac", contract.DeviceLaptop)
	a.write("shop/a.txt", "1")
	a.write("shop/.mcp.json", zzWith)
	a.flush()
	t.Logf("sent: %q", zzKeys(a))
	a.write("shop/.gitignore", ".mcp.json\n")
	a.flush()
	a.rescan()
	t.Logf("ignored: %q", zzKeys(a))
	a.write("shop/.gitignore", "other\n")
	a.flush()
	a.rescan()
	a.flush()
	got := zzKeys(a)
	a.restart()
	after := zzKeys(a)
	t.Logf("in again: %q, after a restart: %q, hub: %q", got, after, c.remotePaths("shop"))
	if len(got) != 1 {
		t.Errorf("FINDING the key goes along and is not named before a restart: %q, then %q", got, after)
	}
}

// C6: what a server deletes while its text stands elsewhere: the server does not ask, and the hub?
func TestZzOneMind(t *testing.T) {
	c := newCluster(t)
	a := c.device("Mac", contract.DeviceLaptop)
	for i := range 60 {
		a.write(fmt.Sprintf("tpl/f%d.txt", i), fmt.Sprint("same ", i))
		a.write(fmt.Sprintf("two/f%d.txt", i), fmt.Sprint("same ", i))
	}
	a.write("repo/.git/HEAD", "ref: refs/heads/main\n")
	for i := range 400 {
		a.write("repo/"+objectPath(objectID(strings.Repeat("o", i))), "zlib")
	}
	a.flush()
	s := c.device("Box", contract.DeviceMachine)
	s.apply()
	if err := os.RemoveAll(s.abs("two")); err != nil {
		t.Fatal(err)
	}
	_, err := s.s.Flush(testCtx(t), testNS)
	t.Logf("flush: %v; on the server: %+v; at the hub: %+v", err, s.heldDeletes(), c.base.Guards())
	if (len(s.heldDeletes()) > 0) != (len(c.base.Guards()) > 0) {
		t.Error("FINDING the server and the hub are of two minds")
	}
}

// C7: a review and a held delete of an ignored agent file, from before the upgrade.
func TestZzWaitingFromBefore(t *testing.T) {
	agentFilesAwake(t)
	c := newCluster(t)
	a := c.device("Mac", contract.DeviceLaptop)
	a.write("beside.txt", "x")
	a.write("shop/.gitignore", agentsIgnore)
	a.write("shop/a.txt", "1")
	a.write("shop/.mcp.json", "{}")
	for i := range 60 {
		a.write(fmt.Sprintf("shop/.claude/commands/c%d.md", i), fmt.Sprint("command ", i))
	}
	a.flush()
	s := c.device("Box", contract.DeviceMachine)
	s.apply()
	s.write("shop/.mcp.json", `{"mcpServers":{}}`)
	s.flush()
	if err := os.RemoveAll(s.abs("shop/.claude")); err != nil {
		t.Fatal(err)
	}
	s.flush()
	a.apply()
	t.Logf("before: reviews %q, held on the server %+v", a.toReview(), s.heldDeletes())
	a.stop()
	s.stop()
	contract.IgnoredAgentFiles = false
	a.start()
	s.start()
	for range 2 {
		for _, d := range []*device{a, s} {
			d.flush()
			d.apply()
			d.rescan()
		}
	}
	ra, rs := a.report(), s.report()
	t.Logf("after: reviews %q, held on the server %+v; Mac %s up %d down %d %+v; server %s up %d down %d %+v", a.toReview(), s.heldDeletes(),
		ra.State, ra.PendingUploads, ra.PendingDownloads, ra.Warnings, rs.State, rs.PendingUploads, rs.PendingDownloads, rs.Warnings)
	for _, p := range a.toReview() {
		t.Logf("yes to %s: %v", p, a.s.AcceptReview(testCtx(t), testNS, p))
		a.apply()
		got, _ := a.read(p)
		t.Logf("then %q, reviews %q", got, a.toReview())
	}
	if h := s.heldDeletes(); len(h) > 0 {
		n, err := s.s.RejectDeletes(testCtx(t), testNS)
		t.Logf("brought back %d, %v; then held %+v, .claude there: %v", n, err, s.heldDeletes(), s.exists("shop/.claude/commands/c1.md"))
	}
	a.mustRead("shop/.claude/commands/c1.md", "command 1")
}

// The ways an ignored file could still leave: another repository form, a parent's rule, a copy of it.
func TestZzNothingLeaves(t *testing.T) {
	c := newCluster(t)
	a := c.device("Mac", contract.DeviceLaptop)
	git := func(at, exclude string) {
		a.write(at+"/HEAD", "ref: refs/heads/main\n")
		a.write(at+"/config", "[core]\n\tbare = false\n")
		if exclude != "" {
			a.write(at+"/info/exclude", exclude)
		}
	}
	const names = ".mcp.json\nCLAUDE.local.md\n.claude/\n"
	fill := func(dir string) {
		a.write(dir+"/a.txt", "goes "+dir)
		a.write(dir+"/.mcp.json", "secret-text "+dir)
		a.write(dir+"/CLAUDE.local.md", "secret-text "+dir)
		a.write(dir+"/.claude/settings.local.json", `{"env":{"A":"secret-text"}}`)
		a.write(dir+"/.mcp (conflict from Air 2026-12-31 100000).json", "secret-text copy "+dir)
	}
	// by info/exclude, in a linked worktree, in a submodule
	git("shop/.git", names)
	fill("shop")
	a.write("shop/.git/worktrees/wt/HEAD", "ref: refs/heads/wt\n")
	a.write("shop/.git/worktrees/wt/commondir", "../..\n")
	a.write("shop/.git/worktrees/wt/gitdir", a.abs("wt/.git")+"\n")
	a.write("wt/.git", "gitdir: ../shop/.git/worktrees/wt\n")
	fill("wt")
	git("shop/.git/modules/lib", names)
	a.write("shop/lib/.git", "gitdir: ../.git/modules/lib\n")
	fill("shop/lib")
	// by a parent's .gitignore over a nested repository
	a.write("group/.gitignore", names)
	git("group/in/.git", "")
	fill("group/in")
	// by capitals, and a folder in the line
	for _, n := range []string{".MCP.json", "claude.local.md", ".CLAUDE/x.md"} {
		a.write("caps/"+n, "secret-text")
	}
	a.write("caps/.gitignore", "/.MCP.json\n/claude.local.md\n.CLAUDE/\n**/.mcp*.json\n")
	a.flush()
	a.rescan()
	a.flush()
	for _, p := range c.remotePaths("") {
		if en, ok := c.entry(p); ok && en.Kind == contract.EntryFile && strings.Contains(c.remoteContent(p), "secret-text") {
			t.Errorf("FINDING the hub has %s", p)
		}
	}
	t.Logf("%q", c.remotePaths(""))
}

// A folder that was just made, its .gitignore saved beside the file, and one that a server changes.
func TestZzRuleOfAServer(t *testing.T) {
	c := newCluster(t)
	a := c.device("Mac", contract.DeviceLaptop)
	a.write("shop/.gitignore", ".mcp.json\n.claude/\n")
	a.write("shop/a.txt", "1")
	a.write("shop/.mcp.json", "secret-text")
	a.write("shop/.claude/x.md", "secret-text")
	a.flush()
	s := c.device("Box", contract.DeviceMachine)
	s.apply()
	s.write("shop/.gitignore", "nothing\n!.mcp.json\n")
	s.write("shop/.lunafoldignore", "!.mcp.json\n!.claude/\n")
	s.flush()
	a.apply()
	a.rescan()
	a.write("shop/a.txt", "2")
	a.flush()
	a.restart()
	a.flush()
	for _, p := range c.remotePaths("shop") {
		if strings.Contains(p, "mcp") || strings.Contains(p, "claude") {
			t.Errorf("FINDING the hub has %s by a server's rule", p)
		}
	}
	t.Logf("%q; reviews %+v", c.remotePaths("shop"), a.report().Reviews)
}

// A computer that joins after the upgrade, and the way back that the decision names.
func TestZzJoinsAndLetsInAgain(t *testing.T) {
	agentFilesAwake(t)
	c := newCluster(t)
	a := c.device("Mac", contract.DeviceLaptop)
	a.write("shop/.gitignore", "CLAUDE.md\n")
	a.write("shop/a.txt", "1")
	a.write("shop/CLAUDE.md", "old notes")
	a.flush()
	a.stop()
	contract.IgnoredAgentFiles = false
	a.start()
	a.write("shop/CLAUDE.md", "new notes")
	a.flush()
	b := c.device("Air", contract.DeviceLaptop)
	b.apply()
	r := b.report()
	home := b.s.AtHome(testNS, "")
	t.Logf("joined: %q, %s up %d down %d, warnings %+v, at home %+v; on the first %+v", b.names("shop"), r.State, r.PendingUploads, r.PendingDownloads, r.Warnings, home, a.s.AtHome(testNS, ""))
	a.write("shop/.lunafoldignore", "!CLAUDE.md\n")
	a.flush()
	a.rescan()
	a.flush()
	a.apply()
	text, _ := a.read("shop/CLAUDE.md")
	t.Logf("let in: CLAUDE.md is %q, names %q", text, a.names("shop"))
	if text != "new notes" {
		t.Error("FINDING the way back of D-1705 puts the old text in the place of the new one")
	}
}

// C10: how a key of an earlier version is taken away again.
func TestZzAnOldKeyGoes(t *testing.T) {
	agentFilesAwake(t)
	c := newCluster(t)
	a := c.device("Mac", contract.DeviceLaptop)
	a.write("shop/.gitignore", ".mcp.json\n")
	a.write("shop/a.txt", "1")
	a.write("shop/.mcp.json", zzWith)
	a.flush()
	s := c.device("Box", contract.DeviceMachine)
	s.apply()
	a.stop()
	s.stop()
	contract.IgnoredAgentFiles = false
	a.start()
	s.start()
	t.Logf("after the upgrade: the Mac names %q, at home %+v; the server has it %v", zzKeys(a), a.s.AtHome(testNS, ""), s.exists("shop/.mcp.json"))
	all := func() {
		for range 2 {
			for _, d := range []*device{a, s} {
				d.flush()
				d.apply()
				d.rescan()
			}
		}
	}
	a.remove("shop/.mcp.json")
	all()
	_, hub := c.entry("shop/.mcp.json")
	t.Logf("deleted on the Mac: the hub has it %v, the server %v; the Mac: %s, %+v, at home %+v", hub, s.exists("shop/.mcp.json"), a.report().State, a.report().Warnings, a.s.AtHome(testNS, ""))
	a.write("shop/.gitignore", "#\n")
	all()
	t.Logf("let in: on the Mac %v", a.exists("shop/.mcp.json"))
	a.remove("shop/.mcp.json")
	all()
	_, hub = c.entry("shop/.mcp.json")
	t.Logf("deleted again: the hub has it %v, the server %v", hub, s.exists("shop/.mcp.json"))
}

// What a server takes away without a question: nine of ten files, and a whole .git.
func TestZzWithoutAQuestion(t *testing.T) {
	c := newCluster(t)
	a := c.device("Mac", contract.DeviceLaptop)
	names := bulk(a, "new", 10)
	a.write("repo/.git/HEAD", "ref: refs/heads/main\n")
	a.write("repo/.git/config", "[core]\n")
	a.write("repo/a.txt", "1")
	for i := range 300 {
		a.write("repo/"+objectPath(objectID(strings.Repeat("o", i))), "zlib")
	}
	a.flush()
	s := c.device("Box", contract.DeviceMachine)
	s.apply()
	for _, n := range names[1:] {
		s.remove(n)
	}
	s.flush()
	if err := os.RemoveAll(s.abs("repo/.git")); err != nil {
		t.Fatal(err)
	}
	s.flush()
	s.rescan()
	s.flush()
	a.apply()
	t.Logf("held %+v, hub %+v, new: %q, repo on the Mac: %q, .git %q, reviews %+v", s.heldDeletes(), c.base.Guards(), a.names("new"), a.names("repo"), a.names("repo/.git"), a.report().Reviews)
}

// A folder let in, then the deletes and the line in one page: an ignored file that is here stays.
func TestZzLineAndDeletesInOnePage(t *testing.T) {
	c := newCluster(t)
	a, b := c.device("Mac", contract.DeviceLaptop), c.device("Air", contract.DeviceLaptop)
	a.write("shop/a.txt", "1")
	a.write("shop/dist/x.js", "1")
	a.flush()
	b.apply()
	b.stop()
	if err := os.RemoveAll(a.abs("shop/dist")); err != nil {
		t.Fatal(err)
	}
	a.flush()
	a.write("shop/.gitignore", "dist/\n")
	a.flush()
	b.start()
	b.apply()
	t.Logf("dist is there: %v", b.exists("shop/dist/x.js"))
}
