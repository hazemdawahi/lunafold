package cli

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/manager"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/daemon"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// checkNames are the checks as a person reads them. --json keeps their ids.
var checkNames = map[string]string{"config": "settings", "config.overrides": "settings", "keychain": "key", "daemon": "program", "router": "hub", "space_fs": "folder", "machine": "computer"}

func runDoctor(ctx context.Context, e *Env, args []string) error {
	f, pos, err := flags(args)
	if err != nil {
		return err
	}
	if err := onlyFlags(f, "json"); err != nil {
		return err
	}
	if len(pos) != 0 {
		return usageError{"unexpected arguments"}
	}
	rctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	checks, err := e.client().Doctor(rctx)
	if errors.Is(err, control.ErrDaemonDown) {
		checks = e.localDoctor(ctx)
	} else if err != nil {
		return err
	}
	if _, ok := f["json"]; ok {
		if err := e.printJSON(contract.DoctorResponse{Checks: checks}); err != nil {
			return err
		}
	} else {
		said := map[string]bool{}
		for _, c := range checks {
			if said[c.Message] { // a computer that was taken off: its place and its hub say the same
				continue
			}
			said[c.Message] = true
			mark := "ok  "
			if !c.OK {
				mark = strings.ToUpper(c.Severity)
			}
			e.printf("%-5s %-9s %s\n", mark, cmp.Or(checkNames[c.ID], c.ID), statustext.Safe(c.Message))
			if !c.OK && c.Fix != nil {
				e.printf("      fix: %s\n", *c.Fix)
			}
		}
	}
	for _, c := range checks {
		if !c.OK && c.Severity == "error" {
			return errSilent
		}
	}
	return nil
}

// localDoctor runs the checks from disk when the daemon is down.
func (e *Env) localDoctor(ctx context.Context) []contract.DoctorCheck {
	p := e.paths()
	in := daemon.DoctorInput{BackgroundOnly: e.backgroundOnly(), Sleeping: e.sleeping(), Secrets: e.Secrets, Probes: daemon.DoctorProbes{Command: e.Command}, Agents: manager.OnComputer(p.Root, p.StateDir)}
	cfg, err := e.loadConfig()
	in.ConfigErr = err
	if err == nil {
		in.Machine = daemon.NoPlace(signing.Open(p.StateDir), nil)
		in.SpaceFS = daemon.SpaceRefusals(cfg.Spaces)
		in.SpaceWarn = daemon.SpaceWarnings(cfg.Spaces, nil)
		in.Adapter, in.AdapterErr = e.adapter(cfg)
		if api, _, aerr := e.api(ctx); aerr == nil {
			pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			_, in.RouterErr = api.GetMode(pctx)
			cancel()
		} else {
			in.RouterErr = aerr
		}
	} else {
		in.AdapterErr, in.RouterErr = err, err
	}
	return daemon.Doctor(ctx, in)
}
