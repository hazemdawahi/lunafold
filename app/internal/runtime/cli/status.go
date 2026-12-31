package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/manager"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/daemon"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// requestTimeout bounds one control-socket request of an interactive command.
const requestTimeout = 30 * time.Second

func runStatus(ctx context.Context, e *Env, args []string) error {
	f, pos, err := flags(args)
	if err != nil {
		return err
	}
	if err := onlyFlags(f, "watch", "json"); err != nil {
		return err
	}
	if len(pos) != 0 {
		return usageError{"unexpected arguments"}
	}
	_, asJSON := f["json"]
	last := ""
	servers := sync.OnceValue(func() []string { return e.serversWait(ctx) }) // once: --watch prints often
	var standstills []string
	var asked time.Time // --watch prints often, and what waits comes and goes
	show := func(st contract.DaemonStatus) error {
		if asJSON {
			return e.printJSON(st)
		}
		var b strings.Builder
		text := *e
		text.Stdout, text.columns = &b, e.width
		text.printStatus(st)
		if st.Router.Connected {
			for _, line := range servers() {
				text.printf("%s\n", line)
			}
			if asked.IsZero() || time.Since(asked) >= contract.RootLookIntervalMs*time.Millisecond {
				standstills, asked = e.standstills(ctx), time.Now()
			}
			for _, line := range standstills {
				text.printf("%s\n", line)
			}
		}
		if back, err := e.askBack(ctx); err == nil { // an older daemon does not know
			if back.Facts != nil && back.Restore != nil && back.Restore.State != contract.RestoreEverything {
				text.printBack(back)
			} else if n := len(back.Notes); n == 1 {
				text.printf("1 thing waits for you: lunafold back\n")
			} else if n > 1 {
				text.printf("%d things wait for you: lunafold back\n", n)
			}
			if back.Tools != "" {
				text.printf("%s\n", back.Tools)
			}
		}
		if b.String() == last { // a status can change in what these lines do not say
			return nil
		}
		if last != "" {
			e.printf("\n")
		}
		last = b.String()
		e.printf("%s", last)
		if e.Interactive && e.Live { // else an agent or a script read it. An older daemon does not know the question
			_ = e.client().SyncControl(ctx, "seen", nil)
		}
		return nil
	}
	if _, watch := f["watch"]; watch {
		return e.client().Stream(ctx, "/v1/events", func(event string, data []byte) error {
			if event != "status" {
				return nil
			}
			var st contract.DaemonStatus
			if err := decodeJSON(data, &st); err != nil {
				return err
			}
			return show(st)
		})
	}
	rctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	st, err := e.client().Status(rctx)
	if err != nil {
		return err
	}
	if st.Router.Connected {
		st.Hub = e.hubUse(ctx)
	}
	return show(st)
}

// hubUse asks the hub how full it is; nil without an answer within ackTimeoutMs.
func (e *Env) hubUse(ctx context.Context) *contract.HubUse {
	ctx, cancel := context.WithTimeout(ctx, contract.AckTimeoutMs*time.Millisecond)
	defer cancel()
	api, _, err := e.api(ctx)
	if err != nil {
		return nil
	}
	hub, err := api.Status(ctx)
	if err != nil || hub.Storage == nil {
		return nil
	}
	return &contract.HubUse{UsedBytes: hub.Storage.UsedBytes, LimitBytes: hub.Limit()}
}

func (e *Env) words() statustext.Words {
	now := e.Now
	if now == nil {
		now = time.Now
	}
	return statustext.Words{Now: now(), Home: e.Home}
}

// printStatus says how this computer is: one line when all is well, else one more for each thing that is not.
func (e *Env) printStatus(st contract.DaemonStatus) {
	if st.Router.Stopped {
		of := signing.Open(e.paths().StateDir).CopyOf().Name
		e.printf("%s\n", stoppedLine(st.Router.LastError, cmp.Or(of, "another computer")))
	}
	level, lines := folderLines(st, e.words(), runtime.GOOS)
	if !st.Router.Stopped {
		first := "Connected."
		if !st.Router.Connected {
			first, level = cmp.Or(e.words().NoHub(st.Router.LastError), "Not connected."), ""
			if n := filesUp(st.Spaces); n > 0 {
				first += " " + statustext.Count(n, "file waits", "files wait") + " to go up."
			}
		}
		if level == "" {
			level = lastLevel(st.Spaces, e.words())
		}
		if level != "" {
			first += " " + level
		}
		if n := int64(len(st.Leases)); n > 0 {
			first += " " + statustext.Count(n, "session runs here.", "sessions run here.")
		}
		e.printf("%s\n", first)
	}
	for _, w := range st.Yes {
		lines = append(lines, statustext.WaitLine(w))
	}
	lines = append(append(lines, e.noFolder(st.Spaces)...), st.Unsigned...)
	for _, l := range lines {
		e.printf("%s\n", l)
	}
}

