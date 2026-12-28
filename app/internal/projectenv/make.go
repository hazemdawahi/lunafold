// Package projectenv makes a project ready to run on a machine: its tools, its packages and its databases, from its own
// files (contracts/environment.md).
package projectenv

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/deps"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/services"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/tools"
)

type (
	Machine = machine.Machine
	Command = machine.Command
	Step    = machine.Step
	Tool    = tools.Tool
	Needs   = needs.Needs
)

// Result is how the project stands.
type Result struct {
	// Path are the folders to put first on the agent's PATH, in this order, and Env the variables it needs. The agent's own
	// program starts by its absolute path, so that it keeps the Node of the image.
	Path, Env []string
	Tools     []Tool // those of Path, one version of each
	Steps     []Step // the last state of each, in order
	NotDone   []string
}

// Make makes the project of n ready and says each step at its begin and its end; say may be nil. A step that fails stops no
// other one: it stands in Steps, and NotDone says in a sentence what the agent can do. An error is a machine that cannot be
// used, or the end of ctx, and comes with what was done until then. The end of a step may name the version more exactly than
// its begin: steps never overlap.
func Make(ctx context.Context, m Machine, n Needs, say func(Step)) (Result, error) {
	k := &making{m: m, say: say, silent: map[needs.Manager]error{}}
	if m.Computer != nil {
		n.Services, n.Setup = nil, false
	}
	if len(n.Units) == 0 && len(n.Services) == 0 && !n.Setup {
		return k.r, nil
	}
	if !filepath.IsAbs(m.Data) || !filepath.IsAbs(n.Root) || m.Run == nil || m.HTTP == nil || m.Free == nil || m.Now == nil {
		return k.r, errors.New("projectenv: incomplete machine or project")
	}
	if _, err := m.State(); err != nil {
		return k.r, err
	}
	units := make([]unit, len(n.Units))
	for i, u := range n.Units {
		if ctx.Err() != nil {
			break
		}
		units[i] = k.unit(ctx, n.Root, u)
	}
	k.paths(units)
	for _, s := range n.Services {
		if ctx.Err() != nil {
			break
		}
		k.step(s.Kind.Title(), "", func() (string, machine.State, error) {
			up, err := services.Start(ctx, m, n.Root, s)
			k.r.NotDone = append(k.r.NotDone, up.Notes...)
			return "", up.State, err
		})
	}
	if n.Setup && ctx.Err() == nil {
		k.step("Setup script", "", func() (string, machine.State, error) {
			done, err := deps.Setup(ctx, m, n.Root, k.r.Path, k.r.Env)
			return "", done.State, err
		})
	}
	return k.r, context.Cause(ctx)
}

// making is one run of Make.
type making struct {
	m   Machine
	say func(Step)
	r   Result
	// silent are the managers whose server did not answer: their next unit would wait as long.
	silent map[needs.Manager]error
}

// unit is what stands of a unit.
type unit struct {
	needs.Unit
	tools []tools.Tool
	bin   string // its .venv/bin
}

// step runs one step. do may give it a better name at its end.
func (k *making) step(what, folder string, do func() (better string, state machine.State, err error)) bool {
	s := Step{What: what, Folder: folder, State: machine.Running}
	tell := func() {
		if k.say != nil {
			k.say(s)
		}
	}
	tell()
	begin := k.m.Now()
	better, state, err := do()
	if better != "" {
		s.What = better
	}
	s.State, s.Took = state, k.m.Now().Sub(begin)
	if err != nil {
		s.State, s.Why = machine.Failed, machine.Why(err)
		if k.m.Computer != nil {
			s.Err = err
		}
		k.r.NotDone = append(k.r.NotDone, fmt.Sprintf("%s%s: this could not be made ready (%s).", s.What, in(folder), s.Why))
	}
	k.r.Steps = append(k.r.Steps, s)
	tell()
	return err == nil
}

