// Command lunafold is the laptop daemon, the cloud machine runner and the CLI (README §6.3 A3).
package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/keeper"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/cli"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/daemon"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/power"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/secrets"
)

// version is set at build time: -ldflags "-X main.version=<semver>".
var version = "0.0.0-dev"

func main() {
	proc.StayAwake()
	if filepath.Base(os.Args[0]) == contract.JobShellName { // the wrapper of an agent's commands: nothing else is set up
		os.Exit(keeper.Main(os.Args[1:]))
	}
	if daemon.EnvCall(os.Args[1:], os.Stdout) { // the owner's shell called it, for his environment
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	home, _ := os.UserHomeDir()
	exe, err := os.Executable()
	if err == nil {
		if resolved, rerr := filepath.EvalSymlinks(exe); rerr == nil {
			exe = resolved
		}
	}
	var store contract.SecretStore = secrets.Default(config.PathsIn(filepath.Join(home, ".lunafold")).SecretsDir)
	var client *http.Client
	if len(os.Args) < 2 || os.Args[1] != "version" { // version reads no secret and no network
		if store, client, err = testHooks(os.Environ(), os.Stderr, store, secretFreeCommand(os.Args[1:])); err != nil {
			fmt.Fprintf(os.Stderr, "lunafold: %s\n", err)
			os.Exit(2)
		}
	}
	env := cli.Env{Args: os.Args[1:], Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Environ: os.Environ(), Home: home,
		Version: version, Executable: exe, Components: components(), Review: review(), HTTPClient: client,
		Secrets: store, ReadSecret: readSecret, Interactive: term.IsTerminal(int(os.Stdin.Fd())), Live: term.IsTerminal(int(os.Stdout.Fd())),
		Command: runCommand, RunInput: runInput, StartPower: power.Start}
	code := cli.Run(ctx, env)
	stop()
	os.Exit(code)
}

// readSecret reads a line without echo from the terminal.
func readSecret(prompt string) (string, error) {
	fmt.Fprint(os.Stderr, prompt)
	b, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	return string(b), err
}

func runCommand(ctx context.Context, name string, args ...string) (string, error) {
	out, err := proc.Command(ctx, name, args...).Output()
	return string(out), err
}

func runInput(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
	// ssh gets the time to give the terminal back as it was: it turns the echo off for a password.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 5 * time.Second
	return cmd.Run()
}
