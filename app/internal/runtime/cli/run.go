package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/signed"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/tools"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/runner"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

const (
	runUsage  = "run <machine> [--results <path>...] [--live] [--older-files] [--without-env] -- <command>"
	jobsUsage = "jobs [--json | read <id or name> [--from <byte>] | stop <id or name> | on | off]"

	// testQuietEnv is how long a big file stands still in an end to end test (datasync.TestQuietEnv, which Windows does not have).
	testQuietEnv = "LUNAFOLD_TEST_DATA_QUIET_MS"
)

const noCommand = "name a machine and a command, for example: lunafold run gpu-box -- python train.py"

// runRun is `lunafold run <machine> -- <command>` (jobs.md §14.6): it prints each new state, and leaves when the command runs
// or did not start. Ctrl-C ends only the waiting.
func runRun(ctx context.Context, e *Env, args []string) error {
	ask := tools.RunAsk{}
	cut := slices.Index(args, "--")
	if len(args) == 0 {
		return usageError{noCommand}
	}
	if cut < 0 {
		return usageError{"put your command behind --, for example: lunafold run gpu-box -- python train.py"}
	}
	results, given := false, 0 // the words behind --results, up to the next flag: the shell makes several of outputs/*
	for _, a := range args[:cut] {
		if strings.HasPrefix(a, "-") && results && len(ask.Results) == given {
			break
		}
		path, one := strings.CutPrefix(a, "--results=")
		switch {
		case one && path != "":
			ask.Results, results = append(ask.Results, path), false
		case a == "--results":
			results, given = true, len(ask.Results)
		case a == "--without-env":
			ask.WithoutEnv, results = true, false
		case a == "--live":
			ask.Live, results = true, false
		case a == "--older-files":
			ask.OlderFiles, results = true, false
		case strings.HasPrefix(a, "-"):
			return usageError{"unknown flag " + a}
		case results:
			ask.Results = append(ask.Results, a)
			results = ask.Machine != "" // else the machine's name comes behind it
		default: // a name with a blank in it, without quotes
			ask.Machine = strings.TrimPrefix(ask.Machine+" "+a, " ")
		}
	}
	if results && len(ask.Results) == given {
		return usageError{"--results needs a file or a folder"}
	}
	if ask.Machine == "" || cut == len(args)-1 {
		return usageError{noCommand}
	}
	if e.getenv(runner.EnvData) != "" {
		return errors.New("commands start from a computer, not from a server")
	}
	ask.Words = args[cut+1:]
	var err error
	if ask.Folder, err = os.Getwd(); err != nil {
		return err
	}
	there := e.there(ctx, true)
	defer there.Close()
	text, err := there.Run(ctx, ask, func(state string) { e.printf("%s\n", state) })
	if ctx.Err() == nil && (err == nil || errors.Is(err, tools.ErrEnded)) { // what it changed there may wait for the person
		for _, line := range e.endSays(ctx, there, ask.Machine) {
			e.printf("%s\n", line)
		}
	}
	switch {
	case ctx.Err() != nil:
		e.printf("\n%s\n", text)
		return exitStatus(exitInterrupted)
	case errors.Is(err, tools.ErrUnsure), errors.Is(err, tools.ErrEnded):
		return errSilent
	case err != nil:
		fmt.Fprintln(e.Stderr, err)
		return errSilent
	}
	return nil
}

// stopWord is `lunafold stop`: the id of a job ends that job, and every other word is the name of a server (power.md §11).
func stopWord(ctx context.Context, e *Env, args []string) error {
	if len(args) == 1 && contract.IsJobID(args[0]) {
		return runJobs(ctx, e, []string{"stop", args[0]})
	}
	return powerCommand(runStop)(ctx, e, args)
}

