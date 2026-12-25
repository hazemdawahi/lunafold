package runner

import (
	"cmp"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/hosthelper"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/fakews"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
)

const thisBoot = "0f7f1c52-6a0e-4d7c-9d6b-3a3b1f0f7c11"

// gpuFile is what root's unit writes, with each edit "key=value" in the place of that key's line.
func gpuFile(edits ...string) string {
	lines := []string{"boot=" + thisBoot, "at=1797431400000", "state=ready", "reason=", "maker=nvidia", "card=NVIDIA L4", "count=1", "memory_mb=23034",
		"driver=580.196.07", "cuda=13", "restart=", "line=The GPU on gpu-box is ready: NVIDIA L4, 23 GB, driver 580.196.07, runs CUDA 13 and older."}
	for _, edit := range edits {
		key, _, _ := strings.Cut(edit, "=")
		i := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, key+"=") })
		lines[i] = edit
	}
	return strings.Join(lines, "\n") + "\n"
}

func readyL4() *contract.GPUReport {
	return &contract.GPUReport{State: contract.GPUReady, Maker: "nvidia", Card: "NVIDIA L4", Count: 1, MemoryMb: new(int64(23034)), Driver: "580.196.07", Cuda: new(int64(13)),
		Line: "The GPU on gpu-box is ready: NVIDIA L4, 23 GB, driver 580.196.07, runs CUDA 13 and older.", At: 1797431400000}
}

// aDevice stands for a device file, which only root can make: a plain file with these words.
const aDevice = "a device"

func isTestDevice(st os.FileInfo) bool {
	return st.Mode().IsRegular() && st.Size() == int64(len(aDevice))
}

// cardRig is the card of a server whose / is a folder.
type cardRig struct {
	*gpuCard
	t     *testing.T
	clock *fakes.Clock
	news  int  // how often device.status had something new to say
	smi   bool // nvidia-smi lists the card
	asked int
	looks int // how often the unit was asked to look
}

func newCardRig(t *testing.T) *cardRig {
	t.Helper()
	g := &cardRig{t: t, clock: fakes.NewClock(time.UnixMilli(1797431500000)), smi: true}
	root := t.TempDir()
	g.gpuCard = &gpuCard{root: root, control: filepath.Join(root, hosthelper.Dir), name: "gpu-box", container: true, ofRoot: func(os.FileInfo) bool { return true },
		device: isTestDevice, every: time.Minute, clock: g.clock, log: slog.New(slog.DiscardHandler), look: make(chan struct{}, 1),
		notes: filepath.Join(root, "etc", "agent", "MACHINE.md"), changed: func() { g.news++ }}
	g.lists = func(context.Context) bool { g.asked++; return g.smi }
	g.unit = func(context.Context) { g.looks++ }
	writeTestFile(t, filepath.Join(root, "proc", "sys", "kernel", "random", "boot_id"), thisBoot+"\n")
	return g
}

func (g *cardRig) write(text string) {
	g.t.Helper()
	writeTestFile(g.t, filepath.Join(g.control, "gpu"), text)
	g.read()
}

// has makes device files, closed to everybody but their owner.
func (g *cardRig) has(names ...string) {
	g.t.Helper()
	for _, name := range names {
		path := filepath.Join(g.root, "dev", name)
		writeTestFile(g.t, path, aDevice)
		if err := os.Chmod(path, 0o600); err != nil {
			g.t.Fatal(err)
		}
	}
}

func (g *cardRig) mode(name string) os.FileMode {
	g.t.Helper()
	st, err := os.Lstat(filepath.Join(g.root, "dev", name))
	if err != nil {
		g.t.Fatal(err)
	}
	return st.Mode().Perm()
}

func (g *cardRig) want(what string, want *contract.GPUReport) {
	g.t.Helper()
	if got := g.said.Load(); !reflect.DeepEqual(got, want) {
		a, _ := json.Marshal(got)
		b, _ := json.Marshal(want)
		g.t.Errorf("%s:\n got %s\nwant %s", what, a, b)
	}
}

func (g *cardRig) note() string {
	g.t.Helper()
	raw, err := os.ReadFile(g.notes)
	if err != nil && !os.IsNotExist(err) {
		g.t.Fatal(err)
	}
	return string(raw)
}

