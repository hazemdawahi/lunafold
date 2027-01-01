package cli

import (
	"context"
	"net/http"
	"runtime"
	"slices"
	"time"

	"golang.org/x/mod/semver"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/tools"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/runner"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
)

// What the servers have to say reaches the person on a computer (files-api.md §12, D-1602).

// says are the lines about the server of r; none for a computer, and none without a signed list, since only that says whose word counts.
func (s machinesStatus) says(r machineRow, list contract.MachineList) []string {
	i := slices.IndexFunc(list.Machines, func(m contract.Machine) bool { return m.ID == r.DeviceID && m.Kind == contract.KindServer })
	if i < 0 {
		return nil
	}
	var is statustext.ServerState
	for _, w := range s.Warnings {
		if w.DeviceID != nil && *w.DeviceID == r.DeviceID {
			is.Warnings = append(is.Warnings, w)
		}
	}
	for _, d := range s.Devices {
		if d.DeviceID == r.DeviceID {
			is.Refused = max(d.FileSync.ProblemCount, 0)
		}
	}
	for _, g := range s.Guards {
		if g.Principal.Kind == contract.PrincipalDevice && g.Principal.ID == r.DeviceID {
			is.Guards = append(is.Guards, g)
		}
	}
	return statustext.ServerSays(r.Name, shellWord(r.Name), is)
}

// serverLines are lines about servers. holds are the folders of which the hub holds changes of a server until the person's yes.
type serverLines struct {
	lines []string
	holds map[string]bool
}

// serversSay are the lines about all servers, for `lunafold status` and the icon; none when the hub does not say. only: of these,
// and only what the hub holds of them.
func (e *Env) serversSay(ctx context.Context, only func(machineRow) bool) (say serverLines) {
	api, cfg, err := e.api(ctx)
	if err != nil {
		return say
	}
	ctx, cancel := context.WithTimeout(ctx, contract.SetupHttpTimeoutMs*time.Millisecond)
	defer cancel()
	var status machinesStatus
	if _, err := api.Do(ctx, routerapi.Request{Method: http.MethodGet, Path: "/v1/status"}, &status); err != nil {
		return say
	}
	list := newCaller(e).book.List()
	if only != nil {
		status.Warnings = nil
		for i := range status.Devices {
			status.Devices[i].FileSync.ProblemCount = 0
		}
	}
	say.holds = map[string]bool{}
	for _, r := range onTheList(machineRows(status, nil, cfg.DeviceID), list) {
		if only != nil {
			if only(r) {
				say.lines = append(say.lines, status.says(r, list)...)
			}
			continue
		}
		if line := r.waits(); line != "" {
			say.lines = append(say.lines, line)
		}
		lines := status.says(r, list)
		say.lines = append(say.lines, lines...)
		for _, g := range status.Guards {
			if len(lines) > 0 && g.State == contract.GuardPending && g.Principal.Kind == contract.PrincipalDevice && g.Principal.ID == r.DeviceID {
				say.holds[g.Namespace] = true
			}
		}
	}
	return say
}

// serversHold are the changes of servers that wait at the hub for the person's yes. Each line has the command for its own.
func (e *Env) serversHold(ctx context.Context) []string {
	return e.serversSay(ctx, func(machineRow) bool { return true }).lines
}

// endSays is serversSay at the end of a command there. What it wrote in its last moment reaches the hub a little later: while the server
// still sends it, this looks for contract.RunHeldLookMs.
func (e *Env) endSays(ctx context.Context, there *tools.There, machine string) []string {
	ctx, cancel := context.WithTimeout(ctx, contract.RunHeldLookMs*time.Millisecond)
	defer cancel()
	for {
		jobs, err := there.Hub.Jobs(ctx)
		lines := e.serversSay(ctx, func(r machineRow) bool { return bare(r.Name) == bare(machine) }).lines
		if err != nil || len(lines) > 0 || there.Ended == "" {
			return lines
		}
		if slices.ContainsFunc(jobs, func(j contract.JobView) bool { return j.JobID == there.Ended && j.EndSeq != nil }) {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(contract.RunHeldLookMs * time.Millisecond / 10):
		}
	}
}

// readSays is what the hub holds of the server where the job id ended.
func (e *Env) readSays(ctx context.Context, there *tools.There, id string) []string {
	jobs, err := there.Hub.Jobs(ctx)
	i := slices.IndexFunc(jobs, func(j contract.JobView) bool { return j.JobID == id && j.EndedAt != nil })
	if err != nil || i < 0 {
		return nil
	}
	return e.serversSay(ctx, func(r machineRow) bool { return r.DeviceID == jobs[i].DeviceID }).lines
}

// iconSays is what the icon says beside the daemon's own status: the servers, a copy of this computer,
// a hub that is almost full, and commands that changes wait for.
func (e *Env) iconSays(ctx context.Context) []string {
	lines := e.serversSay(ctx, nil).lines
	h, copied := e.hubSays(ctx)
	if copied != "" {
		lines = append(lines, copied)
	}
	if statustext.AlmostFull(h) {
		lines = append(lines, statustext.HubHolds(*h))
	}
	return append(lines, e.standstills(ctx)...)
}

// olderVersions names each machine whose Lunafold is older than this one, with the command that updates it. A version of no release says
// nothing, and neither does a text that is no version.
func olderVersions(rows []machineRow, mine string) (lines []string) {
	if !semver.IsValid("v"+mine) || mine == devVersion {
		return nil
	}
	for _, r := range rows {
		if r.ThisComputer || !semver.IsValid("v"+r.version) || r.version == devVersion || semver.Compare("v"+r.version, "v"+mine) >= 0 {
			continue
		}
		how := "type there: npx lunafold"
		if r.Kind == contract.DeviceMachine {
			how = "type here, with its address: " + statustext.AddServer
		}
		lines = append(lines, r.Name+" has Lunafold "+r.version+", and this computer has "+mine+". To update it, "+how)
	}
	return lines
}

// statusOnServer is `lunafold status` in a command on a server: what its runner says of its files (machine.md §1.8).
func (e *Env) statusOnServer(asJSON bool) error {
	data := e.getenv(runner.EnvData)
	if data == "" {
		data = "/data"
	}
	st, home, ok := runner.StatusNow(runner.StatusFile(data), e.Now())
	if !ok {
		e.printf("Lunafold on this server says nothing of its files yet. Try again in a minute.\n")
		return errSilent
	}
	if asJSON {
		return e.printJSON(st)
	}
	if !st.Router.Connected {
		e.printf("This server has no connection to your hub.\n")
	}
	e.printServer(st, home)
	return nil
}

// printServer says how the files of this server are.
func (e *Env) printServer(st contract.DaemonStatus, home string) {
	level, lines := folderLines(st, statustext.Words{Now: e.Now(), Home: home}, runtime.GOOS, nil)
	if level != "" && st.Router.Connected {
		lines = append([]string{level}, lines...)
	}
	for _, l := range append(lines, st.Unsigned...) {
		e.printf("%s\n", l)
	}
}
