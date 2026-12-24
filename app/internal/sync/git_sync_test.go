package sync

import (
	"bytes"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"os"
	"slices"
	"sort"
	"strings"
	gosync "sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func objectID(s string) string {
	h := sha1.Sum([]byte(s))
	return hex.EncodeToString(h[:])
}

func objectPath(id string) string { return ".git/objects/" + id[:2] + "/" + id[2:] }

// writeObject writes a loose object file (its bytes are opaque to the syncer).
func (d *device) writeObject(id string) { d.write(objectPath(id), "zlib bytes of "+id) }

// gitIndexFile builds a version-2 git index naming the given blob ids (path → id); gitlinks get
// mode 160000.
func gitIndexFile(entries map[string]string, gitlinks map[string]string) []byte {
	type ent struct {
		path, id string
		mode     uint32
	}
	var list []ent
	for p, id := range entries {
		list = append(list, ent{p, id, 0o100644})
	}
	for p, id := range gitlinks {
		list = append(list, ent{p, id, 0o160000})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].path < list[j].path })
	var b bytes.Buffer
	b.WriteString("DIRC")
	_ = binary.Write(&b, binary.BigEndian, uint32(2))
	_ = binary.Write(&b, binary.BigEndian, uint32(len(list)))
	for _, e := range list {
		fixed := make([]byte, 62)
		binary.BigEndian.PutUint32(fixed[24:28], e.mode)
		raw, _ := hex.DecodeString(e.id)
		copy(fixed[40:60], raw)
		binary.BigEndian.PutUint16(fixed[60:62], uint16(len(e.path)))
		b.Write(fixed)
		b.WriteString(e.path)
		size := (62 + len(e.path) + 8) &^ 7
		b.Write(make([]byte, size-62-len(e.path)))
	}
	b.Write(make([]byte, 20))
	return b.Bytes()
}

// packIndexFile builds a version-2 pack index holding ids.
func packIndexFile(ids []string) []byte {
	raws := make([][]byte, len(ids))
	for i, id := range ids {
		raws[i], _ = hex.DecodeString(id)
	}
	sort.Slice(raws, func(i, j int) bool { return bytes.Compare(raws[i], raws[j]) < 0 })
	var b bytes.Buffer
	b.Write([]byte{0xff, 't', 'O', 'c'})
	_ = binary.Write(&b, binary.BigEndian, uint32(2))
	for i := 0; i < 256; i++ {
		n := 0
		for _, r := range raws {
			if int(r[0]) <= i {
				n++
			}
		}
		_ = binary.Write(&b, binary.BigEndian, uint32(n))
	}
	for _, r := range raws {
		b.Write(r)
	}
	return b.Bytes()
}

func TestGitFileParsers(t *testing.T) {
	x, y, sub := objectID("x"), objectID("y"), objectID("submodule")
	ids := indexObjects(gitIndexFile(map[string]string{"a.txt": x, "dir/longer-name.go": y}, map[string]string{"vendor/lib": sub}))
	slices.Sort(ids)
	want := []string{x, y}
	slices.Sort(want)
	if !slices.Equal(ids, want) {
		t.Fatalf("index objects %v, want %v (gitlink left out)", ids, want)
	}
	if indexObjects([]byte("DIRC\x00\x00\x00\x09")) != nil || indexObjects([]byte("garbage")) != nil {
		t.Fatal("malformed index")
	}
	packed := "# pack-refs with: peeled fully-peeled sorted\n" + x + " refs/heads/main\n^" + y + "\n" + y + " refs/tags/v1\n"
	if got := parsePackedRefs([]byte(packed)); got["refs/heads/main"] != x || got["refs/tags/v1"] != y || len(got) != 2 {
		t.Fatalf("packed refs %v", got)
	}
	if got := namedObjects("refs/heads/main", []byte(x+"\n")); len(got) != 1 || got[0] != x {
		t.Fatalf("ref objects %v", got)
	}
	if got := namedObjects("refs/heads/sym", []byte("ref: refs/heads/main\n")); got != nil {
		t.Fatalf("symbolic ref objects %v", got)
	}
	idx := packIndexFile([]string{x, y, objectID("z")})
	for _, id := range []string{x, y, objectID("z")} {
		raw, _ := hex.DecodeString(id)
		if !packHas(idx, raw) {
			t.Fatalf("pack misses %s", id)
		}
	}
	raw, _ := hex.DecodeString(objectID("absent"))
	if packHas(idx, raw) || packHas([]byte("short"), raw) {
		t.Fatal("pack lookup false positive")
	}
}

