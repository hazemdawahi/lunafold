package daemon

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/gitwork"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/restore"
)

// The states of a computer that joined, kept in <StateDir>/back.json (state.md §13.8).
const (
	backNew    = "new"    // its state is empty, and it did not see yet what the router has
	backComing = "coming" // until everything was back once
	backDone   = "done"   // also every computer that had a state already, and the first one of a router
)

const (
	lookEvery = contract.DeviceStatusMinIntervalMs * time.Millisecond
	// lookFresh is how old a look may be for a screen that asks every second.
	lookFresh = 900 * time.Millisecond
	// What only the router knows is asked again after this while the owner's work comes, and after it. A look waits askWait
	// for the answer, and shows what it knows: with a line that is cut no screen stands still.
	askEvery     = contract.RestoreAskMs * time.Millisecond
	askEveryRest = contract.DeviceStatusIdleIntervalMs * time.Millisecond
	askWait      = contract.RestoreAskWaitMs * time.Millisecond
	// A speed is said when bytes came in each half of this time.
	speedOver = contract.RestoreSpeedMs * time.Millisecond
	gitLimit  = 10 * time.Second
)

// backTeller is an AgentStateSync that counts what is back (agentstate.Sync).
type backTeller interface{ Restore() agentstate.Back }

// comeback counts what is back on a computer that joined.
type comeback struct {
	d     *Daemon
	file  string
	clock contract.Clock

	looking sync.Mutex // one look at a time; it guards what follows
	heard   heard
	asking  chan heard // the question under way; nil: none
	gits    map[string]restore.Project
	speed   speed
	told    string // what the last change was that went to the router

	mu    sync.Mutex
	state string
	view  restore.View
	at    time.Time // of the view
	last  bool      // the router has to hear once more: everything is back
}

// heard is what only the router knows.
type heard struct {
	at       time.Time // zero: nothing yet
	devices  []contract.Device
	sessions map[string]contract.SessionSummary
	env      contract.ValuesView // the environment files of all computers, by their names, and which of them are here
}

// openBack reads how far this computer is. It runs before the stack makes its state, whose absence is what a computer that
// just joined is known by.
func openBack(d *Daemon, clock contract.Clock) *comeback {
	b := &comeback{d: d, file: filepath.Join(d.opts.Paths.StateDir, "back.json"), clock: clock, gits: map[string]restore.Project{}}
	var kept struct {
		State string `json:"state"`
	}
	if data, err := os.ReadFile(b.file); err == nil && json.Unmarshal(data, &kept) == nil &&
		slices.Contains([]string{backNew, backComing, backDone}, kept.State) {
		b.state = kept.State
		return b
	}
	b.set(backNew)
	for _, name := range []string{"sync.db", "agentstate"} {
		if _, err := os.Lstat(filepath.Join(d.opts.Paths.StateDir, name)); !errors.Is(err, fs.ErrNotExist) {
			b.set(backDone)
		}
	}
	return b
}

func (b *comeback) set(state string) {
	b.mu.Lock()
	b.state = state
	b.mu.Unlock()
	data, _ := json.Marshal(map[string]string{"state": state})
	if err := config.WriteFileAtomic(b.file, data, 0o600); err != nil {
		b.d.log.Warn("how far this computer is was not saved", "error", err.Error())
	}
}

func (b *comeback) now() (state string, v restore.View, at time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.state, b.view, b.at
}

// run looks until everything is back.
func (b *comeback) run(ctx context.Context) {
	t := b.clock.NewTicker(lookEvery)
	defer t.Stop()
	for {
		if state, _, _ := b.now(); state == backDone {
			return
		}
		b.look(ctx, lookFresh)
		select {
		case <-ctx.Done():
			return
		case <-t.C():
		}
	}
}

