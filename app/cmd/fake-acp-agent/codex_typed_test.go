package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// typedCodex is a typed Codex that runs.
type typedCodex struct {
	*testing.T
	cmd *exec.Cmd
	in  io.WriteCloser
	out *bufio.Reader
}

func typeCodex(t *testing.T, home string, more ...string) (*typedCodex, typedAnswer) {
	t.Helper()
	cmd := exec.Command(bin, append([]string{"codex-typed", "--home", home, "--cwd", filepath.Dir(home)}, more...)...)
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
	c := &typedCodex{t, cmd, in, bufio.NewReader(out)}
	return c, c.next()
}

func (c *typedCodex) next() (a typedAnswer) {
	c.Helper()
	line, err := c.out.ReadBytes('\n')
	if err == nil {
		err = json.Unmarshal(line, &a)
	}
	if err != nil {
		c.Fatalf("%q: %v", line, err)
	}
	return a
}

func (c *typedCodex) do(line string) typedAnswer {
	c.Helper()
	if _, err := io.WriteString(c.in, line+"\n"); err != nil {
		c.Fatal(err)
	}
	return c.next()
}

// free reports whether nobody holds the lock name of home. The file of a session that nobody has open can be gone.
func typedFree(t *testing.T, home, name string) bool {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(home, "thread-writer-locks", name), os.O_RDWR, 0)
	if os.IsNotExist(err) {
		return true
	}
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	free, err := tryLock(f, true)
	if err != nil {
		t.Fatal(err)
	}
	return free
}

// A typed Codex keeps its lock and its own memory, in both forms of the file.
func TestTypedCodex(t *testing.T) {
	for form, options := range map[string]string{"paginated": `{}`, "legacy": `{"Legacy": true}`} {
		t.Run(form, func(t *testing.T) {
			home := filepath.Join(t.TempDir(), ".codex")
			if err := os.MkdirAll(home, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(home, "fake.json"), []byte(options), 0o600); err != nil {
				t.Fatal(err)
			}
			c, a := typeCodex(t, home)
			lock := a.SessionID + ".lock"
			if !a.OK || a.SessionID == "" || len(a.Known) != 0 {
				t.Fatalf("a new session: %+v", a)
			}
			if _, err := os.Stat(a.File); err == nil {
				t.Error("a file before the first prompt")
			}
			if a = c.do("say a word"); !a.OK || !slices.Equal(a.Known, []string{"a word", "heard a word"}) {
				t.Fatalf("after a prompt: %+v", a)
			}
			if typedFree(t, home, lock) || !typedFree(t, home, ".coordination.lock") {
				t.Error("an open session holds its own lock, and only that")
			}
			raw, err := os.ReadFile(a.File)
			if err != nil {
				t.Fatal(err)
			}
			first, _, _ := bytes.Cut(raw, []byte("\n"))
			for _, want := range []string{`"originator":"codex-tui"`, `"source":"cli"`, `"history_mode":"` + form + `"`, `"cli_version":"0.171.0"`} {
				if !bytes.Contains(first, []byte(want)) {
					t.Errorf("the first line has no %s", want)
				}
			}
			if numbered := bytes.Contains(raw, []byte(`"ordinal":1`)); numbered != (form == "paginated") {
				t.Errorf("lines with a number: %v", numbered)
			}

			// Somebody else adds a turn: this Codex does not know it, the next one does.
			f, err := os.OpenFile(a.File, os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = f.WriteString(`{"timestamp":"2026-12-26T10:00:00.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"from elsewhere"}]}}` + "\n")
			f.Close()
			if a = c.do("say another"); slices.Contains(a.Known, "from elsewhere") || len(a.Known) != 4 {
				t.Errorf("an open Codex knows %q", a.Known)
			}
			if _, other := typeCodex(t, home, "--resume", a.SessionID); other.OK || !strings.Contains(other.Error, "in use by another Codex") {
				t.Errorf("a second one beside it: %+v", other)
			}
			if a = c.do("nonsense"); a.OK || a.Error == "" {
				t.Errorf("an unknown command: %+v", a)
			}
			a = c.do("close")
			if err := c.cmd.Wait(); err != nil || !typedFree(t, home, lock) {
				t.Errorf("after close: %v", err)
			}

			c, a = typeCodex(t, home, "--resume", a.SessionID)
			if want := []string{"a word", "heard a word", "from elsewhere", "another", "heard another"}; !slices.Equal(a.Known, want) {
				t.Errorf("opened again it knows %q", a.Known)
			}
			if a = c.do("leave open"); a.Known[len(a.Known)-1] != "leave open" {
				t.Errorf("an open turn: %q", a.Known)
			}
			_ = c.cmd.Process.Kill()
			_ = c.cmd.Wait()
			if _, err := os.Stat(filepath.Join(home, "thread-writer-locks", lock)); err != nil || !typedFree(t, home, lock) {
				t.Errorf("a killed one leaves a lock file that nobody holds: %v", err)
			}
			if raw, err = os.ReadFile(a.File); err != nil || !bytes.Contains(raw, []byte(`"leave open"`)) || bytes.Contains(raw, []byte("heard leave open")) {
				t.Errorf("the words of an open turn: %v", err)
			}
		})
	}
}

// The background server of a real Codex keeps the lock for a while after the terminal closed.
func TestTypedCodexKeepsItsLock(t *testing.T) {
	home := filepath.Join(t.TempDir(), ".codex")
	c, _ := typeCodex(t, home)
	c.do("say a word")
	a := c.do("close 3000")
	if !a.OK || typedFree(t, home, a.SessionID+".lock") {
		t.Fatalf("free at once: %+v", a)
	}
	for end := time.Now().Add(30 * time.Second); !typedFree(t, home, a.SessionID+".lock"); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("never free")
		}
	}
	if err := c.cmd.Wait(); err != nil {
		t.Error(err)
	}
}

func TestTypedCodexWithoutAFile(t *testing.T) {
	home := filepath.Join(t.TempDir(), ".codex")
	c, a := typeCodex(t, home, "--resume", "01900000-0000-7000-8000-000000000001")
	if err := c.cmd.Wait(); a.OK || a.Error == "" || err == nil || c.cmd.ProcessState.ExitCode() != 1 {
		t.Errorf("%+v %v", a, err)
	}
}
