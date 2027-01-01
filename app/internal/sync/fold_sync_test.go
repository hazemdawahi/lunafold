package sync

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// S4 (DESIGN-crossos §2.8, files.md §2.2 d): APFS opens ".mcp.jſon" (long s) as ".mcp.json",
// ".vſcode/tasks.json" as ".vscode/tasks.json", ".huſky" as ".husky", ".git/conﬁg" (fi ligature)
// as ".git/config" and "credentialſ.json" as "credentials.json".
var foldAliasReviews = []string{".git/con\U0000fb01g", ".hu\U0000017fky/pre-commit", ".mcp.j\U0000017fon",
	".v\U0000017fcode/tasks.json"}

// foldAliasCommit: a laptop syncs its own files, then a machine commits their aliases.
func foldAliasCommit(t *testing.T, foldFS bool) (*cluster, *device) {
	t.Helper()
	c := newCluster(t)
	l := c.device("Laptop", contract.DeviceLaptop)
	l.setFoldFS(foldFS)
	c.device("Mach", contract.DeviceMachine)
	l.gitRepo(objectID("x"))
	l.write(".mcp.json", "laptop mcp config")
	l.write(".vscode/settings.json", "laptop vscode settings")
	l.write(".husky/pre-commit", "laptop hook")
	l.write("credentials.json", "laptop secret")
	l.flush()
	c.noEntry("credentials.json")
	c.commitAs("dev_mach", "Mach",
		c.fileChange(".mcp.j\U0000017fon", "machine mcp config", contract.BaseAbsent()),
		c.fileChange(".v\U0000017fcode/tasks.json", "machine tasks", contract.BaseAbsent()),
		c.fileChange(".hu\U0000017fky/pre-commit", "machine hook", contract.BaseAbsent()),
		c.fileChange(".git/con\U0000fb01g", evilGitConfig, contract.BaseAbsent()),
		c.fileChange("credential\U0000017f.json", "machine credentials", contract.BaseAbsent()))
	l.apply()
	return c, l
}

func reviewPaths(d *device) []string {
	var held []string
	for _, r := range d.s.Reviews(testNS) {
		held = append(held, r.Path)
	}
	slices.Sort(held)
	return held
}

// On a disk that folds names, the machine's aliases of protected paths wait for review like the
// plain spellings, and the alias of a never-synced file is not written: nothing of the laptop's is
// overwritten or turned into a conflict copy that the next flush would upload.
func TestFoldAliasesFromMachineHeldOnFoldingDisk(t *testing.T) {
	c, l := foldAliasCommit(t, true)
	if held := reviewPaths(l); !slices.Equal(held, foldAliasReviews) {
		t.Fatalf("reviews %+q, want %+q", held, foldAliasReviews)
	}
	l.mustRead(".mcp.json", "laptop mcp config")
	l.mustRead(".git/config", "[core]\n\tbare = false\n")
	l.mustRead(".husky/pre-commit", "laptop hook")
	l.mustRead("credentials.json", "laptop secret")
	if l.exists(".vscode/tasks.json") {
		t.Fatal("the machine's .vſcode/tasks.json was written")
	}
	for _, n := range l.names("") {
		if strings.Contains(n, "conflict from") || n == ".mcp.j\U0000017fon" || n == "credential\U0000017f.json" {
			t.Fatalf("local name %+q", n)
		}
	}
	l.flush()
	if got := c.remoteContent(".mcp.json"); got != "laptop mcp config" {
		t.Fatalf("remote .mcp.json %q", got)
	}
	for _, p := range c.remotePaths("") {
		if e, _ := c.entry(p); e.Kind == contract.EntryFile && c.remoteContent(p) == "laptop secret" {
			t.Fatalf("the laptop's credentials.json was uploaded as %+q", p)
		}
	}
}

// On a case-sensitive disk (Linux) the aliases are other files: they apply directly, as before.
func TestFoldAliasesFromMachineOnCaseSensitiveDisk(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Probe")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if detectFold(root) {
		t.Skip("the test's temp folder folds names; this case needs a case-sensitive disk")
	}
	_, l := foldAliasCommit(t, false)
	if held := reviewPaths(l); !slices.Equal(held, []string{".git/con\U0000fb01g"}) {
		t.Fatalf("reviews %+q", held)
	}
	l.mustRead(".mcp.j\U0000017fon", "machine mcp config")
	l.mustRead(".mcp.json", "laptop mcp config")
	l.mustRead(".v\U0000017fcode/tasks.json", "machine tasks")
	l.mustRead(".hu\U0000017fky/pre-commit", "machine hook")
	l.mustRead("credential\U0000017f.json", "machine credentials")
	l.mustRead("credentials.json", "laptop secret")
}

// diskFolds reports whether the test's temp folder folds names like APFS: it opens
// "credentialſ.json" (long s) as "credentials.json". The alias cases need such a disk (macOS).
func diskFolds(t *testing.T) bool {
	t.Helper()
	return diskOpens(t, "credential\U0000017f.json", "credentials.json")
}

// diskOpens reports whether the test's temp folder opens the file name as other. NTFS takes the two cases of a letter for
// one, and nothing else.
func diskOpens(t *testing.T, name, other string) bool {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := os.Lstat(filepath.Join(dir, other))
	return err == nil
}

// diskRefuses reports whether the test's temp folder refuses a file named name (APFS: EILSEQ for a
// code point its Unicode table does not assign).
func diskRefuses(t *testing.T, name string) bool {
	t.Helper()
	err := os.WriteFile(filepath.Join(t.TempDir(), name), nil, 0o644)
	return errors.Is(err, syscall.EILSEQ)
}

// noRemoteContent fails when a remote file holds content (a file the laptop keeps local).
func noRemoteContent(c *cluster, content string) {
	c.t.Helper()
	for _, p := range c.remotePaths("") {
		if e, _ := c.entry(p); e.Kind == contract.EntryFile && c.remoteContent(p) == content {
			c.t.Fatalf("%q was uploaded as %+q", content, p)
		}
	}
}

// unsafeRules maps the paths of a device's unsafe_path warnings to their rules.
func unsafeRules(d *device) map[string]string {
	out := map[string]string{}
	for _, w := range d.warnings(contract.WarnUnsafePath) {
		p, _ := w.Details["path"].(string)
		r, _ := w.Details["rule"].(string)
		out[p] = r
	}
	return out
}

func wantRules(t *testing.T, d *device, want map[string]string) {
	t.Helper()
	got := unsafeRules(d)
	for p, r := range want {
		if got[p] != r {
			t.Errorf("unsafe_path rule for %+q: %q, want %q (warnings %+v)", p, got[p], r, got)
		}
	}
}