// runJobs is `lunafold jobs`: on a computer the commands on all machines, from the router (jobs.md §14.6), on a server those of
// its own folder.
func runJobs(ctx context.Context, e *Env, args []string) error {
	if e.getenv(runner.EnvData) != "" {
		return runJobsHere(ctx, e, args)
	}
	do, name := "", ""
	args, flag, from := fromByte(args)
	switch {
	case len(args) == 1 && slices.Contains([]string{"--json", "on", "off"}, args[0]):
		do = args[0]
	case len(args) > 1 && (args[0] == "read" || args[0] == "stop"):
		do, name = args[0], strings.Join(args[1:], " ")
	case len(args) > 0:
		return usageError{"expected nothing, --json, read <id or name>, stop <id or name>, on or off"}
	}
	if do == "on" || do == "off" {
		return e.takeCommands(ctx, do == "on")
	}
	if name != "" && contract.IsJobID(name) && e.jobIsHere(ctx, name) {
		return runJobsHere(ctx, e, append(args, flag...)) // it needs no network
	}
	there := e.there(ctx, true)
	defer there.Close()
	var text string
	var err error
	switch do {
	case "":
		text, err = there.Jobs(ctx, tools.JobsAsk{})
	case "--json":
		list, err := there.Hub.Jobs(ctx)
		if err != nil {
			return tools.InWords(err)
		}
		if list == nil {
			list = []contract.JobView{}
		}
		return e.printJSON(contract.JobsResponse{Jobs: list})
	default:
		if !contract.IsJobID(name) {
			list, err := there.Hub.Jobs(ctx)
			if err != nil {
				return tools.InWords(err)
			}
			var why string
			if name, why = jobNamed(list, name, do == "stop"); why != "" {
				return errors.New(why)
			}
			if e.jobIsHere(ctx, name) {
				return runJobsHere(ctx, e, append([]string{do, name}, flag...))
			}
		}
		if do == "read" {
			if text, err = there.Jobs(ctx, tools.JobsAsk{ID: name, From: from}); err == nil {
				text = strings.Join(append([]string{text}, e.readSays(ctx, there, name)...), "\n")
			}
		} else {
			text, err = there.Stop(ctx, name)
		}
	}
	if err != nil {
		return err
	}
	e.printf("%s\n", text)
	return nil
}

// fromByte takes --from <byte> off the end of a read. The words before it are the name of a command, which can have flags too.
func fromByte(args []string) (rest, flag []string, from *int64) {
	n := len(args) - 2
	if n < 2 || args[0] != "read" || args[n] != "--from" {
		return args, nil, nil
	}
	at, err := strconv.ParseInt(args[n+1], 10, 64)
	if err != nil || at < 0 {
		return args, nil, nil
	}
	return args[:n:n], args[n:], &at
}

// jobNamed is the newest job of a name, or why there is none. running: one that goes on, and only when no other one does.
func jobNamed(list []contract.JobView, name string, running bool) (id, why string) {
	named := slices.DeleteFunc(slices.Clone(list), func(j contract.JobView) bool { return bare(j.Name) != bare(name) || running && j.EndedAt != nil })
	slices.SortFunc(named, func(a, b contract.JobView) int { return cmp.Compare(b.StartedAt, a.StartedAt) })
	switch {
	case len(named) == 0 && running:
		return "", fmt.Sprintf("nothing was stopped: no command that runs is called %q. `lunafold jobs` lists them", name)
	case len(named) == 0:
		return "", fmt.Sprintf("no command is called %q: `lunafold jobs` lists them", name)
	case len(named) > 1 && running:
		var ids []string
		for _, j := range named {
			ids = append(ids, j.JobID)
		}
		return "", "nothing was stopped: more than one command has this name. Say which one: " + strings.Join(ids, ", ")
	}
	return named[0].JobID, ""
}

// jobIsHere reports whether a job is in this computer's own folder.
func (e *Env) jobIsHere(ctx context.Context, id string) bool {
	st, _, err := e.jobStore()
	if err != nil {
		return false
	}
	list, err := st.List(ctx)
	return err == nil && slices.ContainsFunc(list, func(j contract.Job) bool { return j.JobID == id })
}

