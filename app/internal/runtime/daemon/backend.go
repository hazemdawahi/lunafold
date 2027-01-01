package daemon

import (
	"cmp"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// backend serves the control socket (config.md §3).
type backend struct {
	d       *Daemon
	listing sync.Mutex // from the flush of a project to its list: another flush begins the Syncer's list anew

	mu      sync.Mutex
	answers int            // how many flushes of a project were answered
	told    map[string]int // the conflict copies that such an answer named, with the number of the first one that did
}

var _ control.Backend = (*backend)(nil)

func (b *backend) Status(context.Context) contract.DaemonStatus {
	st := b.d.Node.Status()
	st.Staying = b.d.found.staying()
	st.Yes = b.d.waits(st.Warnings)
	for _, f := range b.d.values.Waits() {
		if i := slices.IndexFunc(st.Spaces, func(s contract.DaemonSpaceStatus) bool { return s.SpaceID == f.SpaceID }); i >= 0 {
			st.Spaces[i].Values++
		}
	}
	return st
}

func (b *backend) WatchStatus(fn func()) (cancel func()) { return b.d.watch.add(fn) }

// SetMode forwards PUT /v1/mode with the device token.
func (b *backend) SetMode(ctx context.Context, mode contract.Mode) (contract.ModeResponse, error) {
	return b.d.Node.API.SetMode(ctx, mode)
}

// Sessions is the router's list merged with the wrapped terminals attached here.
func (b *backend) Sessions(ctx context.Context) ([]contract.SessionSummary, error) {
	list, err := b.d.Node.API.ListSessions(ctx)
	if err != nil {
		return nil, err
	}
	me := b.d.Node.DeviceID()
	for i := range list {
		if list[i].Attached != nil {
			continue
		}
		if a := b.d.Node.Engine.Wrappers().Attachment(list[i].SessionID); a != nil {
			list[i].Attached = &contract.SessionAttached{DeviceID: me, Kind: a.Kind, Wrapped: a.Wrapped, Since: b.d.clockNow().UnixMilli()}
		}
	}
	if list == nil {
		list = []contract.SessionSummary{}
	}
	return list, nil
}

// Hook passes a hook call to A2's handler; SessionStart also links the terminal claude to its
// wrapper (agents.md §4.1). Without a handler hooks fail open.
func (b *backend) Hook(ctx context.Context, event string, input json.RawMessage, tuiPID int64) (contract.HookReply, error) {
	if event == "SessionStart" && tuiPID > 0 {
		var in struct {
			SessionID string `json:"session_id"`
		}
		if json.Unmarshal(input, &in) == nil && in.SessionID != "" {
			b.d.Node.Engine.Wrappers().MatchChild(tuiPID, in.SessionID)
		}
	}
	switch event {
	case "PermissionRequest", "Notification", "Stop", "StopFailure": // a push can follow in seconds (push.md §1, §2)
		b.d.Node.Engine.LookForOwner()
	}
	if b.d.Node.Hooks == nil {
		return contract.HookReply{ExitCode: 0}, nil
	}
	return b.d.Node.Hooks.Handle(ctx, event, input, tuiPID)
}

func (b *backend) Wrappers() control.WrapperRegistry { return b.d.Node.Engine.Wrappers() }

// targets are the spaces a request names (all when nil); an unknown space is not_found.
func (b *backend) targets(id *string) ([]string, error) {
	var all []string
	for _, s := range b.d.spaces() {
		all = append(all, s.SpaceID)
	}
	if id == nil {
		return all, nil
	}
	if !slices.Contains(all, *id) {
		return nil, contract.NewError(contract.CodeNotFound, "no such space on this laptop")
	}
	return []string{*id}, nil
}

// Flush uploads everything pending now and returns the committed seqs (POST /v1/sync/flush). With a folder only its project has to
// go up whole, and the answer says what stays behind.
func (b *backend) Flush(ctx context.Context, r contract.FlushRequest) (contract.FlushResponse, error) {
	ids, err := b.targets(r.Namespace)
	if err != nil {
		return contract.FlushResponse{}, err
	}
	out := contract.FlushResponse{Heads: map[string]int64{}, Applied: map[string]int64{}}
	if r.Folder != nil {
		err = b.flushProject(contract.WithFlushFor(ctx, r.For), *r.Namespace, *r.Folder, r, &out)
		return out, err
	}
	for _, id := range ids {
		if err := b.flush(ctx, id, &out); err != nil {
			return contract.FlushResponse{}, err
		}
	}
	return out, nil
}

// flush sends what is here of a space and notes in out how far that is.
func (b *backend) flush(ctx context.Context, id string, out *contract.FlushResponse) error {
	seq, err := b.d.Node.Syncer.Flush(ctx, id)
	if err == nil {
		out.Heads[id], out.Applied[id] = seq, max(seq, b.d.Node.Syncer.AppliedSeq(id))
	}
	return err
}

// flushProject sends the project of a folder and says in out what of it the router does not have as it is here (config.md §3).
func (b *backend) flushProject(ctx context.Context, ns, folder string, r contract.FlushRequest, out *contract.FlushResponse) error {
	b.mu.Lock()
	before := b.answers
	b.mu.Unlock()
	space, err := b.open(ns)
	if err != nil {
		return err
	}
	defer space.Close()
	root, err := envfile.ProjectRoot(space, folder)
	if err != nil {
		return contract.NewError(contract.CodeBadRequest, "no such folder here")
	}
	// A folder that waits as a whole can stand above the project, and ends in "/".
	var git []string // of a linked worktree and a submodule, whose branches and HEAD are in the repository beside it
	for _, r := range lfsync.ProjectRoots(space.Name(), root) {
		if r != root {
			git = append(git, strings.TrimPrefix(r+"/.git/", "/"))
		}
	}
	in := func(p string) bool {
		return slices.ContainsFunc(git, func(dir string) bool { return strings.HasPrefix(p, dir) }) || root == "" || p == root || strings.HasPrefix(p, root+"/") || strings.HasSuffix(p, "/") && strings.HasPrefix(root+"/", p)
	}
	files, dbs, open, err := b.stays(ctx, ns, root, r.Data, space, in, out)
	if err == nil && open {
		// Somebody who has just stopped the dev server starts the tests at once. Its database still closes then, or ends a change, and a
		// moment later it goes along. So only what is open after that is named.
		if err = b.wait(ctx, contract.RunFollowMs*time.Millisecond); err == nil {
			files, dbs, _, err = b.stays(ctx, ns, root, r.Data, space, in, out)
		}
	}
	if err != nil {
		return err
	}
	kind := func(f contract.FlushFile) int { // the open ones first, the folders of servers last
		switch {
		case strings.HasSuffix(f.Path, "/"):
			return 2
		case f.Unfinished:
			return 1
		}
		return 0
	}
	slices.SortFunc(dbs, func(a, b contract.FlushFile) int {
		return cmp.Or(cmp.Compare(kind(a), kind(b)), cmp.Compare(a.Path, b.Path))
	})
	out.Pending, out.Databases = firstOf(files), firstOf(dbs)
	if s, ok := b.d.Node.Syncer.(contract.SyncerHome); ok {
		out.Stays = slices.DeleteFunc(s.AtHome(ns, root), func(h contract.HomeFiles) bool { return h.Why == contract.HomeServer }) // Databases has them
	}
	if r.For != "" {
		b.values(ctx, ns, root, r.For, out)
	}
	out.Conflicts, out.ConflictsMore = b.conflicts(ns, before, space, in) // the last, since what an answer named is not named again
	return nil
}

// values sends the environment files of the project at root as they are now, for the device on which a command starts next.
func (b *backend) values(ctx context.Context, ns, root, device string, out *contract.FlushResponse) {
	spaces := b.d.spaces()
	i := slices.IndexFunc(spaces, func(s contract.LocalSpace) bool { return s.SpaceID == ns })
	if i < 0 {
		return
	}
	behind, left, gone := b.d.values.ForStart(ctx, spaces[i], root, device)
	out.Values, out.ValuesGone = behind[:min(len(behind), contract.FlushPendingMax)], gone[:min(len(gone), contract.FlushPendingMax)]
	if n := len(left); n > 0 {
		at := slices.IndexFunc(out.Stays, func(h contract.HomeFiles) bool { return h.Why != contract.HomePrivate })
		if at < 0 {
			at = len(out.Stays)
		}
		out.Stays = slices.Insert(out.Stays, at, contract.HomeFiles{Why: contract.HomeValues, Count: int64(n), Files: left[:min(n, contract.FlushPendingMax)]})
	}
}

// wait lets d go by.
func (b *backend) wait(ctx context.Context, d time.Duration) error {
	clock := b.d.opts.Clock
	if clock == nil {
		clock = contract.SystemClock
	}
	t := clock.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C():
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// stays sends the project at root and lists what the router does not have as it is here, with data the big files too. open: one of dbs
// is a database that changed here and that a program has open.
func (b *backend) stays(ctx context.Context, ns, root string, data bool, space *os.Root, in func(string) bool, out *contract.FlushResponse) (files, dbs []contract.FlushFile, open bool, err error) {
	if files, dbs, open, err = b.behind(contract.WithFlushFolder(ctx, root), ns, space, in, out); err != nil {
		return nil, nil, false, err
	}
	out.BigDatabases = nil
	if fresh := b.d.freshData(); data && fresh != nil {
		big, err := fresh.Said(ctx, ns, root)
		if contract.IsCode(err, contract.CodeUnavailable) {
			return nil, nil, false, err // it says why
		} else if err != nil {
			return nil, nil, false, contract.Errorf(contract.CodeUnavailable, "the big files could not be looked at: %v", err)
		}
		// The Syncer lists a big file too until the router has heard of it. A list that another flush has begun anew says nothing.
		unsent, _, whole := contract.StaysHere(b.d.Node.Syncer, ns)
		files = slices.DeleteFunc(files, func(f contract.FlushFile) bool {
			_, still := unsent[f.Path]
			return whole && !still || slices.ContainsFunc(big, func(b contract.FreshFile) bool { return b.Path == f.Path })
		})
		for _, f := range big {
			if f.Left && f.Database {
				db := contract.FlushFile{Path: f.Path, Unfinished: f.Unfinished}
				if st, err := space.Lstat(filepath.FromSlash(f.Path)); err == nil && st.IsDir() {
					db.Path += "/"
				} else if set, has := b.d.data.Has(ns, f.Path); has {
					db.Router = contract.DatabaseOlder
					if set.Path == f.Path && len(out.BigDatabases) < contract.PendingPathsMax { // else it is one file of a pack
						out.BigDatabases = append(out.BigDatabases, f.Path)
					}
				}
				if !slices.ContainsFunc(dbs, func(o contract.FlushFile) bool { return o.Path == db.Path }) {
					dbs = append(dbs, db)
				}
				open = open || !f.Unfinished && !strings.HasSuffix(db.Path, "/")
				continue
			}
			at := f.ChangedAt
			if f.Left {
				at = 0
			}
			files = append(files, contract.FlushFile{Path: f.Path, Data: true, ChangedAt: &at, Input: f.Input})
		}
		out.Data = true
	}
	return files, dbs, open, nil
}

func firstOf(files []contract.FlushFile) *contract.FlushPending {
	if len(files) == 0 {
		return nil
	}
	return &contract.FlushPending{Count: int64(len(files)), Files: files[:min(len(files), contract.FlushPendingMax)]}
}

func (b *backend) open(ns string) (*os.Root, error) {
	spaces := b.d.spaces()
	at := slices.IndexFunc(spaces, func(s contract.LocalSpace) bool { return s.SpaceID == ns })
	if at < 0 {
		return nil, contract.NewError(contract.CodeNotFound, "no such space on this laptop")
	}
	space, err := os.OpenRoot(spaces[at].Path)
	if err != nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "the folder cannot be read: %v", err)
	}
	return space, nil
}