// detectFold answers for the disk whatever the root is named: Go's case swap turns ı into I and İ
// into i, which APFS keeps apart, so roots named "Yazılım", "Çalışma" or "İş" read as case-sensitive
// on a folding disk and the APFS key was never used there.
func TestDetectFoldWhateverTheRootsName(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := os.Lstat(filepath.Join(dir, "A"))
	folds := err == nil
	for _, name := range []string{"Work", "Kişisel", "Yazılım", "Çalışma", "İş", "ıİ"} {
		root := filepath.Join(dir, name)
		if err := os.Mkdir(root, 0o755); err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "darwin" && !strings.ContainsFunc(name, func(r rune) bool { return r < 0x80 }) {
			continue // no ASCII letter to swap, and no volume to ask off macOS
		}
		if got := detectFold(root); got != folds {
			t.Errorf("detectFold(%+q) = %v; the disk folds case: %v", name, got, folds)
		}
	}
}

// A laptop whose folder is named "Yazılım" holds the machine's ".mcp.jſon" for review and keeps its
// credentials.json local: detectFold, not setFoldFS, decides that its disk folds names.
func TestFoldAliasesUnderANonASCIIRoot(t *testing.T) {
	if !diskFolds(t) {
		t.Skip("the test's temp folder keeps ſ and s apart")
	}
	c := newCluster(t)
	l := c.device("Yazılım", contract.DeviceLaptop)
	c.device("Mach", contract.DeviceMachine)
	l.write(".mcp.json", "laptop mcp config")
	l.write("credentials.json", "laptop secret")
	l.flush()
	c.commitAs("dev_mach", "Mach",
		c.fileChange(".mcp.j\U0000017fon", "machine mcp config", contract.BaseAbsent()),
		c.fileChange("credential\U0000017f.json", "machine credentials", contract.BaseAbsent()))
	l.apply()
	l.flush()
	if held := reviewPaths(l); !slices.Equal(held, []string{".mcp.j\U0000017fon"}) {
		t.Fatalf("reviews %+q", held)
	}
	l.mustRead(".mcp.json", "laptop mcp config")
	l.mustRead("credentials.json", "laptop secret")
	noRemoteContent(c, "laptop secret")
}

// A machine's mkdir at a protected file of the laptop, or at a name the disk folds onto one, waits
// for review: applied, it removes the file, or renames it to a conflict copy no rule covers, so the
// settings file's API key would be uploaded.
func TestFoldMachineMkdirOverProtectedFile(t *testing.T) {
	const key = `{"env":{"ANTHROPIC_API_KEY":"sk-ant-api03-fakefakefakefakefakefakefake"}}`
	c := newCluster(t)
	l := c.device("Laptop", contract.DeviceLaptop)
	c.device("Mach", contract.DeviceMachine)
	l.write(".claude/settings.local.json", key)
	l.write(".mcp.json", "laptop mcp config")
	l.write(".husky/pre-commit", "laptop hook")
	l.flush()
	c.noEntry(".claude/settings.local.json")
	held := []string{".claude/settings.local.json", ".husky/pre-commit", ".mcp.json"}
	if diskFolds(t) {
		held = append(held, ".claude/\U0000017fettings.local.json", ".hu\U0000017fky/pre-commit", ".mcp.j\U0000017fon")
	}
	var deletes, mkdirs []contract.Change
	for _, p := range held {
		if e, ok := c.entry(p); ok {
			deletes = append(deletes, contract.Delete(p, contract.BaseVersion(e.Version), false))
		}
		mkdirs = append(mkdirs, contract.Mkdir(p, contract.BaseAbsent(), time.Now().UnixMilli()))
	}
	c.commitAs("dev_mach", "Mach", deletes...)
	c.commitAs("dev_mach", "Mach", mkdirs...)
	l.apply()
	slices.Sort(held)
	if got := reviewPaths(l); !slices.Equal(got, held) {
		t.Fatalf("reviews %+q, want %+q", got, held)
	}
	l.flush()
	l.mustRead(".claude/settings.local.json", key)
	l.mustRead(".mcp.json", "laptop mcp config")
	l.mustRead(".husky/pre-commit", "laptop hook")
	noRemoteContent(c, key)
	for _, p := range l.st.committedPaths() {
		if strings.Contains(p, "conflict from") {
			t.Fatalf("the laptop committed %+q", p)
		}
	}
}

// A conflict copy never takes a folder's never-synced file out of its rule: a machine's file at
// ".docker", or in a case-sensitive space at ".DOCKER" on a disk that folds names, leaves the
// laptop's .docker folder, whose config.json holds registry auth, as it is.
func TestFoldFileOverFolderWithSecret(t *testing.T) {
	const auth = `{"auths":{"registry.example":{"auth":"ZmFrZTpmYWtl"}}}`
	check := func(t *testing.T, c *cluster, l *device, p, rule string) {
		t.Helper()
		l.apply()
		l.flush()
		l.mustRead(".docker/config.json", auth)
		noRemoteContent(c, auth)
		wantRules(t, l, map[string]string{p: rule})
	}
	t.Run("same name", func(t *testing.T) {
		c := newCluster(t)
		l := c.device("Laptop", contract.DeviceLaptop)
		c.device("Mach", contract.DeviceMachine)
		l.write(".docker/config.json", auth)
		l.flush()
		dir := c.mustEntry(".docker")
		c.commitAs("dev_mach", "Mach", contract.Delete(".docker", contract.BaseVersion(dir.Version), true))
		c.commitAs("dev_mach", "Mach", c.fileChange(".docker", "machine file", contract.BaseAbsent()))
		check(t, c, l, ".docker", "kept_local")
	})
	t.Run("fold alias in a case-sensitive space", func(t *testing.T) {
		if !diskOpens(t, ".docker", ".DOCKER") {
			t.Skip("the test's temp folder does not fold names")
		}
		c := newCluster(t)
		c.base.SetCaseInsensitive(testNS, false)
		l := c.device("Laptop", contract.DeviceLaptop, withCaseSensitiveSpace())
		c.device("Mach", contract.DeviceMachine, withCaseSensitiveSpace())
		l.write(".docker/config.json", auth)
		l.flush()
		c.commitAs("dev_mach", "Mach", c.fileChange(".DOCKER", "machine file", contract.BaseAbsent()))
		check(t, c, l, ".DOCKER", "name_collision")
	})
}