// look counts again, unless the last look is younger than fresh, and tells the router what is new.
func (b *comeback) look(ctx context.Context, fresh time.Duration) {
	b.looking.Lock()
	defer b.looking.Unlock()
	state, before, at := b.now()
	now := b.clock.Now()
	if state == backDone || !at.IsZero() && now.Sub(at) >= 0 && now.Sub(at) < fresh {
		return
	}
	facts, others := b.facts(ctx, now, before)
	if ctx.Err() != nil {
		return
	}
	v := restore.Look(facts, before)
	if state == backNew && facts.Listed {
		if state = backComing; !others || nothing(facts) {
			state, v = backDone, restore.View{}
		} else {
			b.d.ready.begin()      // before the state is kept, so that no stop comes between
			b.d.ready.fill(&facts) // and the first answer knows that projects get ready
			v = restore.Look(facts, before)
		}
	} else if state == backComing && facts.Listed && v.State == restore.Everything {
		state = backDone
	}
	was, _, _ := b.now()
	b.mu.Lock()
	b.view, b.at = v, now
	b.last = was == backComing && state == backDone
	b.mu.Unlock()
	if state != was {
		b.set(state)
	}
	b.d.tools.wake()
	if state == backNew || state == backDone && was == backNew {
		return
	}
	r := report(v)
	r.LeftMs = nil // the time alone is no news
	if key, _ := json.Marshal(r); string(key) != b.told {
		b.told = string(key)
		b.d.watch.notify()
		b.d.Node.Engine.RefreshStatus()
	}
}

// forRouter is device.status.restore (stream.md §7.6). The one that says that everything is back goes out once.
func (b *comeback) forRouter() *contract.RestoreReport {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.state != backComing && !b.last {
		return nil
	}
	b.last = false
	return report(b.view)
}

// answer is GET /v1/back.
func (b *comeback) answer(ctx context.Context) control.Back {
	b.look(ctx, lookFresh)
	b.d.ready.glance()
	state, v, _ := b.now()
	if state == backDone {
		// Nobody looks any more. What gets ready here goes on, and values can still come: a computer that was off for a week
		// seals them at its next start.
		f := &v.Facts
		f.Ready, f.Coming, f.Notes, f.Told, f.Terminal = restore.Count{}, false, nil, nil, nil
		f.Tools, _ = b.d.tools.count()
		b.d.ready.fill(f)
		f.Values, f.ValuesOff = b.values(ctx, *f)
	}
	out := control.Back{Tools: b.d.tools.line(), Notes: v.Facts.Notes, Told: v.Facts.Told, Terminal: v.Facts.Terminal, Terminals: b.d.ready.terminals(),
		Now: b.d.ready.working()}
	if state == backDone && !v.Facts.Listed {
		out.Values = v.Facts.Values
		return out
	}
	out.Restore, out.Facts = report(v), &v.Facts
	return out
}

// values asks the router how far the values are. Without its answer the last one stays.
func (b *comeback) values(ctx context.Context, last restore.Facts) (lines []string, off bool) {
	n := b.d.Node
	if n == nil || n.WS.State() != contract.ConnReady {
		return last.Values, last.ValuesOff
	}
	ctx, cancel := context.WithTimeout(ctx, askWait)
	defer cancel()
	view, err := n.API.Values(ctx)
	if err != nil {
		return last.Values, last.ValuesOff
	}
	lines, all := restore.ValuesLines(b.d.values.OnThis(view), n.DeviceID(), n.Devices(ctx), b.clock.Now().Local())
	return lines, !all
}

func report(v restore.View) *contract.RestoreReport {
	states := map[restore.State]contract.RestoreState{restore.Coming: contract.RestoreComing, restore.GoOn: contract.RestoreGoOn,
		restore.WorkHere: contract.RestoreWorkHere, restore.Everything: contract.RestoreEverything}
	r := &contract.RestoreReport{State: states[v.State]}
	f := v.Facts
	if !f.Listed {
		return r
	}
	count := func(c restore.Count) *contract.RestoreCount {
		return &contract.RestoreCount{Here: int64(c.Here), All: int64(c.All), Bytes: c.Left}
	}
	r.Projects, r.Sessions, r.Setup, r.Tools = count(f.Projects), count(f.Sessions), count(f.Setup), count(f.Tools)
	if f.Ready.All > 0 {
		r.Ready = count(f.Ready)
	}
	r.RestBytes, r.Cannot = &f.Rest, len(f.Cannot)+len(f.Notes) > 0 || f.ValuesOff
	if ms := v.Left.Milliseconds(); ms > 0 {
		r.LeftMs = &ms
	}
	if f.Session != nil {
		r.Last = &contract.RestoreLast{SessionID: f.Session.ID, Here: f.Session.Here}
	}
	return r
}

