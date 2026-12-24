//go:build !windows

package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// signInClaude makes e's claude one that signs in as Claude Code does: its login is a file in its config dir. It notes
// every call, with the parts of its environment that matter, and the end of every `auth status`. While the file hold
// exists, an `auth status` that knows its answer does not end, and a SIGTERM makes it exit with 1.
func signInClaude(t *testing.T, e *testEnv) (calls func(prefix string) []string, hold string) {
	t.Helper()
	dir := t.TempDir()
	log, hold := filepath.Join(dir, "calls"), filepath.Join(dir, "hold")
	writeFile(t, log, "")
	forAgentUser(t, dir)
	e.a.opts.Executable = filepath.Join(dir, "claude")
	script := `#!/bin/sh
cfg="${CLAUDE_CONFIG_DIR:-$HOME/.claude}"
echo "$* pid=$$ uid=$(id -u) home=$HOME dir=$(pwd) token=${CLAUDE_CODE_OAUTH_TOKEN:-none} key=${ANTHROPIC_API_KEY:-none}" >> 'LOG'
case "$1 $2" in
"--version ") echo "2.1.400 (Claude Code)" ;;
"auth login")
  echo "If the browser didn't open, visit: https://claude.ai/oauth/authorize?fake=1"
  printf 'Paste code here if prompted > '
  read -r code
  case "$code" in
  fake-code) echo '{"fake":"login"}' > "$cfg/.credentials.json"; echo 'Login successful.' ;;
  no-login) echo 'Login successful.' ;;
  wait) sleep 30 & trap 'kill $!; echo "asked to stop" >> LOG; exit 0' TERM; wait ;;
  *) echo 'Login failed: Invalid code'; exit 1 ;;
  esac ;;
"auth logout") rm "$cfg/.credentials.json" ;;
"auth status")
  s=0
  if [ -n "$CLAUDE_CODE_OAUTH_TOKEN" ]; then a='{"loggedIn":true,"authMethod":"oauth_token"}'
  elif [ -n "$ANTHROPIC_API_KEY" ]; then a='{"loggedIn":true,"authMethod":"api_key"}'
  elif [ -e "$cfg/.credentials.json" ]; then a='{"loggedIn":true,"authMethod":"claude.ai","loginExpiresAt":"2027-03-20T10:00:00.000Z"}'
  else a='{"loggedIn":false,"authMethod":"none"}' s=1; fi
  trap 'echo "asked to stop" >> LOG; exit 1' TERM
  while [ -e 'HOLD' ]; do sleep 0.02; done
  echo "$a"
  echo "ended" >> 'LOG'
  exit $s ;;
esac
`
	script = strings.NewReplacer("LOG", log, "HOLD", hold).Replace(script)
	if err := os.WriteFile(e.a.opts.Executable, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	// macOS looks at a new program before its first start, for seconds on a busy computer. That is not claude's time.
	if out, err := exec.Command(e.a.opts.Executable, "--version").CombinedOutput(); err != nil {
		t.Fatalf("the stand-in: %v %s", err, out)
	}
	writeFile(t, log, "")
	return func(prefix string) []string {
		data, _ := os.ReadFile(log)
		var out []string
		for _, l := range strings.Split(string(data), "\n") {
			if l != "" && strings.HasPrefix(l, prefix) {
				out = append(out, l)
			}
		}
		return out
	}, hold
}

func (e *testEnv) login() string { return filepath.Join(e.cfg, loginFile) }

// agentUID is the user a machine's programs run as: the agent user when the tests run as root.
func agentUID() string {
	if os.Getuid() == 0 {
		return "1000"
	}
	return strconv.Itoa(os.Getuid())
}

func short(t *testing.T, d time.Duration) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	t.Cleanup(cancel)
	return ctx
}

func method(st contract.AgentAuthStatus) string {
	if st.Method == nil {
		return ""
	}
	return *st.Method
}