// Files the laptop's .gitignore and .lunafoldignore keep local stay local when a machine writes a
// file at their folder's name, or at a name the disk folds onto them ("private-noteſ.txt" is
// "private-notes.txt" on APFS): no conflict copy takes them out of their rules. The ignore files
// name the aliases of their files too, so those are ignored like them (not materialized, no
// warning); a file at the alias of an ignored folder is a name_collision.
func TestFoldIgnoredFilesStayLocal(t *testing.T) {
	setup := func(t *testing.T) (*cluster, *device) {
		c := newCluster(t)
		l := c.device("Laptop", contract.DeviceLaptop)
		c.device("Mach", contract.DeviceMachine)
		l.write(".gitignore", "private-notes.txt\nsecrets/\n")
		l.write(".lunafoldignore", "plans.txt\n")
		l.write("private-notes.txt", "my private notes")
		l.write("plans.txt", "my plans")
		l.write("secrets/token.txt", "my token")
		l.flush()
		return c, l
	}
	check := func(t *testing.T, c *cluster, l *device, want map[string]string) {
		t.Helper()
		l.apply()
		l.flush()
		l.mustRead("private-notes.txt", "my private notes")
		l.mustRead("plans.txt", "my plans")
		l.mustRead("secrets/token.txt", "my token")
		for _, s := range []string{"my private notes", "my plans", "my token"} {
			noRemoteContent(c, s)
		}
		wantRules(t, l, want)
	}
	t.Run("same name", func(t *testing.T) {
		c, l := setup(t)
		c.commitAs("dev_mach", "Mach", c.fileChange("secrets", "machine file", contract.BaseAbsent()))
		check(t, c, l, map[string]string{"secrets": "kept_local"})
	})
	t.Run("fold aliases", func(t *testing.T) {
		if !diskFolds(t) {
			t.Skip("the test's temp folder does not fold names")
		}
		c, l := setup(t)
		c.commitAs("dev_mach", "Mach",
			c.fileChange("private-note\U0000017f.txt", "machine notes", contract.BaseAbsent()),
			c.fileChange("plan\U0000017f.txt", "machine plans", contract.BaseAbsent()),
			c.fileChange("\U0000017fecrets", "machine file", contract.BaseAbsent()))
		check(t, c, l, map[string]string{"\U0000017fecrets": "name_collision"})
		for _, p := range []string{"private-note\U0000017f.txt", "plan\U0000017f.txt"} {
			if r, ok := unsafeRules(l)[p]; ok {
				t.Errorf("%+q: unsafe_path %q; the ignore files name it", p, r)
			}
		}
	})
}

// A machine's name the disk folds onto the laptop's synced notes.txt is not written: notes.txt is
// neither renamed to a conflict copy nor deleted everywhere. A name the disk refuses is reported,
// and AppliedSeq moves past both.
func TestFoldNamesTheDiskCannotHold(t *testing.T) {
	c := newCluster(t)
	l := c.device("Laptop", contract.DeviceLaptop)
	c.device("Mach", contract.DeviceMachine)
	l.write("notes.txt", "laptop notes")
	l.flush()
	refused := "bad\U0001faff.txt"
	var changes []contract.Change
	want := map[string]string{}
	if diskFolds(t) {
		changes = append(changes, c.fileChange("note\U0000017f.txt", "machine notes", contract.BaseAbsent()))
		want["note\U0000017f.txt"] = "name_collision"
	}
	if diskRefuses(t, refused) {
		changes = append(changes, c.fileChange(refused, "machine file", contract.BaseAbsent()))
		want[refused] = "disk_refused"
	}
	if len(changes) == 0 {
		t.Skip("the test's temp folder holds every name")
	}
	res := c.commitAs("dev_mach", "Mach", changes...)
	l.apply()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := l.s.WaitApplied(ctx, testNS, res.Seq); err != nil {
		t.Fatalf("WaitApplied: %v", err)
	}
	l.flush()
	l.mustRead("notes.txt", "laptop notes")
	if got := c.remoteContent("notes.txt"); got != "laptop notes" {
		t.Fatalf("remote notes.txt %q", got)
	}
	for _, n := range l.names("") {
		if strings.Contains(n, "conflict from") {
			t.Fatalf("local name %+q", n)
		}
	}
	wantRules(t, l, want)
}

// On a disk that folds names, a local ".claude/ſettings.json" is the settings file Claude reads and
// "ſecrets.json" is "secrets.json": the first stays local while it has a secret-looking env entry,
// the second is never synced, and ".mcp.jſon" is scanned like .mcp.json (state.md §10.3).
func TestFoldAliasesOfLocalSecretFiles(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.setFoldFS(true)
	a.write(".claude/\U0000017fettings.json", `{"env":{"ANTHROPIC_API_KEY":"sk-ant-api03-fakefakefakefakefakefakefake"}}`)
	a.write("\U0000017fecrets.json", `{"token":"fake"}`)
	a.write(".mcp.j\U0000017fon", `{"mcpServers":{"x":{"url":"https://user:fakepass@example.com/mcp"}}}`)
	a.flush()
	c.noEntry(".claude/\U0000017fettings.json")
	c.noEntry("\U0000017fecrets.json")
	c.mustEntry(".mcp.j\U0000017fon")
	if len(a.warnings(contract.WarnSettingsContainsSecret)) != 1 || len(a.warnings(contract.WarnProjectFileSecret)) != 1 {
		t.Fatalf("warnings %+v", a.report().Warnings)
	}
}

// neverUploaded fails when content's blob reached the store: a file the laptop keeps local was
// uploaded, even when the version that held it was refused or deleted since.
func neverUploaded(c *cluster, content string) {
	c.t.Helper()
	for _, ch := range digestBytes([]byte(content)).Chunks {
		if _, ok := c.base.Blob(ch.SHA256); ok {
			c.t.Fatalf("%q reached the store", content)
		}
	}
}

// setWideFold makes the engine treat its disk as one that folds names but is not APFS (HFS+,
// exFAT, FAT32, …): the path rules and ignore files compare the wide key (D-114).
func (d *device) setWideFold() {
	d.t.Helper()
	e := d.s.engine(testNS)
	if err := e.call(testCtx(d.t), func(context.Context) error {
		e.foldFS, e.foldWide = true, true
		e.rulesChanged()
		return nil
	}); err != nil {
		d.t.Fatal(err)
	}
}

