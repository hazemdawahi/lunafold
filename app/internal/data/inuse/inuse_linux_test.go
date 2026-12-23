package inuse

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// data.md §5.7: root in a container cannot see what the agent's processes hold, and that is an error, never "nobody". A
// thread with the agent's identity can, and the runner's other threads stay root.
func TestLookAsTheAgent(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root in a container with Docker's default rights: TestInAContainer")
	}
	p := project(t)
	agent(t, filepath.Join(p, "data"), "")
	if open, err := read(context.Background(), 1000, p); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("as root: %+v, %v; want a refusal", open, err)
	}
	for range 20 {
		if got := used(t, p); len(got) != 1 || !got[0].Folder {
			t.Fatalf("as the agent: %+v", got)
		}
	}
	if u, _ := unix.SetfsuidRetUid(-1); u != 0 {
		t.Errorf("a thread of the runner is still user %d", u)
	}
	if err := os.WriteFile(filepath.Join(t.TempDir(), "root's"), nil, 0o600); err != nil {
		t.Error(err)
	}
}

// A process without the right to change its identity says so.
func TestLookWithoutTheRight(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may")
	}
	if open, err := Look(os.Getuid()+1, os.Getgid())(context.Background(), t.TempDir()); !contract.IsCode(err, contract.CodeForbidden) {
		t.Errorf("%+v, %v", open, err)
	}
}

// A program that lets nobody look, such as ssh-agent, does not make every folder look used for as long as it runs.
func TestLookPastAMuteProgram(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p := project(t)
	cmd := agent(t, filepath.Join(p, "data"), muteEnv+"=1 exec '"+self+"'")
	if _, err := os.Readlink(fmt.Sprintf("/proc/%d/cwd", cmd.Process.Pid)); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("the program lets us look: %v", err)
	}
	if got := used(t, p); len(got) != 0 {
		t.Errorf("%+v", got)
	}
}

// The kernel also refuses a program with a right or a group that the look has not: the manager that systemd runs for each user, a
// shell of `newgrp docker`. Neither makes every folder look used. A look that is refused all there is has failed, but not when
// they have more rights: on a computer where nobody is logged in there is nobody else.
func TestLookPastOtherRights(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root to start one: TestInAContainer")
	}
	for how, c := range map[string]struct {
		change func(*syscall.SysProcAttr)
		alone  error
	}{
		"a right": {func(a *syscall.SysProcAttr) { a.AmbientCaps = []uintptr{unix.CAP_CHOWN} }, nil}, // the look gave it up with its user (setfsuid(2))
		"a group": {func(a *syscall.SysProcAttr) { a.Credential.Gid++ }, fs.ErrPermission},
	} {
		t.Run(how, func(t *testing.T) {
			p := project(t)
			agent(t, filepath.Join(p, "other"), "", c.change)
			if open, err := Look(agentUID, agentGID)(context.Background(), p); len(open) != 0 || !errors.Is(err, c.alone) {
				t.Errorf("nothing else is there: %+v, %v; want %v", open, err, c.alone)
			}
			agent(t, filepath.Join(p, "data"), "")
			if got := used(t, p); len(got) != 1 || got[0].Path != filepath.Join(p, "data") {
				t.Errorf("beside a program that lets us look: %+v", got)
			}
		})
	}
}

const muteEnv = "LUNAFOLD_TEST_INUSE_MUTE"

func init() {
	if os.Getenv(muteEnv) != "" {
		if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
			panic(err)
		}
		fmt.Println("ready")
		time.Sleep(time.Hour)
	}
}