// waitUntil polls cond; the checks of these tests run in programs of their own.
func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !cond(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// agents.md §3.6, D-357: on a machine the check runs as the agent user in the agents' home, not in the runner's, so it
// sees the login that is there. (It ran as root in /root, where a login in the agents' home reads as none.)
func TestAuthCheckRunsInTheAgentsHome(t *testing.T) {
	ctx := context.Background()
	runnerHome := t.TempDir()
	e := newEnv(t, contract.DeviceMachine, []string{"PATH=/usr/bin:/bin", "HOME=" + runnerHome})
	calls, _ := signInClaude(t, e)
	st, err := e.a.AuthStatus(ctx)
	if err != nil || st.OK || st.Kind != contract.AuthNone || method(st) != "none" || st.LoginExpiresAt != nil {
		t.Fatalf("without a login: %+v %v", st, err)
	}
	writeFile(t, e.login(), "{}")
	st, err = e.a.AuthStatus(ctx)
	if err != nil || !st.OK || st.Kind != contract.AuthSubscription || method(st) != "claude.ai" || st.LoginExpiresAt == nil {
		t.Fatalf("with a login: %+v %v", st, err)
	}
	for _, c := range calls("auth status") {
		if !strings.Contains(c, " uid="+agentUID()+" home="+e.home+" dir="+e.home+" ") {
			t.Fatalf("the check ran as another user or in another home: %s", c)
		}
	}
	// A home that is not there yet (a first start, before the welcome) does not stop the check.
	e.a.opts.Home = filepath.Join(e.home, "later")
	if cmd, err := e.a.authCmd(ctx, false, "status"); err != nil || cmd.Dir != "/" {
		t.Fatalf("without the home: dir %q %v", cmd.Dir, err)
	}
	// A computer's check keeps the environment and the folder of the daemon.
	lap := newEnv(t, contract.DeviceLaptop, []string{"PATH=/usr/bin:/bin", "HOME=" + runnerHome})
	if cmd, err := lap.a.authCmd(ctx, false, "status"); err != nil || cmd.Dir != "" || !slices.Contains(cmd.Env, "HOME="+runnerHome) {
		t.Fatalf("laptop: dir %q env %v %v", cmd.Dir, cmd.Env, err)
	}
}

// agents.md §3.6: a machine keeps an answer for agentAuthCheckIntervalMs, and asks again at once when the login, claude
// or the credential of the environment changed; a laptop asks each time.
func TestAuthCheckIsKeptOnAMachine(t *testing.T) {
	ctx := context.Background()
	env := []string{"PATH=/usr/bin:/bin"}
	e := newEnv(t, contract.DeviceMachine, nil)
	e.a.opts.Environ = func() []string { return env }
	calls, _ := signInClaude(t, e)
	ask := func(what string, want int, wantMethod string) {
		t.Helper()
		st, err := e.a.AuthStatus(ctx)
		if n := len(calls("auth status")); err != nil || n != want || method(st) != wantMethod {
			t.Fatalf("%s: %d checks, %q %v; want %d, %q", what, n, method(st), err, want, wantMethod)
		}
	}
	ask("first", 1, "none")
	ask("again", 1, "none")
	writeFile(t, e.login(), "{}")
	ask("a new login", 2, "claude.ai")
	ask("again", 2, "claude.ai")
	env = append(env, "CLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat01-FAKE")
	ask("a credential", 3, "oauth_token")
	env = env[:1]
	ask("the credential gone", 4, "claude.ai")
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(e.a.opts.Executable, later, later); err != nil {
		t.Fatal(err)
	}
	ask("another claude", 5, "claude.ai")
	e.clock.Advance(contract.AgentAuthCheckIntervalMs*time.Millisecond - time.Second)
	ask("just before the interval ends", 5, "claude.ai")
	e.clock.Advance(time.Second)
	ask("after the interval", 6, "claude.ai")

	// What a caller appends to the warnings stays its own.
	st, _ := e.a.AuthStatus(ctx)
	_ = append(st.Warnings, contract.WarnAgentAuthFailed)
	if st, _ := e.a.AuthStatus(ctx); len(st.Warnings) != 0 || st.Warnings == nil {
		t.Fatalf("warnings %v", st.Warnings)
	}

	lap := newEnv(t, contract.DeviceLaptop, []string{"PATH=/usr/bin:/bin"})
	lap.a.opts.Home, lap.a.opts.Environ = lap.home, func() []string { return []string{"PATH=/usr/bin:/bin", "HOME=" + lap.home} }
	calls, _ = signInClaude(t, lap)
	for range 3 {
		if _, err := lap.a.AuthStatus(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(calls("auth status")); n != 3 {
		t.Fatalf("a laptop asked %d times, want 3", n)
	}
}

// D-357: a check can renew the login, so it never ends with its caller (hello waits 5 s): the check goes on, the caller
// gets the last answer, or an error while there is none, and the next caller gets this one's.
func TestAuthCheckOutlivesItsCaller(t *testing.T) {
	ctx := context.Background()
	for _, role := range []contract.DeviceKind{contract.DeviceMachine, contract.DeviceLaptop} {
		e := newEnv(t, role, nil)
		e.a.opts.Environ = func() []string { return []string{"PATH=/usr/bin:/bin", "HOME=" + e.home} }
		calls, hold := signInClaude(t, e)
		writeFile(t, hold, "")
		if st, err := e.a.AuthStatus(short(t, 100*time.Millisecond)); err == nil {
			t.Fatalf("%s: an answer before the first check ended: %+v", role, st)
		}
		// Nor does a signal to Lunafold's process group reach it.
		waitUntil(t, "the first check", func() bool { return len(calls("auth status")) == 1 })
		_, rest, _ := strings.Cut(calls("auth status")[0], " pid=")
		pid, _ := strconv.Atoi(strings.Fields(rest)[0])
		if group, err := syscall.Getpgid(pid); err != nil || group != pid {
			t.Fatalf("%s: the check %d runs in the process group %d: %v", role, pid, group, err)
		}
		if err := os.Remove(hold); err != nil {
			t.Fatal(err)
		}
		st, err := e.a.AuthStatus(ctx)
		if n := len(calls("auth status")); err != nil || method(st) != "none" || n != 1 || len(calls("ended")) != 1 || len(calls("asked")) != 0 {
			t.Fatalf("%s: the first check was cut or asked again (%d checks): %+v %v", role, n, st, err)
		}

		// The next check is held too: the caller that cannot wait gets the answer from before.
		writeFile(t, e.login(), "{}")
		writeFile(t, hold, "")
		start := time.Now()
		if st, err := e.a.AuthStatus(short(t, 100*time.Millisecond)); err != nil || method(st) != "none" || time.Since(start) > 10*time.Second {
			t.Fatalf("%s: no last answer: %+v %v after %s", role, st, err, time.Since(start))
		}
		if err := os.Remove(hold); err != nil {
			t.Fatal(err)
		}
		if st, err := e.a.AuthStatus(ctx); err != nil || method(st) != "claude.ai" || len(calls("ended")) != len(calls("auth status")) || len(calls("asked")) != 0 {
			t.Fatalf("%s: %+v %v, calls %v", role, st, err, calls(""))
		}
	}
}

// The answer of a check that started before the login changed is not taken for the state after it.
func TestAuthCheckFromBeforeASignInIsNotItsAnswer(t *testing.T) {
	e := newEnv(t, contract.DeviceMachine, []string{"PATH=/usr/bin:/bin"})
	calls, hold := signInClaude(t, e)
	writeFile(t, hold, "")
	go func() { _, _ = e.a.AuthStatus(context.Background()) }()
	waitUntil(t, "the first check", func() bool { return len(calls("auth status")) == 1 })
	time.Sleep(200 * time.Millisecond) // it has looked for a login by now
	writeFile(t, e.login(), "{}")
	time.AfterFunc(200*time.Millisecond, func() { _ = os.Remove(hold) })
	if st, err := e.a.AuthStatus(context.Background()); err != nil || method(st) != "claude.ai" || len(calls("auth status")) != 2 {
		t.Fatalf("%+v %v, calls %v", st, err, calls(""))
	}
}

// agentAuthCheckTimeoutMs: a check that hangs is asked to stop and gives no answer, not even when claude then exits
// with 1, its status for "not logged in". The next caller starts another.
func TestAuthCheckIsGivenUp(t *testing.T) {
	defer func(d time.Duration) { authCheckTimeout = d }(authCheckTimeout)
	authCheckTimeout = time.Second
	e := newEnv(t, contract.DeviceMachine, []string{"PATH=/usr/bin:/bin"})
	calls, hold := signInClaude(t, e)
	writeFile(t, e.login(), "{}")
	writeFile(t, hold, "")
	if st, err := e.a.AuthStatus(context.Background()); !contract.IsCode(err, contract.CodeUnavailable) {
		t.Fatalf("a check that hangs answered %+v %v", st, err)
	}
	if len(calls("asked to stop")) != 1 {
		t.Fatalf("claude was not asked to stop: %v", calls(""))
	}
	if err := os.Remove(hold); err != nil {
		t.Fatal(err)
	}
	authCheckTimeout = 30 * time.Second
	if st, err := e.a.AuthStatus(context.Background()); err != nil || method(st) != "claude.ai" {
		t.Fatalf("after it: %+v %v", st, err)
	}
}

// agents.md §3.6: loginExpiresAt is RFC 3339 text or a number of seconds or milliseconds, else null. A machine warns
// from agentLoginWarnBeforeDays before that date on, a laptop never.
func TestLoginExpiresAt(t *testing.T) {
	day := func(n int) time.Time { return testStart.AddDate(0, 0, n) }
	ms := func(d time.Time) *int64 { v := d.UnixMilli(); return &v }
	for _, c := range []struct {
		json string
		want *int64
		warn bool
	}{
		{`"` + day(10).Format("2006-01-02T15:04:05.000Z") + `"`, ms(day(10)), true},
		{`"` + day(11).Format(time.RFC3339) + `"`, ms(day(11)), false},
		{fmt.Sprint(day(9).UnixMilli()), ms(day(9)), true},
		{fmt.Sprint(day(90).UnixMilli()), ms(day(90)), false},
		{fmt.Sprint(day(9).Unix()), ms(day(9)), true},
		{fmt.Sprint(day(90).Unix()), ms(day(90)), false},
		{`"` + day(-1).Format(time.RFC3339) + `"`, ms(day(-1)), true},
		{`"soon"`, nil, false}, {`null`, nil, false}, {`true`, nil, false}, {`0`, nil, false}, {`-5`, nil, false}, {`1e300`, nil, false},
		{`{"at":1}`, nil, false},
	} {
		for _, role := range []contract.DeviceKind{contract.DeviceMachine, contract.DeviceLaptop} {
			e := newEnv(t, role, []string{"PATH=/usr/bin:/bin"})
			e.a.opts.Executable = fakeClaude(t, e.home, "2.1.400", `{"loggedIn":true,"authMethod":"claude.ai","loginExpiresAt":`+c.json+`}`, 0)
			st, err := e.a.AuthStatus(context.Background())
			if err != nil || !st.OK {
				t.Fatalf("%s: %+v %v", c.json, st, err)
			}
			if (st.LoginExpiresAt == nil) != (c.want == nil) || c.want != nil && *st.LoginExpiresAt != *c.want {
				got, _ := json.Marshal(st.LoginExpiresAt)
				t.Errorf("%s: loginExpiresAt %s, want %v", c.json, got, c.want)
			}
			if warned := slices.Contains(st.Warnings, contract.WarnAgentLoginExpiring); warned != (c.warn && role == contract.DeviceMachine) {
				t.Errorf("%s on a %s: warnings %v", c.json, role, st.Warnings)
			}
		}
	}
}

// agents.md §2.2, §3.6: the date of a credential counts only next to one.
func TestCredentialDateNeedsACredential(t *testing.T) {
	e := newEnv(t, contract.DeviceMachine, []string{"PATH=/usr/bin:/bin", CredentialSetAtEnv + "=1"})
	signInClaude(t, e)
	writeFile(t, e.login(), "{}")
	if st, err := e.a.AuthStatus(context.Background()); err != nil || st.CredentialSetAt != nil || len(st.Warnings) != 0 {
		t.Fatalf("%+v %v", st, err)
	}
}

// agents.md §3.10, D-355: claude's own sign-in runs on the caller's terminal with no credential in its environment, and
// claude's own status decides whether it worked.
func TestSignIn(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, contract.DeviceMachine, []string{"PATH=/usr/bin:/bin", "CLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat01-FAKE",
		"ANTHROPIC_API_KEY=sk-ant-api03-FAKE"})
	calls, _ := signInClaude(t, e)
	signIn := func(ctx context.Context, ifNeeded bool, typed string) (contract.AgentAuthStatus, string, error) {
		var out bytes.Buffer
		st, err := e.a.SignIn(ctx, ifNeeded, strings.NewReader(typed+"\n"), &out, &out)
		return st, out.String(), err
	}

	for typed, why := range map[string]string{"wrong": "not finished", "no-login": "found no login"} {
		if _, _, err := signIn(ctx, false, typed); !contract.IsCode(err, contract.CodeAgentAuthMissing) || !strings.Contains(err.Error(), why) {
			t.Fatalf("%s: %v", typed, err)
		}
	}
	st, out, err := signIn(ctx, false, "fake-code")
	if err != nil || !st.OK || method(st) != "claude.ai" || st.LoginExpiresAt == nil || !strings.Contains(out, "Paste code here if prompted > Login successful.") {
		t.Fatalf("%+v %v %q", st, err, out)
	}
	for _, c := range calls("auth") {
		if !strings.HasSuffix(c, " uid="+agentUID()+" home="+e.home+" dir="+e.home+" token=none key=none") {
			t.Fatalf("a credential, or another user or home: %s", c)
		}
	}
	cmd, err := e.a.authCmd(ctx, true, "login")
	if err != nil || cmd.SysProcAttr.Setpgid || cmd.SysProcAttr.Setsid {
		t.Fatalf("the sign-in left the terminal's process group: %v", err)
	}

	// The runner's own check still says what the agents use: the token, until the runner drops it (§2.2).
	if st, err := e.a.AuthStatus(ctx); err != nil || method(st) != "oauth_token" {
		t.Fatalf("%+v %v", st, err)
	}

	before := len(calls("auth login"))
	if st, out, err := signIn(ctx, true, "wrong"); err != nil || method(st) != "claude.ai" || out != "" || len(calls("auth login")) != before {
		t.Fatalf("signed in already: %+v %q %v", st, out, err)
	}
	// A new one that fails leaves the login from before.
	if _, _, err := signIn(ctx, false, "wrong"); err == nil {
		t.Fatal("a refused code signed in")
	}
	if data, err := os.ReadFile(e.login()); err != nil || len(data) == 0 {
		t.Fatalf("the login from before: %q %v", data, err)
	}

	for range 2 { // the second finds no login, and claude's logout fails
		if err := e.a.SignOut(ctx, nil, nil, nil); err != nil {
			t.Fatalf("sign out: %v", err)
		}
		if _, err := os.Lstat(e.login()); !os.IsNotExist(err) {
			t.Fatalf("still signed in: %v", err)
		}
	}
	if _, _, err := signIn(ctx, true, "fake-code"); err != nil || len(calls("auth login")) == before {
		t.Fatalf("needed: %v", err)
	}

	e.a.opts.Executable = filepath.Join(e.home, "no-claude")
	if _, _, err := signIn(ctx, false, "fake-code"); !contract.IsCode(err, contract.CodeAgentStartFailed) {
		t.Fatalf("without claude: %v", err)
	}
}

// agentLoginWaitMs and Ctrl-C end a sign-in: claude is asked to stop first, and what it then says does not count.
func TestSignInEnds(t *testing.T) {
	defer func(d time.Duration) { loginWait = d }(loginWait)
	e := newEnv(t, contract.DeviceMachine, []string{"PATH=/usr/bin:/bin"})
	calls, _ := signInClaude(t, e)
	signIn := func(ctx context.Context) error {
		_, err := e.a.SignIn(ctx, false, strings.NewReader("wait\n"), &bytes.Buffer{}, nil)
		return err
	}
	loginWait = time.Second
	if err := signIn(context.Background()); !contract.IsCode(err, contract.CodeAgentAuthMissing) || !strings.Contains(err.Error(), "not finished within") {
		t.Fatalf("time up: %v", err)
	}
	loginWait = time.Minute
	if err := signIn(short(t, time.Second)); !contract.IsCode(err, contract.CodeAgentAuthMissing) || !strings.HasSuffix(err.Error(), "not finished") {
		t.Fatalf("left: %v", err)
	}
	if n := len(calls("asked to stop")); n != 2 {
		t.Fatalf("claude was asked to stop %d times, want 2", n)
	}
}
