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
		Book: d.book, Refusals: &d.unsigned,
		Tell: func(ctx context.Context, m *contract.JobEndedSignedMsg) error {
			_, err := d.Node.WS.Call(ctx, m)
			return err
		}})
}

// jobCall is Host.Shell: this program under the name lunafold-sh, as the owner, away from every signal for the daemon and
// without a window. The daemon's own variables stay out of a job.
func (d *Daemon) jobCall(ctx context.Context, stdin io.Reader, args ...string) *exec.Cmd {
	self, _ := os.Executable()
	cmd := exec.CommandContext(ctx, talks(cmp.Or(d.opts.Executable, self)), args...)
	cmd.Args[0], cmd.Stdin, cmd.WaitDelay = contract.JobShellName, stdin, time.Second
	cmd.Env = slices.DeleteFunc(slices.Clone(d.env()), func(kv string) bool { name, _, _ := strings.Cut(kv, "="); return ours(name) })
	cmd.SysProcAttr = apart()
	return cmd
}
