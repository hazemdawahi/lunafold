package cli

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/joining"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/runner"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// runRunnerTrust is `lunafold runner keys` and `lunafold runner trust`, which the owner's computer runs over its own SSH
// (trust.md §17). Each answers one line of JSON; nothing in it is a secret. again is `runner keys --new`: that computer removed
// this server, which has not heard of it.
func runRunnerTrust(e *Env, what string, again bool) error {
	data := e.getenv(runner.EnvData)
	if data == "" {
		data = "/data"
	}
	state := filepath.Join(data, "state")
	d := signing.Open(state)
	if what == "keys" {
		of := signing.ServerKeys // also those of a server that was removed: new ones
		if again {
			of = signing.RenewKeys
		}
		keys, err := of(state)
		if err != nil {
			return err
		}
		host := e.getenv(runner.EnvHostName)
		if host == "" {
			host, _ = os.Hostname()
		}
		k := contract.RunnerKeys{V: 1, Day: keys.Day(), Seal: keys.Seal(), Hostname: host}
		if d.Me() != "" {
			k.Workspace, k.Device = d.Workspace(), d.Me()
		}
		return e.printLine(k)
	}
	text, err := io.ReadAll(io.LimitReader(e.Stdin, contract.TrustAnswerMaxBytes))
	if err == nil {
		err = joining.TakeList(state, text)
	}
	if no := new(signing.DroppedError); errors.As(err, &no) {
		if err := e.printLine(contract.RunnerTrustAnswer{Reason: "dropped", Name: no.Name}); err != nil {
			return err
		}
		return exitStatus(exitError)
	}
	if errors.Is(err, joining.ErrNotMe) || errors.Is(err, joining.ErrForm) || errors.Is(err, joining.ErrOlder) {
		if err := e.printLine(contract.RunnerTrustAnswer{Reason: err.Error()}); err != nil {
			return err
		}
		return exitStatus(exitError)
	}
	if err != nil {
		return err
	}
	return e.printLine(contract.RunnerTrustAnswer{OK: true})
}

// printLine writes v as one line of JSON, for a program that reads it.
func (e *Env) printLine(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	e.printf("%s\n", b)
	return nil
}