func TestTheFileOfTheCard(t *testing.T) {
	g := newCardRig(t)
	g.read()
	g.want("no file", nil)
	g.write(gpuFile())
	g.want("a ready card", readyL4())
	if g.read(); g.news != 1 {
		t.Errorf("%d times news for one change", g.news)
	}

	for state, edits := range map[contract.GPUState][]string{
		contract.GPUSettingUp:   {"reason=waits_for_quiet"},
		contract.GPURestarting:  nil,
		contract.GPURestart:     {"restart=now"},
		contract.GPUUnavailable: {"reason=next_kernel_incomplete"},
		contract.GPUOff:         {"reason=not_agreed"},
	} {
		g.write(gpuFile(append(edits, "state="+string(state))...))
		got := g.said.Load()
		if got == nil || got.State != state || len(edits) > 0 && !strings.HasSuffix(edits[0], "="+got.Reason+got.Restart) {
			t.Errorf("%s became %+v", state, got)
		}
	}
	g.write(gpuFile("state=resting"))
	if got := g.said.Load(); got == nil || got.State != contract.GPUUnavailable {
		t.Errorf("a state of a newer version became %+v", got)
	}
	eight := readyL4()
	eight.Card, eight.Count, eight.MemoryMb, eight.Cuda, eight.Driver = "NVIDIA H100 80GB HBM3", 8, nil, nil, ""
	g.write(gpuFile("card="+eight.Card, "count=8", "memory_mb=", "cuda=", "driver="))
	g.want("8 cards, and nothing else is known", eight)

	whole := gpuFile()
	big := strings.TrimSuffix(whole, "\n") + strings.Repeat("x", 1<<20) + "\n"
	for name, text := range map[string]string{
		"from before the last start": gpuFile("boot=9b1c0a51-0000-4d7c-9d6b-3a3b1f0f7c11"),
		"without a boot id":          gpuFile("boot="),
		"empty":                      "",
		"JSON":                       `{"state":"ready"}` + "\n",
		"1 MB":                       big,
		"a key twice":                whole + "state=off\n",
		"a key too few":              strings.Replace(whole, "cuda=13\n", "", 1),
		"a card with a line break":   gpuFile("card=NVIDIA\rL4"),
		"another maker":              gpuFile("maker=intel"),
		"no number of cards":         gpuFile("count="),
		"no time":                    gpuFile("at=today"),
		"nobody may restart":         gpuFile("state=restart"),
	} {
		g.write(whole)
		g.write(text)
		g.want(name, nil)
	}
	for n := range len(whole) {
		if _, r := parseGPU(whole[:n]); r != nil {
			t.Fatalf("the first %d bytes of the file count", n)
		}
	}
	g.write(whole + "a_newer_key=x\n")
	g.want("a key of a newer version", readyL4())
	raw, _ := json.Marshal(g.said.Load())
	if strings.Contains(string(raw), "newer") || strings.Contains(string(raw), g.root) || strings.Contains(string(raw), thisBoot) {
		t.Errorf("the report has more than its fields: %s", raw)
	}
}

func TestAFileOfTheCardThatIsNotRoots(t *testing.T) {
	g := newCardRig(t)
	path := filepath.Join(g.control, "gpu")
	g.write(gpuFile())
	g.ofRoot = func(os.FileInfo) bool { return false }
	g.read()
	g.want("somebody else's", nil)
	g.ofRoot = func(os.FileInfo) bool { return true }
	g.read()
	g.want("root's again", readyL4())
	if err := os.Rename(path, path+".real"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path+".real", path); err != nil {
		t.Skip("no links here")
	}
	g.read()
	g.want("behind a link", nil)
	_ = os.Remove(path)
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	g.read()
	g.want("a folder", nil)
}

