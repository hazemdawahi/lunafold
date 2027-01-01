package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/manager"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/adaptertest"
)

const pasted = "AIza-FAKE-key-of-the-owner-0123456789"

func geminiKey() contract.KeychainAccount {
	return contract.AgentKeyAccount("gemini", "GEMINI_API_KEY")
}

// A key is pasted, kept for its agent alone, and shown nowhere. One of another maker is not taken.
func TestAgentKeyOnAComputer(t *testing.T) {
	r := newRig(t, false)
	ctx := context.Background()
	code, out, errOut := r.run(t, pasted+"\n", "agent", "key", "gemini")
	if code != 0 || strings.Contains(out+errOut, "FAKE") || !strings.Contains(out, "uses this key on this computer") {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	if v, err := r.secrets.Get(ctx, geminiKey()); err != nil || v != pasted {
		t.Fatalf("kept %v %v", v == pasted, err)
	}
	paths := manager.OnComputer(filepath.Join(r.home, ".lunafold"), filepath.Join(r.home, ".lunafold", "state"))
	if b, err := os.ReadFile(manager.MarkPath(paths.State, "gemini", "")); err != nil || strings.Contains(string(b), "FAKE") || !strings.Contains(string(b), manager.MarkDone) {
		t.Fatalf("the daemon does not hear of it: %q %v", b, err)
	}
	for _, bad := range []string{"sk-FAKE-of-another-maker", "two words FAKE", ""} {
		code, out, errOut := r.run(t, bad+"\n", "agent", "key", "gemini")
		if code != exitError || strings.Contains(out+errOut, "FAKE") {
			t.Fatalf("%q: %d %q %q", bad, code, out, errOut)
		}
	}
	if v, _ := r.secrets.Get(ctx, geminiKey()); v != pasted {
		t.Fatal("a bad key took the place of the good one")
	}
	// OpenCode takes keys of two makers: the person says which.
	if code, out, errOut := r.run(t, "", "agent", "key", "opencode"); code != exitError || !strings.Contains(errOut, "--with=ANTHROPIC_API_KEY") || !strings.Contains(out, "OPENAI_API_KEY") {
		t.Fatalf("no way named: %d %q %q", code, out, errOut)
	}
	if code, _, errOut := r.run(t, "sk-FAKE-openai-key-0123456789\n", "agent", "key", "opencode", "--with=OPENAI_API_KEY"); code != 0 {
		t.Fatalf("opencode: %d %q", code, errOut)
	}
	if code, out, _ := r.run(t, "", "agent", "logout", "gemini"); code != 0 || !strings.Contains(out, "no longer has your key") {
		t.Fatalf("logout: %d %q", code, out)
	}
	if _, err := r.secrets.Get(ctx, geminiKey()); err == nil {
		t.Fatal("the key is still here")
	}
	if v, err := r.secrets.Get(ctx, contract.AgentKeyAccount("opencode", "OPENAI_API_KEY")); err != nil || v == "" {
		t.Fatal("another agent's key went with it")
	}
	if code, _, errOut := r.run(t, "", "agent", "logout", "gemini"); code != exitError || !strings.Contains(errOut, "holds no key") {
		t.Fatalf("logout twice: %d %q", code, errOut)
	}
}

// On a server the key lies in a file that root alone reads.
func TestAgentKeyInTheContainer(t *testing.T) {
	r := newRig(t, false)
	r.stdin = pasted + "\n"
	code, out, errOut := r.inContainer(t, nil, "agent", "key", "gemini", "--as", "box")
	if code != 0 || strings.Contains(out+errOut, "FAKE") || !strings.Contains(out, "uses this key on box") {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	var files []string
	_ = filepath.WalkDir(filepath.Join(r.home, "data"), func(p string, d os.DirEntry, _ error) error {
		if b, err := os.ReadFile(p); err == nil && strings.Contains(string(b), pasted) {
			files = append(files, p)
		}
		return nil
	})
	if len(files) != 1 || filepath.Dir(files[0]) != filepath.Join(r.home, "data", "keys") {
		t.Fatalf("the key is in %q", files)
	}
	file, _ := os.Stat(files[0])
	dir, _ := os.Stat(filepath.Dir(files[0]))
	if contract.HostOS() != contract.OSWindows && (file.Mode().Perm() != 0o600 || dir.Mode().Perm() != 0o700) { // no PC is a server
		t.Fatalf("modes %v %v", file.Mode(), dir.Mode())
	}
	if code, _, _ := r.inContainer(t, nil, "agent", "logout", "gemini"); code != 0 {
		t.Fatalf("logout: %d", code)
	}
	if _, err := os.Stat(files[0]); !os.IsNotExist(err) {
		t.Fatalf("the key is still there: %v", err)
	}
}

// From a computer the key goes through ssh's own input: no argument, and so no list of processes, has it.
func TestAgentKeyOnAServer(t *testing.T) {
	r := newRig(t, false)
	s := newFakeServer(t)
	r.runInput = s.ssh
	s.install("", "")
	code, out, errOut := r.run(t, pasted+"\n", "agent", "key", "gemini", "--on", "sam@box")
	if code != 0 || strings.Contains(out+errOut, "FAKE") {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	if want := []string{"docker exec -it lunafold-machine lunafold agent key gemini --as box"}; !slices.Equal(s.calls(), want) || s.read("typed") != pasted+"\n" {
		t.Fatalf("docker %q", s.calls())
	}
	if strings.Contains(fmt.Sprint(s.argv), "FAKE") {
		t.Fatal("the key is in an argument of ssh")
	}
	if _, err := r.secrets.Get(context.Background(), geminiKey()); err == nil {
		t.Fatal("this computer kept the server's key")
	}
	s.put("login-status", "2")
	if code, _, errOut := r.run(t, "x\n", "agent", "key", "gemini", "--on", "box"); code != exitError || !strings.Contains(errOut, contract.SetupCommand("init")) {
		t.Fatalf("an older server: %d %q", code, errOut)
	}
}

func TestAgentCommandsUsage(t *testing.T) {
	r := newRig(t, true)
	r.runInput = func(context.Context, io.Reader, io.Writer, io.Writer, string, ...string) error {
		t.Error("something ran")
		return nil
	}
	for _, bad := range [][]string{{"login", "nobody"}, {"login", "nobody", "--on", "box"}, {"login", "gemini", "--on", "-oProxyCommand=x"}, {"login", "gemini", "--on", "box'; reboot"},
		{"login", "gemini", "--on", "box", "--with", "a'b"}, {"login", "gemini", "--as", "x"}, {"login", "gemini", "--dir", "/x"}, {"login", "gemini", "--on", "box", "--dir", "rel"},
		{"login", "gemini", "--if-needed"}, {"key"}, {"key", "claude"}, {"key", "nobody"}, {"key", "gemini", pasted}, {"logout", "nobody"}, {"logout", "gemini", "--now"},
		{"list", "x"}, {"add"}, {"add", "nobody"}, {"add", "claude"}, {"remove", "codex"}, {"port", "2000"}} {
		if code, _, errOut := r.run(t, "", append([]string{"agent"}, bad...)...); code != exitUsage || strings.Contains(errOut, "FAKE") {
			t.Fatalf("%v: exit %d %q", bad, code, errOut)
		}
	}
	for _, bad := range [][]string{{"port"}, {"port", "80"}, {"port", "99999"}, {"port", "x"}, {"login", "gemini", "--on", "box"}} {
		if code, _, _ := r.inContainer(t, nil, append([]string{"agent"}, bad...)...); code != exitUsage {
			t.Fatalf("%v in the container: exit %d", bad, code)
		}
	}
	for _, verb := range []string{"add", "remove"} {
		if code, out, _ := r.run(t, "", "agent", verb, "opencode"); code != 0 || !strings.Contains(out, verb+" OpenCode") || !strings.Contains(out, "/#/settings/agents\n") {
			t.Fatalf("%s: %d %q", verb, code, out)
		}
	}
	if code, _, errOut := r.run(t, "", "agent", "login", "opencode", "--with=own_login"); code != exitError || !strings.Contains(errOut, "add it in Lunafold first") {
		t.Fatalf("an agent that is not his: %d %q", code, errOut)
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(time.Minute); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not within a minute: %s", what)
		}
	}
}

// freePort is a port that nobody uses on either address of localhost.
func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// aServersAgent stands in for ssh to a server whose agent signs in with a page that comes back to a port of localhost.
type aServersAgent struct {
	t      *testing.T
	r      *rig
	docker string
	shows  func(port int) string
	port   int // in the link
	inside int // where the agent really waits: both "machines" of a test are one

	mu    sync.Mutex
	argv  [][]string
	came  chan string
	after chan struct{} // the sign-in ends once this is closed
}

func newServersAgent(t *testing.T, r *rig) *aServersAgent {
	a := &aServersAgent{t: t, r: r, docker: "docker", came: make(chan string, 8), after: make(chan struct{})}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	a.inside = l.Addr().(*net.TCPAddr).Port
	a.port = freePort(t) // only now: before, it could be the one that the agent gets
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		a.came <- q.URL.Query().Get("code")
		fmt.Fprint(w, "you can close this page")
	})}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	r.runInput = a.ssh
	return a
}