// nothing says that the router had nothing for a computer that joined.
func nothing(f restore.Facts) bool {
	return f.Projects.All+f.Sessions.All+f.Setup.All+f.Tools.All+f.Ready.All+len(f.Elsewhere)+len(f.Cannot)+len(f.Failed)+len(f.Notes) == 0 && f.Projects.Left == 0
}

// facts puts together what the file sync and the agent state count here, and what only the router knows: what a session is
// called and which device has it. others: another computer was there before this one.
func (b *comeback) facts(ctx context.Context, now time.Time, before restore.View) (f restore.Facts, others bool) {
	n := b.d.Node
	f = restore.Facts{Now: now.Local(), Computer: b.d.cfg.DeviceName}
	files, ok := n.Syncer.(contract.RestoreTeller)
	agent, ok2 := n.Agent.(backTeller)
	if !ok || !ok2 || n.WS.State() != contract.ConnReady {
		return f, false
	}
	projects, listed := b.d.syncs(files)
	back := agent.Restore()
	b.ask(ctx, now, before.State)
	devices := b.heard.devices
	if !listed || !back.Listed || len(devices) == 0 {
		return f, false
	}
	f.Listed = true
	byID := map[string]contract.Device{}
	for _, d := range devices {
		byID[d.DeviceID] = d
	}
	me := n.DeviceID()
	for _, d := range devices {
		mine, known := byID[me]
		others = others || d.Kind == contract.DeviceLaptop && d.DeviceID != me && (!known || d.CreatedAt <= mine.CreatedAt)
	}

	f.Setup, f.Failed = back.Setup, back.Failed
	f.Cannot = slices.Clone(back.Cannot)
	if back.Setup.All > 0 {
		f.Agents = []string{agentName(n.Adapter.Kind())}
	}
	var refused []string
	for _, p := range projects {
		refused = append(refused, p.Refused...)
		f.Projects.Left += p.Left
		here := p.Here >= p.Files && p.Left <= 0
		if p.Path == "" { // files outside every project are none, but they are his work too
			if !here && p.Left <= 0 {
				f.Projects.Left++
			}
			continue
		}
		f.Projects.All++
		if here {
			f.Projects.Here++
		}
	}

	if len(refused) > 2 {
		f.Cannot = append(f.Cannot, restore.Cannot{What: strconv.Itoa(len(refused)) + " files", Why: "the disk of this computer cannot hold them (`lunafold status` names them)"})
	} else {
		for _, p := range refused {
			f.Cannot = append(f.Cannot, restore.Cannot{What: p, Why: "the disk of this computer cannot hold it"})
		}
	}

	roots := map[string]string{}
	for _, s := range b.d.spaces() {
		roots[s.SpaceID] = s.Path
	}
	if len(b.heard.env.Computers) == 0 { // an older hub, which brings no values to a computer
		f.Cannot = append(f.Cannot, envElsewhere(b.heard.env.Files, projects, roots, me, byID)...)
	}
	lines, all := restore.ValuesLines(b.d.values.OnThis(b.heard.env), me, devices, f.Now)
	f.Values, f.ValuesOff = lines, !all
	var newest, newestAway restore.Session
	noFolder := 0
	coming := map[string]bool{}
	for _, s := range back.Sessions {
		coming[s.ID] = true
		sum, known := b.heard.sessions[s.ID]
		if known {
			s.Agent, s.Folder = sum.Agent, filepath.Join(roots[sum.SpaceID], filepath.FromSlash(sum.Cwd))
			if sum.Title != nil {
				s.Title = *sum.Title
			}
			if sum.LastActivityAt > 0 {
				s.Active = time.UnixMilli(sum.LastActivityAt)
			}
			s.Elsewhere = away(sum, me, devices, byID)
		}
		if s.Elsewhere != "" {
			f.Elsewhere = append(f.Elsewhere, s.Elsewhere)
			newestAway = newer(newestAway, s)
			continue
		}
		if known && projectHere(projects, sum.SpaceID, sum.Cwd) && !isFolder(s.Folder) {
			noFolder++
			newestAway = newer(newestAway, s)
			continue
		}
		f.Sessions.All++
		if s.Here {
			f.Sessions.Here++
		}
		f.Sessions.Left += s.Left
		f.Rest += s.LeftRest
		if known && !sum.Archived {
			newest = newer(newest, s)
		}
	}
	only := map[string]int{} // sessions that only another computer has, by that computer
	for id, sum := range b.heard.sessions {
		s := restore.Session{ID: id, Active: time.UnixMilli(sum.LastActivityAt), Elsewhere: away(sum, me, devices, byID)}
		switch d := byID[sum.RegisteredByDeviceID]; {
		case coming[id]:
			continue
		case s.Elsewhere != "":
			f.Elsewhere = append(f.Elsewhere, s.Elsewhere)
		case sum.StateSync == contract.StateSyncMetadata && !back.Stored[id] && d.Kind == contract.DeviceLaptop && d.DeviceID != me:
			only[d.DeviceID]++
		default:
			continue
		}
		newestAway = newer(newestAway, s)
	}
	slices.Sort(f.Elsewhere)
	if noFolder == 1 {
		f.Cannot = append(f.Cannot, restore.Cannot{What: "1 session", Why: "its folder is not here"})
	} else if noFolder > 1 {
		f.Cannot = append(f.Cannot, restore.Cannot{What: strconv.Itoa(noFolder) + " sessions", Why: "their folders are not here"})
	}
	for _, id := range slices.Sorted(maps.Keys(only)) {
		c := restore.Cannot{What: strconv.Itoa(only[id]) + " sessions", Computer: byID[id].Name}
		if only[id] == 1 {
			c.What = "1 session"
		}
		if d := byID[id]; d.Presence != contract.PresenceOnline && d.LastSeenAt != nil {
			c.OffSince = time.UnixMilli(*d.LastSeenAt)
		}
		f.Cannot = append(f.Cannot, c)
	}
	if newest.ID != "" {
		f.Session = &newest
	}
	f.Newer = newestAway.ID != "" && newestAway.Active.After(newest.Active)
	f.Last = b.project(ctx, projects, roots, newest)

	var missing *restore.Cannot
	if f.Tools, missing = b.d.tools.count(); missing != nil {
		f.Cannot = append(f.Cannot, *missing)
	}
	b.d.ready.fill(&f)
	f.Speed = b.speed.of(now, f.Projects.Left+f.Sessions.Left+f.Setup.Left+f.Rest)
	return f, others
}

