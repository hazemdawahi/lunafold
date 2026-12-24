//go:build !windows

package codex

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// On a machine the agent can put anything where a session's file was. A pipe that nobody writes to stops nothing.
func TestRolloutOpenOfAPipe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pipe")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if f, _, err := rolloutOpen(path); err == nil {
		f.Close()
		t.Error("a pipe was opened as a session")
	}
}

// A session that Lunafold made is a terminal's too while another program holds Codex's lock on it.
func TestSessionKindWhileOpen(t *testing.T) {
	h := testFilesAt(t)
	h.write(testFilesName(testFilesSid), testFilesNew(false, testFilesSid, testFilesCwd).String())
	lock, err := os.Open(h.write("thread-writer-locks/"+testFilesSid+".lock", ""))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	for _, c := range []struct {
		how  int
		want contract.RunnerKind
	}{{syscall.LOCK_EX, contract.RunnerTUI}, {syscall.LOCK_UN, contract.RunnerACP}} {
		if err := syscall.Flock(int(lock.Fd()), c.how); err != nil {
			t.Fatal(err)
		}
		if got := h.a.SessionKind(t.Context(), testFilesSid); got != c.want {
			t.Errorf("%s, want %s", got, c.want)
		}
	}
}