func (a *aServersAgent) ssh(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer, name string, args ...string) error {
	a.mu.Lock()
	a.argv = append(a.argv, append([]string{name}, args...))
	a.mu.Unlock()
	cmd := args[len(args)-1]
	switch {
	case cmd == lookCmd:
		_, err := io.WriteString(stdout, "lunafold:name=lunafold-machine\nlunafold:homes=yes\nlunafold:docker="+a.docker+"\n")
		return err
	case strings.Contains(cmd, " exec -it "):
		if _, err := io.WriteString(stdout, a.shows(a.port)); err != nil {
			return err
		}
		select {
		case <-a.after:
		case <-ctx.Done():
		}
		return nil
	}
	if want := a.docker + " exec -i lunafold-machine lunafold agent port " + strconv.Itoa(a.port); cmd != want {
		a.t.Errorf("ssh runs %q, want %q", cmd, want)
	}
	e, _, _ := a.r.env("", "agent", "port", strconv.Itoa(a.inside))
	e.Stdin, e.Stdout, e.Stderr = stdin, stdout, stderr
	e.Environ = []string{"LUNAFOLD_PROVIDER=own", "LUNAFOLD_TEST_HOOKS=1", "LUNAFOLD_SESSIONS=on"}
	if code := Run(ctx, e); code != 0 {
		return exitStatus(code)
	}
	return nil
}

