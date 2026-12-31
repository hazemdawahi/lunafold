package cli

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
)

// `lunafold hook UserPromptSubmit` waits hookPromptMs for the daemon while Lunafold has no sessions of its own, since a
// prompt may wait for the connection. With them, and for every other hook, it is hookFastPathMs as before.
func TestHookWaitsForAPrompt(t *testing.T) {
	r := newRig(t, true)
	be := &hookBackend{reply: contract.HookReply{Stdout: ptr("held back")}}
	l, err := control.Listen(config.PathsIn(filepath.Join(r.home, ".lunafold")).Socket)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = (&control.Server{Backend: be}).Serve(t.Context(), l) }()
	for _, c := range []struct {
		name, event, sessions string
		daemon                time.Duration // until its answer
		hears                 bool
	}{
		{"a slow answer to a prompt", "UserPromptSubmit", "off", 3 * time.Second, true},
		{"none within hookPromptMs", "UserPromptSubmit", "off", time.Minute, false},
		{"a tool", "PreToolUse", "off", 3 * time.Second, false},
		{"a prompt with sessions of our own", "UserPromptSubmit", "on", 3 * time.Second, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			be.setDelay(c.daemon)
			e, out, errOut := r.env(`{"session_id":"s"}`, "hook", c.event)
			e.Environ = []string{"LUNAFOLD_TEST_HOOKS=1", contract.EnvAwake + "=all", contract.EnvSessions + "=" + c.sessions}
			begun := time.Now()
			if code := Run(t.Context(), e); code != 0 || errOut.Len() != 0 {
				t.Fatalf("%d %q", code, errOut)
			}
			if heard := out.String() == "held back"; heard != c.hears {
				t.Fatalf("after %v it prints %q", time.Since(begun), out)
			}
			if took := time.Since(begun); took > contract.HookPromptMs*time.Millisecond+3*time.Second { // three for a busy machine
				t.Fatalf("it waited %v", took)
			}
		})
	}
}