// takeCommands is `lunafold jobs on` and `lunafold jobs off`: whether this computer takes commands from the owner's others. It
// is only here, in config.json, and the hub cannot change it (config.md §1).
func (e *Env) takeCommands(ctx context.Context, on bool) error {
	cfg, err := e.loadConfig()
	if err != nil {
		return err
	}
	if on && (cfg.RunJobs == nil || !*cfg.RunJobs) {
		return e.here(ctx, contract.HereAsk{Kind: contract.HereJobsOn})
	}
	if err := e.setRunJobs(on); err != nil {
		return err
	}
	if on { // it was before
		e.printf("Your other computers can run commands on this computer.\n")
		return nil
	}
	e.printf("Your other computers cannot run commands on this computer any more.\n")
	st, _, err := e.jobStore()
	if err != nil {
		return err
	}
	list, err := st.List(ctx)
	if err != nil {
		return fmt.Errorf("what still runs here cannot be read: %w", err)
	}
	words := e.jobWords(st)
	for _, j := range list {
		if j.State == contract.JobRunning && j.SessionID == nil {
			e.printf("%q still runs here. To stop it: lunafold stop %s\n", words().Command(j), j.JobID)
		}
	}
	return nil
}

// there are the tools of this computer. person: for one in a terminal, who waits as long as it takes and reads words of his own.
func (e *Env) there(ctx context.Context, person bool) *tools.There {
	c := newCaller(e)
	o := tools.ThereOptions{Hub: c.signed, Here: c, StateDir: e.paths().StateDir, BigFiles: e.bigFiles(), Awake: tools.Awake, Patient: person, Sleeping: e.sleeping(), Removed: c.book.TookOff, NoIcon: !e.hasIcon()}
	if e.getenv(control.TestHooksEnv) == "1" {
		if ms, err := strconv.Atoi(e.getenv(testQuietEnv)); err == nil {
			o.Settle = time.Duration(ms) * time.Millisecond
		}
	}
	// A Ctrl-C ends the waiting, and what went out by then is told of truly: that takes a moment more.
	return tools.NewThere(context.WithoutCancel(ctx), o)
}

// caller is the hub and this computer for the tools. An agent starts them before anybody needs them, so nothing is opened
// before the first question.
type caller struct {
	e      *Env
	book   *signing.Disk // the list of machines, and the key of this computer
	signed *tools.Signed // the hub, as far as it can be believed

	noted sync.Map // by job, the starts that noteAsked looked at

	mu   sync.Mutex
	api  *routerapi.Client
	jobs routerapi.JobList // the last one, so that a look that finds nothing new costs almost nothing
}

var (
	_ tools.Wire  = (*caller)(nil)
	_ tools.Here  = (*caller)(nil)
	_ signing.Hub = (*caller)(nil)
)

func newCaller(e *Env) *caller {
	c := &caller{e: e, book: signing.Open(e.paths().StateDir)}
	c.book.Hub, c.signed = c, tools.NewSigned(c, c.book)
	return c
}

func (c *caller) hub(ctx context.Context) (*routerapi.Client, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.api != nil {
		return c.api, nil
	}
	if _, err := c.config(); err != nil {
		return nil, err
	}
	api, _, err := c.e.api(ctx)
	if errors.Is(err, errNoToken) {
		return nil, tools.Trouble("the key of this computer is gone. To get a new one, the owner types: " + contract.SetupCommand(""))
	} else if err != nil {
		return nil, tools.Trouble("the key of this computer cannot be read: " + contract.OneLine(err.Error(), contract.JobToolChars/20))
	}
	c.api = api
	return api, nil
}

func (c *caller) config() (contract.LaptopConfig, error) {
	cfg, err := c.e.loadConfig()
	if err != nil {
		return cfg, tools.Trouble(err.Error())
	}
	return cfg, nil
}

func (c *caller) Lists(ctx context.Context, after int64) ([]contract.Signed, bool, error) {
	api, err := c.hub(ctx)
	if err != nil {
		return nil, false, err
	}
	return api.Lists(ctx, after)
}

func (c *caller) PutList(ctx context.Context, l contract.Signed) error {
	api, err := c.hub(ctx)
	if err != nil {
		return err
	}
	return api.PutList(ctx, l)
}

func (c *caller) StartJob(ctx context.Context, deviceID, jobID string, r contract.SignedAsk) (contract.SignedAnswer, error) {
	api, err := c.hub(ctx)
	if err != nil {
		return contract.SignedAnswer{}, err
	}
	c.noteAsked(ctx, r.Signed)
	return api.StartJob(ctx, deviceID, jobID, r)
}