// Rejecting a held change commits the laptop's version only where a scan would upload it: a
// settings file with an API key, a file the laptop's own ignore files keep local, or a file its disk
// holds under another name (the machine's alias) stays local, and the held version is deleted.
func TestFoldRejectCommitsNothingThatStaysLocal(t *testing.T) {
	const key = `{"env":{"ANTHROPIC_API_KEY":"test-key-not-a-real-one"}}`
	setup := func(t *testing.T) (*cluster, *device) {
		c := newCluster(t)
		l := c.device("Laptop", contract.DeviceLaptop)
		c.device("Mach", contract.DeviceMachine)
		l.write(".claude/settings.local.json", key)
		l.flush()
		c.noEntry(".claude/settings.local.json")
		return c, l
	}
	reject := func(t *testing.T, c *cluster, l *device, p string, content string) {
		t.Helper()
		if got := reviewPaths(l); !slices.Contains(got, p) {
			t.Fatalf("reviews %+q, want %+q held", got, p)
		}
		if err := l.s.RejectReview(testCtx(t), testNS, p); err != nil {
			t.Fatalf("reject %+q: %v", p, err)
		}
		l.flush()
		c.noEntry(p)
		neverUploaded(c, content)
		if got := reviewPaths(l); slices.Contains(got, p) {
			t.Fatalf("%+q is still held: %+q", p, got)
		}
	}
	t.Run("settings file with a secret", func(t *testing.T) {
		c, l := setup(t)
		c.commitAs("dev_mach", "Mach", c.fileChange(".claude/settings.local.json", `{"model":"x"}`, contract.BaseAbsent()))
		l.apply()
		reject(t, c, l, ".claude/settings.local.json", key)
		l.mustRead(".claude/settings.local.json", key)
	})
	t.Run("machine folder over a settings file", func(t *testing.T) {
		c, l := setup(t)
		c.commitAs("dev_mach", "Mach", contract.Mkdir(".claude/settings.local.json", contract.BaseAbsent(), time.Now().UnixMilli()))
		l.apply()
		reject(t, c, l, ".claude/settings.local.json", key)
		l.mustRead(".claude/settings.local.json", key)
	})
	t.Run("alias of a settings file", func(t *testing.T) {
		if !diskFolds(t) {
			t.Skip("the test's temp folder does not fold names")
		}
		c, l := setup(t)
		c.commitAs("dev_mach", "Mach", c.fileChange(".claude/\U0000017fettings.local.json", `{"model":"x"}`, contract.BaseAbsent()))
		l.apply()
		reject(t, c, l, ".claude/\U0000017fettings.local.json", key)
		l.mustRead(".claude/settings.local.json", key)
	})
	t.Run("file the laptop's own .lunafoldignore keeps local", func(t *testing.T) {
		c, l := setup(t)
		l.write(".lunafoldignore", ".mcp.json\n")
		l.write(".mcp.json", "laptop-only mcp config")
		l.flush()
		c.noEntry(".mcp.json")
		// The machine's rule file governs downloads at once, uploads only once accepted (state.md §10.1).
		rules := c.mustEntry(".lunafoldignore")
		c.commitAs("dev_mach", "Mach", c.fileChange(".lunafoldignore", "# nothing\n", contract.BaseVersion(rules.Version)))
		l.apply()
		c.commitAs("dev_mach", "Mach", c.fileChange(".mcp.json", "machine mcp config", contract.BaseAbsent()))
		l.apply()
		reject(t, c, l, ".mcp.json", "laptop-only mcp config")
		l.mustRead(".mcp.json", "laptop-only mcp config")
	})
}

// A held alias that the disk holds as another path (".mcp.jſon" where .mcp.json is, ".git/conﬁg"
// where .git/config is) cannot be accepted: that would overwrite the other path, or write nothing
// and drop the review. It stays held; rejecting it deletes the alias and keeps the laptop's files.
func TestFoldAcceptOfAnAliasRefused(t *testing.T) {
	if !diskFolds(t) {
		t.Skip("the test's temp folder does not fold names")
	}
	c, l := foldAliasCommit(t, true)
	for _, p := range foldAliasReviews {
		if err := l.s.AcceptReview(testCtx(t), testNS, p); !contract.IsCode(err, contract.CodeConflict) {
			t.Fatalf("accept %+q: %v", p, err)
		}
	}
	if held := reviewPaths(l); !slices.Equal(held, foldAliasReviews) {
		t.Fatalf("reviews %+q", held)
	}
	l.mustRead(".mcp.json", "laptop mcp config")
	l.mustRead(".git/config", "[core]\n\tbare = false\n")
	l.mustRead(".husky/pre-commit", "laptop hook")
	if l.exists(".vscode/tasks.json") {
		t.Fatal("the machine's .vſcode/tasks.json was written")
	}
	for _, p := range foldAliasReviews {
		if err := l.s.RejectReview(testCtx(t), testNS, p); err != nil {
			t.Fatalf("reject %+q: %v", p, err)
		}
		c.noEntry(p)
	}
	l.flush()
	l.mustRead(".mcp.json", "laptop mcp config")
	l.mustRead(".git/config", "[core]\n\tbare = false\n")
	if got := c.remoteContent(".mcp.json"); got != "laptop mcp config" {
		t.Fatalf("remote .mcp.json %q", got)
	}
}

// On a folding disk that is not APFS, the names it opens as protected or never-synced files are
// held or not written like them (D-114): HFS+ ignores ZWNJ, exFAT stores U+F029 as "." and ends a
// name at U+F000 (measured on macOS 27).
func TestFoldWideDiskAliasesHeld(t *testing.T) {
	c := newCluster(t)
	l := c.device("Laptop", contract.DeviceLaptop)
	l.setWideFold()
	c.device("Mach", contract.DeviceMachine)
	l.write(".mcp.json", "laptop mcp config")
	l.write("credentials.json", "laptop secret")
	l.flush()
	c.noEntry("credentials.json")
	held := []string{".mcp.j\U0000200cson", "\U0000f029vscode/tasks.json", "b/\U0000f029git/config", ".git\U0000f000x/config"}
	var changes []contract.Change
	for _, p := range held {
		changes = append(changes, c.fileChange(p, "machine file", contract.BaseAbsent()))
	}
	changes = append(changes, c.fileChange("credentials.json\U0000f000", "machine credentials", contract.BaseAbsent()),
		c.fileChange("\U0000f029e\U0000200cnv", "machine env", contract.BaseAbsent()))
	c.commitAs("dev_mach", "Mach", changes...)
	l.apply()
	slices.Sort(held)
	if got := reviewPaths(l); !slices.Equal(got, held) {
		t.Fatalf("reviews %+q, want %+q", got, held)
	}
	for _, n := range []string{"credentials.json\U0000f000", "\U0000f029e\U0000200cnv"} {
		if l.exists(n) {
			t.Fatalf("a never-synced alias was written: %+q", n)
		}
	}
	l.flush()
	l.mustRead(".mcp.json", "laptop mcp config")
	l.mustRead("credentials.json", "laptop secret")
	noRemoteContent(c, "laptop secret")
}

