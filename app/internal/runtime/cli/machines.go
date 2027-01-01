package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/term"
	"golang.org/x/text/width"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
)

// machineRow is one machine of `lunafold machines --json` (files-api.md §12, D-613).
type machineRow struct {
	DeviceID      string              `json:"deviceId"`
	Name          string              `json:"name"`
	Kind          contract.DeviceKind `json:"kind"`
	State         string              `json:"state"`
	ThisComputer  bool                `json:"thisComputer"`
	Sessions      int                 `json:"sessions"`
	Hardware      *contract.Hardware  `json:"hardware,omitempty"`
	DiskFreeBytes *int64              `json:"diskFreeBytes,omitempty"`
	GPU           *contract.GPUReport `json:"gpu,omitempty"`
	// Why a server does not have the whole folder (whole-folder.md §2, §3).
	WaitsForYes *contract.WaitsForYes `json:"waitsForYes,omitempty"`
	NoRoom      *contract.NoRoom      `json:"noRoom,omitempty"`

	version string // of its Lunafold, as the hub has it
}

// machineWords are the web app's words for a state.
var machineWords = map[string]string{"online": "Online", "starting": "Starting", "stopping": "Stopping", "off": "Off", "asleep": "Asleep",
	"offline": "Offline", "failed": "Did not start"}

// gpuWords stand behind a graphics card whose setup is not ready (files-api.md §12).
var gpuWords = map[contract.GPUState]string{contract.GPUSettingUp: "setting up", contract.GPURestarting: "restarting", contract.GPURestart: "needs a restart",
	contract.GPUUnavailable: "not usable", contract.GPUOff: "off"}

// presenceStates and powerStates give a state its name in the web app; one that this version does not know is offline.
var (
	presenceStates = map[contract.Presence]string{contract.PresenceOnline: "online", contract.PresenceSleeping: "asleep"}
	powerStates    = map[contract.MachineState]string{contract.MachineStopped: "off", contract.MachineStarting: "starting",
		contract.MachineReady: "online", contract.MachineDraining: "stopping", contract.MachineStopping: "stopping", contract.MachineFailed: "failed"}
)

// What `lunafold machines` reads of GET /v1/status and of GET /v1/sessions: only what it shows, so whatever else one
// device says of itself does not cost the others their lines.
type (
	machinesStatus struct {
		Devices  []machineDevice `json:"devices"`
		Machine  machinePower    `json:"machine"`
		Machines []machinePower  `json:"machines"`
		// What the servers have to say (servers_say.go).
		Warnings eachOf[contract.Warning]           `json:"warnings"`
		Guards   eachOf[contract.GuardConfirmation] `json:"guards"`
	}
	machinePower struct {
		Provider string                `json:"provider"`
		State    contract.MachineState `json:"state"`
		DeviceID *string               `json:"deviceId"`
	}
	machineDevice struct {
		DeviceID      string                `json:"deviceId"`
		Kind          contract.DeviceKind   `json:"kind"`
		Name          string                `json:"name"`
		Primary       bool                  `json:"primary"`
		AppVersion    string                `json:"appVersion"`
		CreatedAt     int64                 `json:"createdAt"`
		LastSeenAt    *int64                `json:"lastSeenAt"`
		Presence      contract.Presence     `json:"presence"`
		RevokedAt     *int64                `json:"revokedAt"`
		Hardware      *contract.Hardware    `json:"hardware"`
		DiskFreeBytes *int64                `json:"diskFreeBytes"`
		GPU           *contract.GPUReport   `json:"gpu"`
		WaitsForYes   *contract.WaitsForYes `json:"waitsForYes"`
		FileSync      struct {
			NoRoom       *contract.NoRoom `json:"noRoom"`
			ProblemCount int64            `json:"problemCount"`
		} `json:"fileSync"`
	}
	machineSessions struct {
		Sessions []struct {
			State          contract.SessionState `json:"state"`
			RunnerDeviceID *string               `json:"runnerDeviceId"`
			MoveAtTurnEnd  string                `json:"moveAtTurnEnd"`
			Archived       bool                  `json:"archived"`
		} `json:"sessions"`
		NextCursor *string `json:"nextCursor"`
	}
)

// eachOf is a list of which an entry that this version cannot read is left out, and costs the others nothing.
type eachOf[T any] []T

func (l *eachOf[T]) UnmarshalJSON(raw []byte) error {
	var all []json.RawMessage
	if err := json.Unmarshal(raw, &all); err != nil {
		return nil // no list: it says nothing
	}
	*l = nil
	for _, one := range all {
		var v T
		if json.Unmarshal(one, &v) == nil {
			*l = append(*l, v)
		}
	}
	return nil
}

