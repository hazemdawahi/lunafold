package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/localtools"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/restore"
)

// npmTools are the npm tools of this computer (localtools.Npm).
type npmTools interface {
	Check(ctx context.Context, s localtools.Step) localtools.Step
	Run(ctx context.Context, s localtools.Step, log io.Writer) localtools.Result
}

// tools bring the npm tools of the owner's other computers here, one at a time, after his last session (agents.md §5.1).
type tools struct {
	d     *Daemon
	clock contract.Clock
	lists string // the folder with the lists of the other computers
	file  string // what this computer remembers of its tools
	log   string
	find  func(ctx context.Context, env []string) (npmTools, *localtools.Npm, error)
	woken chan struct{}

	mu    sync.Mutex
	mem   localtools.Memory
	npm   *localtools.Npm // what was here when it was last looked at; nil: not looked at, or none
	noNpm string          // why there is none
	fix   string          // the one thing that the owner can do
	again time.Time       // npm did not answer: it is not asked before
}

func newTools(d *Daemon, clock contract.Clock) *tools {
	t := &tools{d: d, clock: clock, lists: filepath.Join(d.opts.Paths.Root, filepath.FromSlash(contract.ToolListsDir)),
		file: filepath.Join(d.opts.Paths.StateDir, "tools.json"), log: filepath.Join(d.opts.Paths.LogDir, "tools.log"), woken: make(chan struct{}, 1),
		find: func(ctx context.Context, env []string) (npmTools, *localtools.Npm, error) {
			n, err := localtools.Find(ctx, env)
			return n, n, err
		}}
	if data, err := os.ReadFile(t.file); err == nil && json.Unmarshal(data, &t.mem) != nil {
		t.mem = localtools.Memory{}
	}
	return t
}

func (t *tools) wake() {
	select {
	case t.woken <- struct{}{}:
	default:
	}
}

