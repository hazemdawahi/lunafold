package sync

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// D-337: a machine's space folder moves when the laptop's paths arrive after its set-up (stream.md §4.1), and the
// same Syncer stops and starts again on the new folder. The space is materialized there from the index, and until it
// is, the Syncer does not claim the old folder's seq (a session granted meanwhile waits for its files). Changes made
// in the new folder are committed, remote changes land there, and nothing more is written in the old folder.
func TestSyncerStartsAgainOnAMovedFolder(t *testing.T) {
	c := newCluster(t)
	m := c.device("Machine", contract.DeviceMachine)
	old := m.root
	m.write("one.md", "one")
	seq := m.flush()
	if got := m.apply(); got != seq {
		t.Fatalf("applied %d before the move, want %d", got, seq)
	}

	ctx := testCtx(t)
	if err := m.s.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if _, err := m.s.Flush(ctx, testNS); !contract.IsCode(err, contract.CodeNotFound) {
		t.Errorf("Flush between Stop and Start: %v, want not_found", err)
	}
	moved := filepath.Join(t.TempDir(), "Moved")
	if err := os.Mkdir(moved, 0o755); err != nil {
		t.Fatal(err)
	}
	// The download of the space's files waits until the test lets it go on.
	held := make(chan struct{})
	release := func() {
		select {
		case <-held:
		default:
			close(held)
		}
	}
	t.Cleanup(release)
	m.st.mu.Lock()
	m.st.onGetBlob = func(string) error {
		<-held
		return nil
	}
	m.st.mu.Unlock()
	space := contract.LocalSpace{SpaceID: testNS, Path: moved, Name: "test"}
	if err := m.s.Start(ctx, []contract.LocalSpace{space}, contract.PathProfile{}); err != nil {
		t.Fatalf("Start after Stop: %v", err)
	}
	m.root = moved
	if err := m.s.Start(ctx, []contract.LocalSpace{space}, contract.PathProfile{}); !contract.IsCode(err, contract.CodeInvalidState) {
		t.Fatalf("Start while running: %v, want invalid_state", err)
	}
	// The new folder is empty while the download is held: the Syncer must not say it reflects seq.
	if got := m.s.AppliedSeq(testNS); got >= seq {
		t.Errorf("before the moved folder was materialized AppliedSeq = %d, want below %d", got, seq)
	}
	short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	if err := m.s.WaitApplied(short, testNS, seq); err == nil {
		t.Errorf("WaitApplied(%d) returned before the moved folder had the space's files", seq)
	}
	cancel()

	release()
	if err := m.s.WaitApplied(ctx, testNS, seq); err != nil {
		t.Fatalf("WaitApplied(%d) after the download went on: %v", seq, err)
	}
	m.mustRead("one.md", "one")
	if got := m.apply(); got < seq {
		t.Fatalf("applied %d after the move, want at least %d", got, seq)
	}
	m.mustRead("one.md", "one")

	m.write("two.md", "two")
	m.flush()
	if got := c.remoteContent("two.md"); got != "two" {
		t.Fatalf("two.md in the router: %q", got)
	}
	c.commitAs("dev_web", "Web", c.fileChange("three.md", "three", nil))
	m.apply()
	m.mustRead("three.md", "three")

	names, err := os.ReadDir(old)
	if err != nil {
		t.Fatal(err)
	}
	var left []string
	for _, n := range names {
		left = append(left, n.Name())
	}
	if !slices.Equal(left, []string{"one.md"}) {
		t.Errorf("the old folder holds %v after the move, want only what was there before it: [one.md]", left)
	}
	if st := m.s.Status(); len(st) != 1 || st[0].Namespace != testNS {
		t.Errorf("Status after the move: %+v", st)
	}
}

// A Stop whose context ends before the spaces have stopped leaves the database open: a Start then refuses, and the
// next Stop finishes the job, after which Start works.
func TestSyncerStopThatTimedOutIsFinishedByTheNextStop(t *testing.T) {
	c := newCluster(t)
	m := c.device("Machine", contract.DeviceMachine)
	held := make(chan struct{})
	m.st.mu.Lock()
	m.st.onCommitCtx = func(ctx context.Context, _ contract.CommitRequest) error {
		<-held
		return ctx.Err()
	}
	m.st.mu.Unlock()
	m.write("slow.md", "slow")
	flushed := make(chan struct{})
	go func() {
		defer close(flushed)
		_, _ = m.s.Flush(context.Background(), testNS)
	}()
	waitFor(t, "the commit to start", func() bool { return len(m.st.requests()) > 0 })

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	err := m.s.Stop(ctx)
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Stop with a commit held: %v, want the deadline", err)
	}
	if err := m.s.Start(testCtx(t), []contract.LocalSpace{m.localSpace()}, contract.PathProfile{}); !contract.IsCode(err, contract.CodeInvalidState) {
		t.Fatalf("Start before the Stop finished: %v, want invalid_state", err)
	}
	close(held)
	<-flushed
	if err := m.s.Stop(testCtx(t)); err != nil {
		t.Fatalf("second Stop: %v", err)
	}
	m.st.mu.Lock()
	m.st.onCommitCtx = nil
	m.st.mu.Unlock()
	if err := m.s.Start(testCtx(t), []contract.LocalSpace{m.localSpace()}, contract.PathProfile{}); err != nil {
		t.Fatalf("Start after the Stop finished: %v", err)
	}
	m.flush()
	if got := c.remoteContent("slow.md"); got != "slow" {
		t.Fatalf("slow.md in the router: %q", got)
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// D-1176: a computer that shuts down leaves a program a second or two (D-429). A Stop waits for the files that are being
// written, and not for the hundreds that came with them in one answer: those come after the next start.
func TestAStopWritesNoFileMore(t *testing.T) {
	const files = 60
	for name, opts := range map[string][]deviceOption{"one by one": nil, "many in one answer": {withBatch()}} {
		t.Run(name, func(t *testing.T) {
			c := newCluster(t)
			m := c.device("Laptop", contract.DeviceLaptop, opts...)
			var made []contract.Change
			for i := range files {
				made = append(made, c.fileChange(fmt.Sprintf("many/%02d.txt", i), fmt.Sprint("file ", i), nil))
			}
			c.commitAs("dev_web", "Web", made...)
			var begun atomic.Int64
			held := make(chan struct{})
			hold := downloadHook(func([]byte) {
				begun.Add(1)
				<-held
			})
			onDownload.Store(&hold)
			goOn := gosync.OnceFunc(func() { close(held) })
			t.Cleanup(func() { goOn(); onDownload.Store(nil) })
			go func() { _, _ = m.s.Apply(context.Background(), testNS) }()
			waitFor(t, "the first files", func() bool { return begun.Load() > 0 })

			e, stopped := m.s.engine(testNS), make(chan error, 1)
			go func() { stopped <- m.s.Stop(testCtx(t)) }()
			waitFor(t, "the stop", func() bool { return e.runCtx.Err() != nil })
			goOn()
			if err := <-stopped; err != nil {
				t.Fatalf("Stop: %v", err)
			}
			if n := begun.Load(); n > contract.UploadConcurrency {
				t.Errorf("%d files were written, want only the %d at most that were being written when the Stop came", n, contract.UploadConcurrency)
			}
			m.start()
			m.apply()
			for i := range files {
				m.mustRead(fmt.Sprintf("many/%02d.txt", i), fmt.Sprint("file ", i))
			}
		})
	}
}
