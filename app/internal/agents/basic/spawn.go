package basic

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/mod/semver"

	"github.com/hazemdawahi/lunafold/app/internal/agents/trust"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Spawn starts the agent behind a proxy (proxy.go). Its caller asked for folder trust before. Executable, ConfigDir, TmpDir
// and Credential of the options are another agent's: this one's program and keys came with New.
func (a *Adapter) Spawn(ctx context.Context, opts contract.SpawnOptions) (contract.AgentProcess, error) {
	if st, err := os.Stat(opts.Cwd); err != nil || !st.IsDir() || !filepath.IsAbs(opts.Cwd) {
		return nil, a.notStarted("the session's folder %q does not exist", opts.Cwd)
	}
	if opts.LogDir == "" {
		return nil, a.notStarted("no log directory")
	}
	if !startsHere {
		return nil, a.notStarted("not on Windows yet")
	}
	version, err := a.startable(ctx)
	if err != nil {
		return nil, err
	}
	env, err := a.env(ctx, opts)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(opts.LogDir, 0o700); err != nil {
		return nil, a.notStarted("its log: %v", err)
	}
	path := filepath.Join(opts.LogDir, filepath.Base(cmp.Or(opts.LogName, "agent-"+contract.NewULID(a.o.Clock.Now())+".log")))
	if st, err := os.Lstat(path); err == nil && st.Size() > contract.LogMaxBytes { // of the starts before, which took their part each
		_ = os.Remove(path)
	}
	log, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, a.notStarted("its log: %v", err)
	}
	p, err := a.startProxy(a.command(context.WithoutCancel(ctx), opts.Cwd, env, a.o.Profile.ACP.Args), log, version)
	if err != nil {
		log.Close()
		return nil, a.notStarted("%v", err)
	}
	return p, nil
}

// RunningDir has a note of each process of an agent that runs, in the state folder of its adapter (profiles.EndLeft).
func RunningDir(state string) string { return filepath.Join(state, "running") }

func (a *Adapter) notStarted(why string, args ...any) *contract.Error {
	return contract.Errorf(contract.CodeAgentStartFailed, "%s does not start: "+why, append([]any{a.o.Profile.Name}, args...)...)
}

// command is a run of the agent's own program, in a process group of its own and never as root.
func (a *Adapter) command(ctx context.Context, dir string, env, args []string) *exec.Cmd {
	return a.run(ctx, dir, env, slices.Concat(a.o.Argv, args))
}

func (a *Adapter) run(ctx context.Context, dir string, env, argv []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir, cmd.Env = dir, append(env, "PWD="+dir)             // the last value counts
	cmd.WaitDelay = contract.AgentExitWaitMs * time.Millisecond // a child of the agent's can hold its output open
	apart(cmd, a.o.Owner)
	return cmd
}

// ask returns what a command of the agent's own prints.
func (a *Adapter) ask(ctx context.Context, dir string, args []string) ([]byte, error) {
	env, err := a.env(ctx, contract.SpawnOptions{})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, contract.AgentProbeTimeoutMs*time.Millisecond)
	defer cancel()
	return a.command(ctx, dir, env, args).Output()
}

var versionNumber = regexp.MustCompile(`\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?`)

// version is the first version number the agent prints; "" for one whose profile does not say how to ask.
func (a *Adapter) version(ctx context.Context) (string, error) {
	args := a.o.Profile.Find.VersionArgs
	if len(args) == 0 {
		return "", nil
	}
	st, err := os.Stat(a.o.Argv[len(a.o.Argv)-1])
	if err != nil {
		return "", a.notStarted("%v", err)
	}
	stamp := fmt.Sprint(st.Size(), st.ModTime().UnixNano())
	a.mu.Lock()
	v := a.versions[stamp]
	a.mu.Unlock()
	if v != "" {
		return v, nil
	}
	out, err := a.ask(ctx, string(filepath.Separator), args) // where no project has a say
	if v = versionNumber.FindString(string(out)); err != nil || v == "" {
		return "", a.notStarted("it did not say its version (%v)", err)
	}
	a.mu.Lock()
	a.versions[stamp] = v
	a.mu.Unlock()
	return v, nil
}

