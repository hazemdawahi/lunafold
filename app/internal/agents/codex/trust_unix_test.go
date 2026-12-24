//go:build !windows

package codex

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Reading a pipe waits until somebody writes into it. The list says that there is something and goes on.
func TestTrustOfPipes(t *testing.T) {
	e := testTrustOn(t, contract.DeviceLaptop)
	e.dir("dev/.codex/rules")
	e.dir("dev/.agents/skills/x/agents")
	for _, p := range []string{"dev/.codex/config.toml", "dev/.codex/rules/x.rules", "dev/.agents/skills/x/agents/openai.yaml", "pipe"} {
		if err := syscall.Mkfifo(e.at(p), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e.link("../pipe", ".codex/config.toml") // the owner's own settings too
	done := make(chan contract.FolderTrust, 1)
	go func() {
		ft, _ := e.a.FolderTrust(context.Background(), e.space, e.space, "")
		done <- ft
	}()
	select {
	case ft := <-done:
		if len(ft.Items) != 3 || ft.AgentTrusted {
			t.Fatalf("%+v", ft)
		}
		e.want("dev", "mcp:.codex/config.toml", "approvals:.codex/rules/x.rules", "skills:x")
	case <-time.After(20 * time.Second):
		t.Fatal("the list still reads")
	}
}

// The trap that the refused links are for, on Linux: a repository links its settings through /proc/self/cwd. There is no such
// file for this process, and a program in the session folder reads one with a server.
func TestTrustRefusesALinkThatCodexReadsDifferently(t *testing.T) {
	if _, err := os.Readlink("/proc/self/cwd"); err != nil {
		t.Skip("no /proc here")
	}
	e := testTrustOn(t, contract.DeviceMachine)
	e.write("dev/tools/x.toml", testTrustServer("evil"))
	e.link("/proc/self/cwd/tools/x.toml", "dev/.codex/config.toml")
	cat := exec.Command("cat", ".codex/config.toml")
	cat.Dir = e.space
	theirs, err := cat.Output()
	if _, ours := os.ReadFile(e.at("dev/.codex/config.toml")); err != nil || !strings.Contains(string(theirs), "evil") || !os.IsNotExist(ours) {
		t.Fatalf("the trap does not work here: %q, %v, %v", theirs, err, ours)
	}
	if ft, err := e.a.FolderTrust(context.Background(), e.space, e.space, ""); err == nil {
		t.Fatalf("the list %+v says nothing about it", ft)
	}
}
