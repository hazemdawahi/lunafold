package daemon

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// openTerminal opens a terminal window on this computer in which this program runs with args. dir is a private folder.
func openTerminal(ctx context.Context, dir string, args []string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	argv := windowCommand(runtime.GOOS, os.Getenv, exec.LookPath, filepath.Join(dir, "sign-in.command"), append([]string{self}, args...))
	if argv == nil {
		return contract.Errorf(contract.CodeNotSupported, "no terminal window opens here: run `lunafold %s`", strings.Join(args, " "))
	}
	if runtime.GOOS == "darwin" {
		if err := config.WriteFileAtomic(argv[len(argv)-1], windowScript(append([]string{self}, args...)), 0o700); err != nil {
			return err
		}
	}
	cmd := exec.CommandContext(context.WithoutCancel(ctx), argv[0], argv[1:]...)
	if err := cmd.Start(); err != nil {
		return contract.Errorf(contract.CodeNotSupported, "no terminal window opens here: %v", err)
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	select {
	case err = <-ended: // open and most terminals hand the window over and end
		if err != nil {
			return contract.Errorf(contract.CodeNotSupported, "no terminal window opens here: %v", err)
		}
	case <-time.After(contract.AgentFollowUpMs * time.Millisecond): // the terminal itself runs
	}
	return nil
}

// windowScript is the file that a Mac's Terminal runs: it takes no command line of its own.
func windowScript(argv []string) []byte {
	return []byte("#!/bin/sh\nclear\nexec " + quoted(argv) + "\n")
}

func quoted(argv []string) string {
	out := make([]string, len(argv))
	for i, a := range argv {
		out[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return strings.Join(out, " ")
}

// windowCommand is what opens a window on such a system, nil where none can. script is the Mac's file.
func windowCommand(goos string, getenv func(string) string, find func(string) (string, error), script string, argv []string) []string {
	if goos == "darwin" {
		return []string{"/usr/bin/open", "-a", "Terminal", script}
	}
	if getenv("DISPLAY") == "" && getenv("WAYLAND_DISPLAY") == "" {
		return nil
	}
	for _, t := range [][]string{{"x-terminal-emulator", "-e"}, {"gnome-terminal", "--"}, {"konsole", "-e"}, {"xfce4-terminal", "-x"}, {"kitty"}, {"alacritty", "-e"}, {"xterm", "-e"}} {
		if file, err := find(t[0]); err == nil {
			return append(append([]string{file}, t[1:]...), argv...)
		}
	}
	return nil
}
