package logsafe

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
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

// status is a named string, as contract.LeaseStatus is.
type status string

// A rule about the value, not about the key: whatever can hold a path is gone at info and above, also in
// a line that somebody adds later (D-563). What says why something failed stays.
func TestHandlerDropsWhatCanNameAPath(t *testing.T) {
	nested := &os.PathError{Op: "walk", Path: "a", Err: &os.PathError{Op: "open", Path: "secret-project/a", Err: os.ErrPermission}}
	line := []any{
		"kept", []string{"secret-project"}, "paths", []string{"secret-project"}, "one", [1]string{"secret-project"}, "count", map[string]int{"secret-project": 1},
		"at", struct{ Name string }{"secret-project"}, "ref", &struct{ Name string }{"secret-project"},
		"reason", "the folder /Users/sam/secret-project is on a network disk", "windows", `C:\secret-project`, "named", status("secret-project/x"),
		"wrapped", fmt.Errorf("reading %w", nested), "scoped", "@secret-project/a/b", slog.Group("g", "kept", []string{"secret-project"}, "n", 1),
		"plain", errors.New("the folder /Users/sam/secret-project is gone"), "below", errors.New("reading secret-project/net/http"),
		"asked", &url.Error{Op: "Get", URL: `https://router.example/secret-project "a b"`, Err: errors.New("bad gateway")},
		"status", status("suspended"), "package", "@agentclientprotocol/claude-agent-acp", "version", "2.1.290", "n", 3,
		"wait", 2 * time.Second, "ok", true, "start", &os.PathError{Op: "fork/exec", Path: "secret-project/npm", Err: os.ErrPermission}, "none", nil,
	}
	for name, wrap := range map[string]func(slog.Handler) slog.Handler{"Handler": Handler, "Whole": Whole} {
		var out bytes.Buffer
		log := slog.New(wrap(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelDebug})))
		for _, level := range []slog.Level{slog.LevelInfo, slog.LevelWarn, slog.LevelError} {
			out.Reset()
			log.Log(t.Context(), level, "line", line...)
			got := out.String()
			if strings.Contains(got, "secret-project") {
				t.Errorf("%s at %s names a path: %s", name, level, got)
			}
			for _, want := range []string{" status=suspended ", " package=@agentclientprotocol/claude-agent-acp ", " version=2.1.290 ", " n=3 ", " wait=2s ",
				" ok=true ", ` start="fork/exec: permission denied" `, " none=<nil>", " g.n=1 ", " plain=internal ", " below=internal "} {
				if !strings.Contains(got, want) {
					t.Errorf("%s at %s lost%s: %s", name, level, want, got)
				}
			}
		}

		out.Reset()
		log.Debug("line", line...)
		for _, want := range []string{"kept=[secret-project]", "/Users/sam/secret-project", `windows=C:\secret-project`, "named=secret-project/x"} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("%s: a debug line lost %s: %s", name, want, out.String())
			}
		}

		// A value set once for every line follows the rule on each of them.
		out.Reset()
		log.With("where", "secret-project/a", "names", []string{"secret-project"}, "component", "sync").Debug("line")
		if got := out.String(); strings.Contains(got, "secret-project") || !strings.Contains(got, "component=sync") {
			t.Errorf("%s: With let a path through, or lost its component: %s", name, got)
		}
	}
}

// The whole log still says why a server does not reach its router: without the address of the request, which has a
// slash as a path has. The parts that work with files keep an error's code, because their errors also name a file
// without its folder.
func TestWholeSaysWhy(t *testing.T) {
	asked := func(err error) error {
		return &url.Error{Op: "Post", URL: "https://router.example/v1/machines/enroll", Err: err}
	}
	lookup := &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: "router.example", IsNotFound: true}}
	refused := &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
	for _, tc := range []struct {
		value              any
		inWhole, inHandler string // "": the value is gone
	}{
		{asked(lookup), "Post: dial tcp: lookup router.example: no such host", "internal"},
		{asked(lookup).Error(), "Post: dial tcp: lookup router.example: no such host", "Post: dial tcp: lookup router.example: no such host"},
		{asked(refused), "connect: connection refused", "connect: connection refused"},
		{asked(errors.New("net/http: TLS handshake timeout")), "Post: net/http: TLS handshake timeout", "internal"},
		{"dial tcp 192.0.2.1:443: i/o timeout", "dial tcp 192.0.2.1:443: i/o timeout", "dial tcp 192.0.2.1:443: i/o timeout"},
		{&os.PathError{Op: "read", Path: "/work/notes.md", Err: errors.New("input/output error")}, "read: input/output error", "read: input/output error"},
		{errors.New("notes.md is not a regular file"), "notes.md is not a regular file", "internal"},
		{contract.NewError(contract.CodeUnavailable, "the router said no"), "unavailable", "unavailable"},
		{contract.NewError(contract.CodeInternal, "the router said no"), "internal", "internal"},
		{"dial unix /work/daemon.sock: connect: no such file", "", ""},
	} {
		for name, want := range map[string]string{"Whole": tc.inWhole, "Handler": tc.inHandler} {
			var out bytes.Buffer
			h := slog.Handler(slog.NewJSONHandler(&out, nil))
			if name == "Whole" {
				h = Whole(h)
			} else {
				h = Handler(h)
			}
			slog.New(h).Warn("line", "error", tc.value)
			var got struct{ Error string }
			if err := json.Unmarshal(out.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got.Error != want {
				t.Errorf("%s says %q of %v, want %q", name, got.Error, tc.value, want)
			}
		}
	}
}