func TestTheDeviceFilesAreOpenToTheAgents(t *testing.T) {
	g := newCardRig(t)
	g.open() // no /dev/dri, no card
	g.has("nvidia0", "nvidiactl", "nvidia-uvm", "kfd", "dri/renderD128", "dri/card0", "sda", "nvidia-caps/nvidia-cap1")
	writeTestFile(t, filepath.Join(g.root, "dev", "nvidia-notes"), "a plain file")
	_ = os.Chmod(filepath.Join(g.root, "dev", "nvidia-notes"), 0o600)
	if err := os.Symlink("sda", filepath.Join(g.root, "dev", "nvidia7")); err != nil {
		t.Skip("no links here")
	}
	g.open()
	for name, want := range map[string]os.FileMode{"nvidia0": 0o666, "nvidiactl": 0o666, "nvidia-uvm": 0o666, "kfd": 0o666, "dri/renderD128": 0o666,
		"dri/card0": 0o600, "sda": 0o600, "nvidia-notes": 0o600, "nvidia-caps/nvidia-cap1": 0o600} {
		if got := g.mode(name); got != want {
			t.Errorf("%s has the mode %o, want %o", name, got, want)
		}
	}

	// A folder behind a link is another folder.
	h := newCardRig(t)
	h.has("other/renderD128")
	if err := os.Symlink("other", filepath.Join(h.root, "dev", "dri")); err != nil {
		t.Fatal(err)
	}
	if h.open(); h.mode("other/renderD128") != 0o600 {
		t.Error("a device file behind a link was opened")
	}
	// On a computer the device files are its owner's.
	h.container = false
	h.has("nvidia0")
	if h.open(); h.mode("nvidia0") != 0o600 {
		t.Error("a computer's device file was opened")
	}
}

func TestACardThatGoesAndComes(t *testing.T) {
	g := newCardRig(t)
	g.has("nvidia0", "nvidiactl", "nvidia-uvm")
	look := func() { g.check(t.Context()) }
	g.write(gpuFile("state=setting_up"))
	if look(); g.asked != 0 {
		t.Error("nvidia-smi was asked about a card that is not ready")
	}
	g.write(gpuFile("count=2"))
	two := readyL4()
	two.Count = 2
	g.smi = false
	look()
	g.want("one miss", two)
	g.smi = true
	look()
	g.smi = false
	look()
	g.want("one miss after an answer", two)
	if g.looks != 0 {
		t.Error("the unit was asked after one miss")
	}
	look()
	g.want("two misses", two)
	if g.looks != 1 {
		t.Errorf("after two misses the unit was asked %d times", g.looks)
	}
	look()
	lost := *two
	lost.State, lost.Reason, lost.Restart, lost.At = contract.GPURestart, "lost", contract.GPURestartOwner, 1797431500000
	lost.Line = "The GPU on gpu-box does not answer any more: 2 x NVIDIA L4. A restart of gpu-box can bring it back."
	g.want("three misses", &lost)
	if contract.TakeGPU(&lost) == nil {
		t.Error("the hub does not take a lost card")
	}
	g.clock.Advance(time.Hour)
	news := g.news
	look()
	g.read()
	if g.want("it stays lost since then", &lost); g.news != news || g.looks != 1 {
		t.Error("a card that stays lost is no news")
	}
	g.has("nvidia-uvm-tools") // it comes with the first use
	g.smi = true
	look()
	if g.want("it answers again", two); g.mode("nvidia-uvm-tools") != 0o666 {
		t.Error("a device file that came later stays closed")
	}

	// The device files are gone, as after a reload of systemd in some modes: nobody asks nvidia-smi then.
	_ = os.Remove(filepath.Join(g.root, "dev", "nvidia-uvm"))
	asked := g.asked
	look()
	look()
	look()
	if g.want("without its device file", func() *contract.GPUReport { l := lost; l.At += time.Hour.Milliseconds(); return &l }()); g.asked != asked {
		t.Error("nvidia-smi was asked without a card")
	}
	g.write(gpuFile("state=unavailable", "reason=start_failed", "at=1797431600000"))
	if got := g.said.Load(); got == nil || got.Reason != "start_failed" {
		t.Errorf("the unit's word does not count over a lost card: %+v", got)
	}

	// An AMD card is there with its two device files.
	g.write(gpuFile("maker=amd", "card=AMD Instinct MI210"))
	g.has("kfd", "dri/renderD128")
	look()
	look()
	if got := g.said.Load(); got.State != contract.GPUReady || g.asked != asked {
		t.Errorf("an AMD card: %+v, asked %d times", got, g.asked-asked)
	}
	_ = os.Remove(filepath.Join(g.root, "dev", "kfd"))
	look()
	look()
	look()
	if got := g.said.Load(); got.Reason != "lost" {
		t.Errorf("an AMD card without /dev/kfd: %+v", got)
	}

	// In WSL2 a card of NVIDIA's is one device file.
	g.write(gpuFile("at=1797431700000"))
	g.has("dxg")
	look()
	look()
	look()
	if got := g.said.Load(); got.State != contract.GPUReady || g.mode("dxg") != 0o666 {
		t.Errorf("a card in WSL2: %+v", got)
	}
}

