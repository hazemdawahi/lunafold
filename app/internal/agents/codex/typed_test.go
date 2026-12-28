package codex_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/codex"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/adaptertest"
)

// typed is a person's own Codex that runs: the stand-in of agents.md §8.11.
type typed struct {
	SessionID, File string

	t   *testing.T
	in  io.WriteCloser
	out *bufio.Reader
	cmd *exec.Cmd
}

func typedStart(t *testing.T, program, home, cwd string) *typed {
	t.Helper()
	cmd := exec.Command(program, "codex-typed", "--home", home, "--cwd", cwd)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	c := &typed{t: t, in: in, out: bufio.NewReader(out), cmd: cmd}
	c.read()
	return c
}

func (c *typed) read() {
	c.t.Helper()
	line, err := c.out.ReadBytes('\n')
	if err != nil || json.Unmarshal(line, c) != nil || !bytes.Contains(line, []byte(`"ok":true`)) {
		c.t.Fatalf("the typed Codex says %q: %v", line, err)
	}
}

func (c *typed) do(line string) {
	c.t.Helper()
	if _, err := io.WriteString(c.in, line+"\n"); err != nil {
		c.t.Fatal(err)
	}
	c.read()
}

// The lock of a session that a person has open in Codex, on every system: the file is not touched while he has it, also not
// while the background server keeps it after him, and it is free after that, also when Codex was killed.
func TestATypedSessionIsOpenUntilItIsClosed(t *testing.T) {
	program := os.Getenv("LUNAFOLD_TEST_FAKE_AGENT") // built before, where the tests run without a compiler
	if program == "" {
		var err error
		if program, err = adaptertest.BuildFakeAgent(t.TempDir()); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	home := filepath.Join(dir, ".codex")
	a, err := codex.New(codex.Options{Role: contract.DeviceLaptop, BackgroundOnly: true, Home: dir, Environ: func() []string { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	wrote := func() error { return nil }
	for _, end := range []string{"close", "close 2000", "kill"} {
		c := typedStart(t, program, home, dir)
		c.do("say a word")
		if open, _ := a.SessionOpen(c.SessionID); !open || a.Attachment(c.SessionID) == nil {
			t.Errorf("%s: it counts as closed while it is open", end)
		}
		if err := a.WhileClosed(c.SessionID, wrote); !contract.IsCode(err, contract.CodeOpenInTerminal) {
			t.Errorf("%s: a write under an open session: %v", end, err)
		}
		list, err := a.ListLocal(t.Context())
		if err != nil || len(list) == 0 {
			t.Fatalf("%s: listed %v %v", end, list, err)
		}
		if end == "kill" {
			_ = c.cmd.Process.Kill()
			_ = c.cmd.Wait()
		} else {
			c.do(end)
		}
		if end == "close 2000" {
			if open, _ := a.SessionOpen(c.SessionID); !open {
				t.Error("it counts as closed while the background server has it")
			}
		}
		for until := time.Now().Add(30 * time.Second); a.WhileClosed(c.SessionID, wrote) != nil; time.Sleep(20 * time.Millisecond) {
			if time.Now().After(until) {
				t.Fatalf("%s: it never counts as closed", end)
			}
		}
		if open, _ := a.SessionOpen(c.SessionID); open || a.Attachment(c.SessionID) != nil {
			t.Errorf("%s: it counts as open after its end", end)
		}
	}
}