// The maker's page sends the browser to localhost, and the agent waits in a server's container: while the sign-in runs, that
// one port of this computer leads there, through ssh. Afterwards nothing listens any more.
func TestASignInComesBackToTheServer(t *testing.T) {
	for name, shows := range map[string]func(port int) string{
		"a link": func(port int) string {
			return fmt.Sprintf("Open https://maker.example/auth?client_id=x&redirect_uri=http%%3A%%2F%%2Flocalhost%%3A%d%%2Fcallback&state=1\r\n", port)
		},
		"at the end": func(port int) string {
			return fmt.Sprintf("https://maker.example/auth?redirect_uri=http://127.0.0.1:%d\r\n", port)
		},
		"over two lines, in colour": func(port int) string {
			return fmt.Sprintf("\x1b[34mhttps://maker.example/auth?redirect_uri=http%%3A%%2F%%2Floc\x1b[0m\r\n\x1b[34malhost%%3A%d%%2Fcallback\x1b[0m\r\n", port)
		},
		"behind a word": func(port int) string {
			return fmt.Sprintf("\x1b]8;;https://maker.example/auth?redirect_uri=http://localhost:%d/callback\x07this page\x1b]8;;\x07\r\n", port)
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, false)
			a := newServersAgent(t, r)
			a.shows = shows
			end := sync.OnceFunc(func() { close(a.after) })
			defer end()
			type result struct {
				code        int
				out, errOut string
			}
			done := make(chan result, 1)
			go func() {
				code, out, errOut := r.run(t, "", "agent", "login", "opencode", "--with=OPENAI_API_KEY", "--on", "sam@box")
				done <- result{code, out, errOut}
			}()
			page := fmt.Sprintf("http://localhost:%d/callback?code=", a.port)
			client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{}} // it keeps its connection open, as a browser
			for i := range 3 {
				code := strconv.Itoa(i)
				body := ""
				eventually(t, "the page comes back", func() bool {
					res, err := client.Get(page + code)
					if err != nil {
						return false
					}
					defer res.Body.Close()
					b, _ := io.ReadAll(res.Body)
					body = string(b)
					return true
				})
				if got := <-a.came; got != code || body != "you can close this page" {
					t.Fatalf("the agent got %q, the browser %q", got, body)
				}
			}
			end()
			select {
			case res := <-done:
				if res.code != 0 || !strings.Contains(res.out, "maker.example") {
					t.Fatalf("%d %q %q", res.code, res.out, res.errOut)
				}
			case <-time.After(20 * time.Second):
				t.Fatal("the command does not end while the browser holds its connection")
			}
			if c, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(a.port))); err == nil {
				c.Close()
				t.Fatal("the port is still open")
			}
			a.mu.Lock()
			defer a.mu.Unlock()
			for _, argv := range a.argv { // one connection for all, which ssh on Windows does not have, and none of the person's forwardings
				shared := slices.ContainsFunc(argv, func(s string) bool { return strings.HasPrefix(s, "ControlPath=/tmp/lunafold-") })
				if shared == (contract.HostOS() == contract.OSWindows) || !slices.Contains(argv, "ClearAllForwardings=yes") || !slices.Contains(argv, "sam@box") {
					t.Fatalf("ssh %q", argv)
				}
			}
		})
	}
}