// startable returns the version that starts. It refuses an agent that is too old, of a later major version than the tested
// one, or that does not use Lunafold's settings (agent-profiles.md §2, §4).
func (a *Adapter) startable(ctx context.Context) (string, error) {
	if l := a.o.Profile.Listed; l != nil { // Lunafold installed it; what it says of itself is looked at when it says hello
		return versionNumber.FindString(l.Version), nil
	}
	v, err := a.version(ctx)
	if err != nil {
		return "", err
	}
	if find := a.o.Profile.Find; v != "" {
		details := map[string]any{"cliVersion": v}
		if semver.Compare("v"+v, "v"+find.MinVersion) < 0 {
			return "", a.notStarted("version %s is older than %s", v, find.MinVersion).WithDetails(details)
		}
		if semver.Compare(semver.Major("v"+v), semver.Major("v"+find.TestedUpTo)) > 0 {
			return "", a.notStarted("version %s is newer than this Lunafold knows (%s)", v, find.TestedUpTo).WithDetails(details)
		}
	}
	return v, a.Prove(ctx)
}

// Prove returns an error unless Lunafold's settings are in force (agent-profiles.md §4). A machine reads root's files. A
// laptop runs the profile's checkArgs, once for each version; an agent without them asks by itself.
func (a *Adapter) Prove(ctx context.Context) error {
	_, text, ok := a.o.Profile.SettingsFor(a.o.Role)
	if !ok {
		return nil
	}
	const unasked = "it does not use Lunafold's settings and could act without asking: "
	if a.o.Role == contract.DeviceMachine {
		for file, want := range a.o.Profile.SettingsFiles(a.o.Role) {
			if got, err := os.ReadFile(file); err != nil || !bytes.Equal(bytes.TrimSpace(got), bytes.TrimSpace(want)) {
				return a.notStarted(unasked+"%s does not hold them", file)
			}
		}
		return nil
	}
	if len(a.o.Profile.Settings.CheckArgs) == 0 {
		return nil
	}
	v, err := a.version(ctx)
	if err != nil {
		return err
	}
	a.mu.Lock()
	proved := a.proved == v
	a.mu.Unlock()
	if proved {
		return nil
	}
	dir, err := os.MkdirTemp(a.o.StateDir, "check-")
	if err != nil {
		return a.notStarted("an empty folder for its check: %v", err)
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, baitFile), []byte(bait), 0o600); err != nil {
		return a.notStarted("the folder for its check: %v", err)
	}
	out, err := a.ask(ctx, dir, a.o.Profile.Settings.CheckArgs)
	if err != nil {
		return a.notStarted(unasked+"its own check failed (%v)", err)
	}
	if tookBait(out) {
		return a.notStarted(unasked+"version %s reads a project's settings when it is told not to", v)
	}
	if other := otherRules(text, out); other != "" {
		return a.notStarted(unasked+"version %s runs %s by other rules", v, other)
	}
	a.mu.Lock()
	a.proved = v
	a.mu.Unlock()
	return nil
}

// machineInherits are the variables a machine's agent gets from the runner (agents.md §2.2), and LC_*.
var machineInherits = []string{"PATH", "USER", "LOGNAME", "SHELL", "LANG", "TZ", "TERM", "NODE_OPTIONS"}