// The unit writes while nvidia-smi is asked: the old answer says nothing about the new state.
func TestAnAnswerThatComesTooLate(t *testing.T) {
	g := newCardRig(t)
	g.has("nvidia0", "nvidia-uvm")
	g.write(gpuFile())
	g.smi = false
	g.check(t.Context())
	g.lists = func(context.Context) bool { g.write(gpuFile("at=1797431600000")); return false }
	g.check(t.Context())
	want := readyL4()
	want.At = 1797431600000
	g.want("the new state", want)
}

func TestTheAgentsAreToldAboutTheCard(t *testing.T) {
	const one = "This machine has a graphics card that programs can use: NVIDIA L4, 23 GB, CUDA 13 and older. Use it for training, rendering and other heavy computing.\n"
	g := newCardRig(t)
	n := &node.Node{Adapter: noteAdapter{fakes.NewAdapter()}}
	begin := func(text string) string {
		g.t.Helper()
		if text != "" {
			writeTestFile(t, filepath.Join(g.control, "gpu"), text)
		}
		g.start(n)
		return g.note()
	}
	writeTestFile(t, filepath.Join(g.root, "etc", "agent", "MACHINE.md"), cardIs+"one that is gone.\n")
	if got := begin(""); got != "" || g.told() != "" {
		t.Errorf("without a card it says %q", got)
	}
	if got := begin(gpuFile()); got != "" {
		t.Errorf("without the device files it says %q", got)
	}
	g.has("nvidia0", "nvidia-uvm")
	if got := begin(""); got != one {
		t.Errorf("it says %q", got)
	}
	if st, err := os.Stat(g.notes); err != nil || st.Mode().Perm() != 0o644 {
		t.Errorf("the agents cannot read it: %v %v", st, err)
	}
	// The container starts before the unit has written anything about this start of the server.
	if got := begin(gpuFile("boot=9b1c0a51-0000-4d7c-9d6b-3a3b1f0f7c11")); got != one {
		t.Errorf("after a restart of the server it says %q", got)
	}
	if got := begin(gpuFile("state=setting_up", "reason=waits_for_quiet")); got != one {
		t.Errorf("in the container that has just got the card it says %q", got)
	}
	g.write(gpuFile("card=NVIDIA H100", "count=8", "memory_mb=81559", "cuda="))
	if got, want := g.note(), "This machine has a graphics card that programs can use: 8 x NVIDIA H100, 80 GB each. Use it for training, rendering and other heavy computing.\n"; got != want {
		t.Errorf("8 cards: %q", got)
	}
	g.write(gpuFile("memory_mb="))
	if got := g.note(); !strings.Contains(got, ": NVIDIA L4, CUDA 13 and older. ") {
		t.Errorf("without its memory: %q", got)
	}
	g.write(gpuFile("state=unavailable", "reason=start_failed"))
	if got := g.note(); got != "" {
		t.Errorf("a card that does not work: %q", got)
	}

	// What the image says of a server stays, with a card and without one, at each start (environment.md §10.6).
	const image = "# This machine is a server\n\n- You have no admin rights.\n"
	writeTestFile(t, g.notes, image)
	for range 2 {
		if got := begin(""); got != image || g.told() != strings.TrimSpace(image) {
			t.Errorf("without a card the image's words are %q", got)
		}
		if got := begin(gpuFile()); got != image+"\n"+one || g.told() != strings.TrimSpace(image+"\n"+one) {
			t.Errorf("with a card the image's words are %q", got)
		}
		if got := begin(gpuFile("state=unavailable", "reason=start_failed")); got != image {
			t.Errorf("without the card again the image's words are %q", got)
		}
	}
}

// noteAdapter is an adapter whose agent has a file for the whole machine.
type noteAdapter struct{ *fakes.Adapter }

func (noteAdapter) MachineFile() string { return "/etc/agent/MACHINE.md" }