// run brings what is missing until ctx ends: when the last session is here, when a list changed, and when a tool that
// waits is due.
func (t *tools) run(ctx context.Context) {
	tick := t.clock.NewTicker(contract.DeviceStatusIdleIntervalMs * time.Millisecond)
	defer tick.Stop()
	for {
		if t.may() {
			t.pass(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.woken:
		case <-tick.C():
		}
	}
}

// off is npmTools in config.json (config.md §1), read again for each look, so that a change counts at once.
func (t *tools) off() bool {
	if contract.HostOS() == contract.OSWindows { // localtools does not install there yet
		return true
	}
	if !t.d.opts.Sleeping.Awake(contract.FeatureAgentState) { // the lists came with the agent's settings
		return true
	}
	var c contract.LaptopConfig
	data, err := os.ReadFile(t.d.opts.Paths.ConfigFile)
	return err != nil || json.Unmarshal(data, &c) != nil || c.NpmTools != nil && !*c.NpmTools
}

// may reports whether a tool may come now: not while the owner's last session does.
func (t *tools) may() bool {
	if !t.d.Node.Engine.Awake() || t.off() {
		return false
	}
	state, v, _ := t.d.back.now()
	f := v.Facts
	return state == backDone || state == backComing && f.Listed && (v.State >= restore.GoOn ||
		f.Last == nil && f.Session == nil && f.Projects.Here >= f.Projects.All && f.Sessions.Here >= f.Sessions.All)
}

// manifests are the lists of the owner's other computers, by the computer.
func (t *tools) manifests() map[string]contract.ToolingManifest {
	out := map[string]contract.ToolingManifest{}
	files, _ := filepath.Glob(filepath.Join(t.lists, "*.json"))
	for _, file := range files {
		id := strings.TrimSuffix(filepath.Base(file), ".json")
		data, err := os.ReadFile(file)
		var m contract.ToolingManifest
		if err != nil || id == t.d.Node.DeviceID() || len(data) > contract.JsonBodyMaxBytes || json.Unmarshal(data, &m) != nil {
			continue
		}
		m.Clean()
		out[id] = m
	}
	return out
}

// others are the tools of the owner's other computers.
func (t *tools) others() (out []localtools.List) {
	all := t.manifests()
	for _, id := range slices.Sorted(maps.Keys(all)) {
		m := all[id]
		l := localtools.List{Computer: id}
		for _, p := range m.NpmGlobals {
			l.Tools = append(l.Tools, localtools.Tool{Name: p.Name, Version: p.Version, Source: string(p.Source)})
		}
		out = append(out, l)
	}
	return out
}

// plan is what is missing here of the tools of others, by what was seen last.
func (t *tools) plan(others []localtools.List) []localtools.Step {
	t.mu.Lock()
	defer t.mu.Unlock()
	mine, mem := localtools.List{}, localtools.Memory{}
	if t.npm != nil {
		mine, mem = t.npm.List, t.mem
	}
	return localtools.Plan(mine, others, mem, t.clock.Now())
}

func installs(s localtools.Step) bool { return s.Kind == localtools.Install }

func (t *tools) pass(ctx context.Context) {
	others := t.others()
	t.mu.Lock()
	again := t.again
	t.mu.Unlock()
	if t.clock.Now().Before(again) || !slices.ContainsFunc(t.plan(others), installs) {
		return
	}
	npm, seen, err := t.find(ctx, t.env())
	if ctx.Err() != nil {
		return
	}
	t.mu.Lock()
	t.npm, t.noNpm, t.fix = seen, "", ""
	if err != nil {
		t.npm, t.noNpm, t.again = nil, "npm does not answer here", t.clock.Now().Add(contract.DeviceStatusIdleIntervalMs*time.Millisecond)
		if errors.Is(err, localtools.ErrNoNpm) || errors.Is(err, localtools.ErrRoot) {
			t.noNpm = err.Error()
		}
		t.mu.Unlock()
		return
	}
	t.mem.See(seen)
	t.mu.Unlock()
	t.save()
	steps := slices.DeleteFunc(t.plan(others), func(s localtools.Step) bool { return !installs(s) })
	if len(steps) == 0 {
		return
	}
	log, err := OpenLog(t.log)
	if err != nil {
		t.d.log.Warn("npm tools wait", "error", err.Error())
		return
	}
	defer log.Close()
	for _, s := range steps {
		if ctx.Err() != nil || !t.may() {
			return // the next pass goes on
		}
		done, ok := t.d.ready.turn(ctx)
		if !ok {
			return
		}
		r := localtools.Result{Step: npm.Check(ctx, s)}
		if installs(r.Step) {
			r = npm.Run(ctx, r.Step, log)
		}
		done()
		t.mu.Lock()
		t.mem.Note(r.Step, t.clock.Now())
		if r.Step.Kind == localtools.Done {
			t.npm.List.Tools = append(t.npm.List.Tools, r.Step.Tool)
		}
		if r.Fix != "" {
			t.fix = r.Fix
		}
		t.mu.Unlock()
		t.save()
		t.d.log.Info("npm tool", "result", string(r.Step.Kind))
	}
}

func (t *tools) save() {
	t.mu.Lock()
	data, err := json.Marshal(t.mem)
	t.mu.Unlock()
	if err == nil {
		err = config.WriteFileAtomic(t.file, data, 0o600)
	}
	if err != nil {
		t.d.log.Warn("what is known of the npm tools was not saved", "error", err.Error())
	}
}

// env is the owner's environment without the folders of his PATH that Lunafold syncs, since another device could put a
// program there, and without those that no path from the root names: they lead into any project that a program works in.
func (t *tools) env() []string {
	env := slices.Clone(t.d.env())
	for i, kv := range env {
		if list, ok := strings.CutPrefix(kv, "PATH="); ok {
			dirs := slices.DeleteFunc(filepath.SplitList(list), func(dir string) bool {
				return !filepath.IsAbs(dir) || slices.ContainsFunc(t.d.spaces(), func(s contract.LocalSpace) bool { return within(dir, s.Path) })
			})
			env[i] = "PATH=" + strings.Join(dirs, string(filepath.ListSeparator))
		}
	}
	return env
}

// within reports whether dir is root or in it, by its name or by where its links lead.
func within(dir, root string) bool {
	real := func(p string) string {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		return filepath.Clean(p)
	}
	for _, pair := range [][2]string{{filepath.Clean(dir), filepath.Clean(root)}, {real(dir), real(root)}} {
		if rel, err := filepath.Rel(pair[1], pair[0]); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// left are the steps of tools that are not here and do not come by themselves for now: one that failed for a day, or that
// waits for room on the disk, is among them, and one that the owner removed himself is not.
func (t *tools) left(steps []localtools.Step) []localtools.Step {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(steps), func(s localtools.Step) bool {
		waits := s.Kind == localtools.Wait && s.Why != localtools.NoRoom && t.mem.Tries[s.Name].Failed < len(contract.NpmRetryHours)
		return s.Why == localtools.Removed || t.noNpm == "" && (installs(s) || waits)
	})
}

// count is how many of the tools of others are here, of those that come, and what is said of the rest.
func (t *tools) count() (c restore.Count, missing *restore.Cannot) {
	if t.off() {
		return c, nil
	}
	others := t.others()
	steps := t.plan(others)
	t.mu.Lock()
	if t.npm != nil {
		theirs := map[string]bool{}
		for _, l := range others {
			for _, x := range l.Tools {
				theirs[x.Name] = true
			}
		}
		for _, x := range t.npm.List.Tools {
			if theirs[x.Name] {
				c.Here++
			}
		}
	}
	t.mu.Unlock()
	left := t.left(steps)
	c.All = c.Here - len(left)
	for _, s := range steps {
		if s.Why != localtools.Removed {
			c.All++
		}
	}
	switch len(left) {
	case 0:
	case 1:
		missing = &restore.Cannot{What: "1 npm tool", Why: "`lunafold status` says why"}
	default:
		missing = &restore.Cannot{What: strconv.Itoa(len(left)) + " npm tools", Why: "`lunafold status` says why"}
	}
	return c, missing
}

// line says in one line which npm tools of the owner's other computers are not here, and why; "" when none is missing.
func (t *tools) line() string {
	if t.off() {
		return ""
	}
	left := t.left(t.plan(t.others()))
	if len(left) == 0 {
		return ""
	}
	t.mu.Lock()
	noNpm, fix := t.noNpm, t.fix
	t.mu.Unlock()
	var names []string
	for _, s := range left[:min(len(left), 3)] {
		name := s.Name
		if noNpm == "" {
			name += " (" + s.Why + ")"
		}
		names = append(names, name)
	}
	out := "npm tools that are not here: " + strings.Join(names, ", ")
	if more := len(left) - len(names); more > 0 {
		out += fmt.Sprintf(" and %d more", more)
	}
	if noNpm != "" {
		out += ": " + noNpm
	}
	out += "."
	if fix != "" {
		out += " " + fix
	}
	return out
}
