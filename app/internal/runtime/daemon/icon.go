package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
)

// IconUntilEOF is the word with which the daemon of a Mac and the supervisor of a PC start `lunafold tray` as the icon: that ends when
// its input does.
const IconUntilEOF = "--until-eof"

// keepIcon keeps Lunafold's icon on a Mac for as long as this daemon runs, as the supervisor of a PC does (Supervise). One that
// crashed starts again; one that the person quit stays away until bringIcon or the next daemon. end returns once the icon is gone.
func (d *Daemon) keepIcon(ctx context.Context) (end func()) {
	if !d.opts.Icon {
		return func() {}
	}
	out, err := os.OpenFile(d.opts.Paths.OutLog, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		d.log.Warn("no icon", "error", err.Error())
		return func() {}
	}
	s := &supervisor{now: time.Now, ending: func() bool { return false }, sleep: sleepCtx,
		say: func(format string, a ...any) { d.log.Warn(fmt.Sprintf(format, a...)) }}
	s.run = func(ctx context.Context, name string) int {
		cmd := proc.Command(ctx, d.opts.Executable, name, IconUntilEOF)
		cmd.Stdout, cmd.Stderr, cmd.Env = out, out, iconEnv(d.env(), d.opts.Home, d.opts.TestHooks)
		in, err := cmd.StdinPipe() // the icon ends when this end is gone, which the system sees to when this program is killed
		if err == nil {
			cmd.Cancel, cmd.WaitDelay = in.Close, contract.DaemonLockRetryMs*time.Millisecond
			err = cmd.Start()
		}
		if err != nil {
			s.say("lunafold %s did not start: %v", name, err)
			return -1
		}
		_ = cmd.Wait()
		return cmd.ProcessState.ExitCode()
	}
	d.iconBack = make(chan struct{})
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			s.keep(ctx, "tray", 0) // 0: its person quit it
			select {
			case <-ctx.Done():
				return
			case <-d.iconBack:
			}
		}
	}()
	return func() {
		cancel()
		<-done
		_ = out.Close()
	}
}

// bringIcon brings back the icon that somebody quit, for `lunafold tray`. One that is there, or about to come again, stays as it is.
func (d *Daemon) bringIcon() error {
	if d.opts.Icon {
		select {
		case d.iconBack <- struct{}{}:
		default:
		}
		return nil
	}
	if _, err := os.Stat(d.opts.Paths.Supervisor); err == nil { // the icon of a PC is the supervisor's
		release, err := lockDaemon(d.opts.Paths.Supervisor)
		if errors.Is(err, ErrAlreadyRunning) {
			return os.WriteFile(d.opts.Paths.IconMark, nil, 0o600)
		}
		if err == nil {
			release()
		}
	}
	return contract.NewError(contract.CodeNotSupported, "this daemon has no icon")
}

// iconEnv is what the icon gets of the daemon's environment. An agent's command can have started the daemon, and the icon opens
// the page of the hub with a code: so it finds only the programs of the system, and nothing else that was set comes along.
func iconEnv(env []string, home string, testHooks bool) []string {
	out := []string{"HOME=" + home, "PATH=/usr/bin:/bin:/usr/sbin:/sbin"}
	for _, kv := range env {
		switch name, _, _ := strings.Cut(kv, "="); name {
		case "USER", "LOGNAME", "TMPDIR", "LANG", "LC_ALL", "LC_CTYPE":
			out = append(out, kv)
		default:
			if testHooks && strings.HasPrefix(name, "LUNAFOLD_TEST_") {
				out = append(out, kv)
			}
		}
	}
	return out
}
