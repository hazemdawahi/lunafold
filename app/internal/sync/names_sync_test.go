package sync

import (
	"bytes"
	"crypto/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestSyncUnicodeNames(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	b := c.device("Beta", contract.DeviceLaptop)
	nfd, nfcName := "café.txt", "café.txt"
	a.write("diŕx/"+nfd, "nfd on disk")
	a.flush()
	if got := c.remoteContent("diŕx/" + nfcName); got != "nfd on disk" {
		t.Fatalf("remote %q", got)
	}
	for _, p := range c.remotePaths("") {
		if pathRule(p) != "" {
			t.Fatalf("remote path %q is not NFC", p)
		}
	}
	b.apply()
	b.mustRead("diŕx/"+nfcName, "nfd on disk")
	b.write("diŕx/"+nfcName, "edited by beta")
	b.flush()
	a.apply()
	// Alpha updates its own (NFD) file; no second name appears.
	if names := a.names("diŕx"); len(names) != 1 {
		t.Fatalf("Alpha has %q", names)
	}
	a.mustRead("diŕx/"+nfd, "edited by beta")
	a.write("diŕx/"+nfd, "edited again on alpha")
	a.flush()
	if got := c.remoteContent("diŕx/" + nfcName); got != "edited again on alpha" {
		t.Fatalf("remote %q", got)
	}

	// Two names equal after NFC: the second becomes a conflict copy (state.md §5.2). Filesystems
	// that normalize names (APFS) cannot hold both, so this part runs where they can.
	a.write("twin-"+nfcName, "composed")
	if err := os.WriteFile(a.abs("twin-"+nfd), []byte("decomposed"), 0o644); err != nil {
		t.Fatal(err)
	}
	if len(a.names("")) < 3 {
		t.Log("the filesystem normalizes names; NFC collisions cannot occur here")
		return
	}
	a.flush()
	copies := 0
	for _, p := range c.remotePaths("") {
		if strings.HasPrefix(p, "twin-café (conflict from Alpha ") {
			copies++
		}
	}
	if copies != 1 {
		t.Fatalf("remote %v", c.remotePaths(""))
	}
}

