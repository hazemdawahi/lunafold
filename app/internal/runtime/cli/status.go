package cli

import (
	"cmp"
	"context"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// requestTimeout bounds one control-socket request of an interactive command.
const requestTimeout = 30 * time.Second

// lookTime is how old a status may be when the person is said to have read it: what came since is on no screen (state.md §18.5). A test
// waits less.
var lookTime = contract.ValuesLookIntervalMs * time.Millisecond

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
	if e.onMachine() {
		return e.statusOnServer(asJSON)
	}
	last := ""
	servers := sync.OnceValue(func() serverLines { return e.serversSay(ctx, nil) }) // once: --watch prints often
	var standstills []string
	var asked time.Time                                             // --watch prints often, and what waits comes and goes
	person := !asJSON && e.Interactive && e.Live                    // else an agent or a script reads it
	seen := func() { _ = e.client().SyncControl(ctx, "seen", nil) } // an older daemon does not know the question
	show := func(st contract.DaemonStatus) (printed bool, err error) {
		if asJSON {
			return true, e.printJSON(st)
		}
		var b strings.Builder
		text := *e
		text.Stdout, text.columns = &b, e.width
		var say serverLines
		if st.Router.Connected {
			say = servers()
		}
		text.printStatus(st, say.holds)
		if st.Router.Connected {
			for _, line := range say.lines {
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
			return false, nil
		}
		if last != "" {
			e.printf("\n")
		}
		last = b.String()
		e.printf("%s", last)
		return true, nil
	}
	if _, watch := f["watch"]; watch {
		var read *time.Timer // it runs while the same text stands on the screen
		return e.client().Stream(ctx, "/v1/events", func(event string, data []byte) error {
			if event != "status" {
				return nil
			}
			var st contract.DaemonStatus
			if err := decodeJSON(data, &st); err != nil {
				return err
			}
			waits := read != nil && read.Stop() // what this one says is on no screen yet
			printed, err := show(st)
			if person && (printed || waits) {
				read = time.AfterFunc(lookTime, seen)
			}
			return err
		})
	}
	from := time.Now()
	rctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	st, err := e.client().Status(rctx)
	if err != nil {
		return err
	}
	if st.Router.Connected {
		var copied string
		if st.Hub, copied = e.hubSays(ctx); copied != "" {
			st.Unsigned = append(st.Unsigned, copied)
		}
	}
	if _, err := show(st); err != nil {
		return err
	}
	if person && time.Since(from) < lookTime { // the hub can take longer to answer
		seen()
	}
	return nil
}

// hubSays asks the hub how full it is, nil without an answer within ackTimeoutMs, and whether it stopped a copy of this computer,
// which keeps its place then (trust.md §1).
func (e *Env) hubSays(ctx context.Context) (use *contract.HubUse, copied string) {
	ctx, cancel := context.WithTimeout(ctx, contract.AckTimeoutMs*time.Millisecond)
	defer cancel()
	api, _, err := e.api(ctx)
	if err != nil {
		return nil, ""
	}
	hub, err := api.Status(ctx)
	if err != nil {
		return nil, ""
	}
	d := signing.Open(e.paths().StateDir)
	if me, name := d.Me(), d.Name(); me != "" && slices.ContainsFunc(hub.Warnings, func(w contract.Warning) bool {
		return w.Code == contract.WarnDuplicateInstance && w.Details["deviceId"] == me
	}) {
		copied = statustext.Copied(name)
	}
	if hub.Storage != nil {
		use = &contract.HubUse{UsedBytes: hub.Storage.UsedBytes, LimitBytes: hub.Limit()}
	}
	return use, copied
}

func (e *Env) words() statustext.Words {
	now := e.Now
	if now == nil {
		now = time.Now
	}
	return statustext.Words{Now: now(), Home: e.Home}
}

// printStatus says how this computer is: one line when all is well, else one more for each thing that is not. holds: a line of a server
// behind these says that changes of it wait for the person's yes, by their folder.
func (e *Env) printStatus(st contract.DaemonStatus, holds map[string]bool) {
	if line := statustext.Ended(st, signing.Open(e.paths().StateDir).CopyOf().Name); line != "" {
		e.printf("%s\n", line)
	}
	level, lines := folderLines(st, e.words(), runtime.GOOS, holds)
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
// Without a connection the counts stay out: one number for all of them stands in the first line. holds are the folders of which something
// waits that another line names.
func folderLines(st contract.DaemonStatus, w statustext.Words, goos string, holds map[string]bool) (level string, lines []string) {
	w = w.Under(st)
	files := map[string][]string{}
	var secrets, kept []string
	var going []statustext.KeyThatGoes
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
			p, _ := warn.Details["path"].(string)
			if at := name(st.Spaces[i])(p); !slices.Contains(secrets, at) {
				secrets = append(secrets, at)
			}
			held[id] = true
			continue
		}
		if k, ok := statustext.KeyGoes(warn, name(st.Spaces[i])); ok { // that keeps nothing from being in sync
			going = append(going, k)
			continue
		}
		if statustext.Asked(st.Yes, warn) { // a line of its own says it, with the way to answer
			held[id] = true
			continue
		}
		if line, waits := statustext.Warning(warn, name(st.Spaces[i])); line != "" {
			if warn.Code == contract.WarnChangeNotUsed && warn.Details["reason"] == "replaced" { // it goes once it was read, so it is never one of "3 more"
				kept = append(kept, line)
				continue
			}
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
				line := f + ": " + statustext.Count(s.PendingDownloads, "file is", "files are") + " coming"
				if s.Counting {
					line = f + ": files are coming"
				}
				if s.Coming != nil {
					line += ", now " + name(s)(s.Coming.Path) + " (" + statustext.Size(s.Coming.Bytes) + ")"
				}
				lines = append(lines, line+".")
			}
		}
		switch s.State {
		case contract.SyncIdle:
			switch {
			case first != nil: // waitLine
			case refused > 0 || held[s.SpaceID] || holds[s.SpaceID] || s.Values > 0:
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
			if why != "" && st.Router.Connected && w.NoWay == "" {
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
			if g.ConfirmationID != nil && g.Reason != string(contract.GuardMassChange) {
				id := shellWord(*g.ConfirmationID)
				lines = append(lines, fmt.Sprintf("  `lunafold sync confirm %s` deletes them on all your machines, `lunafold sync reject %s` brings them back here", id, id))
			}
		}
	}
	var home []string // what never leaves this computer keeps nothing from being in sync
	for _, s := range st.Spaces {
		for _, h := range s.Stays {
			home = append(home, strings.TrimSpace(statustext.AtHome(h, "this computer", name(s))+" "+statustext.AtHomeWayOut(h.Why)+" "+statustext.LetSync(h, s.SpaceID)))
		}
	}
	line := waitLine(st.Spaces, w, goos)
	if h := st.Hub; h != nil && (line != "" || statustext.AlmostFull(h)) {
		lines = append(lines, statustext.HubHolds(*h))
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
	lines = append(lines, kept...)
	lines = append(lines, statustext.Keys(secrets)...)
	if line := statustext.KeysGo(going); line != "" {
		lines = append(lines, line)
	}
	for _, s := range st.Spaces { // both versions are on all machines: that keeps nothing from being in sync
		lines = append(lines, statustext.Copies(s.Copies, name(s))...)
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