// gitRepo writes a minimal repository whose main branch points at head.
func (d *device) gitRepo(head string) {
	d.writeObject(head)
	d.write(".git/HEAD", "ref: refs/heads/main\n")
	d.write(".git/config", "[core]\n\tbare = false\n")
	d.write(".git/refs/heads/main", head+"\n")
	d.write(".git/index", string(gitIndexFile(map[string]string{"a.txt": head}, nil)))
	d.write("a.txt", "work tree file")
}

func commitIndexOf(reqs []contract.CommitRequest, p string) int {
	for i, r := range reqs {
		for _, ch := range r.Changes {
			if ch.Path == p {
				return i
			}
		}
	}
	return -1
}

func TestSyncGitOrderingAndInternals(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	b := c.device("Beta", contract.DeviceLaptop)
	x := objectID("commit x")
	a.gitRepo(x)
	a.write(".git/index.lock", "")
	a.write(".git/hooks/pre-commit", "#!/bin/sh\nexit 0\n")
	a.write(".git/objects/pack/tmp_pack_123", "partial")
	a.flush()
	// index.lock holds every .git metadata upload; objects go first anyway.
	c.mustEntry(objectPath(x))
	c.noEntry(".git/refs/heads/main")
	a.remove(".git/index.lock")
	a.flush()
	for _, p := range []string{".git/HEAD", ".git/config", ".git/refs/heads/main", ".git/index", "a.txt"} {
		c.mustEntry(p)
	}
	for _, p := range []string{".git/index.lock", ".git/hooks/pre-commit", ".git/objects/pack/tmp_pack_123"} {
		c.noEntry(p)
	}
	// Objects, then refs, then HEAD and other top-level files, then the index (state.md §12.2).
	reqs := a.st.requests()
	obj, ref, top, idx := commitIndexOf(reqs, objectPath(x)), commitIndexOf(reqs, ".git/refs/heads/main"),
		commitIndexOf(reqs, ".git/HEAD"), commitIndexOf(reqs, ".git/index")
	if !(obj < ref && ref < top && top < idx) {
		var sent [][]string
		for _, r := range reqs {
			var paths []string
			for _, ch := range r.Changes {
				paths = append(paths, string(ch.Op)+" "+ch.Path)
			}
			sent = append(sent, paths)
		}
		t.Fatalf("commit order objects %d, refs %d, top %d, index %d; requests %q", obj, ref, top, idx, sent)
	}
	b.apply()
	b.mustRead(".git/refs/heads/main", x+"\n")
	b.mustRead(".git/index", string(gitIndexFile(map[string]string{"a.txt": x}, nil)))
	if b.exists(".git/hooks/pre-commit") {
		t.Fatal("hooks synced")
	}
}

func TestSyncGitWaitsForObjectsAndIndexLock(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	b := c.device("Beta", contract.DeviceLaptop)
	x, y, z := objectID("x"), objectID("y"), objectID("z")
	a.gitRepo(x)
	a.flush()
	b.apply()

	// The new object fails to download once: the ref naming it waits for it and AppliedSeq stays
	// below the ref's commit (CR-13).
	a.writeObject(y)
	a.write(".git/refs/heads/main", y+"\n")
	head := a.flush()
	objSHA := c.mustEntry(objectPath(y)).Chunks[0].SHA256
	var once gosync.Once
	b.st.onGetBlob = func(sha string) error {
		var err error
		if sha == objSHA {
			once.Do(func() { err = contract.NewError(contract.CodeDigestMismatch, "corrupt in transit") })
		}
		return err
	}
	if got, err := b.s.Apply(testCtx(t), testNS); err != nil || got >= head {
		t.Fatalf("Apply = %d, %v; want below %d while the ref waits", got, err, head)
	}
	b.mustRead(".git/refs/heads/main", x+"\n")
	if err := b.s.WaitApplied(testCtx(t), testNS, head); err != nil {
		t.Fatal(err)
	}
	b.mustRead(".git/refs/heads/main", y+"\n")
	b.mustRead(objectPath(y), "zlib bytes of "+y)

	// While git holds index.lock, no remote .git change is applied, and local ones wait too.
	b.write(".git/index.lock", "")
	a.writeObject(z)
	a.write(".git/refs/heads/main", z+"\n")
	head = a.flush()
	if got := b.apply(); got >= head {
		t.Fatalf("applied %d under index.lock", got)
	}
	b.mustRead(".git/refs/heads/main", y+"\n")
	if b.exists(objectPath(z)) {
		t.Fatal("an object was written under index.lock")
	}
	b.write(".git/refs/heads/feature", y+"\n")
	b.flush()
	c.noEntry(".git/refs/heads/feature")
	b.remove(".git/index.lock")
	if err := b.s.WaitApplied(testCtx(t), testNS, head); err != nil {
		t.Fatal(err)
	}
	b.mustRead(".git/refs/heads/main", z+"\n")
	eventually(t, 15*time.Second, "the waiting local ref to be committed", func() bool {
		_, ok := c.entry(".git/refs/heads/feature")
		return ok
	})
}

