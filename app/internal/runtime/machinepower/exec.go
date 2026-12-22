package machinepower

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// run runs a provider's tool and returns what it printed. There is no shell, no input and no terminal, and the tool's
// whole session ends with it or at the limit (power.md §5.3). An error is a contract.PowerError with the class of the
// tool's words; the log gets none of them.
func (r *Runner) run(ctx context.Context, p contract.HostProvider, a contract.PowerAction, tool string, args []string) ([]byte, error) {
	file, err := r.program(tool)
	if err != nil {
		return nil, err
	}
	limit := r.readLimit
	if a == contract.PowerStart || a == contract.PowerStop || a == makeKey {
		limit = r.commandLimit
	}
	ctx, end := context.WithTimeout(ctx, limit)
	defer end()
	stdout, stderr := output{end: end}, output{end: end}
	cmd := exec.CommandContext(ctx, file, args...)
	cmd.Args[0] = tool // a program behind a link may go by the name it is called with
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = "/", r.environment(a), &stdout, &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = r.grace
	began := time.Now()
	err = cmd.Run()
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // what it left behind
	}
	switch {
	case stdout.over || stderr.over:
		err = contract.PowerError{Class: contract.PowerFailed, Message: "it printed too much"}
	case errors.Is(err, exec.ErrWaitDelay) && ctx.Err() == nil:
		err = nil // it ended well, and only something that it left behind kept the output open
	case err == nil:
	case ctx.Err() != nil:
		err = contract.PowerError{Class: contract.PowerTimeout}
	case cmd.ProcessState == nil: // it did not start
		err = contract.PowerError{Class: contract.PowerNoTool, Message: err.Error()}
	default:
		err = r.refusal(p, stdout.text.String(), stderr.text.String())
	}
	r.o.Log.Info("ran a provider's tool", "provider", p, "action", a, "class", classOf(err), "exit", cmd.ProcessState.ExitCode(),
		"ms", time.Since(began).Milliseconds())
	if err != nil {
		return nil, err
	}
	return stdout.text.Bytes(), nil
}

// output keeps what a tool prints, up to powerOutputMaxBytes; more ends the run.
type output struct {
	text bytes.Buffer
	end  func()
	over bool
}

func (o *output) Write(p []byte) (int, error) {
	if o.over = o.over || o.text.Len()+len(p) > contract.PowerOutputMaxBytes; o.over {
		o.end()
		return len(p), nil // the tool can still end by itself
	}
	return o.text.Write(p)
}

// refusal is the error of a tool that ended with a failure: the class of its words, and the words themselves from its
// own word for an error on, in one line, without secrets, and cut. Of its output only doctl's error is taken, which is
// JSON there (power.md §5.3, rule 6).
func (r *Runner) refusal(p contract.HostProvider, stdout, stderr string) error {
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	text := lines[len(lines)-1]
	for _, mark := range []string{"ERROR: ", "[ERROR]: ", "hcloud: "} {
		if i := strings.LastIndex(stderr, mark); i >= 0 {
			text = stderr[i+len(mark):]
		}
	}
	var doctl struct{ Errors []struct{ Detail string } }
	if json.Unmarshal([]byte(stdout), &doctl) == nil && len(doctl.Errors) > 0 {
		text = doctl.Errors[0].Detail
	}
	text = strings.Map(func(c rune) rune {
		if unicode.IsPrint(c) {
			return c
		}
		return ' '
	}, text)
	words := []rune(r.o.Redact(strings.Join(strings.Fields(text), " ")))
	return contract.PowerError{
		Class: contract.ClassifyPower(p, stderr+"\n"+stdout), Message: string(words[:min(len(words), contract.PowerMessageMaxChars)]),
	}
}
