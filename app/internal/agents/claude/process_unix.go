//go:build !windows

package claude

import (
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// startProcess starts the adapter argv in dir in its own process group, on a machine whose runner
// is root as the agent user, with its stderr in logf, which its Wait closes.
func (a *Adapter) startProcess(argv []string, dir string, env []string, logf *os.File) (contract.AgentProcess, error) {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir, cmd.Env, cmd.Stderr = dir, env, logf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if uid, gid, ok := a.agentUser(); ok {
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		logf.Close()
		return nil, contract.Errorf(contract.CodeAgentStartFailed, "stdin: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		logf.Close()
		return nil, contract.Errorf(contract.CodeAgentStartFailed, "stdout: %v", err)
	}
	if err := cmd.Start(); err != nil {
		logf.Close()
		return nil, contract.Errorf(contract.CodeAgentStartFailed, "start %s: %v", argv[0], err)
	}
	return &process{cmd: cmd, stdin: stdin, stdout: stdout, log: logf}, nil
}

// process is a running adapter in its own process group.
type process struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	log    *os.File
}

func (p *process) Stdin() io.WriteCloser { return p.stdin }
func (p *process) Stdout() io.ReadCloser { return p.stdout }
func (p *process) Pid() int              { return p.cmd.Process.Pid }

// Wait returns once the whole process group is gone, since the adapter's claude can outlive it
// (agents.md §2.3): it would work on beside the session's next agent. An adapter that ended in order
// has told its claude to end; one that crashed has not.
func (p *process) Wait() error {
	err := p.cmd.Wait()
	if pid := p.Pid(); err != nil || !groupEnds(pid, machineSetupKillGrace) {
		_ = p.Signal(syscall.SIGTERM)
		killGroup(pid, machineSetupKillGrace)
	}
	p.log.Close()
	return err
}

func (p *process) Signal(sig os.Signal) error {
	s, ok := sig.(syscall.Signal)
	if !ok {
		return contract.Errorf(contract.CodeInvalidRequest, "unsupported signal %v", sig)
	}
	if err := syscall.Kill(-p.cmd.Process.Pid, s); err != nil && err != syscall.ESRCH {
		return contract.Errorf(contract.CodeInternal, "signal process group: %v", err)
	}
	return nil
}

func (p *process) Kill() error { return p.Signal(syscall.SIGKILL) }

// asAgentUser runs cmd as the agent user (luna) when the runner is root; cmd.SysProcAttr is set.
func (a *Adapter) asAgentUser(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{}
	if os.Getuid() == 0 {
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: uint32(a.opts.AgentUID), Gid: uint32(a.opts.AgentGID)}
	}
}

// ownGroup gives cmd, whose SysProcAttr is set, a process group of its own, which gets SIGTERM when
// cmd's context ends.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr.Setpgid = true
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
}

// apart keeps cmd, whose SysProcAttr is set, out of reach of a stop signal to Lunafold's process group and
// of a terminal's Ctrl-C.
func apart(cmd *exec.Cmd) { cmd.SysProcAttr.Setsid = true }

// askToStop has the end of cmd's context ask the program to stop; WaitDelay kills it.
func askToStop(cmd *exec.Cmd) {
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
}

// killGroup waits up to grace for the process group pgid, sent SIGTERM, to end, then SIGKILLs what
// is left. Its ID cannot be reused while the group has a member.
func killGroup(pgid int, grace time.Duration) {
	if !groupEnds(pgid, grace) {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
		groupEnds(pgid, grace)
	}
}

// groupEnds waits up to max for the process group pgid, whose first process has been waited for, to
// end. In a server's container this process is the first one of the system, so what a group leaves
// behind is its child and counts until it is waited for.
func groupEnds(pgid int, max time.Duration) bool {
	for deadline := time.Now().Add(max); ; time.Sleep(20 * time.Millisecond) {
		_, _ = syscall.Wait4(-pgid, nil, syscall.WNOHANG, nil)
		if syscall.Kill(-pgid, 0) != nil {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
	}
}