// behind sends what is here and lists the ordinary files of a project that the router does not have as they are on this disk: those
// that only wait for a long way, or for a moment without a write, are the last ones. Settings files with a secret are in out alone. What was saved meanwhile, and what another flush cut short, gets a second look.
// dbs are the databases that a program here has open, and the folders of database servers: they go when that program ends, if at all.
// open: one of them changed here, and is no folder of a server.
func (b *backend) behind(ctx context.Context, ns string, space *os.Root, in func(string) bool, out *contract.FlushResponse) (files, dbs []contract.FlushFile, open bool, err error) {
	b.listing.Lock()
	defer b.listing.Unlock()
	for last := false; ; last = true {
		if err := b.flush(ctx, ns, out); err != nil {
			return nil, nil, false, err
		}
		unsent, inUse, whole := contract.StaysHere(b.d.Node.Syncer, ns)
		var large []contract.FlushFile
		files, dbs, open, out.SecretSettings = nil, nil, false, nil
		for p, f := range inUse {
			if in(p) {
				dbs = append(dbs, contract.FlushFile{Path: p, Router: f.Router, Unfinished: f.Unfinished})
				open = open || f.Moving && !f.Unfinished // else only another device's version waits for it, or no program has it open
			}
		}
		changed, again := map[string]int64{}, false
		repos, whys := map[string]int64{}, map[string]contract.JobResultWhy{} // by the .git
		for p, f := range unsent {
			if !in(p) {
				continue
			}
			if f.Database {
				dbs = append(dbs, contract.FlushFile{Path: p})
				continue
			}
			if f.Secret {
				out.SecretSettings = append(out.SecretSettings, p)
				continue
			}
			st, err := space.Lstat(filepath.FromSlash(strings.TrimSuffix(p, "/")))
			if err == nil {
				changed[p] = st.ModTime().UnixMilli()
			}
			if err == nil && !f.Held && !f.Command && f.Why == "" && (f.Waits || st.Mode().IsRegular() && st.Size() >= contract.DataMinBytes) {
				n := st.Size()
				large = append(large, contract.FlushFile{Path: p, Size: &n})
				continue
			}
			again = again || !f.Held && !f.Command // that one goes when a command here ends, which can be days from now
			n := f.Bytes
			switch git := contract.GitFolder(p); {
			case f.Why.Waits() && git != "":
				repos[git] += n // all of it waits
				whys[git] = f.Why
			case f.Why != "":
				files = append(files, contract.FlushFile{Path: p, Why: f.Why, Bytes: &n, Older: f.Older})
				whys[git] = f.Why
			default:
				files = append(files, contract.FlushFile{Path: p})
			}
		}
		for git, n := range repos {
			files = append(files, contract.FlushFile{Path: git, Why: whys[git], Bytes: &n})
		}
		files = slices.DeleteFunc(files, func(f contract.FlushFile) bool { // that one says it for all that waits behind it
			git := contract.GitFolder(f.Path)
			return f.Why == "" && git != "" && whys[git] != ""
		})
		if whole && (last || !again) {
			newest := func(a, b contract.FlushFile) int { // and first those with a reason
				return cmp.Or(cmp.Compare(min(len(b.Why), 1), min(len(a.Why), 1)), cmp.Compare(changed[b.Path], changed[a.Path]), cmp.Compare(a.Path, b.Path))
			}
			slices.SortFunc(files, newest)
			slices.SortFunc(large, newest)
			slices.Sort(out.SecretSettings)
			out.SecretSettings = out.SecretSettings[:min(len(out.SecretSettings), contract.PendingPathsMax)]
			return append(files, large...), dbs, open, nil
		}
		if last {
			return nil, nil, false, contract.NewError(contract.CodeUnavailable, "the folder changed while it was looked through").WithDetails(map[string]any{"reason": "changed"})
		}
	}
}