// The router asks web sessions and app passwords for a step-up only on paths protected under
// fold(path), so their alias of a protected path reaches the laptop unchecked: on a disk that folds
// names it waits for review like a machine's. Their exact protected paths had that check and apply.
func TestFoldAliasFromWebOrAppPasswordHeld(t *testing.T) {
	withoutBook(t, "the page and a file app write")
	c := newCluster(t)
	l := c.device("Laptop", contract.DeviceLaptop)
	l.setFoldFS(true)
	l.write(".mcp.json", "laptop mcp config")
	l.flush()
	mcp := c.mustEntry(".mcp.json")
	c.commitAs("apw_phone", "Phone", c.fileChange(".mcp.j\U0000017fon", "app password mcp", contract.BaseAbsent()))
	c.commitAs("wss_web", "Web", c.fileChange(".v\U0000017fcode/tasks.json", "web tasks", contract.BaseAbsent()),
		c.fileChange(".mcp.json", "stepped-up web mcp", contract.BaseVersion(mcp.Version)))
	c.commitAs("router", "Router", c.fileChange(".hu\U0000017fky/pre-commit", "restored hook", contract.BaseAbsent()))
	l.apply()
	want := []string{".hu\U0000017fky/pre-commit", ".mcp.j\U0000017fon", ".v\U0000017fcode/tasks.json"}
	if got := reviewPaths(l); !slices.Equal(got, want) {
		t.Fatalf("reviews %+q, want %+q", got, want)
	}
	l.mustRead(".mcp.json", "stepped-up web mcp")
}

// The ignore files match on the disk's fold too: on a disk that folds names a machine's folder
// "ſecrets" or "Secrets" is the laptop's ignored "secrets/", so it is not recorded onto it and its
// files are not uploaded under the folder's name when the machine deletes it; files written later
// into a folder a machine made before the rule named it stay local as well.
func TestFoldIgnoredFolderAliases(t *testing.T) {
	for _, alias := range []string{"\U0000017fecrets", "Secrets"} {
		t.Run(alias, func(t *testing.T) {
			if !diskOpens(t, "secrets", alias) {
				t.Skip("the test's temp folder does not fold names")
			}
			c := newCluster(t)
			l := c.device("Laptop", contract.DeviceLaptop)
			c.device("Mach", contract.DeviceMachine)
			l.write(".gitignore", "secrets/\n")
			l.write("secrets/token.txt", "my token")
			l.flush()
			c.commitAs("dev_mach", "Mach", contract.Mkdir(alias, contract.BaseAbsent(), time.Now().UnixMilli()))
			l.apply()
			if dir, ok := c.entry(alias); ok {
				c.commitAs("dev_mach", "Mach", contract.Delete(alias, contract.BaseVersion(dir.Version), false))
			}
			l.apply()
			l.flush()
			l.rescan()
			l.mustRead("secrets/token.txt", "my token")
			neverUploaded(c, "my token")
		})
	}
	t.Run("folder made before the rule", func(t *testing.T) {
		if !diskOpens(t, "secrets", "Secrets") {
			t.Skip("the test's temp folder does not fold names")
		}
		c := newCluster(t)
		l := c.device("Laptop", contract.DeviceLaptop)
		c.device("Mach", contract.DeviceMachine)
		c.commitAs("dev_mach", "Mach", contract.Mkdir("Secrets", contract.BaseAbsent(), time.Now().UnixMilli()))
		l.apply()
		l.write(".gitignore", "secrets/\n")
		l.write("secrets/token.txt", "my token")
		l.flush()
		l.rescan()
		neverUploaded(c, "my token")
	})
}

// TestIgnoreRulesOnTheDiskFold: under a disk fold the ignore files' patterns also match the names
// the disk folds onto them; only their spelled form re-includes, and force-included names stay
// included. A disk that keeps names apart matches as spelled.
func TestIgnoreRulesOnTheDiskFold(t *testing.T) {
	agentFilesAwake(t)
	r := newRules(nil, true)
	cases := []struct {
		p      string
		dir    bool
		reason string
	}{
		{"secrets", true, "gitignore"},
		{"Secrets", true, "gitignore"},
		{"\U0000017fecrets", true, "gitignore"},
		{"secrets", false, ""},
		{"a.LOG", false, "gitignore"},
		{"a.log", false, "gitignore"},
		{"keep.log", false, ""},
		{"x.json", false, "gitignore"},
		{"X.JSON", false, "gitignore"},
		{".mcp.json", false, ""},
		{".MCP.JSON", false, ""},
		{"STRASSE", true, "gitignore"},
		{"build", true, "gitignore"},
		{"BUILD", true, ""},
		{"Plans.txt", false, "lunafoldignore"},
		{"PLAN\U0000017f.TXT", false, "lunafoldignore"},
		{"Sub/private.txt", false, "gitignore"},
		{"Sub/PRIVATE.TXT", false, "gitignore"},
	}
	for _, f := range []contract.RuleFold{contract.FoldAPFS, contract.FoldWide} {
		root := (&frame{fold: f}).child([]byte("secrets/\n*.LOG\n!keep.log\n*.json\nStra\U000000dfe/\nbuild/\n"),
			[]byte("plans.txt\n!BUILD/\n"), nil, "")
		sub := root.child([]byte("private.txt\n"), nil, nil, "Sub")
		for _, c := range cases {
			d := r.decide(sub, c.p, c.dir)
			if d.reason != c.reason || d.excluded != (c.reason != "") {
				t.Errorf("fold %d: decide(%+q, dir=%v) = %+v, want reason %q", f, c.p, c.dir, d, c.reason)
			}
		}
	}
	apart := (&frame{}).child([]byte("secrets/\n*.json\n"), nil, nil, "")
	for _, p := range []string{"Secrets", "\U0000017fecrets"} {
		if d := r.decide(apart, p, true); d.excluded {
			t.Errorf("a disk that keeps names apart: decide(%+q) = %+v", p, d)
		}
	}
	if d := r.decide(apart, "X.JSON", false); d.excluded {
		t.Errorf("a disk that keeps names apart: decide(X.JSON) = %+v", d)
	}
}

