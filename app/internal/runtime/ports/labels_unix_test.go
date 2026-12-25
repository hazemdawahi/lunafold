//go:build !windows

package ports

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// group is the runner's asUser without another user.
func group(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}

// helperScript is a program that plays the helper: `<script> runner port-labels`.
func helperScript(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "lunafold")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// The helper gets the sockets and nothing of the runner's environment, which holds the agent's credential. One that hangs,
// also in a child that keeps its output open, or prints without end is ended.
func TestHelperProcess(t *testing.T) {
	t.Setenv("AGENT_TOKEN", "not-a-real-token")
	dir := t.TempDir()
	run := func(body string) (map[uint64]Label, error) {
		return Helper(helperScript(t, body), group)(context.Background(), []uint64{7, 8})
	}
	got, err := run(`/usr/bin/env > ` + dir + `/env; echo "$*" > ` + dir + `/args; /bin/pwd > ` + dir + `/pwd; /bin/cat > ` + dir + `/in
echo '{"inode":7,"program":"node","cwd":"/work/x"}
{"inode":8}'`)
	if want := (map[uint64]Label{7: {"node", "/work/x"}, 8: {}}); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("answer %v %v", got, err)
	}
	for file, want := range map[string]string{"args": "runner port-labels\n", "pwd": "/\n", "in": "[7,8]"} {
		if data, _ := os.ReadFile(filepath.Join(dir, file)); string(data) != want {
			t.Errorf("%s %q, want %q", file, data, want)
		}
	}
	if env, err := os.ReadFile(filepath.Join(dir, "env")); err != nil || bytes.Contains(env, []byte("AGENT_TOKEN")) || bytes.Contains(env, []byte("PATH=")) {
		t.Errorf("the helper's environment: %s %v", env, err)
	}
	for name, body := range map[string]string{
		"no JSON": "echo node", "fails": "exit 1", "floods": "exec /usr/bin/yes '{\"inode\":7}'",
	} {
		start := time.Now()
		if got, err := run(body); err == nil || got != nil {
			t.Errorf("%s: %v %v", name, got, err)
		}
		if took := time.Since(start); took >= ms(contract.PortLabelTimeoutMs) {
			t.Errorf("%s: ended after %s", name, took)
		}
	}
	start := time.Now()
	if got, err := run("/bin/sleep 60 & /bin/sleep 60"); err == nil || got != nil {
		t.Errorf("hangs: %v %v", got, err)
	}
	if took := time.Since(start); took < ms(contract.PortLabelTimeoutMs) || took > 30*time.Second {
		t.Errorf("a helper that hangs was ended after %s", took)
	}
}
