package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/restore"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/values"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// runValuesBring is `lunafold values bring`: it takes the values that wait for this computer now. Where a company or another
// admin could read them, or the list of machines gives this computer none, the owner is asked first (values.md §12.4).
func runValuesBring(ctx context.Context, e *Env, args []string) error {
	if len(args) > 0 {
		return usageError{"expected no arguments"}
	}
	c, err := e.valuesComputer(ctx)
	if err != nil {
		return err
	}
	apart := ""
	if !c.Wanted() {
		apart = string(e.apart()(ctx))
	}
	if me, ok := machineOf(c.Book.List(), c.Book.Me()); apart != "" || ok && !me.Values.All {
		d, a, err := e.openYes(ctx, false)
		if err != nil {
			return err
		}
		err = askToBring(ctx, c, d, a)
		a.Close()
		if err != nil {
			return yesFailed(e, err, "values", "bring")
		}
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
	if !slices.ContainsFunc(view.Computers, func(v contract.ValuesComputer) bool { return v.DeviceID == cfg.DeviceID }) {
		return values.ErrOldHub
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

// askToBring asks for the owner's word that the values may come to this computer all the same. Where the list gives it none yet
// that is a new list.
func askToBring(ctx context.Context, c *values.Computer, d *signing.Disk, a *yes.Asker) error {
	if me, _ := machineOf(d.List(), d.Me()); me.Values.All {
		if err := askHere(ctx, a, contract.HereValues); err != nil {
			return err
		}
	} else if err := a.Change(ctx, d, yes.Question{Lines: []string{"Others can read what is on this computer. Bring your .env values all the same?"}}, func(l *contract.MachineList) error {
		for i := range l.Machines {
			if l.Machines[i].ID == d.Me() {
				l.Machines[i].Values = contract.ValuesScope{All: true}
				return nil
			}
		}
		return signing.ErrNoList
	}); err != nil {
		return err
	}
	return c.Want(ctx)
}

func machineOf(l contract.MachineList, id string) (contract.Machine, bool) {
	i := slices.IndexFunc(l.Machines, func(m contract.Machine) bool { return m.ID == id })
	if i < 0 {
		return contract.Machine{}, false
	}
	return l.Machines[i], true
}

// yesFailed is the end of a command that got no yes: without a person there it was called at the wrong place.
// It names the very command: nothing waits for it at the icon (trust.md §12).
func yesFailed(e *Env, err error, command ...string) error {
	if errors.Is(err, yes.ErrNoTerminal) {
		for i, w := range command {
			command[i] = shellWord(w)
		}
		fmt.Fprintf(e.Stderr, "lunafold: this needs your yes. Run it in a terminal of your own: lunafold %s\n", strings.Join(command, " "))
		e.agentsShell()
		return exitStatus(exitUsage)
	}
	return err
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
	for _, line := range keptLines(c, spaces) {
		e.printf("%s\n", line)
	}
}

func keptLines(c *values.Computer, spaces []contract.LocalSpace) (lines []string) {
	for _, f := range c.Kept(spaces) {
		at := valuesPlace(spaces, f.ValuesFileRef)
		if f.Why != "" {
			lines = append(lines, at+" stays as it is: "+whyLeft(f.Why))
			continue
		}
		what := "values that differ"
		if len(f.Differ) == 1 {
			what = "value that differs"
		}
		from := cmp.Or(restore.Clean(f.From), "another computer")
		lines = append(lines, fmt.Sprintf("%s keeps %d %s on %s: %s", at, len(f.Differ), what, from, strings.Join(f.Differ, ", ")))
	}
	return lines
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

// runValuesMay is `lunafold values allow <server> [<project>]` and `lunafold values take-back <server> [<project>]`: a yes to a
// list in which the server may have the values of that project, or of all, or may not any more (values.md §12.5).
func runValuesMay(ctx context.Context, e *Env, args []string, give bool) error {
	if len(args) == 0 || len(args) > 2 || strings.HasPrefix(args[0], "-") {
		return usageError{"expected the name of a server, and of a project or nothing for all of them"}
	}
	c, err := e.valuesComputer(ctx)
	if err != nil {
		return err
	}
	cfg, err := e.loadConfig()
	if err != nil {
		return err
	}
	d, a, err := e.openYes(ctx, false)
	if err != nil {
		return err
	}
	defer a.Close()
	said, err := changeMay(ctx, c, d, a, cfg.Spaces, args, give)
	if err != nil {
		return yesFailed(e, err, append([]string{"values", map[bool]string{true: "allow", false: "take-back"}[give]}, args...)...)
	}
	e.printf("%s\n", said)
	return nil
}

func changeMay(ctx context.Context, c *values.Computer, d *signing.Disk, a *yes.Asker, spaces []contract.LocalSpace, args []string, give bool) (said string, err error) {
	is := func(m contract.Machine) bool {
		return m.Kind == contract.KindServer && (strings.EqualFold(m.Name, args[0]) || m.ID == args[0])
	}
	list := d.List()
	i := slices.IndexFunc(list.Machines, is)
	if i < 0 {
		return "", fmt.Errorf("you have no server named %s: `lunafold machines` lists them", restore.Clean(args[0]))
	}
	server := list.Machines[i]
	var project *contract.ValuesProject
	if len(args) == 2 {
		p, err := projectNamed(ctx, c, spaces, args[1])
		if at := slices.IndexFunc(server.Values.Only, func(o contract.ValuesProject) bool { return o.Root == args[1] }); err != nil && at >= 0 {
			p, err = server.Values.Only[at], nil // one that is not on this computer
		}
		if err != nil {
			return "", err
		}
		project = &p
	}
	return mayUse(ctx, d, a, server, project, give, yes.Question{})
}

// mayUse asks for the list in which server may use the values of project, or of all without one, or may not any more. said is
// what is true then.
func mayUse(ctx context.Context, d *signing.Disk, a *yes.Asker, server contract.Machine, project *contract.ValuesProject, give bool, q yes.Question) (said string, err error) {
	n := restore.Clean(server.Name)
	if give {
		said = n + " may use them from now on. They go there by themselves."
	} else {
		said = n + " may not use them any more. It takes out what it was given as soon as it is on."
	}
	errSame := errors.New("nothing to change")
	err = a.Change(ctx, d, q, func(l *contract.MachineList) error {
		i := slices.IndexFunc(l.Machines, func(m contract.Machine) bool { return m.ID == server.ID })
		if i < 0 {
			return fmt.Errorf("%s is off your list of machines by now", n)
		}
		v := &l.Machines[i].Values
		switch {
		case give && (v.All || project != nil && slices.Contains(v.Only, *project)):
			said = n + " may use them already."
			return errSame
		case give && project == nil:
			*v = contract.ValuesScope{All: true}
		case give:
			v.Only = append(slices.Clone(v.Only), *project)
		case v.All && project != nil:
			return fmt.Errorf("%s may use the values of all projects. Take them all back first (`lunafold values take-back %s`), then allow each project that it needs", n, shellWord(server.Name))
		case !v.All && (len(v.Only) == 0 || project != nil && !slices.Contains(v.Only, *project)):
			said = n + " may not use them."
			return errSame
		case project == nil:
			*v = contract.ValuesScope{Only: []contract.ValuesProject{}}
		default:
			v.Only = slices.DeleteFunc(slices.Clone(v.Only), func(p contract.ValuesProject) bool { return p == *project })
		}
		return nil
	})
	if errors.Is(err, errSame) {
		err = nil
	}
	return said, err
}

// projectNamed is the project of a folder of this computer: its path in the workspace, or any path from here.
func projectNamed(ctx context.Context, c *values.Computer, spaces []contract.LocalSpace, folder string) (contract.ValuesProject, error) {
	for _, s := range spaces {
		if at := filepath.Join(s.Path, folder); !filepath.IsAbs(folder) {
			if space, in, err := spaceOf(spaces, at); err == nil {
				return c.ProjectOf(ctx, space, in)
			}
		}
	}
	space, in, err := spaceOf(spaces, folder)
	if err != nil {
		return contract.ValuesProject{}, fmt.Errorf("%s: %w", restore.Clean(folder), err)
	}
	return c.ProjectOf(ctx, space, in)
}
