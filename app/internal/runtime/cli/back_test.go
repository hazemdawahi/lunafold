package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/kept"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/restore"
)

// backDaemon answers GET /v1/back on the control socket of a home, as the daemon does.
type backDaemon struct {
	mu    sync.Mutex
	facts *restore.Facts
	tools string
	// values are the lines of a computer whose work is back.
	values []string
	asked  int
	notes  []restore.Note
	told   []restore.Note
	term   *restore.Terminal
	terms  []restore.Terminal
	now    []restore.Work
	look   []control.LookItem
	yes    []string // ids
	nots   []string
	// changed, when set, is what the first yes meets.
	changed []control.LookItem
}

func (d *backDaemon) say(values ...string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.values = values
}

func (d *backDaemon) set(f restore.Facts) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.facts = &f
}

// askedAgain waits until the daemon was asked once more.
func (d *backDaemon) askedAgain(t *testing.T) {
	t.Helper()
	asked := func() int { d.mu.Lock(); defer d.mu.Unlock(); return d.asked }
	for from, end := asked(), time.Now().Add(20*time.Second); asked() == from; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("nobody asks the daemon")
		}
	}
}

func (r *rig) backDaemon(t *testing.T, f *restore.Facts) *backDaemon {
	t.Helper()
	d := &backDaemon{facts: f}
	l, err := control.Listen(config.PathsIn(filepath.Join(r.home, ".lunafold")).Socket)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/status", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(contract.DaemonStatus{Version: "0.1.0"})
	})
	mux.HandleFunc("GET /v1/back", func(w http.ResponseWriter, _ *http.Request) {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.asked++
		b := control.Back{Tools: d.tools, Facts: d.facts, Values: d.values, Notes: d.notes, Told: d.told, Terminal: d.term, Terminals: d.terms, Now: d.now}
		if d.facts != nil {
			b.Restore = &contract.RestoreReport{State: contract.RestoreComing}
		}
		_ = json.NewEncoder(w).Encode(b)
	})
	mux.HandleFunc("GET /v1/back/look", func(w http.ResponseWriter, _ *http.Request) {
		d.mu.Lock()
		defer d.mu.Unlock()
		_ = json.NewEncoder(w).Encode(control.LookList{Items: d.look})
	})
	mux.HandleFunc("POST /v1/back/look", func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		defer d.mu.Unlock()
		var says control.LookAnswer
		_ = json.NewDecoder(r.Body).Decode(&says)
		if d.changed != nil {
			d.look, d.changed = d.changed, nil
		}
		for i, it := range d.look {
			if it.ID == says.ID {
				if says.Not {
					d.nots = append(d.nots, says.ID)
				} else {
					d.yes = append(d.yes, says.ID)
				}
				d.look = append(d.look[:i:i], d.look[i+1:]...)
				_, _ = io.WriteString(w, `{"ok":true}`)
				return
			}
		}
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(contract.ErrorResponse{Error: contract.NewError(contract.CodeConflict, "it changed").Body()})
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { srv.Close() })
	return d
}

func backFacts(r *rig, here bool) restore.Facts {
	return restore.Facts{Listed: true, Now: time.Now(), Computer: "MacBook Air", Last: &restore.Project{Name: "shop", Here: here, Branches: 4, Changes: 12},
		Session:  &restore.Session{ID: "11111111-2222-4333-8444-555555555555", Title: "Fix the cart total", Active: time.Now(), Here: here, Agent: "claude", Folder: filepath.Join(r.home, "work")},
		Projects: restore.Count{Here: 1, All: 6, Left: 500}, Sessions: restore.Count{Here: 1, All: 18, Left: 900}, Setup: restore.Count{Here: 2, All: 9}, Agents: []string{"Claude"},
		Tools: restore.Count{All: 5}}
}

func workHere(f restore.Facts) restore.Facts {
	f.Projects, f.Sessions, f.Setup = restore.Count{Here: 6, All: 6}, restore.Count{Here: 18, All: 18}, restore.Count{Here: 9, All: 9}
	return f
}

