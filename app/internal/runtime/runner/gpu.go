package runner

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/hardware"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/hosthelper"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/logsafe"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
)

// This file is the graphics card inside the server's container (machine.md §1.2, §7.11, §7.12): its device files are opened
// for the agents, what root's unit wrote about it goes into device.status, a ready card is looked at now and then, and the
// agents are told once that it is there. Nothing here can stop a start or hold one up.

// machineFiler is an adapter whose agent reads a file for the whole machine, which never syncs. An agent without one gets
// the same text with its first message.
type machineFiler interface{ MachineFile() string }

// gpuCard is the card of this server.
type gpuCard struct {
	root    string // stands for / in tests
	control string // the helper's folder, where root's unit writes the file gpu
	name    string // the server's, for a line
	// container: this is a server's container, so its device files, nvidia-smi and the agents' files are the runner's to use.
	container bool
	ofRoot    func(os.FileInfo) bool // who has to own the file gpu
	device    func(os.FileInfo) bool // a real device file
	lists     func(ctx context.Context) bool
	unit      func(ctx context.Context) // has root's unit look at the card
	every     time.Duration
	clock     contract.Clock
	log       *slog.Logger
	changed   func()        // device.status has something new to say
	look      chan struct{} // a card has just become ready: it is looked at now

	said atomic.Pointer[contract.GPUReport] // what device.status says: known, or that the card is lost

	mu     sync.Mutex
	last   *contract.GPUReport // the file's, also one from before the last start of the server
	known  *contract.GPUReport // the file's, nil while nobody knows
	misses int                 // how often in a row the ready card was not there
	notes  string              // the agent's file for the whole machine; "": it has none
}

func (r *runner) newCard() *gpuCard {
	c := &gpuCard{root: r.pathRoot(), control: r.controlDir(), name: r.env.HostName, container: r.env.Provider == "own", device: r.o.Device,
		every: r.o.GPUEvery, clock: r.clock, log: r.log.With("component", "gpu"), look: make(chan struct{}, 1),
		ofRoot: func(st os.FileInfo) bool { return !r.chown() || ofRoot(st) }}
	if c.device == nil {
		c.device = func(st os.FileInfo) bool { return st.Mode()&os.ModeCharDevice != 0 }
	}
	if c.every <= 0 {
		c.every = contract.GpuStatusIntervalMs * time.Millisecond
	}
	c.lists = func(ctx context.Context) bool {
		return len(hardware.Nvidia(ctx, hardware.Options{Root: c.root, User: r.fileOwner()})) > 0
	}
	c.unit = func(ctx context.Context) {
		if a, err := hosthelper.Ask(ctx, c.control, "gpu", "idle"); err != nil || a.Word != "asked" {
			c.log.Warn("the unit of the graphics card was not asked to look", "answer", a.Word, "error", logsafe.Err(err))
		}
	}
	c.changed = func() {
		if n := r.node(); n != nil {
			n.Engine.RefreshStatus()
		}
	}
	return c
}

// start is what comes before the first agent. n is not running yet.
func (c *gpuCard) start(n *node.Node) {
	if a, ok := n.Adapter.(machineFiler); ok && c.container {
		c.notes = filepath.Join(c.root, a.MachineFile())
	}
	c.open()
	c.read()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.tell() // also without a file: a sentence from before goes
}

// devices are the card's device files in this container, never one behind a link.
func (c *gpuCard) devices() (paths []string) {
	for _, pattern := range []string{"dev/nvidia*", "dev/dxg", "dev/kfd", "dev/dri/renderD*"} {
		if dir, err := os.Lstat(filepath.Join(c.root, filepath.Dir(pattern))); err != nil || !dir.IsDir() {
			continue
		}
		found, _ := filepath.Glob(filepath.Join(c.root, pattern))
		for _, path := range found {
			if st, err := os.Lstat(path); err == nil && c.device(st) {
				paths = append(paths, path)
			}
		}
	}
	return paths
}

// open lets everybody in this container use the card, as the small run of gpu.sh does. The server's own files stay as they
// are.
func (c *gpuCard) open() {
	if !c.container {
		return
	}
	for _, path := range c.devices() {
		st, err := os.Lstat(path)
		if err == nil && st.Mode().Perm()&0o666 != 0o666 {
			err = os.Chmod(path, 0o666)
		}
		if err != nil {
			c.log.Warn("a device file of the graphics card is not open to the agents", "device", filepath.Base(path), "error", logsafe.Err(err))
		}
	}
}