// newCardServer is a runner on a server whose card is ready, with the script nvidia-smi.
func newCardServer(t *testing.T, smi string) *rig {
	t.Helper()
	g := newRig(t, func(e *Env) { e.Provider, e.HostName = "own", "gpu-box" })
	g.opts.Device, g.opts.GPUEvery = isTestDevice, 20*time.Millisecond
	adapter := g.opts.Components.Adapter
	g.opts.Components.Adapter = func(k contract.DeviceKind, a, b string) (contract.AgentAdapter, error) {
		got, err := adapter(k, a, b)
		if err != nil {
			return nil, err
		}
		return noteAdapter{got.(*fakes.Adapter)}, nil
	}
	writeTestFile(t, filepath.Join(g.root, "proc", "sys", "kernel", "random", "boot_id"), thisBoot+"\n")
	writeTestFile(t, filepath.Join(g.root, hosthelper.Dir, "gpu"), gpuFile())
	writeTestFile(t, filepath.Join(g.root, "dev", "nvidia0"), aDevice)
	writeTestFile(t, filepath.Join(g.root, "dev", "nvidia-uvm"), aDevice)
	tool := filepath.Join(g.root, "usr", "bin", "nvidia-smi")
	writeTestFile(t, tool, "#!/bin/sh\n"+smi)
	if err := os.Chmod(tool, 0o755); err != nil {
		t.Fatal(err)
	}
	return g
}

// saidOfCards are the cards of the device.status that the router got, nil for one without.
func (g *rig) saidOfCards() (out []*contract.GPUReport) {
	for _, m := range fakews.OfType[*contract.DeviceStatusMsg](g.router) {
		out = append(out, m.Status.GPU)
	}
	return out
}