func TestSyncCaseCollisions(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	b := c.device("Beta", contract.DeviceLaptop)
	a.write("Notes.txt", "alpha")
	b.write("notes.txt", "beta")
	a.flush()
	// Beta's commit hits the case fold of the space: its file becomes a conflict copy and the
	// remote Notes.txt is materialized (state.md §5.3).
	b.flush()
	b.flush()
	if got := c.remoteContent("Notes.txt"); got != "alpha" {
		t.Fatalf("remote Notes.txt %q", got)
	}
	var copies []string
	for _, p := range c.remotePaths("") {
		if strings.Contains(p, " (conflict from Beta ") {
			copies = append(copies, p)
		}
	}
	if len(copies) != 1 || c.remoteContent(copies[0]) != "beta" {
		t.Fatalf("remote paths %v", c.remotePaths(""))
	}
	if co := c.mustEntry(copies[0]).ConflictOf; co == nil || !strings.EqualFold(co.Path, "notes.txt") {
		t.Fatalf("conflictOf %+v", co)
	}
	b.mustRead("Notes.txt", "alpha")
	b.mustRead(copies[0], "beta")
	for _, p := range c.remotePaths("") {
		if strings.EqualFold(p, "notes.txt") && p != "Notes.txt" {
			t.Fatalf("both case variants exist remotely: %v", c.remotePaths(""))
		}
	}

	// A case-sensitive filesystem can hold both names locally; the second becomes a conflict
	// copy before upload.
	a.write("Readme.md", "one")
	if err := os.WriteFile(a.abs("README.md"), []byte("two"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, _ := a.read("Readme.md"); got == "two" {
		t.Log("the filesystem folds case; local case collisions cannot occur here")
		return
	}
	a.flush()
	n := 0
	for _, p := range c.remotePaths("") {
		if strings.EqualFold(p, "readme.md") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("remote %v", c.remotePaths(""))
	}
}

func TestSyncLargeFiles(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	b := c.device("Beta", contract.DeviceLaptop)
	data := make([]byte, 9<<20+123)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	a.write("big.bin", string(data))
	a.flush()
	e := c.mustEntry("big.bin")
	if e.Size != int64(len(data)) || len(e.Chunks) != 3 || e.Chunks[0].Size != 4<<20 || e.Chunks[2].Size != 1<<20+123 {
		t.Fatalf("entry size %d chunks %+v", e.Size, e.Chunks)
	}
	if e.ContentID != contract.ContentID(e.Chunks) || e.CRC32 != digestBytes(data).CRC32 {
		t.Fatal("content id or crc32 wrong")
	}
	b.apply()
	got, _ := b.read("big.bin")
	if !bytes.Equal([]byte(got), data) {
		t.Fatal("Beta's copy differs")
	}
	// An append re-uploads only the last chunk (state.md §2.3).
	before := a.st.uploaded()
	data = append(data, []byte("appended")...)
	a.write("big.bin", string(data))
	a.flush()
	if sent := a.st.uploaded() - before; sent != 1<<20+123+8 {
		t.Fatalf("an append uploaded %d bytes", sent)
	}
	b.apply()
	if got, _ := b.read("big.bin"); !bytes.Equal([]byte(got), data) {
		t.Fatal("Beta's copy differs after the append")
	}
	if b.s.DownloadedBytes(testNS) < int64(len(data)) {
		t.Fatalf("downloaded bytes %d", b.s.DownloadedBytes(testNS))
	}
}

func TestSyncInvalidLocalNames(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	bad, rule := badName()
	a.write(bad, "x")
	a.write("ok.txt", "ok")
	a.flush()
	c.noEntry(bad)
	if got := c.remoteContent("ok.txt"); got != "ok" {
		t.Fatalf("ok.txt %q", got)
	}
	w := a.warnings(contract.WarnInvalidName)
	if len(w) != 1 || w[0].Details["path"] != bad || w[0].Details["rule"] != rule {
		t.Fatalf("warnings %+v", a.report().Warnings)
	}
	for _, p := range a.st.committedPaths() {
		if strings.Contains(p, `\`) || p == bad {
			t.Fatalf("an invalid name was sent: %q", p)
		}
	}
	// Renamed to a valid name, it syncs and the warning goes away.
	if err := os.Rename(a.abs(bad), a.abs("slash.txt")); err != nil {
		t.Fatal(err)
	}
	a.flush()
	if got := c.remoteContent("slash.txt"); got != "x" {
		t.Fatalf("slash.txt %q", got)
	}
	if w := a.warnings(contract.WarnInvalidName); len(w) != 0 {
		t.Fatalf("warnings %+v", w)
	}
}

// A path the router refuses (invalid_path, never_synced_path, protected_path) is reported and not
// sent again until it changes; the rest of the commit goes through.
func TestSyncRouterRefusedPaths(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.st.onCommit = func(req contract.CommitRequest) error {
		for _, ch := range req.Changes {
			if ch.Path == "refused.txt" {
				return contract.NewError(contract.CodeInvalidPath, "reserved name").WithDetails(map[string]any{"path": ch.Path})
			}
		}
		return nil
	}
	a.write("refused.txt", "v1")
	a.write("fine.txt", "fine")
	a.flush()
	c.noEntry("refused.txt")
	if got := c.remoteContent("fine.txt"); got != "fine" {
		t.Fatalf("fine.txt %q", got)
	}
	check := func() {
		t.Helper()
		w := a.warnings(contract.WarnInvalidName)
		if len(w) != 1 || w[0].Details["path"] != "refused.txt" || w[0].Details["rule"] != "invalid_path" {
			t.Fatalf("warnings %+v", a.report().Warnings)
		}
		if st := a.s.Status()[0]; st.PendingUploads != 0 || st.LastError != nil {
			t.Fatalf("status %+v", st)
		}
	}
	check()
	sent := len(a.st.requests())
	a.flush()
	a.rescan()
	if n := len(a.st.requests()); n != sent {
		t.Fatalf("%d more commit requests for an unchanged refused path", n-sent)
	}
	check()
	// A new version is tried again.
	a.write("refused.txt", "v2")
	a.flush()
	tries := 0
	for _, p := range a.st.committedPaths() {
		if p == "refused.txt" {
			tries++
		}
	}
	if tries != 2 {
		t.Fatalf("refused.txt sent %d times", tries)
	}
	check()
}

// A store that sends paths outside the namespace syntax (a hostile or broken router) never makes a
// device write outside its root (state.md §5.1, §5.4).
func TestSyncRefusesUnsafeRemotePaths(t *testing.T) { asThePage(t, testSyncRefusesUnsafeRemotePaths) }

func testSyncRefusesUnsafeRemotePaths(t *testing.T, web string) {
	c := newCluster(t)
	// The fake store refuses such paths, so the devices read them under another spelling.
	c.hostile = map[string]string{"evil.txt": "../evil.txt", "evil2.txt": "sub/../../evil2.txt"}
	b := c.device("Beta", contract.DeviceLaptop)
	b.flush()
	c.commitAs(web, "Web",
		c.fileChange("evil.txt", "escaped", contract.BaseAbsent()),
		c.fileChange("evil2.txt", "escaped", contract.BaseAbsent()),
		c.fileChange("fine.txt", "fine", contract.BaseAbsent()))
	b.apply()
	b.mustRead("fine.txt", "fine")
	ents, err := os.ReadDir(filepath.Dir(b.root))
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 1 || ents[0].Name() != "Beta" {
		t.Fatalf("entries next to the space: %v", ents)
	}
	if names := b.names(""); !slices.Equal(names, []string{"fine.txt"}) {
		t.Fatalf("root entries %v", names)
	}
	want := []string{"../evil.txt", "sub/../../evil2.txt"}
	if c.signs != nil {
		want = nil // nobody signed these names, so the door does not let them in: they are noted, as in TestHackedHubNamesAnotherPath
	}
	warned := func() []string {
		var out []string
		for _, w := range b.warnings(contract.WarnUnsafePath) {
			if w.Details["rule"] != "dot_segment" {
				t.Fatalf("warning %+v", w)
			}
			out = append(out, w.Details["path"].(string))
		}
		slices.Sort(out)
		return out
	}
	if got := warned(); !slices.Equal(got, want) {
		t.Fatalf("unsafe_path warnings %v", got)
	}
	// Full scans keep the warnings and send nothing for those paths.
	b.flush()
	if got := warned(); !slices.Equal(got, want) {
		t.Fatalf("unsafe_path warnings after a flush %v", got)
	}
	if reqs := b.st.requests(); len(reqs) != 0 {
		t.Fatalf("Beta committed %+v", reqs)
	}
	// The remote delete clears the warning.
	c.commitAs(web, "Web", contract.Delete("evil.txt", contract.BaseAny(), false))
	b.apply()
	if got := warned(); slices.Contains(got, "../evil.txt") {
		t.Fatalf("unsafe_path warnings after the delete %v", got)
	}
}