// conflicts are the files of a project whose version from here has lost its name to another machine's, and how many more there are. An
// answer tells each one once, so that the next start goes on. before: the answers there were when this flush began, since two that wait
// together both have to hear it.
func (b *backend) conflicts(ns string, before int, space *os.Root, in func(string) bool) (out []contract.FlushConflict, more int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.answers++
	s, ok := b.d.Node.Syncer.(contract.SyncerConflicts)
	if !ok {
		return nil, 0
	}
	for _, c := range s.Conflicts(ns) {
		n, told := b.told[ns+"/"+c.Copy]
		if told && n <= before || !in(c.Path) {
			continue
		}
		if _, err := space.Lstat(filepath.FromSlash(c.Copy)); err != nil {
			continue // put right already
		}
		if !told {
			if b.told == nil {
				b.told = map[string]int{}
			}
			b.told[ns+"/"+c.Copy] = b.answers
		}
		out = append(out, c)
	}
	slices.SortStableFunc(out, func(a, b contract.FlushConflict) int { // a start ends only for one that is not kept, so none of these is only counted
		switch {
		case a.Kept == b.Kept:
			return 0
		case b.Kept:
			return -1
		}
		return 1
	})
	n := min(len(out), contract.FlushPendingMax)
	return out[:n], int64(len(out) - n)
}