type lockedOut struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedOut) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedOut) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// terminal runs a command as in a terminal of that width.
func (r *rig) terminal(t *testing.T, columns int, environ []string, args ...string) (keys io.Writer, out *lockedOut, stop context.CancelFunc, done chan int) {
	t.Helper()
	in, w, err := os.Pipe() // a file, as a terminal is: a program that is started gets it as it is
	if err != nil {
		t.Fatal(err)
	}
	out = &lockedOut{}
	e, _, _ := r.env("", args...)
	e.Stdin, e.Stdout, e.Stderr, e.Interactive, e.Live, e.columns = in, out, out, true, true, func() int { return columns }
	e.Environ = append(environ, e.Environ...) // the first entry of a name counts
	ctx, stop := context.WithCancel(context.Background())
	done = make(chan int, 1)
	go func() { done <- Run(ctx, e) }()
	t.Cleanup(func() { stop(); w.Close(); in.Close() })
	return w, out, stop, done
}

func see(t *testing.T, out *lockedOut, want string) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if strings.Contains(out.String(), want) {
			return
		}
	}
	t.Fatalf("no %q in:\n%s", want, out)
}

func ended(t *testing.T, done chan int) int {
	t.Helper()
	select {
	case code := <-done:
		return code
	case <-time.After(20 * time.Second):
		t.Fatal("it did not end")
		return 0
	}
}

func TestBackOnce(t *testing.T) {
	r := newRig(t, true)
	d := r.backDaemon(t, nil)
	if code, out, _ := r.run(t, "", "back"); code != 0 || out != "There is nothing to bring back.\n" {
		t.Fatalf("%d %q", code, out)
	}
	if code, out, _ := r.run(t, "", "back", "--json"); code != 0 || strings.TrimSpace(out) != `{"restore":null}` {
		t.Fatalf("%d %q", code, out)
	}
	d.set(backFacts(r, true))
	code, out, _ := r.run(t, "", "back")
	if code != 0 || !strings.Contains(out, "You can go on now.\nshop is here: 4 branches, 12 changes not committed\n") || strings.Contains(out, "Enter") || strings.Contains(out, "\x1b") {
		t.Fatalf("%d %q", code, out)
	}
	if code, out, _ := r.run(t, "", "back", "--json"); code != 0 || strings.TrimSpace(out) != `{"restore":{"state":"coming"}}` {
		t.Fatalf("%d %q", code, out)
	}
	d.mu.Lock()
	d.tools = "npm tools that are not here: x (y)."
	d.mu.Unlock()
	if code, out, _ := r.run(t, "", "status"); code != 0 || !strings.Contains(out, "You can go on now.") || !strings.Contains(out, "npm tools that are not here: x (y).\n") {
		t.Fatalf("status %d %q", code, out)
	}
	for _, args := range [][]string{{"back", "now"}, {"back", "--watch", "--json"}, {"back", "--all"}} {
		if code, _, _ := r.run(t, "", args...); code != exitUsage {
			t.Fatalf("%v: %d", args, code)
		}
	}
	for _, args := range [][]string{{"--help"}, {"help", "--all"}} {
		if _, _, errOut := r.run(t, "", args...); strings.Contains(errOut, "lunafold back") {
			t.Fatalf("%v names a command that join and status call", args)
		}
	}
}

// Without a terminal it writes a line for each news, and ends when the owner's work is here.
func TestBackInAPipe(t *testing.T) {
	r := newRig(t, true)
	d := r.backDaemon(t, nil)
	d.set(backFacts(r, false))
	e, _, _ := r.env("\n", "back", "--watch")
	out := &lockedOut{}
	e.Stdout = out
	done := make(chan int, 1)
	go func() { done <- Run(context.Background(), e) }()
	see(t, out, "Your projects are coming")
	d.set(backFacts(r, true))
	see(t, out, "You can go on now.")
	d.set(workHere(backFacts(r, true)))
	if code := ended(t, done); code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 || !strings.Contains(lines[2], "Your work is here.") || strings.Contains(out.String(), "\x1b") || strings.Contains(out.String(), "Enter") {
		t.Fatalf("%q", lines)
	}
}