func (c *caller) Jobs(ctx context.Context) (contract.JobsResponse, error) {
	api, err := c.hub(ctx)
	if err != nil {
		return contract.JobsResponse{}, err
	}
	c.mu.Lock()
	last := c.jobs
	c.mu.Unlock()
	next, err := api.JobsAfter(ctx, last)
	if err != nil {
		return contract.JobsResponse{}, err
	}
	list, err := next.Jobs()
	if err == nil {
		c.mu.Lock()
		c.jobs = next
		c.mu.Unlock()
	}
	return list, err
}

func (c *caller) JobOutput(ctx context.Context, deviceID, jobID, ask string, part contract.JobRead, wait time.Duration) (contract.SignedAnswer, error) {
	api, err := c.hub(ctx)
	if err != nil {
		return contract.SignedAnswer{}, err
	}
	return api.JobOutput(ctx, deviceID, jobID, ask, part, wait)
}

func (c *caller) StopJob(ctx context.Context, deviceID, jobID string, r contract.SignedAsk) (contract.SignedAnswer, error) {
	api, err := c.hub(ctx)
	if err != nil {
		return contract.SignedAnswer{}, err
	}
	return api.StopJob(ctx, deviceID, jobID, r)
}

func (c *caller) DataMissing(ctx context.Context, spaceID, cwd, on string) (contract.DataMissing, error) {
	api, err := c.hub(ctx)
	if err != nil {
		return contract.DataMissing{}, err
	}
	return api.DataMissing(ctx, spaceID, cwd, on)
}