// project is the space path of the project of a folder; the folder itself when it is not here.
func (b *backend) project(ns, folder string) (string, error) {
	space, err := b.open(ns)
	if contract.IsCode(err, contract.CodeNotFound) {
		return "", err
	}
	if err == nil {
		if root, err := envfile.ProjectRoot(space, folder); err == nil {
			folder = root
		}
		space.Close()
	}
	return folder, nil
}

// Results says of what a command brings home whether it can be a result, or whether it is here (POST /v1/sync/results).
func (b *backend) Results(ctx context.Context, r contract.SyncResultsRequest) (out contract.SyncResultsResponse, err error) {
	project, err := b.project(r.Namespace, r.Folder)
	if err != nil {
		return out, err
	}
	s, ok := b.d.Node.Syncer.(contract.SyncerResults)
	if !ok {
		return out, contract.NewError(contract.CodeNotSupported, "this file sync knows no results")
	}
	var paths []string
	for _, p := range r.Paths {
		paths = append(paths, strings.TrimSuffix(p, "/"))
	}
	if !r.Check {
		m := s.ResultsIn(r.Namespace, paths, false)
		if out.Here = &m.Here; m.Count > 0 {
			out.Missing = &m
		}
		return out, nil
	}
	for _, p := range r.Paths {
		name, dir := strings.CutSuffix(p, "/")
		why, err := s.CheckResult(ctx, r.Namespace, project, name, dir)
		if err != nil {
			return out, err
		}
		if why != "" {
			out.Refused = &contract.RefusedResult{Path: name, Why: why}
			return out, nil
		}
	}
	s.ResultsIn(r.Namespace, paths, true)
	return out, nil
}

