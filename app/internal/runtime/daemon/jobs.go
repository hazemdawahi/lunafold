//go:build !windows

package daemon

import (
	"cmp"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/jobhost"
)

// newJobs makes the Host of this computer's kept commands (jobs.md §10, §12), before the node. The daemon runs as their
// owner, so it reads their folder itself. The first job makes that folder: until then the Host finds nothing and starts
// nothing.
func (d *Daemon) newJobs(clock contract.Clock) *jobhost.Host {
	dir, log := filepath.Join(d.opts.Paths.Root, "jobs"), d.log.With("component", "jobs")
	return jobhost.New(jobhost.Options{Dir: dir, Shell: d.jobCall, Spaces: d.spaces, Clock: clock, Log: log,
		Store: store.New(dir, store.Options{Log: log, Fresh: func() (secrets, spaces []string) {
			if token, _ := d.currentToken(context.Background()); token != "" {
				secrets = append(secrets, token)
			}
			if d.commands != nil { // what a start gave its command (§13.7)
				secrets = append(secrets, d.commands.shell.secrets()...)
			}
			for _, s := range d.spaces() {
				spaces = append(spaces, s.Path)
			}
			return secrets, spaces
		}}),
		Send: func() { d.Node.Engine.RefreshStatus() },
		Tell: func(ctx context.Context, m *contract.JobEndedMsg) error {
			_, err := d.Node.WS.Call(ctx, m)
			return err
		}})
}

// jobCall is Host.Shell: this program under the name lunafold-sh, as the owner, in a session of its own, so that no signal for
// the daemon reaches it. The daemon's own variables stay out of a job.
func (d *Daemon) jobCall(ctx context.Context, stdin io.Reader, args ...string) *exec.Cmd {
	self, _ := os.Executable()
	cmd := exec.CommandContext(ctx, cmp.Or(d.opts.Executable, self), args...)
	cmd.Args[0], cmd.Stdin, cmd.WaitDelay = contract.JobShellName, stdin, time.Second
	cmd.Env = slices.DeleteFunc(slices.Clone(d.env()), func(kv string) bool { return strings.HasPrefix(kv, "LUNAFOLD_") })
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd
}
