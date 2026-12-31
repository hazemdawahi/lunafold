package cli

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
)

// machineStates words a MachineState for a terminal.
var machineStates = map[contract.MachineState]string{
	contract.MachineNotConfigured: "not set up",
	contract.MachineStopped:       "stopped",
	contract.MachineStarting:      "starting",
	contract.MachineReady:         "running",
	contract.MachineDraining:      "finishing turns",
	contract.MachineStopping:      "stopping",
	contract.MachineFailed:        "failed to start",
	contract.MachineOffline:       "offline",
}

const alwaysOnText = "this machine is always on; start and stop do not apply"

// runMachine is `lunafold machine [status|start|stop|size [<size>]]`, the cloud machine as the web app's
// Machines has it (files-api.md §13, modes.md §8). It reads with the laptop's device token; start,
// stop and resize are owner actions (auth.md §4.2) and use an admin token from the device-authorization
// flow, kept in memory for this one command (auth.md §4.1). Like the page, it asks before a stop or a
// resize stops running turns (409 machine_busy); --yes answers yes for scripts.
func runMachine(ctx context.Context, e *Env, args []string) error {
	f, pos, err := flags(args)
	if err != nil {
		return err
	}
	action := "status"
	if len(pos) > 0 {
		action, pos = pos[0], pos[1:]
	}
	resize := action == "size" && len(pos) > 0
	var allowed []string
	switch {
	case action == "status" || (action == "size" && !resize):
		allowed = []string{"json"}
	case action == "stop" || resize:
		allowed = []string{"yes"}
	case action != "start":
		return usageError{"expected status, start, stop or size"}
	}
	if err := onlyFlags(f, allowed...); err != nil {
		return err
	}
	if len(pos) > 1 || (len(pos) == 1 && !resize) {
		return usageError{"unexpected arguments"}
	}
	var size contract.SizeID
	if resize {
		size = contract.SizeID(pos[0])
		if size != contract.SizeSmall && size != contract.SizeMedium && size != contract.SizeLarge {
			return usageError{"the size is small, medium or large"}
		}
	}
	api, _, err := e.api(ctx)
	if err != nil {
		return err
	}
	_, yes := f["yes"]
	_, asJSON := f["json"]
	switch {
	case action == "status":
		return machineStatus(ctx, e, api, asJSON)
	case resize:
		return machineResize(ctx, e, api, size, yes)
	case action == "size":
		return machineSizes(ctx, e, api, asJSON)
	}
	return machineStartStop(ctx, e, api, action == "start", yes)
}

func machineState(s contract.MachineState) string {
	if t, ok := machineStates[s]; ok {
		return t
	}
	return string(s)
}

// machineConfigured is the page's test for a machine that start, stop and size apply to.
func machineConfigured(m contract.MachineStatus) bool {
	return m.Provider != "none" && m.State != contract.MachineNotConfigured
}

// recoverCost is what `lunafold setup --recover` costs (setup.md "Recover or uninstall").
const recoverCost = ", and every earlier device token, web session and app password stops working"

// notSetUp is the hint for a deployment without a working machine. Setup
// cannot add a machine to a deployment set up without one, and a plain re-run leaves a machine it set up
// alone: only recovery mints a machine device or an enrollment code (setup bootstrap.ts).
func notSetUp(m contract.MachineStatus) string {
	switch m.Provider {
	case "none":
		return "this deployment has no cloud machine: while the laptop sleeps, its sessions wait"
	case "own":
		return "the Linux machine has not enrolled: run the command setup printed on it; once its code is used or expired, " +
			"`lunafold setup --recover` makes a new one" + recoverCost
	}
	return "the machine has no device token, so it cannot connect: `lunafold setup --recover` gives it one" + recoverCost
}

// noSizes answers for a machine without a size list (own and local machines): the router refuses every resize.
func noSizes(m contract.MachineStatus) string {
	return "no sizes to choose from: only a Fly.io machine has sizes (provider: " + m.Provider + ")"
}