// Applied is what has arrived here of the project of a folder (GET /v1/sync/applied).
func (b *backend) Applied(_ context.Context, ns, folder string) (contract.AppliedResponse, error) {
	folder, err := b.project(ns, folder)
	if err != nil {
		return contract.AppliedResponse{}, err
	}
	at := contract.AppliedResponse{}
	if in, ok := b.d.Node.Syncer.(contract.SyncerIn); ok {
		at.Seq, at.Holds = in.AppliedIn(ns, folder)
	} else {
		at.Seq = b.d.Node.Syncer.AppliedSeq(ns)
	}
	if s, ok := b.d.Node.Syncer.(contract.SyncerRefused); ok {
		if p, rule := s.RefusedIn(ns, folder); p != "" {
			at.Refused = &contract.RefusedFile{Path: p, Rule: rule}
		}
	}
	if s, ok := b.d.Node.Syncer.(contract.SyncerInUse); ok && at.Refused == nil {
		if dbs := s.InUseIn(ns, folder); len(dbs) > 0 {
			at.Refused = &contract.RefusedFile{Path: dbs[0], Rule: "in_use", Database: true}
		}
	}
	if s, ok := b.d.Node.Syncer.(contract.SyncerNotHere); ok {
		if list := s.NotHereIn(ns, folder); len(list) > 0 {
			at.NotHere = &contract.NotHereFiles{Count: int64(len(list)), Files: list[:min(len(list), contract.FlushPendingMax)]}
		}
	}
	return at, nil
}

// freshData is what says which big files the router does not know yet; nil where every file is an ordinary one, and on a PC,
// where they are looked at only for the commands that it takes (data.md §5.2).
func (d *Daemon) freshData() contract.FreshData {
	if onPC {
		return nil
	}
	fresh, _ := d.data.(contract.FreshData)
	return fresh
}

func (b *backend) Pause(_ context.Context, id *string, until time.Time) error {
	ids, err := b.targets(id)
	for _, s := range ids {
		b.d.Node.Pause(s, string(contract.SyncPauseUser), until)
	}
	b.d.watch.notify()
	return err
}

func (b *backend) Resume(_ context.Context, id *string) error {
	ids, err := b.targets(id)
	for _, s := range ids {
		b.d.Node.Resume(s)
	}
	b.d.watch.notify()
	return err
}

func (b *backend) Rescan(ctx context.Context, id *string) error {
	ids, err := b.targets(id)
	if err != nil {
		return err
	}
	for _, s := range ids {
		if err := b.d.Node.Syncer.Rescan(ctx, s); err != nil {
			return err
		}
	}
	return nil
}

