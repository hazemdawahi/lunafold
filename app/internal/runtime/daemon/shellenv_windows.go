package daemon

import (
	"context"
	"errors"
	"io"
	"log/slog"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// EnvCall is the call of a shell's environment: no shell is asked here.
func EnvCall([]string, io.Writer) bool { return false }

// shellEnv is the environment that a new terminal of the signed-in person would have (config.md §7). It is asked for each
// command and kept nowhere, and no log, error or message has a word of it.
type shellEnv struct {
	own func() []string // the daemon's environment, which is as old as the sign-in
	log *slog.Logger
	ask func() ([]string, error)
	hidden
}

// plainWord is the first line of the output of a command that does not have it.
const plainWord = "[Lunafold: Windows did not give your current variables, so this runs with the ones of your last sign-in.]"

func newShellEnv(_, _ string, own func() []string, _ contract.Clock, log *slog.Logger) *shellEnv {
	return &shellEnv{own: own, log: log, ask: userEnv}
}

func (*shellEnv) until(context.Context) {}

// get returns the environment for a command. asked is false when Windows gave none: then it is the daemon's own.
func (e *shellEnv) get(ctx context.Context) (env []string, asked bool, err error) {
	if ctx.Err() != nil {
		return nil, false, ctx.Err()
	}
	got, err := e.ask()
	if err == nil && len(got) == 0 {
		err = errors.New("it is empty")
	}
	if err != nil {
		e.log.Warn("Windows gave no environment", "error", err.Error())
		got = e.own()
	}
	env = forCommand(got)
	e.hide(env)
	return env, err == nil, nil
}

// userEnv asks Windows for the variables of this user and of the system as the registry has them now. For that the token has
// to be one that may be duplicated, which that of GetCurrentProcessToken is not.
// https://learn.microsoft.com/en-us/windows/win32/api/userenv/nf-userenv-createenvironmentblock
func userEnv() ([]string, error) {
	var me windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY|windows.TOKEN_DUPLICATE, &me); err != nil {
		return nil, err
	}
	defer me.Close()
	return me.Environ(false)
}
