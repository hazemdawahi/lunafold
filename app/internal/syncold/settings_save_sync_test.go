package sync

import (
	"context"
	"fmt"
	"os"
	"slices"
	gosync "sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const (
	keyedSettings = `{"env":{"ANTHROPIC_API_KEY":"sk-ant-api03-fakefakefakefakefakefakefake"},"model":"x"}`
	plainSettings = `{"env":{"DEBUG":"1"},"model":"x"}`
)

// startSave begins a save in place, as os.WriteFile, a shell redirection and most editors do it: rel
// is there and empty until the program writes its content (write), in one part or several.
func (d *device) startSave(rel string) (write func(part string)) {
	d.t.Helper()
	d.mkdir(parentOf(rel))
	f, err := createShared(d.abs(rel))
	if err != nil {
		d.t.Fatal(err)
	}
	d.t.Cleanup(func() { f.Close() })
	return func(part string) {
		d.t.Helper()
		if _, err := f.WriteString(part); err != nil {
			d.t.Fatal(err)
		}
	}
}

// A scan that comes while a program saves a Claude settings file sees it empty or cut off. Nobody can
// tell then what it holds, so no such version leaves the device: the file waits until it is whole and
// is judged then (state.md §10.3).
func TestSettingsFileCaughtInASave(t *testing.T) {
	for _, rel := range []string{".claude/settings.json", "pkg/.claude/settings.local.json", ".claude/\U0000017fettings.json"} {
		for _, n := range []int{0, 60, len(keyedSettings) - 1} {
			t.Run(fmt.Sprintf("%s after %d bytes", rel, n), func(t *testing.T) {
				c := newCluster(t)
				a := c.device("Alpha", contract.DeviceLaptop)
				a.setFoldFS(true)
				a.settle()
				stays := func(content string, warnings int) {
					t.Helper()
					a.flush()
					c.noEntry(rel)
					neverUploaded(c, content)
					if w := a.warnings(contract.WarnSettingsContainsSecret); len(w) != warnings {
						t.Fatalf("warnings %+v, want %d", w, warnings)
					}
				}
				write := a.startSave(rel)
				write(keyedSettings[:n])
				stays(keyedSettings[:n], 0)
				write(keyedSettings[n:])
				stays(keyedSettings, 1)
				write = a.startSave(rel) // the save that takes the key out
				stays("", 0)
				write(plainSettings)
				a.flush()
				if got := c.remoteContent(rel); got != plainSettings {
					t.Fatalf("remote content %q", got)
				}
			})
		}
	}
}

// A shared settings file keeps its last whole version on the hub and on the other devices while a
// program saves it, and after the save when the new version has a key.
func TestSharedSettingsKeepTheirLastWholeVersion(t *testing.T) {
	const rel, shared = ".claude/settings.json", `{"permissions":{"deny":["Bash(curl:*)"]}}`
	c, a, b := syncedPair(t, map[string]string{rel: shared})
	write := a.startSave(rel)
	a.flush()
	write(keyedSettings)
	a.flush()
	b.apply()
	b.mustRead(rel, shared)
	if got := c.remoteContent(rel); got != shared {
		t.Fatalf("remote content %q", got)
	}
}