func machineStatus(ctx context.Context, e *Env, api *routerapi.Client, asJSON bool) error {
	m, err := api.Machine(ctx)
	if err != nil {
		return err
	}
	if asJSON {
		return e.printJSON(m)
	}
	e.printf("cloud machine: %s\n", machineState(m.State))
	if !machineConfigured(m) {
		e.printf("%s\n", notSetUp(m))
		return nil
	}
	provider := m.Provider
	switch provider {
	case "fly":
		provider = "Fly.io"
	case "own":
		provider = "own machine"
	}
	e.printf("provider: %s\n", provider)
	if m.Size != nil {
		e.printf("size: %s (%s)\n", m.Size.ID, m.Size.Label)
	}
	if m.Region != nil {
		e.printf("region: %s\n", *m.Region)
	}
	now := e.Now()
	if m.StartedAt != nil && m.State == contract.MachineReady {
		e.printf("running for: %s\n", duration(now.Sub(time.UnixMilli(*m.StartedAt))))
	}
	if m.ClaudeCodeVersion != nil {
		e.printf("Claude Code: %s\n", *m.ClaudeCodeVersion)
	}
	if u := m.UsageToday; u != nil {
		cost := ""
		if u.APICostUsd > 0 {
			cost = fmt.Sprintf(" · $%.2f API", u.APICostUsd)
		}
		e.printf("today: %s running%s\n", duration(time.Duration(u.RunS)*time.Second), cost)
	}
	if r := m.Retry; r != nil {
		next := "now"
		if wait := time.UnixMilli(r.NextAt).Sub(now); wait > 0 {
			next = fmt.Sprintf("in %d s", int64(math.Ceil(wait.Seconds())))
		}
		e.printf("start attempt %d failed; next try %s\n", r.Attempt, next)
	}
	if m.LastError != nil {
		e.printf("last error: %s (%s)\n", contract.HubWords(m.LastError.Code), statustext.Safe(string(m.LastError.Code)))
	}
	if m.AlwaysOn {
		e.printf("%s\n", alwaysOnText)
	}
	return nil
}

// duration is the page's formatDuration: seconds, whole minutes, then hours with one decimal.
func duration(d time.Duration) string {
	s := int64(d / time.Second)
	switch {
	case s < 60:
		return fmt.Sprintf("%ds", s)
	case s < 3600:
		return fmt.Sprintf("%d min", int64(math.Round(float64(s)/60)))
	}
	return fmt.Sprintf("%.1f h", float64(s)/3600)
}

// machineSizes lists the router's sizes as the page's size sheet shows them; the router's prices are the
// iad prices times the region factor (machine.md §3.5).
func machineSizes(ctx context.Context, e *Env, api *routerapi.Client, asJSON bool) error {
	sizes, err := api.MachineSizes(ctx)
	if err != nil {
		return err
	}
	if asJSON {
		return e.printJSON(sizes)
	}
	m, err := api.Machine(ctx)
	if err != nil {
		return err
	}
	switch {
	case !machineConfigured(m):
		e.printf("%s\n", notSetUp(m))
		return nil
	case len(sizes.Sizes) == 0:
		e.printf("%s\n", noSizes(m))
		return nil
	}
	e.printf("current size: %s\n", sizes.Current)
	region := ""
	if m.Region != nil {
		region = " for region " + *m.Region
	}
	e.printf("prices%s (%s × the iad price)\n", region, strconv.FormatFloat(sizes.Sizes[0].RegionMultiplier, 'f', -1, 64))
	for _, s := range sizes.Sizes {
		current := ""
		if s.ID == sizes.Current {
			current = " (current)"
		}
		e.printf("  %-7s %d %s CPU · %d GB · $%.4f/h · $%.2f/month always on%s\n", s.ID, s.CPUs, s.CPUKind,
			int64(math.Round(float64(s.MemoryMb)/1024)), s.PricePerHourUsd, s.PricePerMonthUsd, current)
		if !s.Available {
			e.printf("          unavailable: %s\n", unavailableReason(s))
		}
	}
	e.printf("switch with: lunafold machine size <small|medium|large>\n")
	return nil
}

func unavailableReason(s contract.SizeOption) string {
	if s.UnavailableReason != nil {
		return *s.UnavailableReason
	}
	return "the router does not offer it"
}