// inTime waits longer than two device.status are apart, also on a slow machine.
func inTime(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(90 * time.Second); !cond(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func TestARunnerReportsItsCard(t *testing.T) {
	g := newCardServer(t, `[ -e "${0%/usr/bin/*}/broken" ] || echo "NVIDIA L4, 23034"`+"\n")
	var open atomic.Bool
	g.router.SetWelcome(func(*contract.DeviceWelcomeMsg) { // no agent starts before this
		st, err := os.Stat(filepath.Join(g.root, "dev", "nvidia0"))
		open.Store(err == nil && st.Mode().Perm() == 0o666)
	})
	g.run(t)
	inTime(t, "the first status", func() bool { return len(g.saidOfCards()) > 0 })
	if got := g.saidOfCards()[0]; !reflect.DeepEqual(got, readyL4()) {
		t.Errorf("the first status says %+v", got)
	}
	if !open.Load() {
		t.Error("the device file was closed when the router first heard of this server")
	}
	if raw, _ := os.ReadFile(filepath.Join(g.root, "etc", "agent", "MACHINE.md")); !strings.Contains(string(raw), "NVIDIA L4") {
		t.Errorf("the agents are told %q", raw)
	}
	last := func(is func(*contract.GPUReport) bool) func() bool {
		return func() bool { all := g.saidOfCards(); return is(all[len(all)-1]) }
	}
	// The helper on the host answers what the runner asks (power.md §6.3).
	asked := make(chan string, 100)
	go func() {
		for dir := filepath.Join(g.root, hosthelper.Dir); t.Context().Err() == nil; time.Sleep(5 * time.Millisecond) {
			raw, err := os.ReadFile(filepath.Join(dir, "request"))
			if words := strings.Fields(string(raw)); err == nil && len(words) == 4 {
				_ = os.Remove(filepath.Join(dir, "request"))
				_ = os.WriteFile(filepath.Join(dir, "result"), []byte("asked "+words[2]+"\n"), 0o600)
				asked <- words[0]
			}
		}
	}()
	writeTestFile(t, filepath.Join(g.root, "broken"), "")
	inTime(t, "the card to be lost", last(func(r *contract.GPUReport) bool { return r != nil && r.Reason == "lost" }))
	if len(asked) != 1 || <-asked != "gpu" {
		t.Errorf("before that the unit was asked %d times", len(asked))
	}
	_ = os.Remove(filepath.Join(g.root, "broken"))
	inTime(t, "the card to be back", last(func(r *contract.GPUReport) bool { return reflect.DeepEqual(r, readyL4()) }))
	_ = os.Remove(filepath.Join(g.root, hosthelper.Dir, "gpu"))
	inTime(t, "a status without a card", last(func(r *contract.GPUReport) bool { return r == nil }))
}

// A driver that hangs costs neither the start nor the health file, and a stop does not wait for it.
func TestARunnerWhoseCardHangs(t *testing.T) {
	g := newCardServer(t, `: > "${0%/usr/bin/*}/asked"; exec sleep 600`+"\n")
	stop, done := g.run(t)
	inTime(t, "nvidia-smi to be asked", func() bool { _, err := os.Stat(filepath.Join(g.root, "asked")); return err == nil })
	inTime(t, "ready", func() bool { return g.health(t).State == StateReady })
	at := g.health(t).TS
	inTime(t, "the next health file", func() bool { h := g.health(t); return h.TS > at && h.Quiet })
	inTime(t, "the card, which counts as ready", func() bool { all := g.saidOfCards(); return len(all) > 0 && all[len(all)-1] != nil })
	stop()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the stop waits for nvidia-smi")
	}
	if g.health(t).Quiet {
		t.Error("a runner that stops says that it is quiet")
	}
}

// The unit makes the container again when the server is quiet: an agent's install would be cut in that (D-984).
func TestAServerThatInstallsAnAgentIsNotQuiet(t *testing.T) {
	g := newCardServer(t, `echo "NVIDIA L4, 23034"`+"\n")
	cpu := map[string]string{"amd64": "x64"}[runtime.GOARCH]
	for name, does := range map[string]string{
		"node": "echo v24.15.0 " + runtime.GOOS + " " + cmp.Or(cpu, runtime.GOARCH), // the image has one that is new enough
		"npm":  `cd "${0%/*}"; : > asked; while [ ! -e over ]; do sleep 0.05; done; exit 1`,
	} {
		writeTestFile(t, filepath.Join(g.root, name), "#!/bin/sh\n"+does+"\n")
		if err := os.Chmod(filepath.Join(g.root, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", g.root+string(filepath.ListSeparator)+os.Getenv("PATH"))
	g.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) { w.Settings.Agents = []string{"cline"} })
	g.run(t)
	inTime(t, "npm to be asked", func() bool { _, err := os.Stat(filepath.Join(g.root, "asked")); return err == nil })
	at := g.health(t).TS
	inTime(t, "the next health file", func() bool { h := g.health(t); return h.TS > at && h.State == StateReady })
	if g.health(t).Quiet {
		t.Error("a server that installs an agent says that it is quiet")
	}
	writeTestFile(t, filepath.Join(g.root, "over"), "")
	inTime(t, "quiet, until the next try", func() bool { return g.health(t).Quiet })
}

func TestAComputerHasNoCardToSetUp(t *testing.T) {
	g := newCardServer(t, `: > "${0%/usr/bin/*}/asked"`+"\n")
	g.opts.Env.Provider = "local"
	_ = os.Remove(filepath.Join(g.root, hosthelper.Dir, "gpu"))
	g.run(t)
	inTime(t, "ready", func() bool { return g.health(t).State == StateReady && len(g.saidOfCards()) > 0 })
	st, err := os.Stat(filepath.Join(g.root, "dev", "nvidia0"))
	if err != nil || st.Mode().Perm() == 0o666 {
		t.Errorf("its device file was changed: %v %v", st, err)
	}
	if _, err := os.Stat(filepath.Join(g.root, "etc", "agent")); err == nil {
		t.Error("a computer's agents were told")
	}
}

func TestQuiet(t *testing.T) {
	path := filepath.Join(t.TempDir(), "health.json")
	now := time.UnixMilli(1_800_000_000_000)
	quiet := true
	h := &healthFile{path: path, version: "0.1.0", clock: fakeClock{now}, probe: func() (bool, int, string) { return true, 1, "" }, quiet: func() bool { return quiet }}
	check := func(what string, at time.Time, want bool) {
		t.Helper()
		if err := CheckQuiet(path, at); (err == nil) != want {
			t.Errorf("%s: %v", what, err)
		}
	}
	check("no file", now, false)
	h.set(StateStarting)
	check("at the start", now, false)
	h.set(StateReady)
	check("ready, and nothing runs", now, true)
	check("an old file", now.Add(healthMaxAge+time.Second), false)
	quiet = false
	h.write()
	check("a reply runs", now, false)
	quiet = true
	h.set(StateDraining)
	check("it stops", now, false)
	h.set(StateReady)
	if raw, _ := os.ReadFile(path); !strings.Contains(string(raw), `"quiet":true`) {
		t.Errorf("the file: %s", raw)
	}
	h.quiet = nil
	h.write()
	if raw, _ := os.ReadFile(path); strings.Contains(string(raw), "quiet") {
		t.Errorf("a runner that knows nothing of it writes %s", raw)
	}
}
