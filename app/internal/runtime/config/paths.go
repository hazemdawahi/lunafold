// Package config reads and writes the laptop's ~/.lunafold directory (config.md §1).
package config

import (
	"fmt"
	"os"
	"path/filepath"
)

// Paths are the files of one ~/.lunafold directory.
type Paths struct {
	Root       string // ~/.lunafold (0700)
	ConfigFile string // config.json (0600)
	RunDir     string // run/ (0700)
	Socket     string // run/daemon.sock
	Lock       string // run/daemon.lock: held by the running daemon (D-187)
	Supervisor string // run/supervisor.lock: held by the running supervisor (Windows, D-427)
	StopMark   string // run/supervisor.stop: tells that supervisor to end (D-869)
	IconMark   string // run/supervisor.icon: tells it to bring back the icon that somebody quit (D-1615)
	StateDir   string // state/ (0700)
	LogDir     string // logs/
	LogFile    string // logs/daemon.log
	OutLog     string // logs/daemon.out.log: output of a daemon `lunafold daemon start` started itself
	SecretsDir string // secrets/ (0700): the device token on Linux (D-189)
}

// PathsIn returns the layout under root.
func PathsIn(root string) Paths {
	return Paths{
		Root:       root,
		ConfigFile: filepath.Join(root, "config.json"),
		RunDir:     filepath.Join(root, "run"),
		Socket:     filepath.Join(root, "run", "daemon.sock"),
		Lock:       filepath.Join(root, "run", "daemon.lock"),
		Supervisor: filepath.Join(root, "run", "supervisor.lock"),
		StopMark:   filepath.Join(root, "run", "supervisor.stop"),
		IconMark:   filepath.Join(root, "run", "supervisor.icon"),
		StateDir:   filepath.Join(root, "state"),
		LogDir:     filepath.Join(root, "logs"),
		LogFile:    filepath.Join(root, "logs", "daemon.log"),
		OutLog:     filepath.Join(root, "logs", "daemon.out.log"),
		SecretsDir: filepath.Join(root, "secrets"),
	}
}

// DefaultPaths is PathsIn($HOME/.lunafold).
func DefaultPaths() (Paths, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Paths{}, fmt.Errorf("config: home directory: %w", err)
	}
	return PathsIn(filepath.Join(home, ".lunafold")), nil
}

// EnsureDirs creates the private directories (PrivateDir) and tightens existing ones.
func (p Paths) EnsureDirs() error {
	for _, d := range []string{p.Root, p.RunDir, p.StateDir, p.LogDir} {
		if err := PrivateDir(d); err != nil {
			return fmt.Errorf("config: %w", err)
		}
	}
	return nil
}
