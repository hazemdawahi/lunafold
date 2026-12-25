//go:build !windows

package basic_test

import (
	"bytes"
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/basic"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// shown is what the person sees.
type shown struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *shown) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *shown) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func signedIn(t *testing.T, a contract.AgentAdapter) bool {
	t.Helper()
	st, err := a.AuthStatus(t.Context())
	if err != nil || st.OK != (st.Kind != contract.AuthNone) {
		t.Fatalf("%+v %v", st, err)
	}
	return st.OK
}

// §11.5: authenticate goes out once, on the person's tap, and a session that opens afterwards is the only success.
func TestSignInByTheAgent(t *testing.T) {
	d := device(t, "needs-login", fakeWithSignIn)
	a := d.Adapter.(*basic.Adapter)
	if !signedIn(t, a) {
		t.Error("before its first start it counts as signed out")
	}
	first := d.Start()
	if _, _, err := first.NewSession(t.Context(), d.Cwd); rpcCode(err) != -32000 {
		t.Fatalf("a start with no sign-in: %v", err)
	}
	if signedIn(t, a) || own(d.Home, "authenticate") != "" {
		t.Errorf("after it: signed in, or authenticate went out by itself: %q", own(d.Home, "authenticate"))
	}

	page := &shown{}
	err := a.SignIn(t.Context(), "gone", basic.SignInIO{Out: page})
	if !contract.IsCode(err, contract.CodeAgentAuthFailed) || !strings.HasSuffix(err.Error(), "it refused, with error -32602") {
		t.Errorf("a refused one: %v", err)
	}
	if page.String() != "Open https://acme.test/login\nno way gone, token acme-secret\n" { // what the agent said is for the person alone
		t.Errorf("of a refused one the person saw %q", page)
	}
	if err := a.SignIn(t.Context(), "key", basic.SignInIO{Out: io.Discard}); !contract.IsCode(err, contract.CodeInvalidRequest) {
		t.Errorf("a way that the list does not have: %v", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	page = &shown{}
	ended := make(chan error, 1)
	go func() { ended <- a.SignIn(ctx, "stuck", basic.SignInIO{Out: page}) }()
	d.Until("the link is shown", func() bool { return strings.Contains(page.String(), "https://acme.test/login") })
	if err := a.SignIn(t.Context(), "browser", basic.SignInIO{Out: io.Discard}); !contract.IsCode(err, contract.CodeInvalidState) {
		t.Errorf("a second one at the same time: %v", err)
	}
	cancel()
	if err := <-ended; !contract.IsCode(err, contract.CodeAgentAuthFailed) || signedIn(t, a) {
		t.Errorf("a cancelled one: %v", err)
	}

	page = &shown{}
	if err := a.SignIn(t.Context(), "browser", basic.SignInIO{Out: page}); err != nil || !signedIn(t, a) {
		t.Errorf("%v", err)
	}
	if page.String() != "Open https://acme.test/login\n" || own(d.Home, "authenticate") != "gone\nstuck\nbrowser\n" {
		t.Errorf("the person saw %q, the agent got authenticate for %q", page, own(d.Home, "authenticate"))
	}
	d.Start().New()
}

// §11.5: the agent's own program in a terminal, and authenticate never.
func TestSignInInATerminal(t *testing.T) {
	d := device(t, "terminal-login", fakeWithSignIn, withEnv("TERM=dumb"))
	a := d.Adapter.(*basic.Adapter)
	try := func(id, types string) (string, error) {
		screen := &shown{}
		err := a.SignIn(t.Context(), id, basic.SignInIO{In: strings.NewReader(types), Out: screen, Cols: 100, Rows: 30})
		return screen.String(), err
	}
	if _, err := try("tty", "bad\n"); !contract.IsCode(err, contract.CodeAgentAuthFailed) || !strings.HasSuffix(err.Error(), "did not work: exit status 3") {
		t.Errorf("one that it refused: %v", err)
	}
	if _, err := try("tty", "lie\n"); !contract.IsCode(err, contract.CodeAgentAuthFailed) || !strings.HasSuffix(err.Error(), "did not work: it still asks for one") || signedIn(t, a) {
		t.Errorf("one that only says it worked: %v", err)
	}
	if screen, err := try("evil", "good\n"); !contract.IsCode(err, contract.CodeInvalidRequest) || screen != "" {
		t.Errorf("a way that changes the program: %q %v", screen, err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	began := time.Now()
	if err := a.SignIn(ctx, "tty", basic.SignInIO{Out: io.Discard}); !contract.IsCode(err, contract.CodeAgentAuthFailed) || time.Since(began) > 10*time.Second {
		t.Errorf("a cancelled one after %s: %v", time.Since(began), err)
	}

	if screen, err := try("own", "bad\n"); !contract.IsCode(err, contract.CodeAgentAuthFailed) || !strings.Contains(screen, `100x30 xterm-256color ["login"] , code: `) {
		t.Errorf("its own command, with its arguments alone: %q %v", screen, err)
	}
	screen, err := try("tty", "good\n")
	if err != nil || !signedIn(t, a) || !strings.Contains(screen, `100x30 xterm-256color ["acp" "login"] acme, code: `) {
		t.Errorf("%q %v", screen, err)
	}
	if got := own(d.Home, "authenticate"); got != "" {
		t.Errorf("it got authenticate for %q", got)
	}
	d.Start().New()

	if err := device(t, "opencode").Adapter.(*basic.Adapter).SignIn(t.Context(), "tty", basic.SignInIO{}); !contract.IsCode(err, contract.CodeInvalidRequest) {
		t.Errorf("a way that its profile does not have: %v", err)
	}
}

// §2.1: the command of a profile or of the person's file gets the variables of the agent, and no key or token among them.
func TestSignInByTheAgentsOwnCommand(t *testing.T) {
	const line = `printf 'args[%s] home[%s] db[%s] aws[%s] plan[%s] mine[%s] pager[%s]\n' "$*" "$HOME" "$OPENCODE_DB" "$AWS_SECRET_ACCESS_KEY" "$CLAUDE_CODE_OAUTH_TOKEN" "$OPENAI_API_KEY" "$PAGER"; read -r x; exit "$x"`
	secrets := withEnv("AWS_SECRET_ACCESS_KEY=aws-fake", "CLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat01-fake", "OPENAI_API_KEY=sk-fake", "PAGER=less")
	in := true
	status := func(o *basic.Options) {
		o.Argv = []string{"/bin/sh", "-c", line, "sh"}
		o.SignedIn = func(context.Context, contract.AgentProfile, []string, []string) (contract.AgentAuthStatus, error) {
			return contract.AgentAuthStatus{OK: in, Kind: contract.AuthNone}, nil
		}
	}
	d := device(t, "opencode", status, secrets)
	a := d.Adapter.(*basic.Adapter)
	try := func(types string) (string, error) {
		screen := &shown{}
		err := a.SignIn(t.Context(), basic.OwnLogin, basic.SignInIO{In: strings.NewReader(types), Out: screen})
		return screen.String(), err
	}
	screen, err := try("0\n")
	if err != nil || !strings.Contains(screen, "args[auth login --standalone] home["+d.Home+"] db["+d.Home) || !strings.Contains(screen, "aws[] plan[] mine[] pager[less]") {
		t.Errorf("%q %v", screen, err)
	}
	if _, err := try("3\n"); !contract.IsCode(err, contract.CodeAgentAuthFailed) || !strings.HasSuffix(err.Error(), "did not work: exit status 3") {
		t.Errorf("one that it refused: %v", err)
	}
	in = false
	if _, err := try("0\n"); !contract.IsCode(err, contract.CodeAgentAuthFailed) || !strings.HasSuffix(err.Error(), "it still asks for one") {
		t.Errorf("one that only says it worked: %v", err)
	}
}