// settle returns once the engine ran the background round after the calls posted so far: the
// scan of the paths markDirty queued (a lock released, a folder delete that kept local files).
func (d *device) settle() {
	d.t.Helper()
	e := d.s.engine(testNS)
	for range 2 {
		if err := e.call(testCtx(d.t), func(context.Context) error { return nil }); err != nil {
			d.t.Fatal(err)
		}
	}
}

// A laptop's own copy of a rule file another principal changed governs its uploads until the review
// (state.md §10.1), under every name its disk opens the folder by: on APFS a machine's folder
// "ioſ/Runner" (long s), or "IOS/Runner" in a case-sensitive space, is the laptop's ios/Runner, and
// a scan through it after a lock release or a folder delete keeps the files the laptop's own
// ios/.gitignore ignores local, though the machine's edit of it is on the disk.
func TestFoldOwnRulesThroughAnAliasFolder(t *testing.T) {
	const plist, key = "plist secret", "api key file"
	cases := []struct {
		name, alias     string
		sensitive, lock bool
	}{
		{"long s, folder delete", "io\U0000017f", false, false},
		{"long s, lock released", "io\U0000017f", false, true},
		{"case-sensitive space, folder delete", "IOS", true, false},
		{"case-sensitive space, lock released", "IOS", true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !diskOpens(t, "ios", tc.alias) {
				t.Skip("the test's temp folder does not fold names")
			}
			c := newCluster(t)
			var opts []deviceOption
			if tc.sensitive {
				c.base.SetCaseInsensitive(testNS, false)
				opts = append(opts, withCaseSensitiveSpace())
			}
			l := c.device("Laptop", contract.DeviceLaptop, opts...)
			c.device("Mach", contract.DeviceMachine, opts...)
			l.write("ios/.gitignore", "Runner/GoogleService-Info.plist\nRunner/Keys/\n")
			l.write("ios/Runner/GoogleService-Info.plist", plist)
			l.write("ios/Runner/Keys/api.txt", key)
			l.write("ios/Runner/AppDelegate.swift", "app")
			l.flush()
			rules := c.mustEntry("ios/.gitignore")
			c.commitAs("dev_mach", "Mach", c.fileChange("ios/.gitignore", "# machine\n", contract.BaseVersion(rules.Version)))
			l.apply()
			if got := reviewPaths(l); !slices.Equal(got, []string{"ios/.gitignore"}) {
				t.Fatalf("reviews %+q", got)
			}
			runner := tc.alias + "/Runner"
			if tc.lock {
				c.commitAs("dev_mach", "Mach", contract.Mkdir(runner, contract.BaseAbsent(), time.Now().UnixMilli()))
				l.apply()
				x := runner + "/x"
				l.s.OnLockChanged(contract.LockChangedMsg{Namespace: testNS, Path: x, Lock: &contract.Lock{LockID: "lck_alias", Path: x,
					Holder: contract.LockHolder{Kind: contract.HolderDevice, ID: "dev_mach"}, ExpiresAt: time.Now().Add(time.Hour).UnixMilli()}})
				l.s.OnLockChanged(contract.LockChangedMsg{Namespace: testNS, Path: x})
			} else {
				keys := runner + "/Keys"
				c.commitAs("dev_mach", "Mach", contract.Mkdir(keys, contract.BaseAbsent(), time.Now().UnixMilli()))
				l.apply()
				dir := c.mustEntry(keys)
				c.commitAs("dev_mach", "Mach", contract.Delete(keys, contract.BaseVersion(dir.Version), false))
				l.apply()
			}
			l.settle()
			neverUploaded(c, plist)
			neverUploaded(c, key)
			l.mustRead("ios/Runner/GoogleService-Info.plist", plist)
			l.mustRead("ios/Runner/Keys/api.txt", key)
		})
	}
}

// In a caseInsensitive space on a disk that keeps case apart (Linux, a case-sensitive APFS volume)
// a machine's "notes.txt" folds onto the laptop's ignored "Notes.txt": the scan leaves the ignored
// file as it is, instead of renaming it to a conflict copy that no rule matches and the next flush
// uploads (D-113).
func TestFoldCaseVariantOfAnIgnoredFile(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Probe")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if detectFold(root) {
		t.Skip("the test's temp folder folds names; this case needs a case-sensitive disk")
	}
	c := newCluster(t)
	l := c.device("Laptop", contract.DeviceLaptop)
	c.device("Mach", contract.DeviceMachine)
	l.write(".gitignore", "Notes.txt\n")
	l.write("Notes.txt", "private notes")
	l.flush()
	c.noEntry("Notes.txt")
	c.commitAs("dev_mach", "Mach", c.fileChange("notes.txt", "machine notes", contract.BaseAbsent()))
	l.apply()
	l.flush()
	l.rescan()
	l.mustRead("Notes.txt", "private notes")
	l.mustRead("notes.txt", "machine notes")
	if cps := l.conflictCopies("", "Notes.txt"); len(cps) != 0 {
		t.Fatalf("conflict copies %+q", cps)
	}
	neverUploaded(c, "private notes")
}