var plain = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,64}$`)

// in names a unit's folder in a sentence, which the agent reads.
func in(folder string) string {
	switch {
	case folder == "":
		return ""
	case plain.MatchString(folder):
		return " in " + folder
	}
	return " in a folder of the project"
}

func (k *making) unit(ctx context.Context, root string, u needs.Unit) unit {
	out, may, project := unit{Unit: u}, machine.Allowed{}, root
	packages := "Packages (" + string(u.Manager) + ")"
	// A build of Go fetches its packages, and checks them.
	here := k.m.Computer != nil && u.Language != needs.Go
	if here {
		var err error
		if may, err = k.m.Computer.Packages(ctx, u.Folder, string(u.Manager)); err != nil {
			k.step(packages, u.Folder, func() (string, machine.State, error) { return "", "", err })
		}
		if may.Copy != "" {
			root = may.Copy // what is installed there names the tools for it
		} else if !may.There {
			u.Manager = "" // it would be a program that this project named, for packages that may not come
		}
	}
	ok := k.step(toolName(u.Language, u.Asked), u.Folder, func() (string, machine.State, error) {
		with, err := tools.For(ctx, k.m, root, u)
		if err != nil {
			return "", "", err
		}
		out.tools = with
		state := machine.There
		for _, t := range with {
			if t.State == machine.Made {
				state = machine.Made
			}
			if t.Note != "" {
				k.r.NotDone = append(k.r.NotDone, t.Note)
			}
		}
		return toolName(u.Language, with[len(with)-1].Version), state, nil
	})
	if !ok || k.m.Computer != nil && may.Copy == "" {
		return out
	}
	install := func(with []tools.Tool) (deps.Done, error) {
		if here {
			return deps.Here(ctx, k.m, project, u, with, may)
		}
		return deps.Install(ctx, k.m, root, u, with)
	}
	old := false
	k.step(packages, u.Folder, func() (better string, state machine.State, err error) {
		if err := k.silent[u.Manager]; err != nil {
			return "", "", err
		}
		done, err := install(out.tools)
		if errors.Is(err, machine.ErrIdle) {
			k.silent[u.Manager] = err
		}
		if u.Language == needs.Python && deps.TooNew(err) {
			if older, with, tried := k.older(ctx, u, out.tools, install); with != nil {
				done, out.tools, err = older, with, nil
				better = fmt.Sprintf("Packages (%s, %s)", u.Manager, tried[len(tried)-1])
			} else if len(tried) > 0 {
				done.Notes = append(done.Notes, "They did not install with "+strings.Join(tried, " and ")+" either.")
			}
		}
		k.r.NotDone = append(k.r.NotDone, done.Notes...)
		out.bin, old = done.Bin, done.Old
		return better, done.State, err
	})
	k.r.Steps[len(k.r.Steps)-1].Old = old
	return out
}

// older installs a unit's packages with the next older Pythons that the project allows, until one can. with are its tools
// then, nil when none could. An old project often has packages that nobody built for the newest Python.
func (k *making) older(ctx context.Context, u needs.Unit, now []tools.Tool, install func([]tools.Tool) (deps.Done, error)) (done deps.Done, with []tools.Tool, tried []string) {
	for {
		if now = tools.Older(ctx, k.m, u, now); now == nil {
			return deps.Done{}, nil, tried
		}
		tried = append(tried, toolName(needs.Python, now[len(now)-1].Version))
		if done, err := install(now); err == nil {
			return done, now, tried
		} else if !deps.TooNew(err) {
			return deps.Done{}, nil, tried
		}
	}
}

// paths puts what the agent needs on its PATH (§3.2): the .venv of the project's folder or of the only Python unit, then
// the tools, one version of each, those of the first unit first.
func (k *making) paths(units []unit) {
	var pythons []unit
	for _, u := range units {
		if u.Language == needs.Python {
			pythons = append(pythons, u)
		}
	}
	for _, u := range pythons {
		if u.bin != "" && (u.Folder == "" || len(pythons) == 1) {
			k.r.Path = append(k.r.Path, u.bin)
		}
	}
	has, set := map[string]tools.Tool{}, map[string]bool{}
	for _, u := range units {
		for _, t := range u.tools {
			if first, ok := has[t.Name]; ok {
				if first.Bin != t.Bin {
					where := "put " + t.Bin + " first on the PATH there"
					if t.Bin == "" {
						where = "it is the machine's own, which comes later on the PATH than " + first.Bin
					}
					k.r.NotDone = append(k.r.NotDone, fmt.Sprintf("Another %s, %s, is needed%s: %s.", t.Name, t.Version, in(u.Folder), where))
				}
				continue
			}
			has[t.Name] = t
			k.r.Tools = append(k.r.Tools, t)
			if t.Bin != "" && !slices.Contains(k.r.Path, t.Bin) {
				k.r.Path = append(k.r.Path, t.Bin)
			}
			for _, kv := range t.Env {
				if name, _, _ := strings.Cut(kv, "="); !set[name] {
					set[name] = true
					k.r.Env = append(k.r.Env, kv)
				}
			}
		}
	}
}

var digits = regexp.MustCompile(`^v?(\d+)(?:\.(\d+))?(?:\.\d+)?$`)

// toolName is a tool in words: "Node 22", "Python 3.14", "Go 1.27"; without a version that is known, only its name.
func toolName(l needs.Language, version string) string {
	name := map[needs.Language]string{needs.Node: "Node", needs.Python: "Python", needs.Go: "Go"}[l]
	d := digits.FindStringSubmatch(version)
	switch {
	case d == nil:
		return name
	case l == needs.Node || d[2] == "":
		return name + " " + d[1]
	}
	return name + " " + d[1] + "." + d[2]
}

// Stop ends the databases that Make started, before the machine's own end.
func Stop(ctx context.Context, m Machine) error { return services.Stop(ctx, m) }

// Databases are those that Make started on the volume at data, by their process: the name of it. They are Lunafold's own, not
// programs that an agent left running.
func Databases(data string) map[int]string { return services.Running(data) }