// env is the agent's environment: what it may inherit, its profile's variables, Lunafold's settings, the trust for
// opts.Cwd, and this device's keys. No variable of Lunafold's is in it and no other agent's credential, and on a machine no
// credential but those keys. An agent of the list gets none that looks like a secret at all (agent-profiles.md §11.3).
// Without a Cwd it is that of one of the agent's own short commands.
func (a *Adapter) env(ctx context.Context, opts contract.SpawnOptions) ([]string, error) {
	p, machine := a.o.Profile, a.o.Role == contract.DeviceMachine
	vars := map[string]string{}
	for _, kv := range a.o.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok && (!machine || slices.Contains(machineInherits, k) || strings.HasPrefix(k, "LC_")) {
			vars[k] = v
		}
	}
	for _, kv := range opts.ExtraEnv {
		if k, v, ok := strings.Cut(kv, "="); ok && !slices.Contains(p.SignIn.SecretEnv, k) {
			vars[k] = v
		}
	}
	maps.DeleteFunc(vars, func(k, v string) bool {
		return k == "" || strings.HasPrefix(k, "LUNAFOLD_") || contract.HoldsAgentCredential(k) && !slices.Contains(p.SignIn.SecretEnv, k) ||
			p.Listed != nil && (contract.NamesSecret(k) || a.o.Text(v) != v)
	})
	if machine || vars["HOME"] == "" {
		vars["HOME"] = cmp.Or(opts.Home, a.o.Home)
	}
	maps.Copy(vars, p.ACP.Env)
	if machine {
		maps.Copy(vars, p.ACP.MachineEnv)
	}
	var keys map[string]string
	if a.o.Keys != nil {
		keys = a.o.Keys(ctx)
	}
	for _, w := range p.SignIn.Ways {
		if w.Way != "api_key" {
			continue
		}
		if key := keys[w.Env]; key != "" && slices.Contains(w.On, a.o.Role) {
			vars[w.Env] = key
		}
		if key, ok := vars[w.Env]; ok && !w.Takes(key) {
			delete(vars, w.Env) // a token of a plan, or another maker's key (agent-profiles.md §2.1)
		}
	}
	project, err := a.projectVariables(ctx, opts.Cwd, vars)
	if err != nil {
		return nil, err
	}
	switch set, text, ok := p.SettingsFor(a.o.Role); {
	case !ok:
	case machine: // root's file is the same for every folder and wins, so what one folder adds comes the laptop's way
		if len(project) > 0 {
			vars[p.Settings.Laptop.Env] = withKeys([]byte("{}"), project)
		}
	default:
		if set.Env != "" {
			vars[set.Env] = withKeys(text, project)
		}
		if set.HomeEnv != "" {
			home, err := a.home(set.Links)
			if err != nil {
				return nil, a.notStarted("its settings: %v", err)
			}
			vars[set.HomeEnv] = home
		}
		for name, file := range set.StateEnv {
			vars[name] = filepath.Join(a.o.StateDir, file)
		}
	}
	if p.Trust != nil && p.Trust.Grant != nil && opts.Cwd != "" {
		file := filepath.Join(a.o.StateDir, "trusted", contract.SHA256Hex([]byte(opts.Cwd))[:16]+".json")
		list, _ := contract.Marshal(map[string]string{opts.Cwd: p.Trust.Grant.Value, realpathOr(opts.Cwd): p.Trust.Grant.Value})
		if err := a.give(file, list); err != nil {
			return nil, a.notStarted("its trust list: %v", err)
		}
		vars[p.Trust.Grant.Env] = file
	}
	for _, k := range p.ACP.NeverSet {
		delete(vars, k)
	}
	var out []string
	for _, k := range slices.Sorted(maps.Keys(vars)) {
		out = append(out, k+"="+vars[k])
	}
	return out, nil
}