// Machines are those of the list that the owner's computers signed, in the order of `lunafold machines` (jobs.md §15.1). The list
// says who each one is and the machine's own report what it is made of. The hub says only whether it is there.
func (c *caller) Machines(ctx context.Context) ([]tools.Machine, error) {
	api, err := c.hub(ctx)
	if err != nil {
		return nil, err
	}
	me := c.book.Me()
	if me == "" {
		if err := c.book.Problem(); err != nil && !errors.Is(err, signing.ErrNoList) {
			return nil, tools.Trouble("the list of your machines cannot be read here. See why: lunafold status")
		}
		return nil, tools.Trouble("this computer is not connected yet. Type here: " + contract.SetupCommand(""))
	}
	var raw json.RawMessage
	if _, err := api.Do(ctx, routerapi.Request{Method: http.MethodGet, Path: "/v1/status", Retry: true}, &raw); err != nil {
		return nil, err
	}
	var status machinesStatus
	var more struct {
		Devices []struct {
			DeviceID     string                `json:"deviceId"`
			LastSeenAt   int64                 `json:"lastSeenAt"`
			Capabilities []contract.Capability `json:"capabilities"`
		} `json:"devices"`
		Machine struct {
			DeviceID string `json:"deviceId"`
			Power    struct {
				Provider contract.HostProvider `json:"provider"`
			} `json:"power"`
		} `json:"machine"`
	}
	if err := errors.Join(json.Unmarshal(raw, &status), json.Unmarshal(raw, &more)); err != nil {
		return nil, tools.Trouble("your hub's answer cannot be read.")
	}
	rows := machineRows(status, nil, me)
	if slices.ContainsFunc(rows, func(r machineRow) bool { _, on := signed.Machine(c.book.List(), r.DeviceID); return !on }) {
		_ = c.book.Fresh(ctx) // it can be new; without an answer the list that is here counts
	}
	list := c.book.List()
	for _, m := range list.Machines { // the hub cannot leave one out
		if !slices.ContainsFunc(rows, func(r machineRow) bool { return r.DeviceID == m.ID }) {
			rows = append(rows, machineRow{DeviceID: m.ID, State: "offline"})
		}
	}
	reports, err := c.signed.Reports(ctx)
	if err != nil {
		return nil, err
	}
	var out []tools.Machine
	since := map[string]int64{}
	for _, r := range rows {
		on, ok := signed.Machine(list, r.DeviceID)
		if !ok {
			continue
		}
		said, has := reports[on.ID]
		r.Hardware = cleanHardware(said.Hardware)
		m := tools.Machine{ID: on.ID, Name: on.Name, Kind: contract.DeviceLaptop, OS: said.OS, State: r.State, This: on.ID == me, Has: machineHas(r), Yes: r.WaitsForYes,
			NoReport: !has || said.OS == ""}
		if on.Kind == contract.KindServer {
			m.Kind, m.NoFiles = contract.DeviceMachine, on.Files != contract.FilesAll
		}
		for _, d := range more.Devices {
			if d.DeviceID == r.DeviceID {
				m.Since, m.Starts = d.LastSeenAt, slices.Contains(d.Capabilities, contract.CapabilityJobStart)
			}
		}
		m.Rented = r.DeviceID == more.Machine.DeviceID && !slices.Contains([]contract.HostProvider{"", contract.HostHome, contract.HostOther}, more.Machine.Power.Provider)
		since[on.ID] = on.Since
		out = append(out, m)
	}
	// This computer, the others by name, then the servers by age, all as the list says it.
	rank := func(m tools.Machine) int {
		switch {
		case m.This:
			return 0
		case m.Kind != contract.DeviceMachine:
			return 1
		}
		return 2
	}
	slices.SortStableFunc(out, func(a, b tools.Machine) int {
		if c := cmp.Compare(rank(a), rank(b)); c != 0 || rank(a) == 2 {
			return cmp.Or(c, cmp.Compare(since[a.ID], since[b.ID]))
		}
		return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out, nil
}

// standstills are the commands for whose end changes wait on their machine, a line for each project (jobs.md §13.11); none when the hub does
// not answer soon.
func (e *Env) standstills(ctx context.Context) []string {
	ctx, stop := context.WithTimeout(ctx, contract.RunSmallAskMs*time.Millisecond)
	defer stop()
	c := newCaller(e)
	list, err := c.signed.Jobs(ctx)
	wait := func(j contract.JobView) bool {
		return j.EndedAt == nil && j.Waits == "" && slices.Contains(j.Notes, "changes") && contract.IsJobID(j.JobID) // the id is typed too
	}
	if err != nil || !slices.ContainsFunc(list, wait) {
		return nil
	}
	machines, err := c.Machines(ctx)
	if err != nil {
		return nil
	}
	waiting := slices.DeleteFunc(slices.Clone(list), func(j contract.JobView) bool { return !wait(j) })
	return tools.Standstills(waiting, machines, c.Place, func(j contract.JobView) bool {
		id, _ := jobNamed(list, j.Name, true)
		return id == j.JobID
	})
}

// machineHas is what a machine said that it has (jobs.md §14.1).
func machineHas(r machineRow) (has []string) {
	if h := r.Hardware; h != nil {
		if h.CPUs != nil && *h.CPUs > 0 {
			has = append(has, plural(*h.CPUs, "core"))
		}
		if h.MemoryBytes != nil && memoryText(*h.MemoryBytes) != "" {
			has = append(has, memoryText(*h.MemoryBytes)+" memory")
		}
		for _, card := range cardTexts(h.GPUs) {
			if r.GPU != nil && gpuWords[r.GPU.State] != "" {
				card += " (" + gpuWords[r.GPU.State] + ")"
			}
			has = append(has, card)
		}
		if h.Xcode {
			has = append(has, "Xcode")
		}
	}
	if r.DiskFreeBytes != nil && *r.DiskFreeBytes >= 0 {
		has = append(has, diskText(*r.DiskFreeBytes)+" free")
	}
	return has
}

// cardTexts are the different graphics cards of a machine, each once. The machine says their names, an agent reads them, and no
// pattern tells a name from an order: so they always stand in quotes.
func cardTexts(gpus []contract.HardwareGPU) (texts []string) {
	for _, c := range cardGroups(gpus) {
		text := fmt.Sprintf("%q", c.name)
		if c.count > 1 {
			text = fmt.Sprintf("%d × %s", c.count, text)
		}
		if c.memory != "" {
			text += " " + c.memory
		}
		texts = append(texts, text)
	}
	return texts
}

func (c *caller) Folder(dir string) (tools.Folder, error) {
	cfg, err := c.config()
	if err != nil {
		return tools.Folder{}, err
	}
	if !filepath.IsAbs(dir) {
		return tools.Folder{}, tools.Trouble("folder has to be an absolute path.")
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return tools.Folder{}, tools.Trouble("there is no such folder here.")
	}
	if st, err := os.Stat(real); err != nil || !st.IsDir() {
		return tools.Folder{}, tools.Trouble("there is no such folder here.")
	}
	var linked []string
	for _, s := range cfg.Spaces {
		linked = append(linked, c.short(s.Path))
		root, err := os.Stat(s.Path)
		if err != nil {
			continue
		}
		for at := real; ; at = filepath.Dir(at) { // the disk says which folder it is, whatever its letters
			if st, err := os.Stat(at); err == nil && os.SameFile(st, root) {
				rel, err := filepath.Rel(at, real)
				if err != nil {
					return tools.Folder{}, err
				}
				return c.synced(s, real, filepath.ToSlash(rel))
			}
			if at == filepath.Dir(at) {
				break
			}
		}
	}
	if len(linked) == 0 {
		return tools.Folder{}, tools.Trouble("no folder of this computer is linked yet. To link one: " + contract.SetupCommand(""))
	}
	return tools.Folder{}, tools.Trouble("Only folders in " + strings.Join(linked, " and ") + " can run there.")
}

func (c *caller) synced(s contract.LocalSpace, dir, cwd string) (tools.Folder, error) {
	if cwd == "." {
		cwd = ""
	}
	space, err := os.OpenRoot(s.Path)
	if err != nil {
		return tools.Folder{}, err
	}
	defer space.Close()
	if cwd, err = envfile.Synced(space, cwd); errors.Is(err, envfile.ErrLeftOut) {
		return tools.Folder{}, tools.Trouble("This folder does not sync, so %T does not have it. Run it from the project itself.")
	} else if err != nil {
		return tools.Folder{}, err
	}
	if stays := node.Stays(s, cwd); stays != "" {
		return tools.Folder{}, tools.Trouble(stays)
	}
	f := c.Place(s.SpaceID, cwd)
	f.Dir = dir
	if one, more := projectsIn(space, f); one != "" {
		here, one := c.folderText(filepath.Join(s.Path, filepath.FromSlash(cwd))), c.folderText(filepath.Join(s.Path, filepath.FromSlash(one)))
		if more {
			return tools.Folder{}, tools.Trouble(here + " holds several projects. Name the folder of one, such as " + one + ".")
		}
		return tools.Folder{}, tools.Trouble(here + " holds a project and is none itself. Name its folder: " + one)
	}
	return f, nil
}

// projectsIn looks for projects in a folder that is none itself, two levels down at most: the one that git worked in last, and
// whether there are more. A folder below the linked one that has a file of its own beside them, such as a program beside the
// repositories it uses, is a project too: "" then, as with none.
func projectsIn(space *os.Root, f tools.Folder) (newest string, more bool) {
	if _, err := space.Lstat(path.Join(f.Project, ".git")); err == nil || f.Project != f.Cwd {
		return "", false
	}
	var at time.Time
	end := time.Now().Add(contract.RunSmallAskMs * time.Millisecond)
	var look func(dir string, deep int) (own bool)
	look = func(dir string, deep int) (own bool) {
		list, _ := fs.ReadDir(space.FS(), path.Join(".", dir))
		for _, en := range list {
			name := en.Name()
			if strings.HasPrefix(name, ".") || name == "node_modules" || time.Now().After(end) {
				continue
			}
			if !en.IsDir() {
				own = own || en.Type().IsRegular() && !slices.Contains([]string{".md", ".txt"}, path.Ext(name))
				continue
			}
			in := path.Join(dir, name)
			if st, err := space.Lstat(path.Join(in, ".git")); err != nil {
				if deep > 1 {
					look(in, deep-1)
				}
			} else if more = newest != ""; !more || st.ModTime().After(at) {
				newest, at = in, st.ModTime()
			}
		}
		return own
	}
	if look(f.Cwd, 2) && f.Cwd != "" {
		return "", false
	}
	return newest, more
}

// short is a folder as a person writes it.
func (c *caller) short(dir string) string {
	if rel, err := filepath.Rel(c.e.Home, dir); err == nil && filepath.IsLocal(rel) {
		return path.Join("~", filepath.ToSlash(rel))
	}
	return dir
}

// folderName is a path without a blank or a sign that a sentence has.
var folderName = regexp.MustCompile(`^[\p{L}\p{M}\p{N}._~+@:/\\-]+$`)

// folderText is short in a sentence that an agent reads. Another machine can have made the folder, so any other name is quoted.
func (c *caller) folderText(dir string) string {
	if dir = c.short(dir); folderName.MatchString(dir) {
		return dir
	}
	return fmt.Sprintf("%q", contract.OneLine(dir, contract.RunCommandMaxChars))
}

func (c *caller) Place(spaceID, cwd string) tools.Folder {
	f := tools.Folder{SpaceID: spaceID, Cwd: cwd, Project: cwd}
	cfg, _ := c.e.loadConfig()
	i := slices.IndexFunc(cfg.Spaces, func(s contract.LocalSpace) bool { return s.SpaceID == spaceID })
	if i >= 0 {
		if space, err := os.OpenRoot(cfg.Spaces[i].Path); err == nil {
			defer space.Close()
			if root, err := envfile.ProjectRoot(space, cwd); err == nil {
				f.Project = root
			}
		}
	}
	if f.Name = path.Base(f.Project); f.Project == "" {
		f.Name = "this folder"
		if i >= 0 {
			f.Name = filepath.Base(cfg.Spaces[i].Path)
		}
	}
	return f
}

func (c *caller) Flush(ctx context.Context, r contract.FlushRequest) (contract.FlushResponse, error) {
	res, err := c.e.client().FlushFolder(ctx, r)
	return res, daemonWords(ctx, err)
}

func (c *caller) Applied(ctx context.Context, spaceID, folder string) (contract.AppliedResponse, error) {
	at, err := c.e.client().Applied(ctx, spaceID, folder)
	return at, daemonWords(ctx, err)
}

func (c *caller) Results(ctx context.Context, r contract.SyncResultsRequest) (contract.SyncResultsResponse, error) {
	res, err := c.e.client().Results(ctx, r)
	return res, daemonWords(ctx, err)
}

// daemonWords says it when the daemon is the one that does not answer.
func daemonWords(ctx context.Context, err error) error {
	var ce *contract.Error
	switch {
	case err == nil || ctx.Err() != nil || errors.As(err, &ce):
		return err
	case errors.Is(err, control.ErrDaemonDown):
		return tools.Trouble("Lunafold does not run on this computer. To start it: lunafold daemon start")
	}
	return tools.Trouble("Lunafold on this computer did not answer. Ask again in a minute.")
}

func (c *caller) Git(ctx context.Context, dir string) *contract.GitAuthor {
	ctx, stop := context.WithTimeout(ctx, contract.RunSmallAskMs*time.Millisecond)
	defer stop()
	if at, err := exec.LookPath("git"); err != nil {
		return nil
	} else if runtime.GOOS == "darwin" && at == "/usr/bin/git" { // without Apple's tools this one opens a window
		if _, err := c.e.Command(ctx, "/usr/bin/xcode-select", "-p"); err != nil {
			return nil
		}
	}
	get := func(key string) string {
		out, err := c.e.Command(ctx, "git", "-C", dir, "config", "--get", key)
		if err != nil {
			return ""
		}
		return strings.TrimRight(out, "\r\n")
	}
	author := contract.GitAuthor{Name: get("user.name"), Email: get("user.email")}
	if !author.Valid() {
		return nil
	}
	return &author
}

func (c *caller) Packages(ctx context.Context, f tools.Folder) string {
	cfg, err := c.config()
	if err != nil {
		return ""
	}
	i := slices.IndexFunc(cfg.Spaces, func(s contract.LocalSpace) bool { return s.SpaceID == f.SpaceID })
	if i < 0 {
		return ""
	}
	project, err := os.OpenRoot(filepath.Join(cfg.Spaces[i].Path, filepath.FromSlash(f.Project)))
	if err != nil {
		return ""
	}
	defer project.Close()
	ctx, stop := context.WithTimeout(ctx, contract.RunSmallAskMs*time.Millisecond)
	defer stop()
	n, err := needs.Look(ctx, project, nil)
	if err != nil {
		return ""
	}
	var names []string
	for _, u := range n.Units {
		if name := string(u.Manager); name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return strings.Join(names, ", ")
}