// ask asks the router again when its last answer is old. The question goes on when this look waits no more for it.
func (b *comeback) ask(ctx context.Context, now time.Time, state restore.State) {
	every := askEvery
	if state >= restore.WorkHere {
		every = askEveryRest
	}
	if age := now.Sub(b.heard.at); !b.heard.at.IsZero() && age >= 0 && age < every {
		return
	}
	if b.asking == nil {
		b.asking = make(chan heard, 1)
		go func(to chan<- heard, last heard) {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), askEvery)
			defer cancel()
			to <- b.answers(ctx, now, last)
		}(b.asking, b.heard)
	}
	wait := time.NewTimer(askWait)
	defer wait.Stop()
	select {
	case b.heard = <-b.asking:
		b.asking = nil
	case <-wait.C:
	case <-ctx.Done():
	}
}

// answers is what the router says now. What it does not say stays as it was in last.
func (b *comeback) answers(ctx context.Context, now time.Time, last heard) heard {
	n := b.d.Node
	var all []contract.SessionSummary
	var err error
	if b.d.opts.Sleeping.Awake(contract.FeatureAgentState) { // else the router refuses it, and this computer would never be ready
		all, err = n.API.ListSessions(ctx)
	}
	devices := n.Devices(ctx)
	if err != nil || len(devices) == 0 {
		return last
	}
	h := heard{at: now, devices: devices, sessions: make(map[string]contract.SessionSummary, len(all)), env: last.env}
	for _, s := range all {
		h.sessions[s.SessionID] = s
	}
	if view, err := n.API.Values(ctx); err == nil {
		h.env = view
	}
	return h
}

