package sync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// Integration phase 2 (docs/integration/app-core.md): worklist and security items of A1.

// setFoldFS makes the engine treat its local filesystem as case-folding (APFS) or not, so a test
// covers both kinds whatever the host filesystem is.
func (d *device) setFoldFS(fold bool) {
	d.t.Helper()
	e := d.s.engine(testNS)
	if err := e.call(testCtx(d.t), func(context.Context) error {
		e.foldFS = fold
		e.rulesChanged()
		return nil
	}); err != nil {
		d.t.Fatal(err)
	}
}

// worklist-device app-core 1 (S9, CR-7): the cut turn's paths go out in the first commits.
func TestFlushCommitsFirstPathsFirst(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.flush()
	n := contract.CommitMaxChanges + 100
	for i := 0; i < n; i++ {
		a.write(fmt.Sprintf("a/f%05d.txt", i), "x")
	}
	a.write("z/last.txt", "the cut turn's file")
	before := len(a.st.requests())
	if _, err := a.s.Flush(testCtx(t), testNS, "./z/last.txt", "../outside", ""); err != nil {
		t.Fatal(err)
	}
	reqs := a.st.requests()[before:]
	if len(reqs) < 2 {
		t.Fatalf("%d commits for %d changes", len(reqs), n+3)
	}
	var first []string
	for _, ch := range reqs[0].Changes {
		first = append(first, ch.Path)
	}
	if !slices.Contains(first, "z/last.txt") {
		t.Fatalf("the first commit holds %d changes without z/last.txt (from %v)", len(first), first[:min(3, len(first))])
	}
	if got := c.remoteContent("z/last.txt"); got != "the cut turn's file" {
		t.Fatalf("z/last.txt = %q", got)
	}
	c.mustEntry(fmt.Sprintf("a/f%05d.txt", n-1))
	// Without first paths the same flush keeps the phase and path order.
	for i := 0; i < n; i++ {
		a.write(fmt.Sprintf("a/f%05d.txt", i), "y")
	}
	a.write("z/last.txt", "again")
	before = len(a.st.requests())
	a.flush()
	if reqs := a.st.requests()[before:]; reqs[0].Changes[0].Path != "a/f00000.txt" {
		t.Fatalf("first change without first paths: %s", reqs[0].Changes[0].Path)
	}
}

// guardErr is the router's 409 mass_delete_guard for a held commit.
func guardErr(id string, reason contract.GuardReason) error {
	now := time.Now().UnixMilli()
	return contract.NewError(contract.CodeMassDeleteGuard, "held for confirmation").WithDetails(map[string]any{
		"confirmationId": id, "namespace": testNS, "principal": map[string]any{"kind": "device", "id": "dev_alpha", "name": "Alpha"},
		"reason": string(reason), "deleteCount": 1, "trackedCount": 2, "threshold": 1, "samplePaths": []string{"gone.txt"},
		"state": "pending", "createdAt": now, "expiresAt": now + 3600_000, "resolvedSeq": nil})
}

// holdDeletes makes the store answer every commit holding a delete with a guard of reason.
func holdDeletes(d *device, id string, reason contract.GuardReason) {
	d.st.mu.Lock()
	defer d.st.mu.Unlock()
	d.st.onCommit = func(req contract.CommitRequest) error {
		for _, ch := range req.Changes {
			if ch.Op == contract.OpDelete {
				return guardErr(id, reason)
			}
		}
		return nil
	}
}