// Two terminals at once, of 35 columns: both show it, no line is wider, and Ctrl+C ends one of them alone.
func TestBackInTwoNarrowTerminals(t *testing.T) {
	r := newRig(t, true)
	d := r.backDaemon(t, nil)
	d.set(backFacts(r, false))
	keys, one, _, oneDone := r.terminal(t, 35, []string{"NO_COLOR=1"}, "back", "--watch")
	_, two, stopTwo, twoDone := r.terminal(t, 35, []string{"NO_COLOR=1"}, "back", "--watch")
	see(t, one, "Your projects are coming")
	see(t, two, "Your projects are coming")
	if _, err := io.WriteString(keys, "\n"); err != nil { // too early: nothing opens
		t.Fatal(err)
	}
	stopTwo()
	if code := ended(t, twoDone); code != 0 {
		t.Fatalf("Ctrl+C: exit %d", code)
	}
	see(t, two, "It goes on by itself.")
	f := workHere(backFacts(r, true))
	f.Session, f.Tools = nil, restore.Count{Here: 5, All: 5}
	d.set(f)
	if code := ended(t, oneDone); code != 0 {
		t.Fatalf("exit %d", code)
	}
	see(t, one, "Everything is back")
	for _, l := range strings.Split(strings.NewReplacer("\r", "\n", "\x1b[J", "").Replace(one.String()), "\n") {
		if i := strings.Index(l, "A"); strings.HasPrefix(l, "\x1b[") && i > 0 {
			l = l[i+1:]
		}
		if textWidth(l) > 35 {
			t.Fatalf("%d columns: %q", textWidth(l), l)
		}
	}
}