func TestSyncGitAuthority(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	b := c.device("Beta", contract.DeviceLaptop)
	x := objectID("x")
	a.gitRepo(x)
	a.flush()
	b.apply()
	c.mu.Lock()
	c.gitAuth = "dev_alpha"
	c.mu.Unlock()

	// Both move main; Alpha (the authority) commits first, Beta loses: its commit is kept on a branch
	// beside main and the remote ref is applied, without conflict copies (state.md §12.3).
	y, w := objectID("alpha work"), objectID("beta work")
	a.writeObject(y)
	a.write(".git/refs/heads/main", y+"\n")
	a.flush()
	b.writeObject(w)
	b.write(".git/refs/heads/main", w+"\n")
	b.flush()
	b.flush()
	if got := c.remoteContent(".git/refs/heads/main"); got != y+"\n" {
		t.Fatalf("remote main %q", got)
	}
	b.mustRead(".git/refs/heads/main", y+"\n")
	branch := ".git/refs/heads/main-from-Beta-" + w[:8]
	if got := c.remoteContent(branch); got != w+"\n" {
		t.Fatalf("%s holds %q; refs %v", branch, got, c.remotePaths(".git/refs/"))
	}
	if co := c.mustEntry(branch).ConflictOf; co == nil || co.Path != ".git/refs/heads/main" || co.DeviceName != "Beta" {
		t.Fatalf("conflictOf %+v", co)
	}
	if ws := b.warnings(contract.WarnConflictBranch); len(ws) != 1 || ws[0].Details["conflictRef"] != "refs/heads/main-from-Beta-"+w[:8] ||
		!strings.Contains(ws[0].Message, "main-from-Beta-"+w[:8]) {
		t.Fatalf("warnings %+v", b.report().Warnings)
	}
	for _, p := range c.remotePaths(".git/refs/heads/") {
		if strings.Contains(p, "conflict from") {
			t.Fatalf("a conflict copy inside .git: %s", p)
		}
	}
	c.mustEntry(objectPath(w)) // its commits stay reachable

	// The authority wins the same race the other way round, and keeps the commit it replaces.
	u := objectID("beta again")
	b.writeObject(u)
	b.write(".git/refs/heads/main", u+"\n")
	b.flush()
	v := objectID("alpha again")
	a.writeObject(v)
	a.write(".git/refs/heads/main", v+"\n")
	a.flush()
	if got := c.remoteContent(".git/refs/heads/main"); got != v+"\n" {
		t.Fatalf("authority lost: remote main %q", got)
	}
	branch = ".git/refs/heads/main-from-Beta-" + u[:8]
	if co := c.mustEntry(branch).ConflictOf; c.remoteContent(branch) != u+"\n" || co == nil || co.DeviceName != "Beta" {
		t.Fatalf("%s holds %q, conflictOf %+v", branch, c.remoteContent(branch), co)
	}
	if ws := a.warnings(contract.WarnConflictBranch); len(ws) != 1 {
		t.Fatalf("Alpha's warnings %+v", a.report().Warnings)
	}
	b.apply()
	b.mustRead(".git/refs/heads/main", v+"\n")
	b.mustRead(branch, u+"\n")
}

func TestSyncGitFilePointers(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	b := c.device("Beta", contract.DeviceLaptop)
	a.write("inside/.git", "gitdir: ../.git/worktrees/inside\n")
	a.write("outside/.git", "gitdir: /var/empty/elsewhere/.git\n")
	a.flush()
	c.mustEntry("outside/.git")
	b.apply()
	b.mustRead("inside/.git", "gitdir: ../.git/worktrees/inside\n")
	if b.exists("outside/.git") {
		t.Fatal("a .git file pointing outside the synced spaces was materialized")
	}
	if w := b.warnings(contract.WarnGitdirOutsideSpace); len(w) != 1 || w[0].Details["path"] != "outside/.git" {
		t.Fatalf("warnings %+v", b.report().Warnings)
	}
	if _, err := os.Stat(b.abs("outside")); err != nil {
		t.Fatal("the directory itself is still materialized")
	}
}
