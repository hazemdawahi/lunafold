package agentstate_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Fast cloud start (docs/LAUNCH.md item 1; state.md §13.5, §13.6; D-137 to D-140): the config class
// comes in batches, a restart fetches only what differs, the filters skip what cannot be used on the
// machine, and a handoff never waits behind a config sync.

// skillFiles is CLAUDE.md and n small skill files with distinct content, by path below the config dir.
func skillFiles(n int) map[string]string {
	files := map[string]string{"CLAUDE.md": "be brief\n"}
	for i := range n {
		files[fmt.Sprintf("skills/s%03d/SKILL.md", i)] = fmt.Sprintf("# skill %d\n", i)
	}
	return files
}

func (d *device) writeConfig(t *testing.T, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		writeFile(t, filepath.Join(d.cfg, filepath.FromSlash(rel)), content)
	}
}

func (d *device) checkConfig(t *testing.T, files map[string]string) {
	t.Helper()
	for rel, want := range files {
		got, err := os.ReadFile(filepath.Join(d.cfg, filepath.FromSlash(rel)))
		if err != nil || string(got) != want {
			t.Fatalf("%s: %s = %d bytes (%v), want %d bytes", d.name, rel, len(got), err, len(want))
		}
	}
}

// configFilesOn counts the regular files below the device's config dir.
func (d *device) configFilesOn(t *testing.T) int {
	t.Helper()
	n := 0
	err := filepath.WalkDir(d.cfg, func(_ string, e os.DirEntry, err error) error {
		if err == nil && e.Type().IsRegular() {
			n++
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// uploaded is a laptop whose config class (files) is stored.
func uploaded(t *testing.T, w *world, files map[string]string) *device {
	t.Helper()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	lap.writeConfig(t, files)
	if err := lap.s.SyncConfig(context.Background()); err != nil {
		t.Fatal(err)
	}
	return lap
}

func hashOf(content string) string { return contract.SHA256Hex([]byte(content)) }

func flat(reqs [][]string) []string {
	var out []string
	for _, r := range reqs {
		out = append(out, r...)
	}
	return out
}

// within fails the test when fn has not returned after d.
func within(t *testing.T, d time.Duration, what string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("%s did not return within %v", what, d)
	}
}

// storeFile adds data's chunks to the store and returns its put, as a laptop from before the
// filters would have committed it.
func (w *world) storeFile(lp string, data []byte, exec bool) contract.Change {
	size, cs := len(data), len(data)
	if size > contract.SingleChunkMaxBytes {
		cs = contract.WorkerChunkBytes
	}
	var chunks []contract.Chunk
	for off := 0; off < size; off += cs {
		end := min(off+cs, size)
		chunks = append(chunks, contract.Chunk{SHA256: w.storage.AddBlob(data[off:end]), Size: int64(end - off)})
	}
	return contract.PutFile(lp, contract.BaseAny(), chunks, contract.CRC32Hex(crc32.ChecksumIEEE(data)), 1, exec)
}

// machO is n bytes that start like a 64-bit little-endian Mach-O file.
func machO(n int) []byte {
	b := bytes.Repeat([]byte{0x5a}, n)
	copy(b, []byte{0xCF, 0xFA, 0xED, 0xFE, 0x0C, 0x00, 0x00, 0x01})
	return b
}

func skippedWarning(t *testing.T, warnings []contract.Warning) (count int, reasons map[string]any, paths []string) {
	t.Helper()
	for _, wn := range warnings {
		if wn.Code == contract.WarnConfigFilesSkipped {
			return wn.Details["count"].(int), wn.Details["reasons"].(map[string]any), wn.Details["paths"].([]string)
		}
	}
	return 0, nil, nil
}

func TestConfigComesInBatches(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	files := skillFiles(600)
	files["skills/big/table.bin"] = strings.Repeat("lunafold table\n", 5<<20/15+1) // over 5 MiB: two chunks
	uploaded(t, w, files)
	mac, blobs := w.batchDevice(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	if err := mac.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	mac.checkConfig(t, files)
	batches, single := blobs.reads()
	if len(batches) == 0 || len(batches) > 4 || len(flat(batches)) != 601 {
		t.Fatalf("%d batch-get requests for %d hashes, want at most 4 for the 601 small files", len(batches), len(flat(batches)))
	}
	big, _ := w.storage.Entry(ns, "config/skills/big/table.bin")
	if len(big.Chunks) != 2 || len(single) != 2 || !slices.Contains(single, big.Chunks[0].SHA256) || !slices.Contains(single, big.Chunks[1].SHA256) {
		t.Fatalf("single blob reads = %d, want the big file's %d chunks", len(single), len(big.Chunks))
	}
	if st := mac.s.Status(); st[0].PendingDownloads != 0 {
		t.Fatalf("pendingDownloads = %d after the sync", st[0].PendingDownloads)
	}
}

func TestRestartWithKeptFilesFetchesNothing(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	files := skillFiles(40)
	files["settings.json"] = `{"permissions":{"allow":["Bash(ls)"]}}`
	uploaded(t, w, files)
	mac, blobs := w.batchDevice(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	if err := mac.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	batches, single := blobs.reads()
	mac.restart(t)
	if err := mac.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	if b, s := blobs.reads(); len(b) != len(batches) || len(s) != len(single) {
		t.Fatalf("a restart with the files kept read blobs: %d batch requests, %d single reads", len(b)-len(batches), len(s)-len(single))
	}
}

func TestKeptFilesWithoutRecordsAreAdopted(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	files := skillFiles(40)
	uploaded(t, w, files)
	mac, blobs := w.batchDevice(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	if err := mac.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	batches, _ := blobs.reads()
	inode := func(rel string) uint64 {
		info, err := os.Stat(filepath.Join(mac.cfg, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		return uint64(info.Sys().(*syscall.Stat_t).Ino)
	}
	kept := inode("skills/s007/SKILL.md")

	// the state file is lost; one file has other bytes of the same size, one another size
	if err := os.Remove(filepath.Join(mac.state, "agentstate", "state.json")); err != nil {
		t.Fatal(err)
	}
	same, other := "skills/s001/SKILL.md", "skills/s002/SKILL.md"
	writeFile(t, filepath.Join(mac.cfg, same), strings.Repeat("x", len(files[same])))
	writeFile(t, filepath.Join(mac.cfg, other), "edited on the machine, longer than before\n")
	mac.restart(t)
	if err := mac.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	after, single := blobs.reads()
	got := flat(after[len(batches):])
	slices.Sort(got)
	want := []string{hashOf(files[same]), hashOf(files[other])}
	slices.Sort(want)
	if !slices.Equal(got, want) || len(single) != 0 {
		t.Fatalf("with the state file lost the machine fetched %d blobs in batches and %d singly, want only the 2 that differ", len(got), len(single))
	}
	mac.checkConfig(t, files)
	if inode("skills/s007/SKILL.md") != kept {
		t.Fatal("an adopted file was written again")
	}

	// adopted files are recorded: the next pass hashes and fetches nothing
	mac.restart(t)
	if err := mac.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	if b, _ := blobs.reads(); len(b) != len(after) {
		t.Fatalf("%d batch requests after the adoption", len(b)-len(after))
	}
}

func TestWipedFilesAreFetchedAgain(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	files := skillFiles(300)
	uploaded(t, w, files)
	mac, blobs := w.batchDevice(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	if err := mac.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	batches, _ := blobs.reads()
	head := w.storage.Head(ns)

	// the config dir is gone, the state is kept (a start that lost its trees)
	if err := os.RemoveAll(mac.cfg); err != nil {
		t.Fatal(err)
	}
	mac.restart(t)
	if err := mac.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	mac.checkConfig(t, files)
	after, single := blobs.reads()
	if n := len(after) - len(batches); n == 0 || n > 4 || len(single) != 0 {
		t.Fatalf("the wiped files came back with %d batch requests and %d single reads", n, len(single))
	}
	if w.storage.Head(ns) != head {
		t.Fatalf("the wipe was committed: head %d, was %d", w.storage.Head(ns), head)
	}
}

func TestPartlyWipedFilesAreRepaired(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	files := skillFiles(40)
	uploaded(t, w, files)
	mac, blobs := w.batchDevice(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	if err := mac.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	batches, _ := blobs.reads()
	gone := []string{"skills/s003/SKILL.md", "skills/s030/SKILL.md"}
	for _, rel := range gone {
		if err := os.Remove(filepath.Join(mac.cfg, filepath.FromSlash(rel))); err != nil {
			t.Fatal(err)
		}
	}
	if err := mac.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	mac.checkConfig(t, files)
	after, single := blobs.reads()
	want := []string{hashOf(files[gone[0]]), hashOf(files[gone[1]])}
	if len(after) != len(batches)+1 || !slices.Equal(after[len(after)-1], want) || len(single) != 0 {
		t.Fatalf("repair: %d batch requests (%v), %d single reads, want one request for the two missing files",
			len(after)-len(batches), after[len(batches):], len(single))
	}
}

func TestCancelledConfigSyncKeepsItsProgress(t *testing.T) {
	w := newWorld()
	files := skillFiles(300) // two groups
	uploaded(t, w, files)
	one := int64(1) // one group at a time, so "after the first group" is exact
	mac, blobs := w.batchDevice(t, contract.DeviceMachine, machineID, "cloud", "work/app",
		func(d *contract.AgentDeps) { d.Overrides.UploadConcurrency = &one })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var cancelled time.Time
	blobs.onBatch = func(ctx context.Context, n int) error {
		if n < 2 {
			return nil
		}
		cancelled = time.Now()
		cancel() // the stop signal arrives while the second group is being fetched
		<-ctx.Done()
		return ctx.Err()
	}
	err := mac.s.SyncConfig(ctx)
	if err == nil || cancelled.IsZero() || time.Since(cancelled) > 5*time.Second {
		t.Fatalf("cancelled SyncConfig = %v, %v after the cancel, want an error within 5 s", err, time.Since(cancelled))
	}
	first, _ := blobs.reads()
	written := mac.configFilesOn(t)
	if len(first) != 1 || written != len(first[0]) || written >= len(files) {
		t.Fatalf("after the cancel: %d batch requests, %d files written, want the %d of the first group", len(first), written, len(first[0]))
	}
	raw, err := os.ReadFile(filepath.Join(mac.state, "agentstate", "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	var st struct {
		Files map[string]json.RawMessage `json:"files"`
	}
	if err := json.Unmarshal(raw, &st); err != nil || len(st.Files) != written {
		t.Fatalf("the state file records %d files (%v), want the %d written", len(st.Files), err, written)
	}

	blobs.onBatch = nil
	mac.restart(t)
	if err := mac.s.SyncConfig(context.Background()); err != nil {
		t.Fatal(err)
	}
	after, single := blobs.reads()
	for _, h := range flat(after[1:]) {
		if slices.Contains(first[0], h) {
			t.Fatalf("blob %s of the first group was fetched again", h)
		}
	}
	if len(flat(after)) != len(files) || len(single) != 0 {
		t.Fatalf("%d blobs fetched in all, %d singly, want each of the %d once", len(flat(after)), len(single), len(files))
	}
	mac.checkConfig(t, files)
}

func TestHandoffDoesNotWaitBehindConfigSync(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	files := skillFiles(300) // two groups
	lap := uploaded(t, w, files)
	mac, blobs := w.batchDevice(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	// a session the laptop releases to the machine
	w.storage.SetSessionLease(sid, 1, laptopID, "", "")
	lap.leases.Grant(sid, 1)
	l1 := prompt(t, "u1", lap.space, 1, "build it")
	lap.writeTranscript(t, l1)
	res, err := lap.s.FlushSession(ctx, sid, 1)
	if err != nil {
		t.Fatal(err)
	}
	w.storage.SetSessionLease(sid, 2, machineID, laptopID, "")
	lap.leases.Release(sid)
	mac.leases.Grant(sid, 2)

	// the machine's first config sync hangs in its fetch after the first group arrived
	gate, held := make(chan struct{}), make(chan struct{}, 8)
	blobs.onBatch = func(ctx context.Context, n int) error {
		if n == 1 {
			return nil
		}
		held <- struct{}{}
		select {
		case <-gate:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	syncDone := make(chan error, 1)
	go func() { syncDone <- mac.s.SyncConfig(ctx) }()
	select {
	case <-held:
	case <-time.After(20 * time.Second):
		t.Fatal("the config sync never fetched a second group")
	}

	var seq int64
	var aerr, perr error
	within(t, 5*time.Second, "Apply during the config sync", func() { seq, aerr = mac.s.Apply(ctx) })
	if aerr != nil || seq < res.AgentSeq {
		t.Fatalf("Apply = %d, %v, want at least %d", seq, aerr, res.AgentSeq)
	}
	within(t, 5*time.Second, "PrepareSession during the config sync", func() {
		perr = mac.s.PrepareSession(ctx, sid, 2, contract.ResumeFrom{AgentSeq: res.AgentSeq, Transcript: res.Transcript}, false)
	})
	if perr != nil {
		t.Fatal(perr)
	}
	if got := mac.readTranscript(t); got != strings.ReplaceAll(l1, lap.space, mac.space) {
		t.Fatalf("machine transcript = %q", got)
	}
	select {
	case err := <-syncDone:
		t.Fatalf("SyncConfig returned while its fetch was held: %v", err)
	default:
	}
	if st := mac.s.Status(); st[0].PendingDownloads == 0 {
		t.Fatal("pendingDownloads is 0 while the config sync still has files to fetch")
	}
	close(gate)
	if err := <-syncDone; err != nil {
		t.Fatal(err)
	}
	mac.checkConfig(t, files)
}

func TestSyncConfigWaitsForARunningMaterialization(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	files := skillFiles(40)
	uploaded(t, w, files)
	mac, blobs := w.batchDevice(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	gate, held := make(chan struct{}), make(chan struct{}, 8)
	blobs.onBatch = func(ctx context.Context, _ int) error {
		held <- struct{}{}
		select {
		case <-gate:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	// the background pass starts the materialization and hangs in its fetch
	passDone := make(chan error, 1)
	go func() { passDone <- mac.s.RunOnce(ctx) }()
	select {
	case <-held:
	case <-time.After(20 * time.Second):
		t.Fatal("the background pass never fetched")
	}
	syncDone := make(chan error, 1)
	go func() { syncDone <- mac.s.SyncConfig(ctx) }()
	select {
	case err := <-syncDone:
		t.Fatalf("SyncConfig returned while a materialization was running: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(gate)
	if err := <-passDone; err != nil {
		t.Fatal(err)
	}
	if err := <-syncDone; err != nil {
		t.Fatal(err)
	}
	mac.checkConfig(t, files)
	if batches, _ := blobs.reads(); len(flat(batches)) != len(files) {
		t.Fatalf("%d blobs fetched for %d files: the waiting SyncConfig copied again", len(flat(batches)), len(files))
	}
}

// A stop signal also ends a SyncConfig that still waits for the lock: the background pass holds it
// while it reads a shared file (the shared class keeps the lock), and the runner's stop begins only
// when SyncConfig has returned (D-135, D-140).
func TestCancelledSyncConfigDoesNotWaitForTheLock(t *testing.T) {
	w := newWorld()
	note := []byte("remember this\n")
	commitShared(t, w, laptopID, "MacBook", []contract.Change{putShared("agent-memory/notes.md", note)}, note)
	mac, blobs := w.batchDevice(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	gate, held := make(chan struct{}), make(chan struct{}, 1)
	blobs.onBatch = func(ctx context.Context, _ int) error {
		held <- struct{}{}
		<-gate
		return nil
	}
	passDone := make(chan error, 1)
	go func() { passDone <- mac.s.RunOnce(context.Background()) }()
	select {
	case <-held:
	case <-time.After(20 * time.Second):
		t.Fatal("the background pass never read the shared file")
	}
	ctx, cancel := context.WithCancel(context.Background())
	var err error
	within(t, 5*time.Second, "a cancelled SyncConfig behind the lock", func() {
		time.AfterFunc(50*time.Millisecond, cancel)
		err = mac.s.SyncConfig(ctx)
	})
	if err == nil {
		t.Fatal("SyncConfig returned no error although it never got the lock")
	}
	close(gate)
	if err := <-passDone; err != nil {
		t.Fatal(err)
	}
	if got, rerr := os.ReadFile(filepath.Join(mac.cfg, "agent-memory", "notes.md")); rerr != nil || string(got) != string(note) {
		t.Fatalf("the background pass did not finish its file: %q, %v", got, rerr)
	}
}

// The same between two steps of the materialization: SyncConfig has released the lock to fetch a
// group when the background pass takes it and keeps it in a slow read. The stop signal ends the
// fetch, and SyncConfig returns without waiting for the lock; its pass ends once the lock is free,
// and nothing is lost (state.md §13.6, D-135).
func TestCancelledSyncConfigDoesNotWaitForTheLockBetweenSteps(t *testing.T) {
	w := newWorld()
	files := skillFiles(300) // two groups
	uploaded(t, w, files)
	one := int64(1) // one group at a time
	mac, blobs := w.batchDevice(t, contract.DeviceMachine, machineID, "cloud", "work/app",
		func(d *contract.AgentDeps) { d.Overrides.UploadConcurrency = &one })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	syncHeld, passHeld, gate := make(chan struct{}, 1), make(chan struct{}, 1), make(chan struct{})
	blobs.onBatch = func(bctx context.Context, n int) error {
		switch n {
		case 1:
			return nil
		case 2: // SyncConfig's second group, held until the stop signal
			syncHeld <- struct{}{}
			<-bctx.Done()
			return bctx.Err()
		default: // the background pass reads a shared file, with the lock held
			select {
			case passHeld <- struct{}{}:
			default:
			}
			<-gate
			return nil
		}
	}
	syncDone := make(chan error, 1)
	go func() { syncDone <- mac.s.SyncConfig(ctx) }()
	select {
	case <-syncHeld:
	case <-time.After(20 * time.Second):
		t.Fatal("the config sync never fetched its second group")
	}
	note := []byte("remember this\n")
	commitShared(t, w, laptopID, "MacBook", []contract.Change{putShared("agent-memory/notes.md", note)}, note)
	passDone := make(chan error, 1)
	go func() { passDone <- mac.s.RunOnce(context.Background()) }()
	select {
	case <-passHeld:
	case <-time.After(20 * time.Second):
		t.Fatal("the background pass never read the shared file")
	}
	cancel()
	var err error
	select {
	case err = <-syncDone:
	case <-time.After(5 * time.Second):
		close(gate)
		t.Fatal("SyncConfig did not return within 5 s of its context ending: it waited for the lock behind the background pass")
	}
	if err == nil {
		t.Fatal("a cancelled SyncConfig returned no error")
	}
	close(gate)
	if err := <-passDone; err != nil {
		t.Fatal(err)
	}
	// the next sync waits for the cancelled pass to end and copies what is left
	if err := mac.s.SyncConfig(context.Background()); err != nil {
		t.Fatal(err)
	}
	mac.checkConfig(t, files)
	if batches, _ := blobs.reads(); len(flat(batches)) != len(files)+1 {
		t.Fatalf("%d blobs fetched in all, want each of the %d files and the shared file once", len(flat(batches)), len(files))
	}
}

// A machine that lost its trees while its records stayed (install.sh recreated the container, or a
// Fly start could not mount its trees) must not take the missing shared files for deletes: the
// stored memory stays, and the files come back. A file an agent deletes afterwards still
// propagates (state.md §13.1, §13.6).
func TestWipedMachineKeepsSharedMemory(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	note, user, plan := []byte("remember this\n"), []byte("the owner likes short answers\n"), []byte("# the plan\n")
	commitShared(t, w, laptopID, "MacBook", []contract.Change{putShared("agent-memory/notes.md", note),
		putShared("agent-memory/user.md", user), putShared("plans/next.md", plan)}, note, user, plan)
	mac, _ := w.batchDevice(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	if err := mac.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	shared := map[string]string{"agent-memory/notes.md": string(note), "agent-memory/user.md": string(user), "plans/next.md": string(plan)}
	mac.checkConfig(t, shared)
	head := w.storage.Head(ns)

	// the trees are gone, the state is kept
	if err := os.RemoveAll(mac.cfg); err != nil {
		t.Fatal(err)
	}
	mac.restart(t)
	if err := mac.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	for lp := range shared {
		if _, ok := w.stored(t, lp); !ok {
			t.Errorf("the wiped machine deleted %s from the namespace", lp)
		}
	}
	if w.storage.Head(ns) != head {
		t.Errorf("the wipe was committed: head %d, was %d", w.storage.Head(ns), head)
	}
	mac.checkConfig(t, shared)

	// A memory file an agent deletes is a delete: one this start wrote, and after a restart with the
	// files kept one this start found.
	deleted := func(lp string) {
		t.Helper()
		if err := os.Remove(filepath.Join(mac.cfg, filepath.FromSlash(lp))); err != nil {
			t.Fatal(err)
		}
		if err := mac.s.SyncConfig(ctx); err != nil {
			t.Fatal(err)
		}
		if _, ok := w.stored(t, lp); ok {
			t.Errorf("%s was deleted on the machine and is still stored", lp)
		}
	}
	deleted("agent-memory/notes.md")
	mac.restart(t)
	if err := mac.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	deleted("agent-memory/user.md")
}

func TestApplyMaterializesOnlyTheFirstGroup(t *testing.T) {
	// an empty CLAUDE.md needs no blob: it must not count as the first group
	for _, claudeMD := range []string{"be brief\n", ""} {
		applyFirstGroup(t, claudeMD)
	}
}

// Apply stays at one request when the first files are large too: twenty files of 1 MiB are three
// groups by bytes.
func TestApplyFetchesOneGroupOfLargeFiles(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	files := map[string]string{"CLAUDE.md": "be brief\n"}
	for i := range 20 {
		files[fmt.Sprintf("skills/big/f%02d.bin", i)] = strings.Repeat(string(rune('a'+i)), contract.BlobBatchItemMaxBytes)
	}
	uploaded(t, w, files)
	mac, blobs := w.batchDevice(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	if _, err := mac.s.Apply(ctx); err != nil {
		t.Fatal(err)
	}
	batches, single := blobs.reads()
	if n := mac.configFilesOn(t); len(batches) != 1 || len(single) != 0 || n != len(batches[0]) || n >= len(files) {
		t.Fatalf("Apply made %d batch requests and %d single reads and wrote %d of %d files, want one group", len(batches), len(single), n, len(files))
	}
	if err := mac.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	mac.checkConfig(t, files)
}

func applyFirstGroup(t *testing.T, claudeMD string) {
	t.Helper()
	ctx := context.Background()
	w := newWorld()
	files := skillFiles(300) // more than one group
	files["CLAUDE.md"] = claudeMD
	files["settings.json"] = `{"permissions":{"allow":["Bash(ls)"]}}`
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	lap.writeConfig(t, files)
	writeFile(t, filepath.Join(lap.home, ".claude.json"), `{"mcpServers":{"docs":{"command":"docs-mcp"}}}`)
	if err := lap.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	mac, blobs := w.batchDevice(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	if _, err := mac.s.Apply(ctx); err != nil {
		t.Fatal(err)
	}
	batches, single := blobs.reads()
	if len(batches) != 1 || len(batches[0]) > contract.BlobBatchMaxCount || len(single) != 0 {
		t.Fatalf("Apply made %d batch requests and %d single reads, want one group", len(batches), len(single))
	}
	// the single files come first: they are in that group
	for _, p := range []string{filepath.Join(mac.cfg, "CLAUDE.md"), filepath.Join(mac.cfg, "settings.json"), filepath.Join(mac.home, ".claude.json")} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("after Apply: %v", err)
		}
	}
	if n := mac.configFilesOn(t); n > contract.BlobBatchMaxCount || n >= len(files) {
		t.Fatalf("Apply wrote %d config files of %d", n, len(files))
	}
	// the rest is the background pass's (SyncConfig here)
	if err := mac.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	delete(files, "settings.json") // merged on the machine, not byte-equal
	mac.checkConfig(t, files)
}

func TestMachineSkipsFilteredConfig(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	gitConfig, cached, skill, run := []byte("[core]\n"), []byte("module.exports = 1\n"), []byte("# tool\n"), []byte("#!/bin/sh\necho run\n")
	smallMach, bigMach := machO(4096), machO(5<<20)
	var huge []contract.Chunk // 17 MiB, never fetched: its blobs need not exist
	for i := range 5 {
		size := int64(contract.WorkerChunkBytes)
		if i == 4 {
			size = 1 << 20
		}
		huge = append(huge, contract.Chunk{SHA256: contract.SHA256Hex([]byte{byte(i)}), Size: size})
	}
	big := w.storeFile("config/skills/tool/bin/big-tool", bigMach, true)
	commitShared(t, w, laptopID, "MacBook", []contract.Change{
		w.storeFile("config/skills/tool/SKILL.md", skill, false),
		w.storeFile("config/skills/tool/run", run, true),
		w.storeFile("config/skills/tool/.git/config", gitConfig, false),
		w.storeFile("config/skills/tool/node_modules/dep/index.js", cached, false),
		w.storeFile("config/skills/tool/bin/tool", smallMach, true),
		big,
		contract.PutFile("config/skills/tool/weights.bin", contract.BaseAny(), huge, contract.CRC32Hex(0), 1, false),
	})
	mac, blobs := w.batchDevice(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	if err := mac.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	tool := filepath.Join(mac.cfg, "skills", "tool")
	for _, rel := range []string{".git", "node_modules", "bin/tool", "bin/big-tool", "weights.bin"} {
		if _, err := os.Lstat(filepath.Join(tool, filepath.FromSlash(rel))); !os.IsNotExist(err) {
			t.Errorf("%s was written on the machine (%v)", rel, err)
		}
	}
	mac.checkConfig(t, map[string]string{"skills/tool/SKILL.md": string(skill), "skills/tool/run": string(run)})
	batches, single := blobs.reads()
	got := flat(batches)
	slices.Sort(got)
	want := []string{contract.SHA256Hex(skill), contract.SHA256Hex(run), contract.SHA256Hex(smallMach)}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("batch items = %d, want the two normal files and the small Mach-O file only", len(got))
	}
	if !slices.Equal(single, []string{big.Chunks[0].SHA256}) {
		t.Errorf("single blob reads = %d, want only the first chunk of the big Mach-O file", len(single))
	}
	count, reasons, paths := skippedWarning(t, mac.s.Warnings())
	if count != 5 || reasons["git_dir"] != 1 || reasons["cache_dir"] != 1 || reasons["too_large"] != 1 || reasons["mac_binary"] != 2 ||
		!slices.Contains(paths, "config/skills/tool/.git") || !slices.Contains(paths, "config/skills/tool/node_modules") {
		t.Errorf("config_files_skipped = %d, %v, %v", count, reasons, paths)
	}

	// a second pass, also after a restart, asks for nothing: the Mach-O files are remembered
	mac.restart(t)
	if err := mac.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	if b, s := blobs.reads(); len(b) != len(batches) || len(s) != len(single) {
		t.Errorf("the second pass read blobs: %d batch requests, %d single reads", len(b)-len(batches), len(s)-len(single))
	}
	if count, _, _ := skippedWarning(t, mac.s.Warnings()); count != 5 {
		t.Errorf("config_files_skipped after the restart = %d", count)
	}

	// an entry the machine wrote earlier becomes a Mach-O file: its copy is removed
	commitShared(t, w, laptopID, "MacBook", []contract.Change{w.storeFile("config/skills/tool/run", machO(2048), true)})
	if err := mac.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(tool, "run")); !os.IsNotExist(err) {
		t.Errorf("the copy written before the entry became a Mach-O file is still there (%v)", err)
	}
	if count, reasons, _ := skippedWarning(t, mac.s.Warnings()); count != 6 || reasons["mac_binary"] != 3 {
		t.Errorf("config_files_skipped = %d, %v", count, reasons)
	}
}

func TestLaptopFiltersConfigUploads(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	universal := append([]byte{0xCA, 0xFE, 0xBA, 0xBE, 0, 0, 0, 2}, bytes.Repeat([]byte{1}, 64)...)
	class := append([]byte{0xCA, 0xFE, 0xBA, 0xBE, 0, 0, 0, 65}, bytes.Repeat([]byte{2}, 64)...)
	weights := strings.Repeat("\x00", contract.ConfigFileMaxBytes+1)
	lap.writeConfig(t, map[string]string{
		"skills/pdf/SKILL.md":                  "# pdf\n",
		"skills/pdf/.git/config":               "[core]\n",
		"skills/pdf/node_modules/dep/index.js": "module.exports = 1\n",
		"skills/pdf/bin/tool":                  string(machO(4096)),
		"skills/pdf/bin/universal":             string(universal),
		"skills/pdf/lib/Main.class":            string(class),
		"skills/pdf/weights.bin":               weights,
	})
	// copies stored before the filters existed
	commitShared(t, w, laptopID, "MacBook", []contract.Change{
		w.storeFile("config/skills/pdf/.git/config", []byte("[core]\n"), false),
		w.storeFile("config/skills/pdf/bin/tool", machO(4096), true),
	})
	if err := lap.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	stored := w.storedUnder(t, "config/skills/")
	slices.Sort(stored)
	if !slices.Equal(stored, []string{"config/skills/pdf/SKILL.md", "config/skills/pdf/lib/Main.class"}) {
		t.Fatalf("stored skill files = %v, want only SKILL.md and the Java class file", stored)
	}
	raw, ok := w.stored(t, "config/skipped.json")
	var skipped contract.SkippedFiles
	if !ok || json.Unmarshal([]byte(raw), &skipped) != nil {
		t.Fatalf("config/skipped.json = %q, %v", raw, ok)
	}
	var items []string
	for _, it := range skipped.Items {
		s := it.Path + " " + string(it.Reason)
		if it.Bytes != nil {
			s += fmt.Sprint(" ", *it.Bytes)
		}
		items = append(items, s)
	}
	want := []string{
		"config/skills/pdf/.git git_dir",
		"config/skills/pdf/bin/tool mac_binary 4096",
		"config/skills/pdf/bin/universal mac_binary 72",
		"config/skills/pdf/node_modules cache_dir",
		fmt.Sprint("config/skills/pdf/weights.bin too_large ", contract.ConfigFileMaxBytes+1),
	}
	if !slices.Equal(items, want) {
		t.Fatalf("skipped.json items = %v, want %v", items, want)
	}
	if count, reasons, _ := skippedWarning(t, lap.s.Warnings()); count != 5 || reasons["mac_binary"] != 2 {
		t.Fatalf("config_files_skipped = %d, %v", count, reasons)
	}
	head := w.storage.Head(ns)
	lap.restart(t)
	if err := lap.s.SyncConfig(ctx); err != nil || w.storage.Head(ns) != head {
		t.Fatalf("a second pass committed again: %v (head %d, was %d)", err, w.storage.Head(ns), head)
	}

	// the owner replaces the Mac program by a script: it syncs and leaves the list
	writeFile(t, filepath.Join(lap.cfg, "skills", "pdf", "bin", "tool"), "#!/bin/sh\nexec pdftotext \"$@\"\n")
	if err := lap.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := w.stored(t, "config/skills/pdf/bin/tool"); !ok {
		t.Fatal("the script that replaced the Mach-O file is not stored")
	}
	if raw, _ := w.stored(t, "config/skipped.json"); strings.Contains(raw, "bin/tool") {
		t.Fatalf("skipped.json still lists the replaced file: %s", raw)
	}
}

// oldRouter is a storage client talking to a router from before D-139: its agent layout does not
// know config/skipped.json.
type oldRouter struct {
	contract.Storage
	refused int
}

func (o *oldRouter) Commit(ctx context.Context, ns string, req contract.CommitRequest) (contract.CommitResult, error) {
	for _, c := range req.Changes {
		if c.Path == "config/skipped.json" {
			o.refused++
			return contract.CommitResult{}, contract.NewError(contract.CodeInvalidAgentPath, c.Path)
		}
	}
	return o.Storage.Commit(ctx, ns, req)
}

// A router that refuses config/skipped.json must not fail the config upload: the file goes in a
// commit of its own, and after one refusal the laptop does not send it again (D-139).
func TestARouterWithoutSkippedJSONStillGetsTheConfig(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	old := &oldRouter{Storage: w.storage.As(laptopID, "MacBook")}
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app", func(d *contract.AgentDeps) { d.Storage = old })
	lap.writeConfig(t, map[string]string{"skills/pdf/SKILL.md": "# pdf\n", "skills/pdf/.git/config": "[core]\n"})
	for range 2 {
		if err := lap.s.SyncConfig(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if got, ok := w.stored(t, "config/skills/pdf/SKILL.md"); !ok || got != "# pdf\n" {
		t.Fatalf("the config was not uploaded: %q, %v", got, ok)
	}
	if _, ok := w.stored(t, "config/skipped.json"); ok || old.refused != 1 {
		t.Fatalf("skipped.json stored = %v after %d refusals, want one refusal and no second try", ok, old.refused)
	}
	if count, reasons, _ := skippedWarning(t, lap.s.Warnings()); count != 1 || reasons["git_dir"] != 1 {
		t.Fatalf("config_files_skipped = %d, %v", count, reasons)
	}
}

func TestLaptopUploadDoesNotHoldTheLock(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	lap, blobs := w.batchDevice(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	files := skillFiles(20)
	lap.writeConfig(t, files)
	w.storage.SetSessionLease(sid, 1, laptopID, "", "")
	lap.leases.Grant(sid, 1)
	lap.writeTranscript(t, prompt(t, "u1", lap.space, 1, "build it"))

	// the config upload's blobs hang on a slow link
	gate, held := make(chan struct{}), make(chan struct{}, 1)
	blobs.onPut = func(ctx context.Context, n int) error {
		if n != 1 {
			return nil
		}
		held <- struct{}{}
		select {
		case <-gate:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	syncDone := make(chan error, 1)
	go func() { syncDone <- lap.s.SyncConfig(ctx) }()
	select {
	case <-held:
	case <-time.After(20 * time.Second):
		t.Fatal("the config upload never started")
	}
	var ferr error
	within(t, 5*time.Second, "FlushSession during the config upload", func() { _, ferr = lap.s.FlushSession(ctx, sid, 1) })
	if ferr != nil {
		t.Fatal(ferr)
	}
	if _, ok := w.stored(t, transcriptLP); !ok {
		t.Fatal("the release flush did not commit the transcript")
	}
	close(gate)
	if err := <-syncDone; err != nil {
		t.Fatal(err)
	}
	for rel, want := range files {
		if got, ok := w.stored(t, "config/"+rel); !ok || got != want {
			t.Fatalf("config/%s not stored after the upload", rel)
		}
	}
}

func TestSessionFilesComeInBatches(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	mac, blobs := w.batchDevice(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	w.storage.SetSessionLease(sid, 1, laptopID, "", "")
	lap.leases.Grant(sid, 1)
	lap.writeTranscript(t, prompt(t, "u1", lap.space, 1, "edit many files"))
	const backups = 300
	for i := range backups {
		writeFile(t, filepath.Join(lap.cfg, "file-history", sid, fmt.Sprintf("%016x@v1", i)), fmt.Sprintf("backup %d\n", i))
	}
	res, err := lap.s.FlushSession(ctx, sid, 1)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(w.storedUnder(t, "sessions/"+sid+"/file-history/")); n != backups {
		t.Fatalf("%d file-history files stored, want %d", n, backups)
	}
	w.storage.SetSessionLease(sid, 2, machineID, laptopID, "")
	lap.leases.Release(sid)
	mac.leases.Grant(sid, 2)
	if err := mac.s.PrepareSession(ctx, sid, 2, contract.ResumeFrom{AgentSeq: res.AgentSeq, Transcript: res.Transcript}, false); err != nil {
		t.Fatal(err)
	}
	batches, single := blobs.reads()
	transcript, _ := w.storage.Entry(ns, transcriptLP)
	if len(batches) == 0 || len(batches) > 2 || len(flat(batches)) != backups || len(single) != len(transcript.Chunks) {
		t.Fatalf("PrepareSession made %d batch requests for %d hashes and %d single reads, want at most 2 requests for the %d files",
			len(batches), len(flat(batches)), len(single), backups)
	}
	for i := range backups {
		got, err := os.ReadFile(filepath.Join(mac.cfg, "file-history", sid, fmt.Sprintf("%016x@v1", i)))
		if err != nil || string(got) != fmt.Sprintf("backup %d\n", i) {
			t.Fatalf("backup %d on the machine: %q, %v", i, got, err)
		}
	}
}
