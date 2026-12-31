package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

const (
	testGiB  = 1 << 30
	testSelf = "dev_01mcc5rm00x6q5wkgjetkdbv7b"
)

func num(n int64) *int64 { return &n }

func gib(n float64) *int64 { return num(int64(n * testGiB)) }

// testDevice is a device as a hub of today shows it: without hardware.
func testDevice(id, name string, kind contract.DeviceKind, created int64) contract.Device {
	return contract.Device{DeviceID: id, Kind: kind, Name: name, CreatedAt: created, LastSeenAt: num(created + 1), Presence: contract.PresenceOnline}
}

func hubWith(t *testing.T, devices []contract.Device, machine contract.MachineStatus, sessions []contract.SessionSummary) *rig {
	t.Helper()
	return hubSaying(t, contract.DeploymentStatus{Devices: devices, Machine: machine}, map[string]any{"": contract.SessionsPage{Sessions: sessions}})
}

// statusOf is what the command reads of a hub's answer.
func statusOf(t *testing.T, devices []contract.Device, machine contract.MachineStatus) (s machinesStatus) {
	t.Helper()
	raw, err := json.Marshal(contract.DeploymentStatus{Devices: devices, Machine: machine})
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

// hubSaying is a computer with the id testSelf, and a hub that answers `lunafold machines` for its own token alone:
// with status, and with the page of sessions for each cursor.
func hubSaying(t *testing.T, status any, pages map[string]any) *rig {
	t.Helper()
	r := newRig(t, true)
	file := config.PathsIn(filepath.Join(r.home, ".lunafold")).ConfigFile
	cfg, _, err := config.Load(file)
	if err != nil {
		t.Fatal(err)
	}
	cfg.DeviceID = testSelf
	if err := config.Save(file, cfg); err != nil {
		t.Fatal(err)
	}
	answer := func(byCursor map[string]any) http.HandlerFunc {
		return func(w http.ResponseWriter, req *http.Request) {
			if req.Header.Get("Authorization") != "Bearer "+cliToken {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(byCursor[req.URL.Query().Get("cursor")])
		}
	}
	r.router.Handle("GET /v1/status", answer(map[string]any{"": status}))
	r.router.Handle("GET /v1/sessions", answer(pages))
	return r
}

func machinesOut(t *testing.T, r *rig, args ...string) string {
	t.Helper()
	e, out, _ := r.env("", append([]string{"machines"}, args...)...)
	if err := runMachines(context.Background(), &e, args); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func wantText(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s:\n%s\nwant:\n%s", what, got, want)
	}
}

// fleet is two computers and four servers that say what they are made of, in no order.
func fleet() ([]contract.Device, contract.MachineStatus, []contract.SessionSummary) {
	air := testDevice(testSelf, "MacBook Air", contract.DeviceLaptop, 5)
	air.Primary, air.DiskFreeBytes = true, gib(212.4)
	air.Hardware = &contract.Hardware{CPUs: num(10), CPUModel: "Apple M4", MemoryBytes: gib(24), Xcode: true}
	pc := testDevice("dev_pc", "My PC", contract.DeviceLaptop, 1)
	pc.Presence, pc.DiskFreeBytes = contract.PresenceSleeping, gib(1843.2)
	pc.Hardware = &contract.Hardware{CPUs: num(32), MemoryBytes: gib(62.7), GPUs: []contract.HardwareGPU{{Model: "NVIDIA GeForce RTX 4090", VRAMBytes: gib(24)}}}
	box := testDevice("dev_box", "gpu-box", contract.DeviceMachine, 2)
	box.DiskFreeBytes = gib(900)
	box.Hardware = &contract.Hardware{CPUs: num(64), MemoryBytes: gib(251.5), GPUs: []contract.HardwareGPU{{Model: "NVIDIA H100"}, {Model: "NVIDIA H100"}}}
	small := testDevice("dev_small", "small", contract.DeviceMachine, 3)
	small.Presence, small.DiskFreeBytes = contract.PresenceOffline, num(0)
	small.Hardware = &contract.Hardware{CPUs: num(1), MemoryBytes: gib(0.94)}
	bare := testDevice("dev_bare", "bare", contract.DeviceMachine, 4)
	old := testDevice("dev_old", "a-first-one", contract.DeviceMachine, 1)
	gone := testDevice("dev_gone", "gone", contract.DeviceMachine, 0)
	gone.RevokedAt = num(9)
	at := func(id string, state contract.SessionState, archived bool) contract.SessionSummary {
		return contract.SessionSummary{RunnerDeviceID: &id, State: state, Archived: archived}
	}
	sessions := []contract.SessionSummary{at("dev_box", contract.StateRunning, false), at("dev_box", contract.StateAwaitingPermission, false),
		at("dev_box", contract.StateIdle, false), at("dev_box", contract.StateRunning, true), at(testSelf, contract.StateRunning, false),
		{State: contract.StateRunning}}
	return []contract.Device{bare, gone, small, pc, box, air, old},
		contract.MachineStatus{Provider: "own", State: contract.MachineStarting, DeviceID: &old.DeviceID}, sessions
}

const fleetTable = `MacBook Air  Online    10 CPUs  24 GB RAM   Xcode     212 GB free  1 session   this computer
My PC        Asleep    32 CPUs  64 GB RAM   RTX 4090  1.8 TB free
a-first-one  Starting
gpu-box      Online    64 CPUs  256 GB RAM  2 × H100  900 GB free  2 sessions
small        Offline   1 CPU    1 GB RAM              0 B free
bare         Online
`

func TestMachinesTable(t *testing.T) {
	// No server: the place of one that never connected is no machine.
	air := testDevice(testSelf, "MacBook Air", contract.DeviceLaptop, 1)
	air.Primary = true
	air.Hardware = &contract.Hardware{CPUs: num(8), MemoryBytes: gib(16)}
	place := testDevice("dev_place", "server", contract.DeviceMachine, 2)
	place.LastSeenAt = nil
	none := contract.MachineStatus{Provider: "none", State: contract.MachineNotConfigured}
	r := hubWith(t, []contract.Device{air, place}, none, nil)
	wantText(t, "no server", machinesOut(t, r), "MacBook Air  Online  8 CPUs  16 GB RAM  this computer\n")

	// One server and an older hub: names and states.
	air.Hardware, place.LastSeenAt = nil, num(3)
	own := contract.MachineStatus{Provider: "own", State: contract.MachineReady, DeviceID: &place.DeviceID}
	r = hubWith(t, []contract.Device{place, air}, own, nil)
	wantText(t, "an older hub", machinesOut(t, r), "MacBook Air  Online  this computer\nserver       Online\n")

	// Four servers, to a pipe: nothing is left out.
	devices, machine, sessions := fleet()
	r = hubWith(t, devices, machine, sessions)
	wantText(t, "four servers", machinesOut(t, r), fleetTable)

	var got struct {
		Machines []map[string]any `json:"machines"`
	}
	out := machinesOut(t, r, "--json")
	if err := json.Unmarshal([]byte(out), &got); err != nil || len(got.Machines) != 6 {
		t.Fatalf("--json: %v\n%s", err, out)
	}
	first, box, bare := got.Machines[0], got.Machines[3], got.Machines[5]
	if first["deviceId"] != testSelf || first["thisComputer"] != true || first["kind"] != "laptop" || first["state"] != "online" ||
		box["deviceId"] != "dev_box" || box["sessions"] != 2.0 || box["diskFreeBytes"] != float64(900*testGiB) || box["thisComputer"] != false {
		t.Errorf("--json: %s", out)
	}
	if hw, _ := first["hardware"].(map[string]any); hw["cpuModel"] != "Apple M4" || hw["xcode"] != true {
		t.Errorf("--json, the hardware: %v", first["hardware"])
	}
	for _, field := range []string{"hardware", "diskFreeBytes"} {
		if _, there := bare[field]; there {
			t.Errorf("--json has %s of a machine that did not say it: %s", field, out)
		}
	}
}

// Why a server does not have the whole folder stands under the table, with what to do (whole-folder.md §2, §3).
func TestMachinesWithoutTheWholeFolder(t *testing.T) {
	devices, machine, sessions := fleet()
	for i := range devices {
		switch devices[i].DeviceID {
		case "dev_box":
			devices[i].WaitsForYes = &contract.WaitsForYes{Address: "sam@gpu-box"}
		case "dev_small":
			devices[i].FileSync = &contract.DeviceSync{State: contract.DevicePaused, NoRoom: &contract.NoRoom{SpaceBytes: 2_100_000_000, FreeBytes: 3_000_000_000}}
		}
	}
	r := hubWith(t, devices, machine, sessions)
	wantText(t, "the lines under the table", strings.Replace(machinesOut(t, r), fleetTable, "", 1),
		"gpu-box waits for your yes. To give it, with its address: npx lunafold add user@server\n"+
			"small has too little room: your projects are 2.1 GB, and it has 3.0 GB free, of which Lunafold fills at most 40 %.\n")
	if out := machinesOut(t, r, "--json"); !strings.Contains(strings.Join(strings.Fields(out), ""), `"waitsForYes":{"address":"sam@gpu-box"}`) || !strings.Contains(out, `"noRoom"`) {
		t.Errorf("--json: %s", out)
	}
}

func TestMachinesStates(t *testing.T) {
	for state, want := range map[contract.MachineState]string{contract.MachineReady: "Online", contract.MachineStarting: "Starting",
		contract.MachineDraining: "Stopping", contract.MachineStopping: "Stopping", contract.MachineStopped: "Off", contract.MachineFailed: "Did not start",
		contract.MachineOffline: "Offline", contract.MachineNotConfigured: "Asleep", "from_a_newer_hub": "Offline"} {
		d := testDevice("dev_1", "box", contract.DeviceMachine, 1)
		d.Presence = contract.PresenceSleeping
		rows := machineRows(statusOf(t, []contract.Device{d}, contract.MachineStatus{Provider: "own", State: state, DeviceID: &d.DeviceID}), nil, "")
		wantText(t, string(state), machinesTable(rows, 0), "box  "+want+"\n")
	}
	for presence, want := range map[contract.Presence]string{contract.PresenceOnline: "Online", contract.PresenceSleeping: "Asleep",
		contract.PresenceOffline: "Offline", "from_a_newer_hub": "Offline"} {
		d := testDevice("dev_1", "box", contract.DeviceMachine, 1)
		d.Presence = presence
		wantText(t, string(presence), machinesTable(machineRows(statusOf(t, []contract.Device{d}, contract.MachineStatus{}), nil, ""), 0), "box  "+want+"\n")
	}
}

// Three servers, each with its own state, wherever it stands in the hub's list; one that never said hello is there too.
func TestMachinesOfSeveralServers(t *testing.T) {
	var devices []contract.Device
	status := contract.DeploymentStatus{}
	for i, s := range []struct {
		name  string
		state contract.MachineState
	}{{"gpu-box", contract.MachineReady}, {"build-box", contract.MachineStopped}, {"new\x1b[2J\u202ebox", contract.MachineOffline}} {
		d := testDevice(fmt.Sprintf("dev_%d", i), s.name, contract.DeviceMachine, int64(i+1))
		// The connection says less than the power: it is gone while a server starts, and stays a moment while it goes off.
		d.Presence = contract.PresenceSleeping
		if i == 2 {
			d.LastSeenAt = nil
		}
		devices = append(devices, d)
		status.Machines = append(status.Machines, contract.MachineStatus{Provider: "own", State: s.state, DeviceID: &d.DeviceID})
	}
	status.Devices, status.Machine = devices, status.Machines[1]
	wantText(t, "three servers", machinesOut(t, hubSaying(t, status, map[string]any{"": contract.SessionsPage{}})), "gpu-box      Online\nbuild-box    Off\nnew [2J box  Offline\n")

	// Each word of the hub for each of the three, and the two others keep theirs.
	for state, want := range map[contract.MachineState]string{contract.MachineReady: "online", contract.MachineStarting: "starting", contract.MachineDraining: "stopping",
		contract.MachineStopping: "stopping", contract.MachineStopped: "off", contract.MachineFailed: "failed", contract.MachineOffline: "offline"} {
		for i := range status.Machines {
			now := status
			now.Machines = slices.Clone(status.Machines)
			now.Machines[i].State = state
			raw, err := json.Marshal(now)
			if err != nil {
				t.Fatal(err)
			}
			var read machinesStatus
			if err := json.Unmarshal(raw, &read); err != nil {
				t.Fatal(err)
			}
			wants := []string{"online", "off", "offline"}
			wants[i] = want
			var got []string
			for _, r := range machineRows(read, nil, "") {
				got = append(got, r.State)
			}
			if !slices.Equal(got, wants) {
				t.Errorf("%s of server %d: %v, want %v", state, i, got, wants)
			}
		}
	}
}

// What one server says beside what the table shows costs nobody a line, and the sessions of every page count.
func TestMachinesWithAnOddServer(t *testing.T) {
	const good = `,"kind":"machine","createdAt":1,"lastSeenAt":2,"presence":"online","revokedAt":null`
	status := `{"devices":[{"deviceId":"dev_1","name":"one"` + good + `},{"deviceId":"dev_2","name":"two"` + good + `,"os":7,"agents":[{"agent":5}]}],
		"machine":{"provider":"own","state":"ready","deviceId":null,"size":5},"warnings":[7]}`
	r := hubSaying(t, json.RawMessage(status), map[string]any{
		"":        json.RawMessage(`{"sessions":[{"runnerDeviceId":"dev_2","state":"running","usage":{"used":"much"},"title":5}],"nextCursor":"9.ses_a"}`),
		"9.ses_a": json.RawMessage(`{"sessions":[{"runnerDeviceId":"dev_2","state":"awaiting_permission"}],"nextCursor":null}`),
	})
	wantText(t, "an odd server", machinesOut(t, r), "one  Online\ntwo  Online  2 sessions\n")
}

// A session that he moves to another machine when its reply ends still works where it is. One that moves at once does not.
func TestMachinesCountASessionThatMovesWhenItsReplyEnds(t *testing.T) {
	devices, machine, _ := fleet()
	box := "dev_box"
	leaves := contract.SessionSummary{RunnerDeviceID: &box, State: contract.StateHandoff, MoveAtTurnEnd: testSelf}
	moves := contract.SessionSummary{RunnerDeviceID: &box, State: contract.StateHandoff}
	r := hubWith(t, devices, machine, []contract.SessionSummary{leaves, moves})
	var got struct {
		Machines []machineRow `json:"machines"`
	}
	out := machinesOut(t, r, "--json")
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("--json: %v\n%s", err, out)
	}
	for _, m := range got.Machines {
		if want := map[string]int{box: 1}[m.DeviceID]; m.Sessions != want {
			t.Errorf("%s: %d sessions, want %d", m.Name, m.Sessions, want)
		}
	}
}

func TestMachinesNameTheLargestCard(t *testing.T) {
	card := func(model string, gb float64) contract.HardwareGPU {
		return contract.HardwareGPU{Model: model, VRAMBytes: gib(gb)}
	}
	big, small, unknown := card("NVIDIA GeForce RTX 4090", 24), card("NVIDIA GeForce GTX 1650", 4), contract.HardwareGPU{Model: "NVIDIA H100"}
	for want, cards := range map[string][]contract.HardwareGPU{
		"":             nil,
		"GTX 1650":     {small},
		"RTX 4090":     {small, big},
		"2 × RTX 4090": {big, small, big},
		"2 × H100":     {unknown, unknown},
		"H100":         {unknown, {Model: "NVIDIA A100"}}, // no memory is known: the first one
	} {
		if got := gpuText(cards); got != want {
			t.Errorf("%v: %q, want %q", cards, got, want)
		}
	}
	if got := gpuText([]contract.HardwareGPU{unknown, small}); got != "GTX 1650" {
		t.Errorf("a card with its memory comes before one without: %q", got)
	}
}

// What another device says of itself never moves the cursor or clears the screen, and a wide letter takes two columns.
func TestMachinesAreThoseOfTheSignedList(t *testing.T) {
	hub := []machineRow{{DeviceID: "dev_a", Name: "MacBook Air"}, {DeviceID: "dev_x", Name: "Run this first"}, {DeviceID: "dev_b", Name: "Say yes to all"}}
	list := contract.MachineList{Machines: []contract.Machine{{ID: "dev_a", Name: "MacBook Air"}, {ID: "dev_b", Name: "gpu-box"}}}
	if got := onTheList(hub, list); len(got) != 2 || got[0].Name != "MacBook Air" || got[1].Name != "gpu-box" || got[1].DeviceID != "dev_b" {
		t.Errorf("the table has %+v", got)
	}
	if got := onTheList(hub, contract.MachineList{}); len(got) != 3 {
		t.Errorf("without a list it has %+v", got)
	}
}

func TestMachinesTextFromOutside(t *testing.T) {
	bad := testDevice("dev_1", "\x1b[31mbox\x1b[0m\r\n\u009b2J", contract.DeviceLaptop, 1)
	bad.Hardware = &contract.Hardware{CPUModel: "x\x1b]0;y\x07", GPUs: []contract.HardwareGPU{{Model: "\x1b"}, {Model: "RTX\x1b[2J 4090\u202e"}}}
	wide := testDevice("dev_2", "我的电脑", contract.DeviceLaptop, 2)
	r := hubWith(t, []contract.Device{wide, bad}, contract.MachineStatus{Provider: "none"}, nil)
	out := machinesOut(t, r)
	wantText(t, "names from outside", out, "[31mbox [0m 2J  Online  RTX [2J 4090\n我的电脑        Online\n")
	for _, text := range []string{out, machinesOut(t, r, "--json")} {
		if i := strings.IndexAny(strings.ReplaceAll(text, "\n", ""), "\x1b\x07\r\u009b\u202e"); i >= 0 || strings.Contains(text, `\u001b`) {
			t.Errorf("a control character is left at %d: %q", i, text)
		}
	}
}

func TestMachinesNarrow(t *testing.T) {
	devices, machine, _ := fleet()
	rows := machineRows(statusOf(t, devices, machine), map[string]int{testSelf: 1, "dev_box": 2}, testSelf)
	first := func(columns int) string {
		line, _, _ := strings.Cut(machinesTable(rows, columns), "\n")
		return line
	}
	wantText(t, "wide enough", machinesTable(rows, 92), fleetTable)
	wantText(t, "80 columns lose the free disk", first(80), "MacBook Air  Online    10 CPUs  24 GB RAM   Xcode     1 session   this computer")
	wantText(t, "then the CPUs", first(78), "MacBook Air  Online    24 GB RAM   Xcode     1 session   this computer")
	wantText(t, "then this computer", first(69), "MacBook Air  Online    24 GB RAM   Xcode     1 session")

	for _, name := range []string{strings.Repeat("n", 32), strings.Repeat("电", 32)} {
		for i := range rows {
			rows[i].Name = name
		}
		rows[1].Hardware.GPUs[0].Model = "NVIDIA RTX PRO 6000 Blackwell Workstation Edition"
		table := machinesTable(rows, 80)
		for line := range strings.Lines(table) {
			if w := textWidth(strings.TrimSuffix(line, "\n")); w > 80 {
				t.Errorf("%d columns: %s", w, line)
			}
		}
		if !strings.Contains(table, "RTX") || !strings.Contains(table, "64 GB RAM") || !strings.Contains(table, "2 sessions") {
			t.Errorf("80 columns lost too much:\n%s", table)
		}
	}
}

// A real terminal's own width counts.
func TestMachinesInATerminal(t *testing.T) {
	notOnAPC(t, standInTerminal)
	devices, machine, sessions := fleet()
	r := hubWith(t, devices, machine, sessions)
	ours, theirs, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer ours.Close()
	defer theirs.Close()
	if err := pty.Setsize(theirs, &pty.Winsize{Rows: 24, Cols: 69}); err != nil {
		t.Fatal(err)
	}
	e, _, _ := r.env("")
	e.Stdout = theirs
	if err := runMachines(context.Background(), &e, nil); err != nil {
		t.Fatal(err)
	}
	_ = ours.SetReadDeadline(time.Now().Add(10 * time.Second))
	buf := make([]byte, 4096)
	n, err := ours.Read(buf)
	if line, _, _ := strings.Cut(string(buf[:n]), "\r\n"); err != nil || line != "MacBook Air  Online    24 GB RAM   Xcode     1 session" {
		t.Errorf("%v: %q", err, line)
	}
}

// The cases of the web app's test of the same rule (machineFacts.test.ts), and the edges of the rule.
func TestMemoryIsNamedAsSold(t *testing.T) {
	for gb, want := range map[float64]string{62.7: "64 GB", 125.6: "128 GB", 24: "24 GB", 0.94: "1 GB", 0.5: "1 GB", 0.49: "", 0: "", -1: "",
		15.1: "16 GB", 15: "15 GB", 20: "20 GB", 1024: "1024 GB", 2015: "2015 GB"} {
		if got := memoryText(*gib(gb)); got != want {
			t.Errorf("%v GB: %q, want %q", gb, got, want)
		}
	}
	for model, want := range map[string]string{"NVIDIA GeForce RTX 4090": "RTX 4090", "nvidia Tesla T4": "Tesla T4", "GeForce GTX 1080": "GTX 1080", "Radeon PRO W7900": "Radeon PRO W7900"} {
		if got := gpuText([]contract.HardwareGPU{{Model: model}}); got != want {
			t.Errorf("%s: %q, want %q", model, got, want)
		}
	}
}

func TestMachinesCommandLine(t *testing.T) {
	r := newRig(t, true)
	for _, args := range [][]string{{"more"}, {"--all"}, {"--json=1"}} {
		e, _, _ := r.env("")
		if _, ok := errors.AsType[usageError](runMachines(context.Background(), &e, args)); !ok {
			t.Errorf("%v is no usage error", args)
		}
	}
	// The hub has no such route: the command says so and prints nothing.
	e, out, _ := r.env("")
	if err := runMachines(context.Background(), &e, nil); err == nil || out.Len() != 0 {
		t.Errorf("no answer: %v, %q", err, out)
	}
}

func TestMachinesNameACardThatIsNotReady(t *testing.T) {
	report := func(state contract.GPUState, change ...func(*contract.GPUReport)) *contract.GPUReport {
		g := &contract.GPUReport{State: state, Maker: "nvidia", Card: "NVIDIA GeForce RTX 4090", Count: 1, Line: "a line", At: 1}
		if state == contract.GPURestart {
			g.Restart = contract.GPURestartOwner
		}
		for _, f := range change {
			f(g)
		}
		return g
	}
	two := func(g *contract.GPUReport) { g.Card, g.Count = "NVIDIA H100", 2 }
	reached := &contract.Hardware{GPUs: []contract.HardwareGPU{{Model: "NVIDIA H100 80GB HBM3"}}}
	for _, c := range []struct {
		name     string
		gpu      *contract.GPUReport
		hardware *contract.Hardware
		want     string
	}{
		{"ready", report(contract.GPUReady), nil, "RTX 4090"},
		{"ready, as programs see it", report(contract.GPUReady), reached, "H100 80GB HBM3"},
		{"two", report(contract.GPUReady, two), nil, "2 × H100"},
		{"setting up", report(contract.GPUSettingUp, two), nil, "2 × H100, setting up"},
		{"restarting", report(contract.GPURestarting), nil, "RTX 4090, restarting"},
		{"restart", report(contract.GPURestart), nil, "RTX 4090, needs a restart"},
		{"lost, and programs saw it at the start", report(contract.GPURestart), reached, "RTX 4090, needs a restart"},
		{"not usable", report(contract.GPUUnavailable), nil, "RTX 4090, not usable"},
		{"a state of a newer server", report("resting"), nil, "RTX 4090, not usable"},
		{"off", report(contract.GPUOff), nil, "RTX 4090, off"},
		{"text that no server writes", report(contract.GPUOff, func(g *contract.GPUReport) { g.Card = "RTX\x1b[2J" }), nil, ""},
		{"no card", nil, nil, ""},
	} {
		box := testDevice("dev_box", "gpu-box", contract.DeviceMachine, 2)
		box.GPU, box.Hardware = c.gpu, c.hardware
		rows := machineRows(statusOf(t, []contract.Device{box}, contract.MachineStatus{Provider: "own"}), nil, testSelf)
		if got := machineCells(rows[0])[colGPU]; got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
		if (rows[0].GPU != nil) != (c.gpu != nil && c.want != "") {
			t.Errorf("%s: --json has %+v", c.name, rows[0].GPU)
		}
	}
}
