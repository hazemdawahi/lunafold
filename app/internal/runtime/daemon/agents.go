package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/agents/manager"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// keepAgents gives the node its keeper of the agents that the owner added (agents.md §3.12).
func (d *Daemon) keepAgents(clock contract.Clock) {
	n, o := d.Node, d.opts
	keep := func(keys []string) {
		if err := n.Tokenizer.SetSecrets(keys); err != nil {
			d.log.Error("an agent's key may go out with a chat", "error", err.Error())
		}
	}
	window := openTerminal
	if o.TestHooks {
		window = noteWindow
	}
	d.agents = manager.New(manager.Options{Folders: manager.OnComputer(o.Paths.Root, o.Paths.StateDir), Role: contract.DeviceLaptop,
		First: n.Adapter.Kind(), Home: o.Home, Path: os.Getenv("PATH"), Version: o.Version, Text: n.RedactText,
		Spaces: func() []string {
			var roots []string
			for _, s := range d.spaces() {
				roots = append(roots, s.Path)
			}
			return roots
		},
		Keys: manager.KeysFrom(o.Secrets, keep), Node: n, Worked: n.Engine.ClearAuthFailureOf, Changed: n.Engine.RefreshStatus,
		Handover: n.Engine.BuildHandover,
		Window:   func(ctx context.Context, args []string) error { return window(ctx, o.Paths.RunDir, args) },
		ServerOf: func(deviceID string) (string, bool) { return ServerOf(o.Paths, deviceID) },
		Clock:    clock, Logger: d.log.With("component", "agents")})
	n.Keep(d.agents)
}

// ServerOf is the address with which this computer added the server of that device id, as setup wrote it down.
func ServerOf(p config.Paths, deviceID string) (host string, ok bool) {
	var state struct {
		Own struct{ Host, DeviceID string }
	}
	b, err := ownfile.Read(filepath.Join(p.Root, "setup-state.json"))
	if err != nil || json.Unmarshal(b, &state) != nil || deviceID == "" || state.Own.DeviceID != deviceID {
		return "", false
	}
	host = state.Own.Host
	return host, host != "" && !strings.HasPrefix(host, "-") // ssh would read that as an option
}

// noteWindow stands in for a terminal window under the test hooks: what would run in it is one line of windows.jsonl.
func noteWindow(_ context.Context, dir string, args []string) error {
	line, err := json.Marshal(args)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, "windows.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}