func machineResize(ctx context.Context, e *Env, api *routerapi.Client, size contract.SizeID, yes bool) error {
	m, err := api.Machine(ctx)
	if err != nil {
		return err
	}
	if !machineConfigured(m) {
		return errors.New(notSetUp(m))
	}
	sizes, err := api.MachineSizes(ctx)
	if err != nil {
		return err
	}
	// What the router's list answers needs no approval, as on the page. Without a list (own and local
	// machines) the router refuses every resize: 501 not_supported or 422 invalid_request.
	if len(sizes.Sizes) == 0 {
		return errors.New(noSizes(m))
	}
	var opt *contract.SizeOption
	for i := range sizes.Sizes {
		if sizes.Sizes[i].ID == size {
			opt = &sizes.Sizes[i]
		}
	}
	switch {
	case opt == nil:
		return fmt.Errorf("the router offers no %s size", size)
	case !opt.Available:
		return fmt.Errorf("%s is not available: %s", size, unavailableReason(*opt))
	case size == sizes.Current:
		e.printf("the cloud machine is already %s\n", size)
		return nil
	}
	owner, err := e.owner(ctx, api, "resize the cloud machine to "+string(size))
	if err != nil {
		return err
	}
	res, done, err := e.withForce("Resize", yes, func(force bool) (contract.MachineStatus, error) {
		return owner.ResizeMachine(ctx, size, force)
	})
	if err != nil || !done {
		return err
	}
	e.printf("resizing the cloud machine to %s; it is %s\n", size, machineState(res.State))
	return nil
}

func machineStartStop(ctx context.Context, e *Env, api *routerapi.Client, start, yes bool) error {
	m, err := api.Machine(ctx)
	if err != nil {
		return err
	}
	switch {
	case !machineConfigured(m):
		return errors.New(notSetUp(m))
	case m.AlwaysOn:
		return errors.New(alwaysOnText)
	case start && (m.State == contract.MachineReady || m.State == contract.MachineStarting),
		!start && (m.State == contract.MachineStopped || m.State == contract.MachineStopping):
		e.printf("the cloud machine is already %s\n", machineState(m.State))
		return nil
	}
	verb := "stop"
	if start {
		verb = "start"
	}
	owner, err := e.owner(ctx, api, verb+" the cloud machine")
	if err != nil {
		return err
	}
	var res contract.MachineStatus
	done := true
	if start {
		res, err = owner.StartMachine(ctx)
	} else {
		res, done, err = e.withForce("Stop", yes, func(force bool) (contract.MachineStatus, error) {
			return owner.StopMachine(ctx, force)
		})
	}
	if err != nil || !done {
		return err
	}
	again := ""
	if start && (res.State == contract.MachineDraining || res.State == contract.MachineStopping) {
		again = "; it starts again once it has stopped" // the router's restart flag (modes.md §8)
	}
	e.printf("the cloud machine is %s%s\n", machineState(res.State), again)
	return nil
}

// owner is a client with an admin token for this one command: the owner approves the request on a
// signed-in page (auth.md §4.1); the token stays in this process's memory.
func (e *Env) owner(ctx context.Context, api *routerapi.Client, purpose string) (*routerapi.Client, error) {
	tok, err := e.adminToken(ctx, api, purpose)
	if err != nil {
		return nil, err
	}
	return api.WithToken(tok), nil
}

// withForce runs a stop or a resize; on 409 machine_busy it asks the page's question before forcing,
// which stops the running turns (each continues when its session runs again). --yes answers yes;
// without a terminal and without --yes nothing is forced. done is false when the owner said no.
func (e *Env) withForce(what string, yes bool, action func(force bool) (contract.MachineStatus, error)) (contract.MachineStatus, bool, error) {
	m, err := action(false)
	var ce *contract.Error
	if err == nil || !errors.As(err, &ce) || ce.Code != contract.CodeMachineBusy {
		return m, err == nil, err
	}
	n := 0
	if s, ok := ce.Details["sessions"].([]any); ok {
		n = len(s)
	}
	busy := busyText(what, n)
	switch {
	case yes:
		fmt.Fprintln(e.Stderr, busy)
	case !e.Interactive:
		return m, false, fmt.Errorf("%s Run again with --yes to %s anyway.", busy, strings.ToLower(what))
	default:
		answer, err := e.ask(busy + " " + what + " anyway? [y/N] ")
		if err != nil {
			return m, false, err
		}
		if a := strings.ToLower(answer); a != "y" && a != "yes" {
			e.printf("nothing changed\n")
			return m, false, nil
		}
	}
	m, err = action(true)
	return m, err == nil, err
}

// busyText is the question at a machine_busy answer; the page asks its own (router/web ui/machines/power.ts).
func busyText(what string, n int) string {
	who, them := strconv.Itoa(n)+" sessions are", "them"
	switch n {
	case 0:
		who = "Some sessions are"
	case 1:
		who, them = "A session is", "it"
	}
	return fmt.Sprintf("%s running a turn on the machine. %s now stops %s; each continues when it runs again.", who, what, them)
}
