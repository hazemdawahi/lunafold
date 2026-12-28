package sync

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// unsent is Syncer.Unsent as text, sorted: "path size", with "moving", "held" and "database" behind it, and "not whole" at the end.
func (d *device) unsent() string {
	files, whole := d.s.Unsent(testNS)
	var out []string
	for _, f := range files {
		line := fmt.Sprintf("%s %d", f.Path, f.Bytes)
		if f.Moving {
			line += " moving"
		}
		if f.Held {
			line += " held"
		}
		if f.Database {
			line += " database"
		}
		out = append(out, line)
	}
	slices.Sort(out)
	if !whole {
		out = append(out, "not whole")
	}
	return strings.Join(out, ", ")
}

func (d *device) wantUnsent(want string) {
	d.t.Helper()
	if got := d.unsent(); got != want {
		d.t.Errorf("unsent: %q\nwant %q", got, want)
	}
}

// Unsent holds each file that is not with the router, also one that no change is made of, and nothing else.
func TestUnsentNamesWhatStaysHere(t *testing.T) {
	c := newCluster(t)
	a := c.device("Box", contract.DeviceMachine)
	a.write("old.txt", "1")
	a.write("notes.md", "12345")
	a.flush()
	a.wantUnsent("")

	// The router is away: what changed is left, a delete is not.
	a.remove("old.txt")
	a.write("notes.md", "123456")
	a.write("data/new.bin", "123")
	a.st.mu.Lock()
	a.st.onCommit = func(contract.CommitRequest) error { return contract.NewError(contract.CodeUnavailable, "away") }
	a.st.mu.Unlock()
	if _, err := a.s.Flush(testCtx(t), testNS); err == nil {
		t.Fatal("a flush without the router")
	}
	a.wantUnsent("data/new.bin 3, notes.md 6")

	// It refuses one of them for good.
	a.st.mu.Lock()
	a.st.onCommit = func(r contract.CommitRequest) error {
		for _, ch := range r.Changes {
			if ch.Path == "data/new.bin" {
				return contract.NewError(contract.CodeProtectedPath, "no").WithDetails(map[string]any{"path": ch.Path})
			}
		}
		return nil
	}
	a.st.mu.Unlock()
	a.flush()
	a.wantUnsent("data/new.bin 3 held")
	a.flush()
	a.wantUnsent("data/new.bin 3 held")
	a.remove("data/new.bin")
	a.flush()
	a.wantUnsent("")
}

func TestUnsentNamesWhatNeverGoesUp(t *testing.T) {
	onlyOnAServer(t)
	c := newCluster(t)
	a := c.device("Box", contract.DeviceMachine)
	a.write("notes.md", "1")
	a.write(".lunafoldignore", "*.log\n")
	a.write(`one\two.txt`, "12")
	a.write(`one\two.log`, "12") // the owner left it out
	a.write(`sub/three\four/five.txt`, "12")
	settings := `{"env":{"MY_API_KEY":"sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789"}}`
	a.write(".claude/settings.json", settings)
	a.write("big.bin", "")
	if err := os.Truncate(a.abs("big.bin"), contract.MaxFileBytes+1); err != nil {
		t.Fatal(err)
	}
	// git works in this repository. That ends by itself.
	a.write("repo/.git/HEAD", "ref: refs/heads/main\n")
	a.write("repo/.git/index.lock", "")
	want := fmt.Sprintf(`.claude/settings.json %d held, big.bin %d held, one\two.txt 2 held, repo/.git/HEAD 21, sub/three\four/ 0 held`,
		len(settings), contract.MaxFileBytes+1)
	if os.Geteuid() != 0 { // root may read everything
		a.write("secret.txt", "123")
		if err := os.Chmod(a.abs("secret.txt"), 0); err != nil {
			t.Fatal(err)
		}
		want = strings.Replace(want, "sub/", "secret.txt 3 held, sub/", 1)
	}
	a.flush()
	a.wantUnsent(want)

	for _, p := range []string{"big.bin", `one\two.txt`, `sub/three\four`, ".claude/settings.json", "repo/.git/index.lock", "secret.txt"} {
		a.remove(p)
	}
	a.flush()
	a.wantUnsent("")
}

// A file that changes under the upload stays on the list until a whole version of it went up: a small one goes up as it is
// now, a larger one waits for the next round (state.md §4.1).
func TestUnsentKeepsAFileThatMoves(t *testing.T) {
	c := newCluster(t)
	a := c.device("Box", contract.DeviceMachine, onlyFlushes)
	big := strings.Repeat("x", contract.BlobBatchItemMaxBytes+1)
	a.write("notes.md", "1")
	a.write("run.log", "line 0\n")
	a.write("model.bin", big)
	n := 0
	a.onMissingCheck(func() {
		n++
		a.write("run.log", strings.Repeat("line\n", n))
		a.write("model.bin", big+strings.Repeat("x", n))
	})
	a.flush()
	a.wantUnsent(fmt.Sprintf("model.bin %d moving", len(big)+n))
	if got := c.remoteContent("run.log"); got != strings.Repeat("line\n", n) {
		t.Errorf("run.log went up as %q", got)
	}
	a.st.mu.Lock()
	a.st.onMissing = nil
	a.st.mu.Unlock()
	a.flush()
	a.wantUnsent("")

	// What a scan finds about files that it could not read.
	e := a.s.engine(testNS)
	out := newScanOut(true)
	item := func(p string, err error) {
		out.items[p] = &localItem{path: p, st: localStat{Kind: kindFile, Size: 7}, unstable: err != nil, unread: err}
	}
	item("moved.bin", errFileChanged)
	item("gone.tmp", &os.PathError{Op: "open", Err: syscall.ENOENT})
	item("disk.bin", &os.PathError{Op: "read", Err: syscall.EIO})
	item("torn/x", nil)
	out.torn = []string{"torn"}
	e.noteUnsent(out, nil)
	if got := a.unsent(); got != "disk.bin 7 moving, moved.bin 7 moving, torn/x 7 moving" {
		t.Errorf("unsent: %q", got)
	}
}

// While much goes up the list gets shorter with every commit. A Flush that did not get as far as to look says so.
func TestUnsentDuringAndWithoutAFlush(t *testing.T) {
	c := newCluster(t)
	a := c.device("Box", contract.DeviceMachine)
	for i := range contract.CommitMaxChanges + 1 {
		a.write(fmt.Sprintf("f%05d", i), "x")
	}
	var left []int
	a.st.mu.Lock()
	a.st.onCommit = func(contract.CommitRequest) error {
		files, _ := a.s.Unsent(testNS)
		left = append(left, len(files))
		return nil
	}
	a.st.mu.Unlock()
	a.flush()
	a.wantUnsent("")
	if want := []int{contract.CommitMaxChanges + 1, 1}; !slices.Equal(left, want) {
		t.Errorf("left at each commit: %v, want %v", left, want)
	}
	a.s.Pause(testNS, "user", time.Time{})
	a.write("new", "1")
	if _, err := a.s.Flush(testCtx(t), testNS); err == nil {
		t.Fatal("a flush of a paused folder")
	}
	a.wantUnsent("not whole")
	if files, whole := a.s.Unsent("spc_other"); files != nil || whole {
		t.Errorf("a folder that is not here: %v %v", files, whole)
	}
}
