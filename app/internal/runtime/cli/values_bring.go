package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/restore"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/values"
)

// runValuesBring is `lunafold values bring`: it takes the values that wait for this computer now. Where a company or
// another admin could read them, this is the owner's word that they may come all the same (values.md §10.4, §10.5).
func runValuesBring(ctx context.Context, e *Env, args []string) error {
	if len(args) > 0 {
		return usageError{"expected no arguments"}
	}
	c, err := e.valuesComputer(ctx)
	if err != nil {
		return err
	}
	cfg, err := e.loadConfig()
	if err != nil {
		return err
	}
	api, _, err := e.api(ctx)
	if err != nil {
		return err
	}
	view, err := api.Values(ctx)
	if err != nil && !contract.IsCode(err, contract.CodeNotFound) {
		return err
	}
	mine := func() int {
		return slices.IndexFunc(view.Computers, func(v contract.ValuesComputer) bool { return v.DeviceID == cfg.DeviceID })
	}
	if mine() < 0 {
		return values.ErrOldHub
	}
	if view.Computers[mine()].Apart != "" {
		if err := c.Want(ctx); err != nil {
			return err
		}
		// The daemon sees the word when it looks, and says hello again without what kept the values away.
		_, _ = e.client().BringValues(ctx)
		began := time.Now()
		for view.Computers[mine()].Apart != "" {
			if time.Since(began) > 2*contract.ValuesLookIntervalMs*time.Millisecond {
				e.printf("Values come to this computer from now on, as soon as its daemon runs: `lunafold daemon start`\n")
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(contract.RestoreScreenMs * time.Millisecond):
			}
			if next, err := api.Values(ctx); err == nil && slices.ContainsFunc(next.Computers, func(v contract.ValuesComputer) bool { return v.DeviceID == cfg.DeviceID }) {
				view = next
			}
		}
	}
	came, failed := e.takeValues(ctx, c, api, cfg.Spaces)
	for _, f := range came {
		e.printf("%s\n", valuesPlace(cfg.Spaces, f))
	}
	e.printKept(c, cfg.Spaces)
	devices, err := api.Devices(ctx)
	if err != nil {
		return errors.Join(failed, err)
	}
	if view, err = api.Values(ctx); err != nil {
		return errors.Join(failed, err)
	}
	lines, _ := restore.ValuesLines(view, cfg.DeviceID, devices, e.Now())
	for _, l := range lines {
		e.printf("%s\n", l)
	}
	if len(lines)+len(came) == 0 && failed == nil {
		e.printf("No values wait for this computer.\n")
	}
	return failed
}

// takeValues has the daemon take what waits: it keeps the values out of chats before a session can read them (values.md §6.7).
// Where none runs, or an older one, this command takes it.
func (e *Env) takeValues(ctx context.Context, c *values.Computer, api *routerapi.Client, spaces []contract.LocalSpace) ([]contract.ValuesFileRef, error) {
	if came, err := e.client().BringValues(ctx); !errors.Is(err, control.ErrDaemonDown) && !contract.IsCode(err, contract.CodeNotFound) {
		return came.Files, err
	}
	projects, err := api.Projects(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := c.PublicKey(); err != nil {
		return nil, err
	}
	came, err := c.Take(ctx, projects, spaces)
	return values.Written(came), err
}

// printKept names what did not come as it is on another computer: names whose value here is another one, which stays, and
// files that were left as they were. This terminal is the only place that says those names.
func (e *Env) printKept(c *values.Computer, spaces []contract.LocalSpace) {
	for _, f := range c.Kept(spaces) {
		at := valuesPlace(spaces, f.ValuesFileRef)
		if f.Why != "" {
			e.printf("%s stays as it is: %s\n", at, whyLeft(f.Why))
			continue
		}
		what := "values that differ"
		if len(f.Differ) == 1 {
			what = "value that differs"
		}
		from := cmp.Or(restore.Clean(f.From), "another computer")
		e.printf("%s keeps %d %s on %s: %s\n", at, len(f.Differ), what, from, strings.Join(f.Differ, ", "))
	}
}

// keptHere is printKept for a command that does not speak to the hub.
func (e *Env) keptHere() {
	if cfg, _, err := config.Load(e.paths().ConfigFile); err == nil {
		e.printKept(&values.Computer{Dir: e.paths().Root, DeviceID: cfg.DeviceID}, cfg.Spaces)
	}
}

// valuesPlace is a file's path in the linked folder, or below that folder's name when it is right in there.
func valuesPlace(spaces []contract.LocalSpace, f contract.ValuesFileRef) string {
	at := path.Join(f.Root, f.Name)
	if i := slices.IndexFunc(spaces, func(s contract.LocalSpace) bool { return s.SpaceID == f.SpaceID }); i >= 0 && !strings.Contains(at, "/") {
		at = path.Join(spaces[i].Name, at)
	}
	return restore.Clean(at)
}

// runValuesAllow is `lunafold values allow <computer>`: another computer of the owner's joined at a place that is new to
// his computers, and he says here that its values wait no longer (values.md §10.3).
func runValuesAllow(ctx context.Context, e *Env, args []string) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return usageError{"expected the name of a computer"}
	}
	if !e.Interactive { // a session of an agent runs commands too, and a phone can start one
		return errors.New("run this yourself, in a terminal")
	}
	name := strings.Join(args, " ") // a name can have spaces, and the page shows the command without quotes
	api, cfg, err := e.api(ctx)
	if err != nil {
		return err
	}
	devices, err := api.Devices(ctx)
	if err != nil {
		return err
	}
	devices = slices.DeleteFunc(devices, func(d contract.Device) bool {
		return d.Kind != contract.DeviceLaptop || d.RevokedAt != nil || d.DeviceID != name && !strings.EqualFold(d.Name, name)
	})
	switch {
	case len(devices) != 1:
		return fmt.Errorf("you have no computer named %s: `lunafold devices` lists them", restore.Clean(name))
	case devices[0].DeviceID == cfg.DeviceID:
		return errors.New("run this on another of your computers: this one cannot say it for itself")
	}
	d := devices[0]
	err = api.AllowValues(ctx, d.DeviceID)
	switch {
	case contract.IsCode(err, contract.CodeForbidden):
		return errors.New("this computer cannot say it yet: it is new itself, or its own values wait. Run this on another one")
	case contract.IsCode(err, contract.CodeNotFound):
		return values.ErrOldHub
	case err != nil:
		return err
	}
	e.printf("The values of your projects come to %s now.\n", restore.Clean(d.Name))
	return nil
}