// lastLevel says when the folders were in sync last, for a computer where none of them is now; "" when nobody knows.
func lastLevel(spaces []contract.DaemonSpaceStatus, w statustext.Words) string {
	var at int64
	for i, s := range spaces {
		if s.LastSyncAt == nil {
			return ""
		}
		if i == 0 || *s.LastSyncAt < at {
			at = *s.LastSyncAt
		}
	}
	if at == 0 {
		return ""
	}
	return "Last in sync: " + w.At(at) + "."
}

// stoppedLine says why the connection ended for good, and the way back. Setup knows whether this computer made its hub or
// joined it, and names the rest of the way. of is the machine that this one is a copy of.
func stoppedLine(why *contract.ErrorBody, of string) string {
	code := contract.CodeUnauthorized
	if why != nil {
		code = why.Code
	}
	switch code {
	case contract.CodeUnauthorized, contract.CodeForbidden:
		return "This computer was removed from your workspace. Nothing syncs until you set it up again: `npx lunafold init`."
	case contract.ErrorCode(contract.WarnDuplicateInstance):
		return "This computer is a copy of " + of + ", which is connected and goes on. Nothing syncs here, and your files stay. To add this one as a computer " +
			"of its own: `" + contract.SetupCommand("") + "`."
	}
	return "Not connected any more: this Lunafold does not fit your hub. Nothing syncs until you update it: `npx lunafold init`."
}

// noFolder is about the folders of config.json that are not among synced: the daemon refuses them (D-190). Or there is none.
func (e *Env) noFolder(synced []contract.DaemonSpaceStatus) []string {
	cfg, err := e.loadConfig()
	if len(synced) == 0 && (err != nil || len(cfg.Spaces) == 0) {
		return []string{"No folder is linked yet."}
	}
	var out []string
	for _, s := range cfg.Spaces {
		if !slices.ContainsFunc(synced, func(x contract.DaemonSpaceStatus) bool { return x.SpaceID == s.SpaceID }) {
			out = append(out, "The folder "+e.words().Folder(s.Path)+" does not sync here. `lunafold doctor` says why.")
		}
	}
	return out
}

// filesUp are the files that wait to go up, without the first copies that wait for room or for the day.
func filesUp(spaces []contract.DaemonSpaceStatus) (n int64) {
	for _, s := range spaces {
		n += s.PendingUploads
		if s.Waiting != nil {
			n -= s.Waiting.Files
		}
	}
	return max(n, 0)
}