func (b *backend) ReadChanges(ctx context.Context, id *string) error {
	ids, err := b.targets(id)
	if err != nil {
		return err
	}
	r, ok := b.d.Node.Syncer.(contract.ChangeReader)
	if !ok {
		return contract.NewError(contract.CodeNotSupported, "this computer checks no signed changes")
	}
	for _, s := range ids {
		if err := r.ReadChanges(ctx, s); err != nil {
			return err
		}
	}
	return nil
}

func (b *backend) Seen(context.Context) error {
	if s, ok := b.d.Node.Syncer.(contract.Seer); ok {
		s.Seen()
	}
	return nil
}

func (b *backend) RejectGuard(ctx context.Context, confirmationID string) (contract.GuardConfirmation, error) {
	return b.d.Node.API.RejectGuard(ctx, confirmationID)
}

func (b *backend) Ports(ctx context.Context) (contract.PortsStatus, error) {
	st, err := b.d.Node.API.Ports(ctx)
	return st, olderRouter(err)
}

func (b *backend) OpenPort(ctx context.Context, port int) (contract.Forward, error) {
	if contract.HostOS() == contract.OSWindows { // D-529
		return contract.Forward{}, contract.NewError(contract.CodeNotSupported, "a Windows PC cannot open a port of a server: use a Mac or Linux computer")
	}
	fw, err := b.d.ports.Open(ctx, port)
	return fw, olderRouter(err)
}

// olderRouter names what a 404 of these routes means: a router from before them (files-api.md §13.1).
func olderRouter(err error) error {
	if contract.IsCode(err, contract.CodeNotFound) {
		return contract.NewError(contract.CodeNotSupported, "Your hub needs an update before it can open ports.")
	}
	return err
}

func (b *backend) ClosePort(ctx context.Context, port int) error {
	return b.d.ports.Close(ctx, port)
}

func (b *backend) Doctor(ctx context.Context) ([]contract.DoctorCheck, error) {
	return b.d.doctor(ctx), nil
}

func (b *backend) Whose(ctx context.Context, id string) (control.Whose, error) {
	return b.d.servers.whose(ctx, id)
}

func (b *backend) SayMine(ctx context.Context, id string, saw control.Whose) error {
	return b.d.servers.confirm(ctx, id, saw)
}

func (b *backend) Back(ctx context.Context) control.Back { return b.d.back.answer(ctx) }

func (b *backend) BackLook(ctx context.Context) (items []control.LookItem) {
	for _, w := range b.d.ready.lookAt(ctx) {
		items = append(items, w.LookItem)
	}
	return items
}

func (b *backend) BackLookYes(ctx context.Context, id string) error { return b.d.ready.yes(ctx, id) }

func (b *backend) BackLookNot(ctx context.Context, id string) error { return b.d.ready.refuse(ctx, id) }

func (b *backend) Shutdown() { b.d.Shutdown() }

// testHooks simulate sleep, wake and network loss on a running daemon (LUNAFOLD_TEST_HOOKS=1).
type testHooks struct{ d *Daemon }

func (t testHooks) Power(kind contract.PowerEventKind) error {
	switch kind {
	case contract.PowerWillSleep, contract.PowerWillShutdown, contract.PowerDidWake, contract.PowerDarkWake, contract.PowerDisplayOff:
	default:
		return contract.NewError(contract.CodeBadRequest, "event must be will_sleep, will_shutdown, did_wake, dark_wake or display_off")
	}
	<-t.d.Hub.Dispatch(kind, t.d.sleepBudget())
	return nil
}

func (t testHooks) Network(online bool) error {
	if t.d.netSwitch != nil {
		t.d.netSwitch.offline.Store(!online) // first, so the socket's reconnect dials through
	}
	t.d.Node.WS.SetOnline(online)
	return nil
}

// broadcaster fans status changes out to the SSE streams.
type broadcaster struct {
	mu   sync.Mutex
	next int
	fns  map[int]func()
}

func newBroadcaster() *broadcaster { return &broadcaster{fns: map[int]func(){}} }

func (b *broadcaster) add(fn func()) (cancel func()) {
	b.mu.Lock()
	id := b.next
	b.next++
	b.fns[id] = fn
	b.mu.Unlock()
	return func() {
		b.mu.Lock()
		delete(b.fns, id)
		b.mu.Unlock()
	}
}

func (b *broadcaster) notify() {
	b.mu.Lock()
	fns := make([]func(), 0, len(b.fns))
	for _, fn := range b.fns {
		fns = append(fns, fn)
	}
	b.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
}