var nvidiaCard = regexp.MustCompile(`^nvidia[0-9]+$`)

// has reports whether the container was given a card of maker that a program can compute on. In WSL2 it is one file, dxg.
func (c *gpuCard) has(maker string) bool {
	var card, memory, wsl, compute, render bool
	for _, path := range c.devices() {
		name := filepath.Base(path)
		card = card || nvidiaCard.MatchString(name)
		memory = memory || name == "nvidia-uvm"
		wsl = wsl || name == "dxg"
		compute = compute || name == "kfd"
		render = render || strings.HasPrefix(name, "renderD")
	}
	if maker == "amd" {
		return compute && render
	}
	return card && memory || wsl
}

// read takes what root's unit wrote. It runs at every health tick.
func (c *gpuCard) read() {
	boot, last := c.file()
	known := last
	if id, err := os.ReadFile(filepath.Join(c.root, "proc", "sys", "kernel", "random", "boot_id")); err != nil || boot == "" || boot != strings.TrimSpace(string(id)) {
		known = nil // from before the last start of the server
	}
	c.mu.Lock()
	news := !reflect.DeepEqual(known, c.known)
	if news {
		c.known, c.misses = known, 0
		c.say(known)
	}
	if !reflect.DeepEqual(last, c.last) {
		c.last = last
		c.tell()
	}
	c.mu.Unlock()
	if news && known != nil && known.State == contract.GPUReady {
		select {
		case c.look <- struct{}{}:
		default:
		}
	}
}

// file is the unit's file with the boot id in it; nil for one that is not there, not root's or not whole.
func (c *gpuCard) file() (boot string, r *contract.GPUReport) {
	path := filepath.Join(c.control, "gpu")
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || !c.ofRoot(st) {
		return "", nil
	}
	f, err := os.Open(path)
	if err != nil {
		return "", nil
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, contract.GpuStateMaxBytes+1))
	if err != nil {
		return "", nil
	}
	return parseGPU(string(raw))
}

// gpuKeys are the keys of the unit's file (machine.md §7.11).
var gpuKeys = []string{"boot", "at", "state", "reason", "maker", "card", "count", "memory_mb", "driver", "cuda", "restart", "line"}

func parseGPU(text string) (boot string, r *contract.GPUReport) {
	if len(text) > contract.GpuStateMaxBytes || !strings.HasSuffix(text, "\n") {
		return "", nil
	}
	v := map[string]string{}
	for line := range strings.Lines(text) {
		key, value, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "=")
		if _, twice := v[key]; !ok || twice {
			return "", nil
		}
		v[key] = value
	}
	for _, key := range gpuKeys {
		if _, ok := v[key]; !ok {
			return "", nil
		}
	}
	number := func(key string) *int64 {
		n, err := strconv.ParseInt(v[key], 10, 64)
		if err != nil {
			return nil
		}
		return &n
	}
	at, count := number("at"), number("count")
	if at == nil || count == nil {
		return "", nil
	}
	return v["boot"], contract.TakeGPU(&contract.GPUReport{State: contract.GPUState(v["state"]), Reason: v["reason"], Maker: v["maker"], Card: v["card"],
		Count: *count, MemoryMb: number("memory_mb"), Driver: v["driver"], Cuda: number("cuda"), Line: v["line"], Restart: v["restart"], At: *at})
}

// say changes what device.status says; c.mu is held.
func (c *gpuCard) say(r *contract.GPUReport) {
	c.said.Store(r)
	if r == nil {
		c.log.Info("nothing is known of a graphics card")
	} else {
		c.log.Info("graphics card", "state", string(r.State), "reason", r.Reason)
	}
	c.changed()
}

// watch looks at a ready card until ctx ends: at once when it became ready, then every gpuStatusIntervalMs.
func (c *gpuCard) watch(ctx context.Context) {
	if !c.container {
		return
	}
	t := c.clock.NewTicker(c.every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.look:
		case <-t.C():
		}
		c.check(ctx)
	}
}