// folderLines are what is not level on this device, one line each, and the sentence about what is; "" when nothing is.
// Without a connection the counts stay out: one number for all of them stands in the first line.
func folderLines(st contract.DaemonStatus, w statustext.Words, goos string) (level string, lines []string) {
	files, secrets := map[string][]string{}, map[string]bool{}
	held := map[string]bool{}
	name := func(s contract.DaemonSpaceStatus) func(string) string {
		return func(p string) string {
			switch {
			case p == "":
				return w.Folder(s.Path)
			case len(st.Spaces) > 1:
				return w.Folder(strings.TrimRight(s.Path, `/\`) + "/" + p)
			}
			return statustext.Safe(p)
		}
	}
	for _, warn := range st.Warnings {
		id, _ := warn.Details["spaceId"].(string)
		i := slices.IndexFunc(st.Spaces, func(s contract.DaemonSpaceStatus) bool { return s.SpaceID == id })
		if i < 0 {
			continue
		}
		if statustext.Secret(warn) {
			secrets[fmt.Sprint(id, "\x00", warn.Details["path"])], held[id] = true, true
			continue
		}
		if statustext.Asked(st.Yes, warn) { // a line of its own says it, with the way to answer
			held[id] = true
			continue
		}
		if line, waits := statustext.Warning(warn, name(st.Spaces[i])); line != "" {
			files[id], held[id] = append(files[id], line), held[id] || waits
		}
	}
	var good, rest, fileLines []string
	var more int64 // refused files that the daemon only counts
	for _, s := range st.Spaces {
		f := w.Folder(s.Path)
		for _, p := range s.Problems {
			fileLines = append(fileLines, w.Problem(name(s)(p.Path), p))
		}
		var refused int64
		if s.ProblemCount != nil {
			refused = *s.ProblemCount
			more += refused - int64(len(s.Problems))
		}
		fileLines = append(fileLines, files[s.SpaceID]...)
		first := s.Waiting
		up := max(s.PendingUploads-refused, 0)
		if first != nil {
			up = max(up-first.Files, 0)
			if first.For == contract.WaitForRoom && first.More != nil {
				more += *first.More
			}
		}
		moving := func() {
			if !st.Router.Connected {
				return
			}
			if up > 0 {
				line := f + ": " + statustext.Count(up, "file waits", "files wait") + " to go up"
				switch {
				case s.OldestPendingAt == nil:
				case up == 1:
					line += ", since " + w.At(*s.OldestPendingAt)
				default:
					line += ", the oldest since " + w.At(*s.OldestPendingAt)
				}
				lines = append(lines, line+".")
			}
			if s.PendingDownloads > 0 && !statustext.DiskFull(st.Warnings, s.SpaceID) {
				lines = append(lines, f+": "+statustext.Count(s.PendingDownloads, "file is", "files are")+" coming.")
			}
		}
		switch s.State {
		case contract.SyncIdle:
			switch {
			case first != nil: // waitLine
			case refused > 0 || held[s.SpaceID]:
				rest = append(rest, f)
			default:
				good = append(good, f)
			}
		case contract.SyncPausedRootMissing:
			lines = append(lines, w.NoFolder(s))
		case contract.SyncPaused:
			if !statustext.Paused(s) {
				lines = append(lines, "The folder "+f+" is too big for this disk.")
				break
			}
			what := "Sync is paused"
			if len(st.Spaces) > 1 {
				what = f + ": sync is paused"
			}
			lines = append(lines, w.Pause(what, s)+" `lunafold sync resume` ends the pause now.")
		case contract.SyncGuardPending:
		case contract.SyncError:
			why := statustext.Stopped(s, st.Warnings, name(s))
			if why != "" && st.Router.Connected {
				lines = append(lines, f+": syncing stopped: "+why+". "+w.Again(s.LastError))
			}
			if refused > 0 && why == "" && up == 0 && s.PendingDownloads == 0 {
				rest = append(rest, f)
			}
			moving()
		default:
			moving()
			if up == 0 && s.PendingDownloads == 0 && st.Router.Connected {
				lines = append(lines, f+": looking through its files.")
			}
		}
		for _, g := range st.Guards {
			if g.SpaceID != s.SpaceID || g.Reason == contract.LocalGuardRootMissing {
				continue
			}
			lines = append(lines, f+": "+statustext.GuardLine(g))
			if g.ConfirmationID != nil {
				id := statustext.Safe(*g.ConfirmationID)
				lines = append(lines, fmt.Sprintf("  `lunafold sync confirm %s` applies the held changes, `lunafold sync reject %s` drops them", id, id))
			}
		}
	}
	var home []string // what never leaves this computer keeps nothing from being in sync
	for _, s := range st.Spaces {
		for _, h := range s.Stays {
			line := strings.TrimSpace(statustext.AtHome(h, "this computer", name(s)) + " " + statustext.AtHomeWayOut(h.Why))
			if h.Why == contract.HomePrivate { // Talk.key is a talk
				line += " One that holds no secret can go to your other computers: lunafold spaces allow-secret " + statustext.Safe(s.SpaceID) + ` "its name"`
			}
			home = append(home, line)
		}
	}
	line := waitLine(st.Spaces, w, goos)
	if h := st.Hub; h != nil && (line != "" || h.UsedBytes*100 >= h.LimitBytes*contract.StorageWarnPercent) {
		lines = append(lines, "Your hub holds "+statustext.Size(h.UsedBytes)+" of "+statustext.Size(h.LimitBytes)+".")
	}
	if line != "" {
		lines = append(lines, line)
	}
	if n := int64(len(fileLines)); n > contract.SyncProblemsMax {
		more += n - contract.SyncProblemsMax
		fileLines = fileLines[:contract.SyncProblemsMax]
	}
	lines = append(lines, fileLines...)
	if more > 0 {
		lines = append(lines, "And "+statustext.Number(more)+" more.")
	}
	if n := int64(len(secrets)); n > 0 {
		lines = append(lines, statustext.Count(n, "file waits", "files wait")+" for your answer in the app.")
	}
	lines = append(append(append(lines, home...), agentLines(st, w)...), stayLines(st.Staying)...)
	var is []string
	if len(good) > 0 {
		is = append(is, strings.Join(good, " and ")+" "+map[bool]string{true: "is", false: "are"}[len(good) == 1]+" in sync.")
	}
	if len(rest) > 0 {
		is = append(is, "Everything else in "+strings.Join(rest, " and ")+" is in sync.")
	}
	return strings.Join(is, " "), lines
}

// agentLines are the agents' own files that are not level. The first look has no line: it says nothing to act on.
func agentLines(st contract.DaemonStatus, w statustext.Words) []string {
	var out []string
	if !st.Router.Connected {
		return nil
	}
	for _, ns := range st.AgentFiles {
		whose := statustext.Safe(contract.PickedName(strings.TrimPrefix(ns.Namespace, contract.AgentNamespace("")))) + "'s files: "
		up := ns.PendingUploads
		if ns.Waiting != nil {
			up -= ns.Waiting.Files
		}
		switch {
		case ns.LastError != nil:
			out = append(out, whose+statustext.Reason(ns.LastError.Code)+". "+w.Again(ns.LastError))
		case ns.Waiting != nil && ns.Waiting.For == contract.WaitForDay:
			day := statustext.DayError(ns.Waiting)
			out = append(out, whose+statustext.Reason(day.Code)+". "+w.Again(day))
		case ns.Waiting != nil:
			out = append(out, whose+statustext.Reason(contract.CodeInsufficientStorage)+". It tries again.")
		case up > 0:
			out = append(out, whose+statustext.Count(up, "waits", "wait")+" to go up.")
		case ns.PendingDownloads > 0:
			out = append(out, whose+statustext.Count(ns.PendingDownloads, "is", "are")+" coming.")
		}
	}
	return out
}

// stayLines are about the sessions of agents that stay on this computer (agents.md §8.5).
func stayLines(staying []contract.DaemonStaying) (out []string) {
	for _, s := range staying {
		name := statustext.Safe(contract.PickedName(s.Agent))
		switch {
		case s.TooOld:
			out = append(out, name+" on this computer is too old, so its sessions stay here. Update "+name+".")
		case s.Sessions != nil && *s.Sessions == 1:
			out = append(out, "1 "+name+" session stays on this computer. It was edited or forked.")
		case s.Sessions != nil && *s.Sessions > 1:
			out = append(out, statustext.Number(*s.Sessions)+" "+name+" sessions stay on this computer. They were edited or forked.")
		}
	}
	return out
}

// waitLine says in one line what waits on this computer for the hub, and why; "" when nothing does (state.md §2.5). What has no
// room has a line with its name each (the warning no_room), so only what waits for the next day is named here.
func waitLine(spaces []contract.DaemonSpaceStatus, words statustext.Words, goos string) string {
	var room int64
	var day *contract.SyncWaiting
	var names []string
	named := false
	for _, s := range spaces {
		switch w := s.Waiting; {
		case w == nil:
		case w.For == contract.WaitForDay:
			day = w
			for _, p := range w.Names {
				if names = append(names, statustext.Safe(p)); p == "" {
					names[len(names)-1] = "the files in " + words.Folder(s.Path)
				}
			}
			if w.More != nil {
				names = append(names, statustext.Number(*w.More)+" more")
			}
		default:
			room += max(w.Bytes, 1)
			named = named || len(w.Names) > 0
		}
	}
	here := "computer"
	if goos == "darwin" {
		here = "Mac"
	}
	switch {
	case named:
		return fmt.Sprintf("Your hub is full. %s wait on this %s.", statustext.Size(room), here)
	case room > 0:
		return fmt.Sprintf("Your hub is full. %s of older projects wait on this %s.", statustext.Size(room), here)
	case day != nil:
		line := "The rest waits to go up. It tries again."
		if until, _ := words.Rests(statustext.DayError(day)); until != "" {
			line = "The rest goes up " + until + ", when Cloudflare's free day starts again."
		}
		if last := len(names) - 1; last > 0 {
			names = []string{strings.Join(names[:last], ", ") + " and " + names[last]}
		}
		if len(names) > 0 {
			line += fmt.Sprintf(" It is %s: %s.", statustext.Size(max(day.Bytes, 1)), names[0])
		}
		return line
	}
	return ""
}

// modeNote follows every answer of `lunafold mode`: on stderr, so that a script reads only the value (D-451).
const modeNote = "You pick the machine of each session. This only says where a new one starts when you pick none."

func runMode(ctx context.Context, e *Env, args []string) error {
	rctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	c := e.client()
	switch len(args) {
	case 0:
		st, err := c.Status(rctx)
		if err != nil {
			return err
		}
		if st.Mode == nil {
			e.printf("unknown (not connected yet)\n")
			return nil
		}
		e.printf("%s\n", *st.Mode)
	case 1:
		m := contract.Mode(args[0])
		if m != contract.ModeAuto && m != contract.ModeLaptop && m != contract.ModeCloud {
			return usageError{"mode must be laptop or cloud"}
		}
		res, err := c.SetMode(rctx, m)
		if err != nil {
			return err
		}
		e.printf("mode: %s\n", res.Mode)
	default:
		return usageError{"too many arguments"}
	}
	fmt.Fprintln(e.Stderr, modeNote)
	return nil
}

func runSessions(ctx context.Context, e *Env, args []string) error {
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
	rctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	list, err := e.client().Sessions(rctx)
	if err != nil {
		return err
	}
	if _, ok := f["json"]; ok {
		return e.printJSON(contract.LocalSessionsResponse{Sessions: list})
	}
	for _, s := range list {
		title := ""
		if s.Title != nil {
			title = *s.Title
		}
		where := string(s.Where)
		if s.Attached != nil {
			where += ", open in a terminal here"
		}
		e.printf("%s  %-27s %-10s %s\n", s.SessionID, stateText(s), where, title)
	}
	if len(list) == 0 {
		e.printf("no sessions\n")
	}
	return nil
}

// stateText is a session's state as the web app says it: `handoff` is a move only while the old holder still has the
// session (modes.md §3.1), and one that waits for a machine names it.
func stateText(s contract.SessionSummary) string {
	switch {
	case s.State == contract.StateHandoff && s.Lease != nil && s.Lease.Status == contract.LeaseRevoking:
		return "moving"
	case s.State == contract.StateHandoff:
		return "starting"
	case s.PausedReason != nil && *s.PausedReason == contract.PausedLaptopAway:
		return "waits for the laptop"
	case s.PausedReason != nil && *s.PausedReason == contract.PausedMachineOffline:
		return "waits for the cloud machine"
	}
	return string(s.State)
}

func runDoctor(ctx context.Context, e *Env, args []string) error {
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
	rctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	checks, err := e.client().Doctor(rctx)
	if errors.Is(err, control.ErrDaemonDown) {
		checks = e.localDoctor(ctx)
	} else if err != nil {
		return err
	}
	if _, ok := f["json"]; ok {
		if err := e.printJSON(contract.DoctorResponse{Checks: checks}); err != nil {
			return err
		}
	} else {
		for _, c := range checks {
			mark := "ok  "
			if !c.OK {
				mark = strings.ToUpper(c.Severity)
			}
			e.printf("%-5s %-18s %s\n", mark, c.ID, statustext.Safe(c.Message))
			if !c.OK && c.Fix != nil {
				e.printf("      fix: %s\n", *c.Fix)
			}
		}
	}
	for _, c := range checks {
		if !c.OK && c.Severity == "error" {
			return errSilent
		}
	}
	return nil
}

// localDoctor runs the checks from disk when the daemon is down.
func (e *Env) localDoctor(ctx context.Context) []contract.DoctorCheck {
	p := e.paths()
	in := daemon.DoctorInput{BackgroundOnly: e.backgroundOnly(), Sleeping: e.sleeping(), Secrets: e.Secrets, Probes: daemon.DoctorProbes{Command: e.Command}, Agents: manager.OnComputer(p.Root, p.StateDir)}
	cfg, err := e.loadConfig()
	in.ConfigErr = err
	if err == nil {
		in.SpaceFS = daemon.SpaceRefusals(cfg.Spaces)
		in.SpaceWarn = daemon.SpaceWarnings(cfg.Spaces, nil)
		in.Adapter, in.AdapterErr = e.adapter(cfg)
		if api, _, aerr := e.api(ctx); aerr == nil {
			pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			_, in.RouterErr = api.GetMode(pctx)
			cancel()
		} else {
			in.RouterErr = aerr
		}
	} else {
		in.AdapterErr, in.RouterErr = err, fmt.Errorf("no router URL: %w", err)
	}
	return daemon.Doctor(ctx, in)
}