// envElsewhere are the environment files that stay on the other computers and are not here, with a hub that brings values
// to servers alone.
func envElsewhere(files []contract.ValuesFile, projects []contract.ProjectRestore, roots map[string]string, me string, byID map[string]contract.Device) []restore.Cannot {
	on := map[string][]string{} // by the computer that has them
	for _, f := range files {
		dir := filepath.Join(roots[f.SpaceID], filepath.FromSlash(f.Root))
		known := slices.ContainsFunc(projects, func(p contract.ProjectRestore) bool { return p.SpaceID == f.SpaceID && p.Path == f.Root })
		if len(f.Names) == 0 || f.By == me || roots[f.SpaceID] == "" || !known && !isFolder(dir) {
			continue
		}
		if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(f.Name))); err != nil {
			on[f.By] = append(on[f.By], "The "+path.Base(f.Name)+" of "+filepath.Base(dir))
		}
	}
	var out []restore.Cannot
	for _, id := range slices.Sorted(maps.Keys(on)) {
		computer := cmp.Or(byID[id].Name, "another computer")
		if len(on[id]) == 1 {
			out = append(out, restore.Cannot{What: on[id][0], Why: "it stays on " + computer})
		} else {
			out = append(out, restore.Cannot{What: strconv.Itoa(len(on[id])) + " .env files", Why: "they stay on " + computer})
		}
	}
	return out
}

// away names the other device where a session runs, is open, or has its place on a server, and so stays (modes.md §1, §6);
// "" for none.
func away(s contract.SessionSummary, me string, devices []contract.Device, byID map[string]contract.Device) string {
	name := func(d contract.Device) string { return cmp.Or(d.Name, "another machine") }
	if s.RunnerDeviceID != nil {
		if *s.RunnerDeviceID == me {
			return ""
		}
		return name(byID[*s.RunnerDeviceID])
	}
	if s.Where == contract.WhereCloud {
		server := func(d contract.Device) bool { return d.Kind == contract.DeviceMachine && d.RevokedAt == nil }
		if s.LastHolderDeviceID != nil && server(byID[*s.LastHolderDeviceID]) {
			return name(byID[*s.LastHolderDeviceID])
		}
		if i := slices.IndexFunc(devices, server); i >= 0 {
			return name(devices[i])
		}
		return ""
	}
	if a := s.Attached; a != nil && a.DeviceID != me && byID[a.DeviceID].Presence == contract.PresenceOnline {
		return name(byID[a.DeviceID])
	}
	return ""
}

func newer(a, b restore.Session) restore.Session {
	if a.ID == "" || cmp.Or(b.Active.Compare(a.Active), cmp.Compare(a.ID, b.ID)) > 0 {
		return b
	}
	return a
}

// projectOf is the project that a folder of a space is in: the innermost one, or the files outside every project.
func projectOf(projects []contract.ProjectRestore, spaceID, folder string) *contract.ProjectRestore {
	var in *contract.ProjectRestore
	folder = path.Clean("/" + folder)
	for i, p := range projects {
		root := path.Clean("/" + p.Path)
		if p.SpaceID == spaceID && (root == "/" || folder == root || strings.HasPrefix(folder, root+"/")) && (in == nil || len(p.Path) > len(in.Path)) {
			in = &projects[i]
		}
	}
	return in
}

func projectHere(projects []contract.ProjectRestore, spaceID, folder string) bool {
	p := projectOf(projects, spaceID, folder)
	return p == nil || p.Here >= p.Files && p.Left <= 0
}