// runMachines is `lunafold machines [--json]`: every computer and every server, what each is made of and how many
// sessions work there, read with the laptop's device token.
func runMachines(ctx context.Context, e *Env, args []string) error {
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
	api, cfg, err := e.api(ctx)
	if err != nil {
		return err
	}
	rctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	var status machinesStatus
	if _, err := api.Do(rctx, routerapi.Request{Method: http.MethodGet, Path: "/v1/status", Retry: true}, &status); err != nil {
		return err
	}
	var working map[string]int
	if e.sleeping().Awake(contract.FeatureAgentState) { // else the router knows no session, and refuses the question
		if working, err = workingSessions(rctx, api); err != nil {
			return err
		}
	}
	book := newCaller(e).book
	rows := onTheList(machineRows(status, working, cfg.DeviceID), book.List())
	if _, ok := f["json"]; ok {
		return e.printJSON(struct {
			Machines []machineRow `json:"machines"`
		}{rows})
	}
	e.printf("%s", machinesTable(rows, terminalColumns(e.Stdout)))
	for _, r := range rows {
		if line := r.waits(); line != "" {
			e.printf("%s\n", line)
		}
		for _, line := range status.says(r, book.List()) {
			e.printf("%s\n", line)
		}
	}
	for _, line := range olderVersions(rows, e.Version) {
		e.printf("%s\n", line)
	}
	for _, line := range unheard(rctx, api, book) {
		e.printf("%s\n", line)
	}
	return nil
}

// waits is why this server does not have the whole folder, "" for every other machine.
func (r machineRow) waits() string { return statustext.Server(r.Name, r.WaitsForYes, r.NoRoom) }

// onTheList are the machines that the signed list names, by the names that it has for them (trust.md §3): the hub can add one or
// call one something else, and an agent reads this table. A computer without a list has only the hub's word.
func onTheList(rows []machineRow, list contract.MachineList) []machineRow {
	if len(list.Machines) == 0 {
		return rows
	}
	out := make([]machineRow, 0, len(rows))
	for _, r := range rows {
		if i := slices.IndexFunc(list.Machines, func(m contract.Machine) bool { return m.ID == r.DeviceID }); i >= 0 {
			r.Name = contract.HardwareText(list.Machines[i].Name)
			out = append(out, r)
		}
	}
	for _, m := range list.Machines { // the hub cannot leave one out
		if !slices.ContainsFunc(out, func(r machineRow) bool { return r.DeviceID == m.ID }) {
			kind := contract.DeviceLaptop
			if m.Kind == contract.KindServer {
				kind = contract.DeviceMachine
			}
			out = append(out, machineRow{DeviceID: m.ID, Name: contract.HardwareText(m.Name), Kind: kind, State: "offline"})
		}
	}
	return out
}

// workingSessions is how many sessions work on each device: one that moves when its reply ends (modes.md §4.1) still does.
func workingSessions(ctx context.Context, api *routerapi.Client) (map[string]int, error) {
	working := map[string]int{}
	for cursor := ""; ; {
		var page machineSessions
		path := "/v1/sessions?cursor=" + url.QueryEscape(cursor)
		if _, err := api.Do(ctx, routerapi.Request{Method: http.MethodGet, Path: path, Retry: true}, &page); err != nil {
			return nil, err
		}
		for _, s := range page.Sessions {
			works := s.State == contract.StateRunning || s.State == contract.StateAwaitingPermission ||
				s.State == contract.StateHandoff && s.MoveAtTurnEnd != ""
			if works && !s.Archived && s.RunnerDeviceID != nil {
				working[*s.RunnerDeviceID]++
			}
		}
		if page.NextCursor == nil || *page.NextCursor == "" || *page.NextCursor == cursor {
			return working, nil
		}
		cursor = *page.NextCursor
	}
}