// The scan hashes a settings file, the check reads it again, and the upload sends the bytes that were
// hashed. A file saved in between must not pass by one version and leave as the other. A new version
// without a key is looked at again by itself; one that does not parse waits for its next change, so
// that a typo is not scanned over and over.
func TestSettingsCheckedAreTheBytesUploaded(t *testing.T) {
	const rel = ".claude/settings.json"
	for saved, again := range map[string]bool{plainSettings: true, "": false} {
		c := newCluster(t)
		a := c.device("Alpha", contract.DeviceLaptop)
		a.write(rel, keyedSettings)
		e := a.s.engine(testNS)
		if err := e.call(testCtx(t), func(ctx context.Context) error {
			out, err := e.scan(ctx, true, nil)
			if err != nil {
				return err
			}
			changes := e.diff(out)
			if err := os.WriteFile(a.abs(rel), []byte(saved), 0o644); err != nil {
				return err
			}
			ready, _ := e.filter(changes, stepFlush)
			if slices.ContainsFunc(ready, func(c change) bool { return c.path == rel }) {
				t.Errorf("the check read %q and let the version with the key go out", saved)
			}
			e.mu.Lock()
			defer e.mu.Unlock()
			if e.dirty[rel] != again {
				t.Errorf("the check read %q: looked at again = %v, want %v", saved, e.dirty[rel], again)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
}

// A conflict copy leaves the name that keeps a settings file local. One caught in a save stays where
// it is, so the rest of the save does not land in the copy; once the file is whole and has no key,
// both versions are kept as for any other file.
func TestSettingsFileCaughtInASaveMakesNoConflictCopy(t *testing.T) {
	const rel, remote = ".claude/settings.local.json", `{"model":"y"}`
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	b := c.device("Beta", contract.DeviceLaptop)
	b.write(rel, remote)
	b.flush()
	write := a.startSave(rel)
	a.apply()
	write(keyedSettings)
	a.flush()
	neverUploaded(c, keyedSettings)
	a.mustRead(rel, keyedSettings)
	a.write(rel, plainSettings)
	a.flush()
	a.mustRead(rel, remote)
	if _, content := c.conflictCopy(rel, "Alpha"); content != plainSettings {
		t.Fatalf("copy %q", content)
	}
}

// A settings file with a typo stays here, and the owner is told why once nobody is saving it. It is no upload that waits.
func TestSettingsFileThatDoesNotParseIsNamed(t *testing.T) {
	const rel = ".claude/settings.json"
	r := newRetryRig(t, contract.DeviceLaptop)
	r.d.write(rel, `{"model":"x",}`)
	r.d.flush()
	if w := r.d.warnings(contract.WarnInvalidName); len(w) != 0 {
		t.Fatalf("named while a program may be saving it: %+v", w)
	}
	r.advance(time.Minute, time.Minute)
	r.d.flush()
	r.c.noEntry(rel)
	w, st := r.d.warnings(contract.WarnInvalidName), r.d.report()
	if len(w) != 1 || w[0].Message != rel+" is not valid JSON and is not synced" || w[0].Details["path"] != rel ||
		w[0].Details["rule"] != "invalid_json" || st.State != contract.SyncIdle || st.PendingUploads != 0 {
		t.Fatalf("warnings %+v, state %q, %d uploads wait", w, st.State, st.PendingUploads)
	}
	r.d.write(rel, plainSettings)
	r.d.flush()
	if got, w := r.c.remoteContent(rel), r.d.warnings(contract.WarnInvalidName); got != plainSettings || len(w) != 0 {
		t.Fatalf("mended: remote %q, warnings %+v", got, w)
	}
}

// Another computer's version arrives while a program saves the same content again. It comes once the watcher reports
// the end of the save, not with the next full scan.
func TestOtherVersionThatCameDuringASave(t *testing.T) {
	const rel, other = ".claude/settings.json", `{"model":"y"}`
	r := newRetryRig(t, contract.DeviceLaptop)
	b := r.c.device("Beta", contract.DeviceLaptop)
	r.d.write(rel, plainSettings)
	r.d.flush()
	b.apply()
	b.write(rel, other)
	b.flush()
	write := r.d.startSave(rel)
	r.d.apply()
	write(plainSettings)
	r.d.mustRead(rel, plainSettings)
	r.e.notify([]string{rel}, false)
	r.until("the other version", 50*time.Millisecond, time.Minute, func() bool { got, _ := r.d.read(rel); return got == other })
	if names := r.d.names(".claude"); len(names) != 1 {
		t.Fatalf("names %q", names)
	}
}

// A machine's change of a protected file waits for the review, also when it reaches the hub right before the laptop's
// own commit. The laptop's file stays at its path, and a reject commits it.
func TestHeldChangeThatWinsTheRace(t *testing.T) {
	const rel, mine, server = ".mcp.json", `{"mcpServers":{"mine":{"command":"m"}}}`, `{"mcpServers":{"server":{"command":"s"}}}`
	c := newCluster(t)
	l := c.device("Laptop", contract.DeviceLaptop)
	c.device("Mach", contract.DeviceMachine)
	l.write(rel, `{"mcpServers":{}}`)
	l.flush()
	var once gosync.Once
	l.st.onCommit = func(contract.CommitRequest) error {
		once.Do(func() {
			c.commitAs("dev_mach", "Mach", c.fileChange(rel, server, contract.BaseVersion(c.mustEntry(rel).Version)))
		})
		return nil
	}
	l.write(rel, mine)
	l.flush()
	l.apply()
	l.mustRead(rel, mine)
	if held, names := reviewPaths(l), l.names(""); len(held) != 1 || len(names) != 1 {
		t.Fatalf("reviews %q, names %q", held, names)
	}
	if err := l.s.RejectReview(testCtx(t), testNS, rel); err != nil {
		t.Fatal(err)
	}
	if got := c.remoteContent(rel); got != mine {
		t.Fatalf("the reject left %q on the hub", got)
	}
}

// The laptop was away for longer than the hub keeps its feed, and a machine deleted a protected file meanwhile. The
// index does not say who deleted it: it waits for the review like any delete by a machine.
func TestDeleteOfAProtectedFileWaitsAfterTheFeedRanOut(t *testing.T) {
	const rel = ".claude/settings.json"
	c := newCluster(t)
	l := c.device("Laptop", contract.DeviceLaptop)
	c.device("Mach", contract.DeviceMachine)
	l.write(rel, plainSettings)
	l.write("x.txt", "x")
	l.flush()
	for _, p := range []string{rel, "x.txt"} {
		c.commitAs("dev_mach", "Mach", contract.Delete(p, contract.BaseVersion(c.mustEntry(p).Version), false))
	}
	l.st.FailNext("Changes", contract.NewError(contract.CodeFeedExpired, "the feed is older than the retained log").
		WithDetails(map[string]any{"oldestSeq": int64(1)}))
	l.apply()
	l.mustRead(rel, plainSettings)
	if held := reviewPaths(l); len(held) != 1 || l.exists("x.txt") {
		t.Fatalf("reviews %q, x.txt here %v", held, l.exists("x.txt"))
	}
}

// A reject commits the laptop's version of a held path (state.md §10.4). It is hashed after the check
// that found it free to go: a key saved in between stays on the laptop.
func TestRejectLeavesAKeySavedMeanwhile(t *testing.T) {
	const rel = ".claude/settings.json"
	c := newCluster(t)
	l := c.device("Laptop", contract.DeviceLaptop)
	l.write(rel, keyedSettings)
	e := l.s.engine(testNS)
	err := e.call(testCtx(t), func(context.Context) error {
		st, err := e.lstatPath(rel)
		if err != nil {
			return err
		}
		_, err = e.localVersion(rel, st, false)
		return err
	})
	if !contract.IsCode(err, contract.CodeConflict) {
		t.Fatalf("the version a reject commits: %v, want conflict", err)
	}
}