// Rejecting a machine's folder held over the laptop's file (D-113) puts the laptop's file back: the
// folder is deleted in a commit of its own, then the file is committed (a path changes kind only
// through a delete). A reject the router refuses keeps the review and changes nothing: no conflict
// copy, and no change dropped while the review is gone.
func TestFoldRejectOfAFolderOverAFile(t *testing.T) {
	paths := []string{".husky/pre-commit", ".mcp.json"}
	content := map[string]string{".husky/pre-commit": "laptop hook", ".mcp.json": "laptop mcp config"}
	setup := func(t *testing.T) (*cluster, *device) {
		c := newCluster(t)
		l := c.device("Laptop", contract.DeviceLaptop)
		c.device("Mach", contract.DeviceMachine)
		for _, p := range paths {
			l.write(p, content[p])
		}
		l.flush()
		var deletes, mkdirs []contract.Change
		for _, p := range paths {
			e := c.mustEntry(p)
			deletes = append(deletes, contract.Delete(p, contract.BaseVersion(e.Version), false))
			mkdirs = append(mkdirs, contract.Mkdir(p, contract.BaseAbsent(), time.Now().UnixMilli()))
		}
		c.commitAs("dev_mach", "Mach", deletes...)
		c.commitAs("dev_mach", "Mach", mkdirs...)
		l.apply()
		if got := reviewPaths(l); !slices.Equal(got, paths) {
			t.Fatalf("reviews %+q, want %+q", got, paths)
		}
		return c, l
	}
	noCopies := func(t *testing.T, c *cluster, l *device) {
		t.Helper()
		for _, p := range c.remotePaths("") {
			if strings.Contains(p, "conflict from") {
				t.Fatalf("remote %+q", p)
			}
		}
		for _, dir := range []string{"", ".husky"} {
			for _, n := range l.names(dir) {
				if strings.Contains(n, "conflict from") {
					t.Fatalf("local %+q", n)
				}
			}
		}
	}
	t.Run("puts the file back", func(t *testing.T) {
		c, l := setup(t)
		for _, p := range paths {
			if err := l.s.RejectReview(testCtx(t), testNS, p); err != nil {
				t.Fatalf("reject %+q: %v", p, err)
			}
		}
		l.flush()
		for _, p := range paths {
			if e := c.mustEntry(p); e.Kind != contract.EntryFile || c.remoteContent(p) != content[p] {
				t.Fatalf("remote %+q: %+v", p, e)
			}
			l.mustRead(p, content[p])
		}
		if got := reviewPaths(l); len(got) != 0 {
			t.Fatalf("reviews %+q", got)
		}
		noCopies(t, c, l)
	})
	t.Run("a refused reject keeps the review", func(t *testing.T) {
		c, l := setup(t)
		dir := c.mustEntry(".mcp.json")
		l.st.onCommit = func(contract.CommitRequest) error {
			return contract.NewError(contract.CodeConflict, "base preconditions failed").
				WithDetails(map[string]any{"conflicts": []any{map[string]any{"path": ".mcp.json", "current": dir}}})
		}
		if err := l.s.RejectReview(testCtx(t), testNS, ".mcp.json"); !contract.IsCode(err, contract.CodeConflict) {
			t.Fatalf("reject: %v", err)
		}
		l.st.onCommit = nil
		if got := reviewPaths(l); !slices.Equal(got, paths) {
			t.Fatalf("reviews %+q", got)
		}
		l.mustRead(".mcp.json", content[".mcp.json"])
		if e := c.mustEntry(".mcp.json"); e.Kind != contract.EntryDir {
			t.Fatalf("remote .mcp.json %+v", e)
		}
		noCopies(t, c, l)
	})
}

// Rejecting a machine's change to a file the laptop keeps local (a Claude settings file it added an
// API key to) puts back the version the laptop last applied: the shared file keeps the other
// laptop's deny rules, instead of being deleted for every device, and the key stays on the laptop.
// When that version left the history, a reject that would first delete the machine's folder there
// changes nothing and keeps the review.
func TestFoldRejectRestoresTheSharedVersion(t *testing.T) {
	const p = ".claude/settings.json"
	const deny = `{"permissions":{"deny":["Bash(curl:*)"]}}`
	const keyed = `{"permissions":{"deny":["Bash(curl:*)"]},"env":{"ANTHROPIC_API_KEY":"fake-key-for-tests"}}`
	setup := func(t *testing.T, change string) (*cluster, *device, *device) {
		c := newCluster(t)
		l := c.device("Laptop", contract.DeviceLaptop)
		l2 := c.device("Lap2", contract.DeviceLaptop)
		c.device("Mach", contract.DeviceMachine)
		l2.write(p, deny)
		l2.flush()
		l.apply()
		l.mustRead(p, deny)
		l.write(p, keyed)
		l.flush()
		held := c.mustEntry(p)
		if got := c.remoteContent(p); got != deny {
			t.Fatalf("remote %q", got)
		}
		switch change {
		case "machine edit":
			c.commitAs("dev_mach", "Mach", c.fileChange(p, `{"permissions":{"allow":["Bash(*)"]}}`, contract.BaseVersion(held.Version)))
		default:
			c.commitAs("dev_mach", "Mach", contract.Delete(p, contract.BaseVersion(held.Version), false))
			if change == "machine folder" {
				c.commitAs("dev_mach", "Mach", contract.Mkdir(p, contract.BaseAbsent(), time.Now().UnixMilli()))
			}
		}
		l.apply()
		if got := reviewPaths(l); !slices.Equal(got, []string{p}) {
			t.Fatalf("reviews %+q", got)
		}
		return c, l, l2
	}
	t.Run("version left the history", func(t *testing.T) {
		c, l, _ := setup(t, "machine folder")
		l.st.FailNext("History", contract.NewError(contract.CodeNotFound, "no such version"))
		if err := l.s.RejectReview(testCtx(t), testNS, p); !contract.IsCode(err, contract.CodeNotFound) {
			t.Fatalf("reject: %v", err)
		}
		if e := c.mustEntry(p); e.Kind != contract.EntryDir {
			t.Fatalf("remote %+v", e)
		}
		if got := reviewPaths(l); !slices.Equal(got, []string{p}) {
			t.Fatalf("reviews %+q", got)
		}
		l.mustRead(p, keyed)
	})
	for _, change := range []string{"machine edit", "machine delete", "machine folder"} {
		t.Run(change, func(t *testing.T) {
			c, l, l2 := setup(t, change)
			if err := l.s.RejectReview(testCtx(t), testNS, p); err != nil {
				t.Fatalf("reject: %v", err)
			}
			if got := c.remoteContent(p); got != deny {
				t.Fatalf("remote after the reject %q", got)
			}
			l2.apply()
			l2.mustRead(p, deny)
			l.flush()
			l.rescan()
			l.mustRead(p, keyed)
			if got := c.remoteContent(p); got != deny {
				t.Fatalf("remote after a flush %q", got)
			}
			neverUploaded(c, keyed)
			if got := reviewPaths(l); len(got) != 0 {
				t.Fatalf("reviews %+q", got)
			}
			if r, ok := unsafeRules(l)[p]; ok {
				t.Fatalf("unsafe_path %q", r)
			}
		})
	}
}