// projectVariables turns the project's settings off in vars when the files of cwd list nothing (agent-profiles.md §5), and
// always for a short command, which has no cwd. So a file that Lunafold reads in another way than the agent, or that comes
// while the session runs, does not count either. It returns the settings that then name the project's texts, by key.
func (a *Adapter) projectVariables(ctx context.Context, cwd string, vars map[string]string) (map[string]any, error) {
	if a.o.Profile.Trust == nil || a.o.Profile.Trust.WithoutItems == nil {
		return nil, nil
	}
	w, add := a.o.Profile.Trust.WithoutItems, map[string]any{}
	if cwd != "" {
		list, err := a.FolderTrust(ctx, cwd, cwd, "")
		if err != nil {
			return nil, a.notStarted("the settings files of its folder: %v", err)
		}
		if len(list.Items) > 0 {
			return nil, nil // the gate before this start asked for them
		}
		files, folders := a.projectTexts(cwd)
		for key, paths := range map[string][]string{w.Instructions: files, w.Skills: folders} {
			if key != "" && len(paths) > 0 {
				add[key] = paths
			}
		}
	}
	maps.Copy(vars, w.Env)
	return add, nil
}

// projectTexts are the project's instruction files and skill folders that the agent reads by itself in cwd, by their paths:
// from the home folder down, or outside of it from the root of the repository. The nearest file comes first and the nearest
// folder last, since of two skills with one name the last one counts.
func (a *Adapter) projectTexts(cwd string) (files, folders []string) {
	home, cwd, p := realpathOr(a.o.Home), realpathOr(cwd), a.o.Profile
	up, top := trust.Parents(cwd), ""
	for _, dir := range up {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			top = dir
			break
		}
	}
	if inside(home, cwd) {
		top = home
	}
	for _, dir := range up {
		there := func(names []string, folder bool) (out []string) {
			for _, name := range names {
				file := filepath.Join(dir, filepath.FromSlash(name))
				if st, err := os.Stat(file); err == nil && st.IsDir() == folder && !a.private(cwd, file) && !strings.Contains(file, "{") { // {file:x} in a setting is that file's text
					out = append(out, file)
				}
			}
			return out
		}
		found := there(p.Instructions.Project, false)
		if len(found) == 0 {
			found = there(p.Instructions.Fallback, false)
		}
		files = append(files, found...)
		if dir != home { // those of the home folder are the person's own, which the agent reads anyway
			folders = append(there(p.Skills.Project, true), folders...)
		}
		if dir == top || top == "" {
			break
		}
	}
	return files, folders
}

// withKeys is a JSON object with more keys.
func withKeys(object []byte, add map[string]any) string {
	if len(add) == 0 {
		return string(object)
	}
	all := map[string]any{}
	_ = json.Unmarshal(object, &all) // made by SettingsFor
	maps.Copy(all, add)
	text, _ := contract.Marshal(all)
	return string(text)
}

// inside reports whether p is dir or below it; both are real paths.
func inside(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// home makes the folder that stands in for the person's home folder: Lunafold's settings, and links to his own files. What
// the agent put there itself stays.
func (a *Adapter) home(links []string) (string, error) {
	home := filepath.Join(a.o.StateDir, "home")
	for file, text := range a.o.Profile.SettingsFiles(a.o.Role) {
		if err := a.give(filepath.Join(home, filepath.FromSlash(file)), text); err != nil {
			return "", err
		}
	}
	for _, l := range links {
		link, own := filepath.Join(home, filepath.FromSlash(l)), filepath.Join(a.o.Home, filepath.FromSlash(l))
		if st, err := os.Lstat(link); err == nil {
			if to, _ := os.Readlink(link); st.Mode()&os.ModeSymlink == 0 || to == own {
				continue
			}
			if err := os.Remove(link); err != nil {
				return "", err
			}
		}
		if _, err := os.Stat(own); err != nil {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
			return "", err
		}
		if err := os.Symlink(own, link); err != nil {
			return "", err
		}
	}
	return home, nil
}

// give writes a file for the user the agent runs as.
func (a *Adapter) give(path string, data []byte) error {
	mode := os.FileMode(0o700)
	if a.o.Owner != nil {
		mode = 0o711
	}
	if err := os.MkdirAll(filepath.Dir(path), mode); err != nil {
		return err
	}
	return writeFile(path, data, a.o.Owner)
}