func TestNoWayBack(t *testing.T) {
	link := func(port int) string {
		return fmt.Sprintf("https://maker.example/auth?redirect_uri=http://localhost:%d/callback\r\n", port)
	}
	login := func(a *aServersAgent) (int, string, string) {
		close(a.after)
		return a.r.run(t, "", "agent", "login", "opencode", "--with=OPENAI_API_KEY", "--on", "box")
	}
	a := newServersAgent(t, newRig(t, false))
	a.shows, a.docker = link, "sudo docker"
	if code, _, errOut := login(a); code != 0 || !strings.Contains(errOut, "asks for a password") {
		t.Fatalf("docker asks for a password: %d %q", code, errOut)
	}
	a = newServersAgent(t, newRig(t, false))
	a.shows = link
	for _, at := range []string{"127.0.0.1", "::1"} {
		l, err := net.Listen("tcp", net.JoinHostPort(at, strconv.Itoa(a.port)))
		if err != nil {
			t.Skip(err)
		}
		defer l.Close()
	}
	if code, _, errOut := login(a); code != 0 || !strings.Contains(errOut, "is in use") {
		t.Fatalf("the port is in use: %d %q", code, errOut)
	}
	a = newServersAgent(t, newRig(t, false))
	a.shows = func(port int) string {
		return "https://maker.example/auth?redirect_uri=http://localhost:80/x https://maker.example/?redirect_uri=https://maker.example:" + strconv.Itoa(port) + "/ http://localhost:" + strconv.Itoa(port) + "/\r\n"
	}
	if code, _, errOut := login(a); code != 0 || errOut != "" || len(a.argv) != 2 {
		t.Fatalf("no link that comes back: %d %q %q", code, errOut, a.argv)
	}
}

// An agent of the person's own file, with the daemon: it is found, asked, listed, and signed in to with its own command.
func TestAnAgentOfAFile(t *testing.T) {
	if contract.HostOS() == contract.OSWindows {
		t.Skip("a person's own agent does not run on a PC yet (D-434)")
	}
	r := newRig(t, true)
	fake, err := adaptertest.BuildFakeAgent(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	login := filepath.Join(r.home, "acme-login")
	if err := os.WriteFile(login, []byte("#!/bin/sh\nread -r code\necho \"hello $code\"\n[ \"$code\" = good ]\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(r.home, ".lunafold", "agents")
	if err := os.MkdirAll(own, 0o700); err != nil {
		t.Fatal(err)
	}
	file, _ := json.Marshal(contract.OwnAgentProfile{Name: "Acme Agent", Command: []string{fake}, ModesThatAsk: []string{"ask"}, Login: []string{login}, Env: map[string]string{"FAKE_ACP_PROFILE": "plain"}})
	for name, content := range map[string]string{"acme.json": string(file), "broken.json": `{"name": "Broken", "colour": "red"}`} {
		if err := os.WriteFile(filepath.Join(own, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r.startDaemon(t)
	last := ""
	eventually(t, "the agent is ready", func() bool {
		_, last, _ = r.run(t, "", "agent", "list")
		return strings.Contains(last, "Acme Agent, ready")
	})
	if !strings.Contains(last, "claude") {
		t.Fatalf("list %q", last)
	}
	_, out, _ := r.run(t, "", "doctor")
	if !strings.Contains(out, "Acme Agent: ready") || !strings.Contains(out, "broken.json: ") {
		t.Fatalf("doctor:\n%s", out)
	}
	if code, out, errOut := r.run(t, "good\n", "agent", "login", "myacme"); code != 0 || !strings.Contains(out, "hello good\r\n") || !strings.Contains(out, "Signed in to Acme Agent on this computer.") {
		t.Fatalf("login: %d %q %q", code, out, errOut)
	}
	if code, out, errOut := r.run(t, "bad\n", "agent", "login", "myacme"); code != exitError || strings.Contains(out, "Signed in") || !strings.Contains(errOut, "the sign-in to Acme Agent did not work") {
		t.Fatalf("a sign-in that fails: %d %q %q", code, out, errOut)
	}
	if code, _, errOut := r.run(t, pasted+"\n", "agent", "key", "myacme"); code != exitError || !strings.Contains(errOut, "takes no key") {
		t.Fatalf("a key for it: %d %q", code, errOut)
	}
}