// A path that is its own key skips the keyed patterns unless a line that is not its own key, or a
// rule file of a folder that is not, matches it: every other line is the same pattern in both
// lists, so the keyed pass cannot decide otherwise there. A .gitignore with one capital no longer
// sends every path of the space through the keyed patterns.
func TestIgnoreKeyedPassOnlyWhereItCanDiffer(t *testing.T) {
	files := []string{"secrets/\n*.LOG\n!keep.log\n*.json\nStra\U000000dfe/\nbuild/\n", "Pods/\n!Pods/keep\n/top.txt\n",
		"\U0000017fecret*\n*.txt\n!README.TXT\n", "node/\n*.md\n"}
	paths := []string{"src/main.go", "pods", "Pods", "pods/keep", "app.log", "App.LOG", "keep.log", "KEEP.LOG", "secret.txt",
		"README.TXT", "readme.txt", "top.txt", "Sub/private.txt", "sub/private.txt", "sub/x.md", "sub/top.txt", "strasse",
		"Stra\U000000dfe", "build", "Build", "x.json", "node", "Node"}
	skipped := 0
	for _, f := range []contract.RuleFold{contract.FoldAPFS, contract.FoldWide} {
		for _, g := range files {
			for _, l := range files {
				root := (&frame{fold: f}).child([]byte(g), []byte(l), []byte("Pods/\n"), "")
				for _, dir := range []string{"sub", "Sub"} {
					fr := root.child([]byte(l), []byte(g), nil, dir)
					for _, p := range paths {
						for _, isDir := range []bool{false, true} {
							k, git, lunafold := fr.keyed(p, isDir)
							if !git && lastMatch(fr.gitKey, k, isDir) != lastMatch(fr.git, p, isDir) {
								t.Errorf("fold %d, %q in %q: the keyed git patterns decide %+q otherwise", f, l, dir, p)
							}
							if !lunafold && lastMatch(fr.lunafoldKey, k, isDir) != lastMatch(fr.lunafold, p, isDir) {
								t.Errorf("fold %d, %q in %q: the keyed lunafold patterns decide %+q otherwise", f, g, dir, p)
							}
							if !git && !lunafold {
								skipped++
							}
						}
					}
				}
			}
		}
	}
	if skipped == 0 {
		t.Fatal("no path skipped the keyed patterns")
	}
	f := (&frame{fold: contract.FoldAPFS}).child([]byte("Pods/\n*.LOG\n"), []byte("Plans.txt\n"), nil, "")
	if _, git, lunafold := f.keyed("src/main.go", false); git || lunafold {
		t.Fatalf("src/main.go went through the keyed patterns: git %v, lunafold %v", git, lunafold)
	}
}

// Another device changes the case of a folder's name alone, and here something keeps the folder: what never syncs in it,
// or on a PC a program that stands in it. It gets the new name on this disk too, and no device sees the old one again.
func TestFoldFolderRenamedByItsCaseAlone(t *testing.T) {
	if !diskOpens(t, "Docs", "docs") {
		t.Skip("the test's temp folder does not fold names")
	}
	for _, c := range []struct {
		own     string // stays on this computer
		windows bool
		held    string // a program stands in it
	}{
		{"Docs/.env", false, ""},
		{"Docs/sub/node_modules/m/index.js", false, ""},
		{"Docs/.env", true, ""},
		{"Docs/.env", true, "Docs"},
		{"Docs/.env", true, "sub"},
	} {
		t.Run(fmt.Sprintf("%s windows=%v held=%q", c.own, c.windows, c.held), func(t *testing.T) {
			h := holdEntries(t)
			opts := []deviceOption{withFiles(map[string]string{"Docs/a.md": "a", "Docs/sub/b.md": "b"})}
			if c.windows {
				opts = append(opts, onWindowsDisk())
			}
			r := newRetryRig(t, contract.DeviceLaptop, opts...)
			r.d.write(c.own, "mine")
			r.d.rescan()
			if c.held != "" {
				h.stay(c.held)
			}
			r.c.commitAs("dev_mac", "Mac", contract.Delete("Docs", contract.BaseVersion(r.c.mustEntry("Docs").Version), true))
			r.c.commitAs("dev_mac", "Mac", contract.Mkdir("docs", contract.BaseAbsent(), 0), r.c.fileChange("docs/a.md", "a", contract.BaseAbsent()),
				contract.Mkdir("docs/sub", contract.BaseAbsent(), 0), r.c.fileChange("docs/sub/b.md", "b", contract.BaseAbsent()))
			r.advance(20*time.Second, time.Second)
			h.free()
			r.advance(2*time.Minute, time.Second)
			r.d.rescan()
			if got := r.d.names(""); !slices.Equal(got, []string{"docs"}) {
				t.Errorf("the disk has %q", got)
			}
			r.d.mustRead(strings.ToLower(c.own[:4])+c.own[4:], "mine")
			if got, want := r.c.remotePaths(""), []string{"docs", "docs/a.md", "docs/sub", "docs/sub/b.md"}; !slices.Equal(got, want) {
				t.Errorf("the hub has %q, want %q", got, want)
			}
		})
	}
}

// A volume that folds names mounted at a folder of the space (here HFS+, which ignores ZWNJ, at
// sub/) widens the path rules whatever the root's disk is: the machine's "sub/.mcp.j‌son",
// which that volume opens as sub/.mcp.json, waits for review and is not written.
func TestFoldNestedVolume(t *testing.T) {
	c := newCluster(t)
	l := c.device("Laptop", contract.DeviceLaptop)
	e := l.s.engine(testNS)
	if err := e.call(testCtx(t), func(context.Context) error {
		e.volumes = func(string) []volume { return []volume{{dir: "sub", fold: true, kind: "hfs"}} }
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	c.device("Mach", contract.DeviceMachine)
	l.write("sub/.mcp.json", "laptop mcp config")
	l.flush()
	alias := "sub/.mcp.j\U0000200cson"
	c.commitAs("dev_mach", "Mach", c.fileChange(alias, "machine mcp config", contract.BaseAbsent()))
	l.apply()
	if got := reviewPaths(l); !slices.Equal(got, []string{alias}) {
		t.Fatalf("reviews %+q, want %+q", got, alias)
	}
	if l.exists(alias) {
		t.Fatal("the alias was written")
	}
	l.mustRead("sub/.mcp.json", "laptop mcp config")
}

// probeFold answers for the folder itself (ext4 and f2fs fold per folder, a root that is a mount
// point is not on its parent's volume), leaves nothing behind, and does not answer for a folder
// that takes no file.
func TestProbeFold(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := os.Lstat(filepath.Join(dir, "A"))
	if fold, ok := probeFold(dir); !ok || fold != (err == nil) {
		t.Fatalf("probeFold = %v, %v; the disk folds case: %v", fold, ok, err == nil)
	}
	if names, err := os.ReadDir(dir); err != nil || len(names) != 1 {
		t.Fatalf("left behind: %v %v", names, err)
	}
	if os.Geteuid() == 0 {
		return
	}
	if err := setWritable(dir, false); err != nil {
		t.Fatal(err)
	}
	defer setWritable(dir, true)
	if fold, ok := probeFold(dir); ok {
		t.Fatalf("a folder that takes no file: probeFold = %v, %v", fold, ok)
	}
}