// check looks once whether the ready card is still there. Twice in a row not so, and root's unit looks: often a new
// container is enough. Once more not so makes it lost, until it answers again or the unit says something new. nvidia-smi
// runs as the agents' user, so its answer is theirs.
func (c *gpuCard) check(ctx context.Context) {
	c.mu.Lock()
	known := c.known
	c.mu.Unlock()
	if known == nil || known.State != contract.GPUReady {
		return
	}
	c.open()
	there := c.has(known.Maker) && (known.Maker != "nvidia" || c.lists(ctx))
	c.open() // the first use of a card can bring more of them
	if ctx.Err() != nil {
		return
	}
	if c.count(known, there) == 2 {
		c.unit(ctx)
	}
}

// count takes the answer of a look at known, and says how often in a row the card was not there.
func (c *gpuCard) count(known *contract.GPUReport, there bool) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.known != known {
		return 0 // the unit wrote something new meanwhile
	}
	if !there {
		if c.misses++; c.misses == 3 {
			c.say(c.lost(known))
		}
		return c.misses
	}
	if c.misses >= 3 {
		c.say(known)
	}
	c.misses = 0
	return 0
}

func (c *gpuCard) lost(r *contract.GPUReport) *contract.GPUReport {
	name := c.hostName()
	l := *r
	l.State, l.Reason, l.Restart, l.At = contract.GPURestart, "lost", contract.GPURestartOwner, c.clock.Now().UnixMilli()
	l.Line = fmt.Sprintf("The GPU on %s does not answer any more: %s. A restart of %s can bring it back.", name, cards(r), name)
	return &l
}

var noName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// hostName is the server's name, fit for a line.
func (c *gpuCard) hostName() string {
	name := c.name
	if name == "" {
		name, _ = os.Hostname()
	}
	if name = noName.ReplaceAllString(name, ""); name == "" {
		return "this server"
	}
	return name[:min(len(name), 64)]
}

// cards is `{card}` of machine.md §7.2.
func cards(r *contract.GPUReport) string {
	if r.Count > 1 {
		return fmt.Sprintf("%d x %s", r.Count, r.Card)
	}
	return r.Card
}

// cardIs begins the sentence of machine.md §7.12.
const cardIs = "This machine has a graphics card that programs can use: "

// tell writes the sentence about the card into the agent's file for the whole machine, behind the image's own words there
// (environment.md §10.6), or takes it away; c.mu is held. The container is often made with the card before the unit says
// ready, so a state on the way there counts too.
func (c *gpuCard) tell() {
	if c.notes == "" {
		return
	}
	had, err := os.ReadFile(c.notes)
	if os.IsNotExist(err) {
		err = nil
	}
	text, _, _ := strings.Cut(string(had), cardIs)
	if r := c.last; r != nil && (r.State == contract.GPUReady || r.State == contract.GPUSettingUp || r.State == contract.GPURestarting) && c.has(r.Maker) {
		if text = strings.TrimRight(text, "\n"); text != "" {
			text += "\n\n"
		}
		text += cardSentence(r)
	}
	switch text = strings.TrimRight(text, "\n"); {
	case err != nil || text+"\n" == string(had):
	case text == "":
		if err = os.Remove(c.notes); os.IsNotExist(err) {
			err = nil
		}
	default:
		if err = os.MkdirAll(filepath.Dir(c.notes), 0o755); err == nil {
			err = config.WriteFileAtomic(c.notes, []byte(text+"\n"), 0o644)
		}
	}
	if err != nil {
		c.log.Warn("the agents are not told about the graphics card", "error", logsafe.Err(err))
	}
}

// told is what stands in that file, for an agent that has none: it gets it with its first message.
func (c *gpuCard) told() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.notes == "" {
		return ""
	}
	had, err := os.ReadFile(c.notes)
	if err != nil && !os.IsNotExist(err) {
		c.log.Warn("an agent is not told about this server", "error", logsafe.Err(err))
	}
	return strings.TrimSpace(string(had))
}

// cardSentence is the sentence of machine.md §7.12.
func cardSentence(r *contract.GPUReport) string {
	what := cards(r)
	if r.MemoryMb != nil {
		what += fmt.Sprintf(", %d GB", (*r.MemoryMb+1023)/1024)
		if r.Count > 1 {
			what += " each"
		}
	}
	if r.Cuda != nil {
		what += fmt.Sprintf(", CUDA %d and older", *r.Cuda)
	}
	return cardIs + what + ". Use it for training, rendering and other heavy computing."
}