// project is the project used last: that of the newest session, and without one that whose files changed last.
func (b *comeback) project(ctx context.Context, projects []contract.ProjectRestore, roots map[string]string, newest restore.Session) *restore.Project {
	var p *contract.ProjectRestore
	if sum, ok := b.heard.sessions[newest.ID]; ok {
		p = projectOf(projects, sum.SpaceID, sum.Cwd)
	} else {
		for i := range projects {
			if projects[i].Path != "" && (p == nil || projects[i].Used > p.Used) {
				p = &projects[i]
			}
		}
	}
	if p == nil {
		return nil
	}
	dir := filepath.Join(roots[p.SpaceID], filepath.FromSlash(p.Path))
	out := restore.Project{Name: filepath.Base(dir), Here: p.Here >= p.Files && p.Left <= 0, Branches: -1, Changes: -1}
	if !out.Here {
		delete(b.gits, dir)
		return &out
	}
	if known, ok := b.gits[dir]; ok {
		return &known
	}
	out.Branches, out.Changes = lookGit(ctx, dir)
	b.gits[dir] = out
	return &out
}

// lookGit counts the branches of a project and its changes that are not committed; -1 for what git does not say.
func lookGit(ctx context.Context, dir string) (branches, changes int) {
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err != nil || !hasGit() {
		return -1, -1
	}
	ctx, cancel := context.WithTimeout(ctx, gitLimit)
	defer cancel()
	lines := func(args ...string) int {
		out, err := gitwork.Command(ctx, gitwork.Run{Dir: dir,
			Args: append([]string{"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null"}, args...)})
		if err != nil {
			return -1
		}
		return strings.Count(string(out), "\n")
	}
	return lines("for-each-ref", "--format=x", "refs/heads"), lines("status", "--porcelain", "--untracked-files=normal")
}

// hasGit reports whether git can be asked. On a Mac without Apple's tools /usr/bin/git only opens a window that offers them.
func hasGit() bool {
	file, err := exec.LookPath("git")
	if err != nil || runtime.GOOS != "darwin" || file != "/usr/bin/git" {
		return err == nil
	}
	for _, tools := range []string{"/Library/Developer/CommandLineTools/usr/bin/git", "/var/db/xcode_select_link", "/Applications/Xcode.app"} {
		if _, err := os.Stat(tools); err == nil {
			return true
		}
	}
	return false
}

func isFolder(dir string) bool {
	st, err := os.Stat(dir)
	return err == nil && st.IsDir()
}

func agentName(kind string) string {
	for _, p := range contract.AgentProfiles() {
		if p.Kind == kind {
			return p.PickerName
		}
	}
	return kind
}

// speed measures how fast what is left gets less. New work that comes in meanwhile does not count against it.
type speed struct {
	left  int64
	looks []struct {
		at   time.Time
		came int64
	}
}

// of is the bytes a second over the last speedOver; 0 while it is not steady.
func (s *speed) of(now time.Time, left int64) int64 {
	came := int64(0)
	if len(s.looks) > 0 {
		came = max(0, s.left-left)
	}
	s.left = left
	if n := len(s.looks); n > 0 && (now.Before(s.looks[n-1].at) || now.Sub(s.looks[n-1].at) > speedOver) {
		s.looks = nil // the clock jumped, or the computer slept
	}
	s.looks = append(s.looks, struct {
		at   time.Time
		came int64
	}{now, came})
	for len(s.looks) > 1 && now.Sub(s.looks[0].at) > speedOver {
		s.looks = s.looks[1:]
	}
	first := s.looks[0].at
	if now.Sub(first) < speedOver*2/3 {
		return 0
	}
	var early, late int64
	for _, l := range s.looks[1:] {
		if now.Sub(l.at) >= speedOver/2 {
			early += l.came
		} else {
			late += l.came
		}
	}
	if early == 0 || late == 0 {
		return 0
	}
	return int64(float64(early+late) / now.Sub(first).Seconds())
}
