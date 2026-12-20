package logsafe

import (
	"bytes"
	"log/slog"
	"os"
	"strings"
	"testing"
)

// The file sync and the agent state sync log paths; through Handler their lines at info and above
// carry none (machine.md §1.8, SEC-24), and the full line stays at debug.
func TestHandlerKeepsPathsOutAboveDebug(t *testing.T) {
	var out bytes.Buffer
	log := slog.New(Handler(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelDebug}))).
		With("component", "sync").With("namespace", "spc_1")
	perr := &os.PathError{Op: "create", Path: "secret-project/notes.md", Err: os.ErrPermission}
	log.Warn("applying a remote change", "path", "secret-project/notes.md", "err", perr, "retryIn", "2s")
	log.Warn("space root replaced; materializing it again", "root", "/Users/sam/secret-project")
	log.Warn("lease lost: scanning the session folder", "cwd", "secret-project/src", "err", perr)
	log.Info("a volume mounted in the space folds names", "mount", "secret-project/disk", "wide", true)
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("%d lines: %q", len(lines), out.String())
	}
	for _, l := range lines {
		if strings.Contains(l, "secret-project") {
			t.Fatalf("a line at info or above names a path: %s", l)
		}
		if !strings.Contains(l, "component=sync") || !strings.Contains(l, "namespace=spc_1") {
			t.Fatalf("a line lost its component or namespace: %s", l)
		}
	}
	if !strings.Contains(lines[0], `err="create: permission denied"`) || !strings.Contains(lines[0], "retryIn=2s") {
		t.Fatalf("the error's cause or another attribute is gone: %s", lines[0])
	}
	if !strings.Contains(lines[3], "wide=true") {
		t.Fatalf("an attribute without a path is gone: %s", lines[3])
	}

	out.Reset()
	log.Debug("applying a remote change", "path", "secret-project/notes.md", "err", perr)
	if l := out.String(); !strings.Contains(l, "path=secret-project/notes.md") || !strings.Contains(l, "create secret-project/notes.md") {
		t.Fatalf("a debug line lost its path: %s", l)
	}

	// With and WithGroup keep the rule.
	out.Reset()
	log.With("path", "secret-project/with.txt").WithGroup("g").Error("saving sync state", "err", perr, "root", "/Users/sam/secret-project")
	if l := out.String(); strings.Contains(l, "secret-project") || !strings.Contains(l, "permission denied") {
		t.Fatalf("With or WithGroup let a path through: %s", l)
	}
}
