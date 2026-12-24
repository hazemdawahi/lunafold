package claude

import (
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
)

// startProcess starts the adapter argv in dir in a job of its own (D-428), without a window and with
// its stderr in logf, which its Wait closes.
func (a *Adapter) startProcess(argv []string, dir string, env []string, logf *os.File) (contract.AgentProcess, error) {
	fail := func(err error, open ...*os.File) (contract.AgentProcess, error) {
		for _, f := range open {
			f.Close()
		}
		return nil, contract.Errorf(contract.CodeAgentStartFailed, "start %s: %v", argv[0], err)
	}
	childIn, stdin, err := os.Pipe()
	if err != nil {
		return fail(err, logf)
	}
	stdout, childOut, err := os.Pipe()
	if err != nil {
		return fail(err, logf, childIn, stdin)
	}
	job, err := proc.StartJob(argv, dir, env, childIn, childOut, logf)
	childIn.Close()
	childOut.Close()
	if err != nil {
		return fail(err, logf, stdin, stdout)
	}
	return &process{job: job, stdin: stdin, stdout: stdout, log: logf}, nil
}

// process is a running adapter in its job.
type process struct {
	job                *proc.Job
	stdin, stdout, log *os.File
}

func (p *process) Stdin() io.WriteCloser { return p.stdin }
func (p *process) Stdout() io.ReadCloser { return p.stdout }
func (p *process) Pid() int              { return p.job.Pid }

// Wait leaves stdout to its reader, who reads it to its end: no writer is left once the job is over.
func (p *process) Wait() error {
	err := p.job.Wait()
	p.stdin.Close()
	p.log.Close()
	return err
}

// Signal ends the job for the signals that end a process group elsewhere. Nothing in it could act on
// one: Windows has no signals between processes.
func (p *process) Signal(sig os.Signal) error {
	if sig != syscall.SIGTERM && sig != syscall.SIGKILL {
		return contract.Errorf(contract.CodeInvalidRequest, "unsupported signal %v", sig)
	}
	return p.Kill()
}

func (p *process) Kill() error {
	if err := p.job.Kill(); err != nil {
		return contract.Errorf(contract.CodeInternal, "end the agent's job: %v", err)
	}
	return nil
}

// apart gives cmd, whose SysProcAttr is set, no window: a daemon has no console that it could share (D-428).
func apart(cmd *exec.Cmd) { cmd.SysProcAttr.CreationFlags |= windows.CREATE_NO_WINDOW }

// askToStop changes nothing: no program can be asked here, so the end of cmd's context ends it.
func askToStop(*exec.Cmd) {}

// The rest is a server's tool setup (SetupTools), and a server runs Linux.

func (a *Adapter) asAgentUser(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{} }

func ownGroup(*exec.Cmd) {}

func killGroup(int, time.Duration) {}