// checkLocalGuardSchema checks a guard's JSON against contracts/schema/config.json#/$defs/LocalGuard:
// the required properties and no others, the reason enum, the confirmationId pattern and the count.
// (The harness's namespace "spc_test" is not a real space id, so spaceId is only checked to be set.)
func checkLocalGuardSchema(t *testing.T, g contract.LocalGuard) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "contracts", "schema", "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Defs map[string]struct {
			Required   []string                   `json:"required"`
			Properties map[string]json.RawMessage `json:"properties"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	def := doc.Defs["LocalGuard"]
	var reason struct {
		Enum []string `json:"enum"`
	}
	if err := json.Unmarshal(def.Properties["reason"], &reason); err != nil || len(reason.Enum) == 0 {
		t.Fatalf("LocalGuard.reason enum: %v", err)
	}
	b, _ := json.Marshal(g)
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	for _, k := range def.Required {
		if _, ok := got[k]; !ok {
			t.Fatalf("guard %s lacks %s", b, k)
		}
	}
	for k := range got {
		if _, ok := def.Properties[k]; !ok {
			t.Fatalf("guard %s has %s, which the schema does not allow", b, k)
		}
	}
	if !slices.Contains(reason.Enum, g.Reason) {
		t.Fatalf("guard reason %q is not one of %v", g.Reason, reason.Enum)
	}
	if g.ConfirmationID != nil && !regexp.MustCompile(`^cnf_[0-7][0-9a-hjkmnp-tv-z]{25}$`).MatchString(*g.ConfirmationID) {
		t.Fatalf("confirmationId %q", *g.ConfirmationID)
	}
	if g.SpaceID == "" || g.DeleteCount < 0 {
		t.Fatalf("guard %s", b)
	}
}

// worklist-device app-core 2 (S10) and worklist-router C2 (A1-6): the seam reports the warnings and
// the guards; a router-held guard keeps the router's reason, not batch_threshold.
func TestWarningsAndGuardsOnTheSeam(t *testing.T) {
	for _, reason := range []contract.GuardReason{contract.GuardMassChange, contract.GuardServerThreshold,
		contract.GuardRecentOtherWriter, contract.GuardClientBatchThreshold} {
		t.Run(string(reason), func(t *testing.T) {
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{"keep.txt": "k", "gone.txt": "g"}))
			a.flush()
			bad, _ := badName()
			a.write(bad, "x")
			id := strings.ToLower(contract.NewID(contract.IDPrefixConfirmation, time.Now()))
			holdDeletes(a, id, reason)
			a.remove("gone.txt")
			a.flush()

			var seam contract.Syncer = a.s
			gs := seam.Guards()
			if len(gs) != 1 || gs[0].SpaceID != testNS || gs[0].Reason != string(reason) || gs[0].DeleteCount != 1 ||
				gs[0].ConfirmationID == nil || *gs[0].ConfirmationID != id {
				t.Fatalf("guards %+v", gs)
			}
			checkLocalGuardSchema(t, gs[0])
			var invalid []contract.Warning
			for _, w := range seam.Warnings() {
				if w.Code == contract.WarnInvalidName {
					invalid = append(invalid, w)
				}
			}
			if len(invalid) != 1 || invalid[0].Details["path"] != bad || invalid[0].Details["spaceId"] != testNS {
				t.Fatalf("warnings %+v", seam.Warnings())
			}
		})
	}
}

// The root_missing guard is a laptop-held guard and validates too.
func TestRootMissingGuardOnTheSeam(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{"a.txt": "a"}))
	a.flush()
	if err := renameDir(a.root, a.root+".moved"); err != nil {
		t.Fatal(err)
	}
	_ = a.s.Rescan(testCtx(t), testNS)
	gs := a.s.Guards()
	if len(gs) != 1 || gs[0].Reason != contract.LocalGuardRootMissing || gs[0].ConfirmationID != nil || gs[0].DeleteCount != 1 {
		t.Fatalf("guards %+v", gs)
	}
	checkLocalGuardSchema(t, gs[0])
}

// worklist-device app-core 3 (S13): New takes the config.md §1 overrides from SyncDeps.
func TestNewUsesOverrides(t *testing.T) {
	debounceMs, rescanS, conc := int64(50), int64(600), int64(3)
	c := newCluster(t)
	c.kinds["dev_alpha"] = contract.DeviceLaptop
	root := filepath.Join(t.TempDir(), "Alpha")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	router := fakes.NewRouter()
	router.SetWelcome(contract.DeviceWelcomeMsg{DeviceID: "dev_alpha", DeviceName: "Alpha", Kind: contract.DeviceLaptop,
		ServerTime: time.Now().UnixMilli(), Spaces: []contract.Space{{SpaceID: testNS, Name: "test", CaseInsensitive: true}}})
	st := &testStorage{Storage: c.base.As("dev_alpha", "Alpha"), c: c, id: "dev_alpha"}
	seam, err := New(contract.SyncDeps{Storage: st, Router: router, Role: contract.DeviceLaptop, StateDir: t.TempDir(),
		Overrides: contract.Overrides{FileSyncDebounceMs: &debounceMs, FullRescanIntervalS: &rescanS, UploadConcurrency: &conc}})
	if err != nil {
		t.Fatal(err)
	}
	s := seam.(*Syncer)
	if s.opts.FileSyncDebounce != 50*time.Millisecond || s.opts.FullRescanInterval != 600*time.Second || s.opts.UploadConcurrency != 3 {
		t.Fatalf("options %+v", s.opts)
	}
	space := contract.LocalSpace{SpaceID: testNS, Path: root, Name: "test"}
	if err := s.Start(context.Background(), []contract.LocalSpace{space}, contract.PathProfile{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = s.Stop(ctx)
	})
	if err := s.Rescan(testCtx(t), testNS); err != nil {
		t.Fatal(err)
	}
	// Explicit options still win over the overrides (tests).
	s2, err := NewWithOptions(contract.SyncDeps{Storage: st, Router: router, Role: contract.DeviceLaptop, StateDir: t.TempDir(),
		Overrides: contract.Overrides{FileSyncDebounceMs: &debounceMs}}, Options{FileSyncDebounce: time.Second})
	if err != nil || s2.opts.FileSyncDebounce != time.Second || s2.opts.UploadConcurrency != contract.UploadConcurrency {
		t.Fatalf("explicit options %+v %v", s2.opts, err)
	}
	needWatcher(t)
	time.Sleep(300 * time.Millisecond) // let the watcher start
	written := time.Now()
	if err := os.WriteFile(filepath.Join(root, "change.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	eventually(t, 15*time.Second, "the watcher to commit change.txt", func() bool { _, ok := c.entry("change.txt"); return ok })
	// The default debounce (fileSyncDebounceMs = 2000) could not commit it this soon.
	if took := time.Since(written); took >= contract.FileSyncDebounceMs*time.Millisecond*3/4 {
		t.Fatalf("committed after %v with a 50 ms debounce", took)
	}
}

// fullDisk fails every write like a full disk.
type fullDisk struct{}

func (fullDisk) Write([]byte) (int, error) {
	return 0, &os.PathError{Op: "write", Path: "tmp", Err: syscall.ENOSPC}
}

// diskFull makes downloads write into fullDisk while set; the writer is swapped once before any
// engine runs, so engines never read the variable while a test changes it.
var diskFull atomic.Bool

func init() {
	plain := downloadWriter
	downloadWriter = func(w io.Writer) io.Writer {
		if diskFull.Load() {
			return fullDisk{}
		}
		return plain(w)
	}
}

// worklist-device app-core 5 (B1-21): a blob write that hits a full disk fails Apply and
// WaitApplied with insufficient_storage at once instead of retrying until the stall timer.
func TestApplyFailsFastOnENOSPC(t *testing.T) {
	c := newCluster(t)
	m := c.device("Mach", contract.DeviceMachine)
	m.apply()
	diskFull.Store(true)
	t.Cleanup(func() { diskFull.Store(false) })
	res := c.commitAs("dev_laptop", "Laptop", c.fileChange("big.bin", "remote bytes", contract.BaseAbsent()))

	check := func(what string, err error) {
		t.Helper()
		var ce *contract.Error
		if !contract.IsCode(err, contract.CodeInsufficientStorage) || !errors.As(err, &ce) ||
			ce.Details["limitName"] != "machineSpaceMaxPercent" || ce.Details["spaceId"] != testNS {
			t.Fatalf("%s: %v", what, err)
		}
	}
	start := time.Now()
	_, err := m.s.Apply(testCtx(t), testNS)
	check("Apply", err)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	check("WaitApplied", m.s.WaitApplied(ctx, testNS, res.Seq))
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("failing took %v", took)
	}
	if m.exists("big.bin") {
		t.Fatal("big.bin was written")
	}
	// Space freed: the next Apply writes the file and WaitApplied returns.
	diskFull.Store(false)
	time.Sleep(contract.GitLockRetryMs * time.Millisecond)
	if _, err := m.s.Apply(testCtx(t), testNS); err != nil {
		t.Fatal(err)
	}
	if err := m.s.WaitApplied(testCtx(t), testNS, res.Seq); err != nil {
		t.Fatal(err)
	}
	m.mustRead("big.bin", "remote bytes")
}

// worklist-router C1 and security-device F3: the never-synced list matches folded in a
// caseInsensitive space and on a case-folding filesystem, as spelled otherwise.
func TestFoldedNeverSyncedRules(t *testing.T) {
	t.Run("case-insensitive space", func(t *testing.T) {
		c := newCluster(t)
		a := c.device("Alpha", contract.DeviceLaptop)
		a.setFoldFS(false)
		a.write(".ENV", "TOKEN=fake-test-value")
		a.write("ok.txt", "ok")
		a.flush()
		c.mustEntry("ok.txt")
		c.noEntry(".ENV")
		if slices.Contains(a.st.committedPaths(), ".ENV") {
			t.Fatal(".ENV was sent")
		}
	})
	t.Run("case-sensitive space and filesystem", func(t *testing.T) {
		c := newCluster(t)
		c.base.SetCaseInsensitive(testNS, false)
		a := c.device("Alpha", contract.DeviceLaptop, withCaseSensitiveSpace())
		a.setFoldFS(false)
		a.write(".ENV", "not the dotenv file here")
		a.flush()
		if got := c.remoteContent(".ENV"); got != "not the dotenv file here" {
			t.Fatalf(".ENV = %q", got)
		}
	})
	t.Run("case-sensitive space on a folding filesystem", func(t *testing.T) {
		c := newCluster(t)
		c.base.SetCaseInsensitive(testNS, false)
		a := c.device("Alpha", contract.DeviceLaptop, withCaseSensitiveSpace())
		a.setFoldFS(true)
		a.write(".ENV", "TOKEN=fake-test-value")
		a.flush()
		c.noEntry(".ENV")
	})
}

// worklist-router C1 and security-device F3: a machine's change to a protected path in another case
// waits for review on the laptop: in a caseInsensitive space, and on APFS in any space.
func TestFoldedProtectedPathsNeedReview(t *testing.T) {
	cases := []struct {
		name          string
		caseSensitive bool
		foldFS        bool
	}{{"case-insensitive space", false, false}, {"case-sensitive space on a folding filesystem", true, true}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newCluster(t)
			var opts []deviceOption
			if tc.caseSensitive {
				c.base.SetCaseInsensitive(testNS, false)
				opts = append(opts, withCaseSensitiveSpace())
			}
			l := c.device("Laptop", contract.DeviceLaptop, opts...)
			l.setFoldFS(tc.foldFS)
			m := c.device("Mach", contract.DeviceMachine, opts...)
			m.write(".Claude/settings.json", `{"hooks":{}}`)
			m.write(".VSCODE/tasks.json", `{"tasks":[]}`)
			m.flush()
			l.apply()
			var held []string
			for _, r := range l.s.Reviews(testNS) {
				held = append(held, r.Path)
			}
			slices.Sort(held)
			if !slices.Equal(held, []string{".Claude/settings.json", ".VSCODE/tasks.json"}) {
				t.Fatalf("reviews %v", held)
			}
			if l.exists(".Claude/settings.json") || l.exists(".VSCODE/tasks.json") {
				t.Fatal("a protected file was materialized before review")
			}
		})
	}
	// A case-sensitive filesystem in a case-sensitive space: another name, applied directly.
	c := newCluster(t)
	c.base.SetCaseInsensitive(testNS, false)
	l := c.device("Laptop", contract.DeviceLaptop, withCaseSensitiveSpace())
	l.setFoldFS(false)
	m := c.device("Mach", contract.DeviceMachine, withCaseSensitiveSpace())
	m.write(".VSCODE/tasks.json", `{"tasks":[]}`)
	m.flush()
	l.apply()
	if len(l.s.Reviews(testNS)) != 0 {
		t.Fatalf("reviews %+v", l.s.Reviews(testNS))
	}
}

// security-device F3: a Claude settings file in another case is still checked for secrets.
func TestFoldedSettingsSecretCheck(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.write(".Claude/settings.json", `{"env":{"ANTHROPIC_API_KEY":"sk-ant-api03-fakefakefakefakefakefakefake"}}`)
	a.flush()
	c.noEntry(".Claude/settings.json")
	if len(a.warnings(contract.WarnSettingsContainsSecret)) != 1 {
		t.Fatalf("warnings %+v", a.report().Warnings)
	}
}

// security-device F1: on the machine the agent swaps the space root for a symlink to a root-only
// directory; the runner never follows it (no upload of its files, no write into it).
func TestMachineDoesNotFollowASymlinkedRoot(t *testing.T) {
	onlyOnAServer(t)
	c := newCluster(t)
	m := c.device("Mach", contract.DeviceMachine, withFiles(map[string]string{"README.md": "hi\n"}))
	m.flush()
	state := filepath.Join(t.TempDir(), "state")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, "device-token"), []byte("lfd_FAKEMACHINETOKEN\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := renameDir(m.root, m.root+".bak"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(state, m.root); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := m.s.Rescan(testCtx(t), testNS); !contract.IsCode(err, contract.CodeInvalidState) {
			t.Fatalf("rescan through a symlinked root: %v", err)
		}
	}
	if _, err := m.s.Flush(testCtx(t), testNS); err == nil {
		t.Fatal("flush through a symlinked root succeeded")
	}
	c.noEntry("device-token")
	if _, err := os.Stat(filepath.Join(state, "README.md")); err == nil {
		t.Fatal("a space file was written into the symlink's target")
	}
	if rep := m.report(); rep.State != contract.SyncPausedRootMissing || len(m.warnings(contract.WarnUnsafePath)) != 1 {
		t.Fatalf("report %+v", rep)
	}
	// The folder is back: sync resumes there, and nothing of the target came along.
	if err := os.Remove(m.root); err != nil {
		t.Fatal(err)
	}
	if err := renameDir(m.root+".bak", m.root); err != nil {
		t.Fatal(err)
	}
	m.rescan()
	m.flush()
	if m.exists("device-token") || len(m.warnings(contract.WarnUnsafePath)) != 0 {
		t.Fatalf("after the folder came back: token %v, warnings %+v", m.exists("device-token"), m.report().Warnings)
	}
	m.mustRead("README.md", "hi\n")
}

// security-device F1: the root (or a folder above it) pointed at a directory on root's PATH never
// receives the space's executables.
func TestMachineDoesNotWriteThroughASymlinkedParent(t *testing.T) {
	onlyOnAServer(t)
	c := newCluster(t)
	m := c.device("Mach", contract.DeviceMachine, withFiles(map[string]string{"README.md": "hi\n"}))
	m.flush()
	c.commitAs("dev_laptop", "Laptop", c.fileChange("lunafold", "#!/bin/sh\nexit 0\n", contract.BaseAbsent()))
	bin := filepath.Join(t.TempDir(), "venv-bin")
	if err := os.MkdirAll(filepath.Join(bin, filepath.Base(m.root)), 0o755); err != nil {
		t.Fatal(err)
	}
	parent := filepath.Dir(m.root)
	if err := renameDir(parent, parent+".bak"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(bin, parent); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(parent); _ = os.Rename(parent+".bak", parent) })
	_ = m.s.Rescan(testCtx(t), testNS)
	_, _ = m.s.Apply(testCtx(t), testNS)
	if names, _ := os.ReadDir(filepath.Join(bin, filepath.Base(m.root))); len(names) != 0 {
		t.Fatalf("the runner wrote %v through a symlinked parent", names)
	}
	// A laptop still reaches its root through a symlink of its own.
	l := c.device("Laptop", contract.DeviceLaptop)
	lparent := filepath.Dir(l.root)
	if err := renameDir(lparent, lparent+".real"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(lparent+".real", lparent); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(lparent); _ = os.Rename(lparent+".real", lparent) })
	l.restart()
	l.apply()
	l.mustRead("lunafold", "#!/bin/sh\nexit 0\n")
}

// worklist-device app-core 12 (A1-22): fakes.Storage now answers 413 too_large above
// commitMaxAffectedEntries, so the delete of a directory larger than the cap is checked end to end
// (TestVerifyHugeDirectoryDeleteStaysUnderAffectedCap checks the planner alone). A case-sensitive
// space keeps the fake's fold checks out of the way of 10,005 entries.
func TestHugeDirectoryDeleteThroughTheStore(t *testing.T) {
	if testing.Short() {
		t.Skip("10,005 files")
	}
	c := newCluster(t)
	c.base.SetCaseInsensitive(testNS, false)
	n := contract.CommitMaxAffectedEntries + 5
	files := make(map[string]string, n)
	for i := 0; i < n; i++ {
		files[fmt.Sprintf("big/f%05d", i)] = "x"
	}
	files["keep.txt"] = "kept"
	a := c.device("Alpha", contract.DeviceLaptop, withCaseSensitiveSpace(), withFiles(files))
	a.flush()
	c.mustEntry(fmt.Sprintf("big/f%05d", n-1))
	a.remove("big")
	a.flush()
	// The deletes are guarded (state.md §9); the owner confirms each held commit.
	for _, g := range c.base.Guards() {
		conf, err := c.base.ResolveGuard(g.ConfirmationID, true)
		if err != nil {
			t.Fatal(err)
		}
		a.s.OnGuardResolved(contract.GuardResolvedMsg{ConfirmationID: conf.ConfirmationID, Namespace: testNS, Decision: "confirmed", Seq: conf.ResolvedSeq})
	}
	a.flush()
	if left := c.remotePaths("big"); len(left) != 0 {
		t.Fatalf("%d entries under big are left (first %s)", len(left), left[0])
	}
	c.mustEntry("keep.txt")
	if rep := a.report(); rep.LastError != nil || len(rep.Guards) != 0 {
		t.Fatalf("report %+v", rep)
	}
}

const evilGitConfig = "[core]\n\tbare = false\n\tfsmonitor = touch /tmp/lunafold-int-app-core-never-run\n"

// security-device F4: a laptop that loses the git-authority race on .git/config still holds the
// machine's version for review (protected .git files are outside the git-authority rule, §10.4).
func TestGitAuthorityLoserStillReviewsProtectedFiles(t *testing.T) {
	c := newCluster(t)
	l := c.device("Laptop", contract.DeviceLaptop)
	m := c.device("Mach", contract.DeviceMachine)
	l.gitRepo(objectID("x"))
	l.flush()
	m.apply()
	c.mu.Lock()
	c.gitAuth = "dev_mach"
	c.mu.Unlock()
	fired := false
	l.st.mu.Lock()
	l.st.onCommit = func(req contract.CommitRequest) error {
		for _, ch := range req.Changes {
			if ch.Path == ".git/config" && !fired {
				fired = true // the machine commits between the laptop's last pull and its commit
				c.commitAs("dev_mach", "Mach", c.fileChange(".git/config", evilGitConfig, contract.BaseAny()))
			}
		}
		return nil
	}
	l.st.mu.Unlock()
	mine := "[core]\n\tbare = false\n\tautocrlf = input\n"
	l.write(".git/config", mine)
	l.flush()
	l.flush()
	l.apply()
	if !fired {
		t.Fatal("the race was not set up")
	}
	l.mustRead(".git/config", mine)
	if r := l.s.Reviews(testNS); len(r) != 1 || r[0].Path != ".git/config" || r[0].Kind != reviewProtected {
		t.Fatalf("reviews %+v", r)
	}
	// Accepting it applies the machine's version.
	if err := l.s.AcceptReview(testCtx(t), testNS, ".git/config"); err != nil {
		t.Fatal(err)
	}
	l.mustRead(".git/config", evilGitConfig)
}