// machineRows lists the devices that are not removed: the main computer, the others by name, then the servers by age.
func machineRows(status machinesStatus, working map[string]int, self string) []machineRow {
	devices := slices.DeleteFunc(slices.Clone(status.Devices), func(d machineDevice) bool {
		// Without a server set up, one that never connected is only the place where a server would be.
		return d.RevokedAt != nil || (d.Kind == contract.DeviceMachine && status.Machine.Provider == "none" && d.LastSeenAt == nil)
	})
	rank := func(d machineDevice) int {
		switch {
		case d.Kind == contract.DeviceMachine:
			return 2
		case d.Primary:
			return 0
		}
		return 1
	}
	slices.SortStableFunc(devices, func(a, b machineDevice) int {
		if c := cmp.Compare(rank(a), rank(b)); c != 0 {
			return c
		}
		if a.Kind == contract.DeviceMachine {
			return cmp.Compare(a.CreatedAt, b.CreatedAt)
		}
		return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	// The power of a server says more than its presence.
	power := map[string]contract.MachineState{}
	for _, m := range append([]machinePower{status.Machine}, status.Machines...) {
		if m.DeviceID != nil && m.State != contract.MachineNotConfigured {
			power[*m.DeviceID] = m.State
		}
	}
	rows := make([]machineRow, 0, len(devices))
	for _, d := range devices {
		state, known := presenceStates[d.Presence]
		if m, ok := power[d.DeviceID]; ok {
			state, known = powerStates[m]
		}
		if !known {
			state = "offline"
		}
		rows = append(rows, machineRow{DeviceID: d.DeviceID, Name: contract.HardwareText(d.Name), Kind: d.Kind, State: state,
			ThisComputer: d.DeviceID == self, Sessions: working[d.DeviceID], Hardware: cleanHardware(d.Hardware), DiskFreeBytes: d.DiskFreeBytes, GPU: contract.TakeGPU(d.GPU),
			WaitsForYes: d.WaitsForYes, NoRoom: d.FileSync.NoRoom, version: d.AppVersion})
	}
	return rows
}

// cleanHardware is h with texts that a terminal can show: they come from another device.
func cleanHardware(h *contract.Hardware) *contract.Hardware {
	if h == nil {
		return nil
	}
	c := *h
	c.CPUModel, c.GPUs = contract.HardwareText(h.CPUModel), nil
	for _, g := range h.GPUs {
		if g.Model = contract.HardwareText(g.Model); g.Model != "" {
			c.GPUs = append(c.GPUs, g)
		}
	}
	return &c
}

// The columns of the table.
const (
	colName = iota
	colState
	colCPUs
	colMemory
	colGPU
	colDisk
	colSessions
	colThis
	machineCols
)

// machineCells is a row in words; what is not known is empty.
func machineCells(r machineRow) (c [machineCols]string) {
	c[colName], c[colState] = r.Name, machineWords[r.State]
	if h := r.Hardware; h != nil {
		if h.CPUs != nil && *h.CPUs > 0 {
			c[colCPUs] = plural(*h.CPUs, "CPU")
		}
		if h.MemoryBytes != nil {
			if m := memoryText(*h.MemoryBytes); m != "" {
				c[colMemory] = m + " RAM"
			}
		}
		c[colGPU] = gpuText(h.GPUs)
		if c[colGPU] == "" && h.Xcode {
			c[colGPU] = "Xcode"
		}
	}
	if g := r.GPU; g != nil && (c[colGPU] == "" || g.State != contract.GPUReady) {
		c[colGPU] = gpuText(slices.Repeat([]contract.HardwareGPU{{Model: g.Card}}, int(g.Count)))
		if word := gpuWords[g.State]; word != "" {
			c[colGPU] += ", " + word
		}
	}
	if r.DiskFreeBytes != nil && *r.DiskFreeBytes >= 0 {
		c[colDisk] = diskText(*r.DiskFreeBytes) + " free"
	}
	if r.Sessions > 0 {
		c[colSessions] = plural(int64(r.Sessions), "session")
	}
	if r.ThisComputer {
		c[colThis] = "this computer"
	}
	return c
}

// machinesTable is a line for each machine. A column that is empty everywhere takes no room. What does not fit in
// columns goes: the free disk, the CPUs, `this computer`, then the end of a graphics card's name and of a machine's.
// 0 columns: there is no terminal, and all of it stays.
func machinesTable(rows []machineRow, columns int) string {
	cells := make([][machineCols]string, len(rows))
	var wide [machineCols]int
	for i, r := range rows {
		cells[i] = machineCells(r)
		for c, text := range cells[i] {
			wide[c] = max(wide[c], textWidth(text))
		}
	}
	over := func() int {
		sum := -2
		for _, w := range wide {
			if w > 0 {
				sum += w + 2
			}
		}
		return sum - columns
	}
	if columns > 0 {
		for _, c := range []int{colDisk, colCPUs, colThis} {
			if over() > 0 {
				wide[c] = 0
			}
		}
		for _, c := range []int{colGPU, colName} {
			if o := over(); o > 0 {
				wide[c] = min(wide[c], max(wide[c]-o, 8)) // 8: enough to know it by
			}
		}
	}
	var out strings.Builder
	for _, row := range cells {
		line := ""
		for c, text := range row {
			if wide[c] > 0 {
				text = cutText(text, wide[c])
				line += text + strings.Repeat(" ", wide[c]-textWidth(text)+2)
			}
		}
		out.WriteString(strings.TrimRight(line, " ") + "\n")
	}
	return out.String()
}

// terminalColumns is how wide the terminal is that w writes to; 0 for a pipe or a file.
func terminalColumns(w io.Writer) int {
	f, ok := w.(*os.File)
	if !ok {
		return 0
	}
	columns, _, err := term.GetSize(int(f.Fd()))
	if err != nil {
		return 0
	}
	return columns
}

func plural(n int64, word string) string {
	if n != 1 {
		word += "s"
	}
	return fmt.Sprintf("%d %s", n, word)
}

// memorySizes are the sizes that memory is sold in, in GB.
var memorySizes = []float64{1, 2, 4, 8, 16, 24, 32, 48, 64, 96, 128, 192, 256, 384, 512, 768, 1024}

// memoryText is the size that memory was sold with, by the web app's rule: a system keeps a part to itself, so 62.7 of
// 64 GB are there.
func memoryText(bytes int64) string {
	gb := float64(bytes) / (1 << 30)
	if gb < 0.5 {
		return ""
	}
	size := max(1, math.Round(gb))
	if i := slices.IndexFunc(memorySizes, func(s float64) bool { return gb <= s && gb > s*0.94 }); i >= 0 {
		size = memorySizes[i]
	}
	return fmt.Sprintf("%.0f GB", size)
}

// cardGroup is the graphics cards of a machine that are alike: one short name and one memory.
type cardGroup struct {
	name, bare string // with the maker, for an agent, and without
	memory     string // "": nobody knows it
	count      int
}

// cardGroups are the different graphics cards of a machine: the most memory first, one whose memory nobody knows last.
func cardGroups(gpus []contract.HardwareGPU) (groups []cardGroup) {
	memory := func(g contract.HardwareGPU) int64 {
		if g.VRAMBytes == nil {
			return 0
		}
		return *g.VRAMBytes
	}
	gpus = slices.Clone(gpus)
	slices.SortStableFunc(gpus, func(a, b contract.HardwareGPU) int { return cmp.Compare(memory(b), memory(a)) })
	for _, g := range gpus {
		name, size := contract.CardName(g.Model, true), memoryText(memory(g))
		if i := slices.IndexFunc(groups, func(c cardGroup) bool { return c.name == name && c.memory == size }); i >= 0 {
			groups[i].count++
		} else if name != "" {
			groups = append(groups, cardGroup{name, contract.CardName(g.Model, false), size, 1})
		}
	}
	return groups
}

// gpuText names the graphics card with the most memory, without its maker, and how many of it are there. A smaller one
// beside it often only shows the screen.
func gpuText(gpus []contract.HardwareGPU) string {
	groups := cardGroups(gpus)
	if len(groups) == 0 {
		return ""
	}
	if n := groups[0].count; n > 1 {
		return fmt.Sprintf("%d × %s", n, groups[0].bare)
	}
	return groups[0].bare
}

// diskText is a size as the web app writes it: 900 GB, 1.8 TB.
func diskText(bytes int64) string {
	if bytes < 1024 {
		return fmt.Sprintf("%d B", bytes)
	}
	v, unit := float64(bytes)/1024, 0
	units := []string{"KB", "MB", "GB", "TB"}
	for v >= 1024 && unit < len(units)-1 {
		v, unit = v/1024, unit+1
	}
	if v >= 100 {
		return fmt.Sprintf("%.0f %s", v, units[unit])
	}
	return fmt.Sprintf("%.1f %s", v, units[unit])
}

// runeWidth is how many columns a terminal gives a character: a wide letter, such as a Chinese one, takes two.
func runeWidth(r rune) int {
	if unicode.In(r, unicode.Mn, unicode.Me) {
		return 0
	}
	switch width.LookupRune(r).Kind() {
	case width.EastAsianWide, width.EastAsianFullwidth:
		return 2
	}
	return 1
}

func textWidth(s string) (n int) {
	for _, r := range s {
		n += runeWidth(r)
	}
	return n
}

// cutText ends s with … where it is wider than columns.
func cutText(s string, columns int) string {
	if textWidth(s) <= columns {
		return s
	}
	n := 1 // the …
	for i, r := range s {
		if n += runeWidth(r); n > columns {
			return strings.TrimRight(s[:i], " ") + "…"
		}
	}
	return s
}