// state.md §13.7: --undo puts back what the last change from another computer replaced.
func TestBackUndo(t *testing.T) {
	r := newRig(t, true)
	if code, out, errOut := r.run(t, "", "back", "--undo"); code != 0 || out != "Nothing was replaced here.\n" {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	file := filepath.Join(r.home, "settings.json")
	if err := os.WriteFile(file, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := kept.New(filepath.Join(r.home, ".lunafold", "kept"), contract.SystemClock)
	if err := store.Keep(store.Begin("claude", "MacBook-Pro"), "config/settings.json", file, false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("theirs"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := r.run(t, "", "back", "--undo")
	if data, _ := os.ReadFile(file); code != 0 || string(data) != "mine" || !strings.HasPrefix(out, "1 file is back as before the change from MacBook-Pro on ") {
		t.Fatalf("%d %q %q, file %q", code, out, errOut, data)
	}
}

func TestBackWithoutADaemon(t *testing.T) {
	r := newRig(t, true)
	if code, _, errOut := r.run(t, "", "back", "--watch"); code != exitError || !strings.Contains(errOut, "lunafold daemon start") {
		t.Fatalf("%d %q", code, errOut)
	}
}

// The end of a join starts the daemon and this screen in one moment.
func TestBackWaitsForADaemonThatStarts(t *testing.T) {
	r := newRig(t, true)
	_, out, _, done := r.terminal(t, 80, nil, "back", "--watch")
	time.Sleep(300 * time.Millisecond)
	d := r.backDaemon(t, nil)
	d.set(backFacts(r, false))
	see(t, out, "Your projects are coming")
	f := workHere(backFacts(r, true))
	f.Session = nil
	d.set(f)
	if code := ended(t, done); code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
}

// program puts a stand-in for an agent into a folder of its own.
func program(t *testing.T, name, script string) (path string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// Enter goes on with the last session in its folder, by the agent's own program. What is missing is one line with the
// maker's own command, and the next Enter looks again.
func TestEnterGoesOnWithTheLastSession(t *testing.T) {
	if contract.HostOS() == contract.OSWindows {
		t.Skip("the stand-ins are shell scripts")
	}
	r := newRig(t, true)
	t.Setenv("HOME", r.home)
	t.Chdir(r.home) // the program goes to the session's folder, and the next test needs its own
	d := r.backDaemon(t, nil)
	f := workHere(backFacts(r, true))
	f.Session.Agent = "codex"
	d.set(f)
	dir := t.TempDir()
	keys, out, _, done := r.terminal(t, 80, []string{"PATH=" + dir + ":/usr/bin:/bin"}, "back", "--watch")
	enter := func() {
		t.Helper()
		if _, err := io.WriteString(keys, "\n"); err != nil {
			t.Fatal(err)
		}
	}
	see(t, out, "Enter opens your last session.")
	enter()
	see(t, out, "Codex is not on this computer. Install it, then press Enter: ")
	script := func(signedIn string) {
		text := "#!/bin/sh\ncase \"$*\" in --version) echo codex-cli 0.179.0 ;; 'login status') exit " + signedIn + " ;; *) echo \"started $* in $(pwd -P)\"; exit 7 ;; esac\n"
		if err := os.WriteFile(filepath.Join(dir, "codex"), []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	script("1")
	enter()
	see(t, out, "Codex is not signed in here. Sign in, then press Enter: codex login")
	script("0")
	enter()
	if code := ended(t, done); code != 7 {
		t.Fatalf("exit %d: %s", code, out)
	}
	work, _ := filepath.EvalSymlinks(filepath.Join(r.home, "work"))
	see(t, out, "started resume "+f.Session.ID+" in "+work)
}

// Without sessions of our own (config.md §3), as at the end of a join, it names no key, opens no agent and asks none for its
// sign-in: it ends when the owner's work is here.
func TestBackInATerminalWithoutSessions(t *testing.T) {
	for _, c := range []struct{ name, agent, claude string }{
		{"no agent on this computer", "claude", ""},
		{"an agent that is signed out", "claude", `case "$1" in --version) echo "2.1.300 (Claude Code)" ;; *) exit 1 ;; esac`},
		{"a session of another agent", "opencode", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.claude != "" && contract.HostOS() == contract.OSWindows {
				t.Skip("the stand-in is a shell script")
			}
			r := newRig(t, true)
			t.Setenv("HOME", r.home)
			called, path := filepath.Join(r.home, "called"), t.TempDir()
			if c.claude != "" {
				path = program(t, "claude", "echo \"$*\" >> '"+called+"'\n"+c.claude)
			}
			facts := func(here bool) restore.Facts {
				f := backFacts(r, here)
				f.Session.Agent = c.agent
				return f
			}
			d := r.backDaemon(t, nil)
			watch := func() (keys io.Writer, out *lockedOut, stop context.CancelFunc, done chan int) {
				d.set(facts(false))
				keys, out, stop, done = r.terminal(t, 80, []string{"LUNAFOLD_SESSIONS=", "NO_COLOR=1", "PATH=" + path}, "back", "--watch")
				see(t, out, "Your projects are coming.")
				return keys, out, stop, done
			}

			keys, out, _, done := watch()
			d.set(facts(true))
			see(t, out, "You can go on now.\nshop is here: 4 branches, 12 changes not committed\nYour last session: Fix the cart total")
			if _, err := io.WriteString(keys, "\n"); err != nil {
				t.Fatal(err)
			}
			d.askedAgain(t)
			d.set(workHere(facts(true)))
			if code := ended(t, done); code != 0 {
				t.Fatalf("exit %d: %s", code, out)
			}
			if s := out.String(); !strings.Contains(s, "Your work is here.") || strings.Contains(s, "Enter") || strings.Contains(s, "opens") {
				t.Errorf("%q", s)
			}
			if b, err := os.ReadFile(called); err == nil {
				t.Errorf("the agent was called: %q", b)
			}

			_, out, stop, done := watch()
			stop()
			if code := ended(t, done); code != 0 || !strings.HasSuffix(out.String(), "\nIt goes on by itself. See it again: lunafold back --watch\n") {
				t.Errorf("Ctrl+C: exit %d, %q", code, out)
			}
		})
	}
}

// Claude goes on as `lunafold claude --resume` does.
func TestAgentForClaude(t *testing.T) {
	if contract.HostOS() == contract.OSWindows {
		t.Skip("the stand-ins are shell scripts")
	}
	r := newRig(t, true)
	t.Setenv("HOME", r.home)
	s := *backFacts(r, true).Session
	try := func(path string, s restore.Session) ([]string, string) {
		e, _, _ := r.env("")
		e.Environ = []string{"PATH=" + path + ":/usr/bin:/bin", "HOME=" + r.home, "LUNAFOLD_TEST_HOOKS=1", "LUNAFOLD_SESSIONS=on"}
		return e.agentFor(context.Background(), s)
	}
	dir := program(t, "claude", `case "$1" in --version) echo "2.1.300 (Claude Code)" ;; auth) echo "{}"; exit 0 ;; esac`)
	if argv, why := try(dir, s); why != "" || len(argv) != 1 || argv[0] != filepath.Join(dir, "claude") {
		t.Fatalf("%v %q", argv, why)
	}
	out := program(t, "claude", `case "$1" in --version) echo "2.1.300 (Claude Code)" ;; auth) echo "{}"; exit 1 ;; esac`)
	if _, why := try(out, s); !strings.HasSuffix(why, ": claude auth login") {
		t.Fatalf("signed out: %q", why)
	}
	gone := s
	gone.Folder = filepath.Join(r.home, "work", "gone")
	if _, why := try(dir, gone); !strings.HasPrefix(why, "Its folder is not here: ") {
		t.Fatalf("no folder: %q", why)
	}
	other := s
	other.Agent = "opencode"
	if _, why := try(dir, other); why != "This session opens on your phone and in the browser." {
		t.Fatalf("another agent: %q", why)
	}
}
