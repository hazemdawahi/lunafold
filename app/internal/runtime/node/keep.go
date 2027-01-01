package node

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/keephere"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/wsclient"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// KeepConfig is what a device needs to keep folders on one computer (contracts/keep-here.md).
type KeepConfig struct {
	// Store is the one list of this process, which the spaces and the path profile have too.
	Store *keephere.Store
	// Quiet returns once nothing that was sent of environment files before the call is on its way; nil: at once.
	Quiet func(ctx context.Context) error
	// Changed is told when the list, or why a click waits, is another one; nil: nobody.
	Changed func()
	// Wait and Again replace keepHereWaitMs and keepHereAgainMs in tests.
	Wait, Again time.Duration
}

// keepHub are the questions about a folder that is kept on one computer. Only the first two name it.
type keepHub interface {
	CloseFolder(ctx context.Context, spaceID, id string, req contract.KeepRequest) (contract.KeepResponse, error)
	OpenFolder(ctx context.Context, spaceID, id string) (contract.KeepResponse, error)
	Projects(ctx context.Context) ([]contract.Project, error)
	Values(ctx context.Context) (contract.ValuesView, error)
	Data(ctx context.Context, spaceID string) (contract.DataView, error)
}

// Keeper does the click, the way back and the router's list, for the daemon and the runner alike. Each step is written down
// before the next one, so that a crash goes on from there.
type Keeper struct {
	KeepConfig
	n   *Node
	hub keepHub

	woken chan struct{}

	mu sync.Mutex
	// steps has an entry's id while somebody closes its folder or has the router open it.
	steps map[string]*step
	// opened are the entries whose folder a click in this process opened: only then is what is gone here their owner's delete.
	opened map[string]bool
	// over is closed, and made anew, each time a folder syncs again.
	over chan struct{}
	// rev is the highest one that this process has seen, rows the folders of the list that had it; heard: there was one. before is rev
	// when the last hello left.
	rev    int64
	before int64
	heard  bool
	rows   map[string]contract.KeptFolder
	clicks map[string]*click
	whys   map[string]KeepWhy
	// listed are the router's projects as they came last.
	listed []contract.Project
}

// KeepWhy is why a click is not at its end.
type KeepWhy struct {
	Reason contract.KeepReason
	Device string // the name of the device of the reason
}

// click is a person who waits for the end of a click.
type click struct {
	fresh bool // the click began here: a no takes it back
	taken bool // it is being taken back, which the person waits for
	done  chan contract.KeepAnswer
	err   error
}

// soon is the pause before a click that only waits for something on its way here looks again.
const soon = contract.KeepHereLookMs * time.Millisecond

func newKeeper(n *Node, cfg KeepConfig) *Keeper {
	if cfg.Wait <= 0 {
		cfg.Wait = contract.KeepHereWaitMs * time.Millisecond
	}
	if cfg.Again <= 0 {
		cfg.Again = contract.KeepHereAgainMs * time.Millisecond
	}
	return &Keeper{KeepConfig: cfg, n: n, hub: n.API, woken: make(chan struct{}, 1), steps: map[string]*step{},
		opened: map[string]bool{}, over: make(chan struct{}), rows: map[string]contract.KeptFolder{}, clicks: map[string]*click{}, whys: map[string]KeepWhy{}}
}

// Count is device.status.keptHere: how many folders this computer keeps that the router has no row of.
func (k *Keeper) Count() *int {
	n := 0
	for _, f := range k.Store.List() {
		if f.By == nil && f.State == contract.KeepKept && f.HubPath == "" {
			n++
		}
	}
	return &n
}

// Why is why the click of an entry is not at its end, as far as the router or this computer said it.
func (k *Keeper) Why(id string) KeepWhy {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.whys[id]
}

// Projects is GET /v1/projects, which Listed remembers.
func (k *Keeper) Projects(ctx context.Context) ([]contract.Project, error) {
	list, err := k.hub.Projects(ctx)
	if err != nil {
		return nil, err
	}
	k.mu.Lock()
	k.listed = list
	k.mu.Unlock()
	return list, nil
}

// Listed are the router's projects as Projects last got them. It asks nobody.
func (k *Keeper) Listed() []contract.Project {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.listed
}

// machines are the owner's devices that have connected once, as they were last heard. One that is still being added has no files
// yet, and is asked about again.
func (k *Keeper) machines() (list []contract.Device) {
	k.n.mu.Lock()
	defer k.n.mu.Unlock()
	adding := false
	for _, d := range k.n.names {
		switch {
		case d.RevokedAt != nil:
		case d.LastSeenAt == nil:
			adding = true
		default:
			list = append(list, d)
		}
	}
	if adding && k.n.clockNow().Sub(k.n.namesAt) > devicesRefresh {
		go k.n.refreshDevices(context.Background())
	}
	return list
}

// Servers are the names of the owner's servers.
func (k *Keeper) Servers() (names []string) {
	for _, d := range k.machines() {
		if d.Kind == contract.DeviceMachine {
			names = append(names, d.Name)
		}
	}
	slices.Sort(names)
	return names
}

// Stays is the sentence for a job whose folder is kept on one computer, "" for one that syncs.
func Stays(s contract.LocalSpace, rel string) string {
	if !s.Outside(rel) {
		return ""
	}
	if st, ok := s.Kept.(*keephere.Store); ok {
		if f, ok := st.At(s.SpaceID, s.Path, rel); ok && f.By != nil {
			return statustext.StaysOn(cmp.Or(f.By.Name, "another computer"))
		}
	}
	return statustext.StaysHere
}

func (k *Keeper) wake() {
	select {
	case k.woken <- struct{}{}:
	default:
	}
}

func (k *Keeper) changed() {
	if k.Changed != nil {
		k.Changed()
	}
	k.n.Engine.RefreshStatus()
}

func (k *Keeper) space(spaceID string) (contract.LocalSpace, bool) {
	list := k.n.cfg.Spaces()
	i := slices.IndexFunc(list, func(s contract.LocalSpace) bool { return s.SpaceID == spaceID })
	if i < 0 {
		return contract.LocalSpace{}, false
	}
	return list[i], true
}

// root is the folder of a space on this disk.
func (k *Keeper) root(spaceID string) (string, bool) {
	s, ok := k.space(spaceID)
	return s.Path, ok
}

// entry is the one of id. Copies of a folder that another computer keeps have one id: a path tells them apart.
func (k *Keeper) entry(id string, at ...string) (keephere.Folder, bool) {
	list := k.Store.List()
	i := slices.IndexFunc(list, func(f keephere.Folder) bool { return f.ID == id && (len(at) == 0 || f.Path == at[0]) })
	if i < 0 {
		return keephere.Folder{}, false
	}
	return list[i], true
}

// OldPlaces are the places of an entry other than its folder now: the one that the router has closed, those that the folder had
// on this disk, and the worktrees beside it.
func OldPlaces(f keephere.Folder) (places []string) {
	seen := map[string]bool{"": true, contract.WideKey(f.Path): true}
	for _, p := range append([]string{f.HubPath}, f.Was...) {
		if key := contract.WideKey(p); !seen[key] {
			seen[key], places = true, append(places, p)
		}
	}
	return places
}

// Stands reports whether a folder of its own is at a path of a linked folder: a worktree is a part of its repository.
func Stands(root, at string) bool {
	st, err := os.Lstat(filepath.Join(root, filepath.FromSlash(at)))
	if err != nil || !st.IsDir() {
		return false
	}
	whole, ok := keephere.WholeOf(root, at)
	return !ok || whole == at
}

// ---------------------------------------------------------------------------------------------
// The click
// ---------------------------------------------------------------------------------------------

// Whole is what a click on a path of a linked folder is about (keep-here.md §1): the folder itself, or the repository of a
// worktree. A part of a repository is refused: what its files say is in the store of the whole one too.
func Whole(s contract.LocalSpace, at string) (string, error) {
	whole, ok := keephere.WholeOf(s.Path, at)
	if ok {
		return whole, nil
	}
	if whole == "" {
		whole = filepath.ToSlash(s.Path)
	}
	return "", contract.NewError(contract.CodeInvalidRequest, statustext.PartOf(path.Base(at), path.Base(whole))).WithDetails(map[string]any{"field": "path"})
}

// Keep is the click (keep-here.md §4). It answers at its end, or with stopping after keepHereWaitMs: the rest follows by
// itself. The same click again goes on with the one that is there.
func (k *Keeper) Keep(ctx context.Context, spaceID, at string) (contract.KeepAnswer, error) {
	s, ok := k.space(spaceID)
	if !ok || !lfsync.ValidPath(at) {
		return contract.KeepAnswer{}, NoProject(s, at)
	}
	at, err := Whole(s, at)
	if err != nil {
		return contract.KeepAnswer{}, err
	}
	wait, cancel := context.WithTimeout(ctx, k.Wait)
	defer cancel()
	f, has := k.own(spaceID, at)
	if !has {
		if st, err := os.Lstat(filepath.Join(s.Path, filepath.FromSlash(at))); err != nil || !st.IsDir() {
			if stays := Stays(s, at); stays != "" { // on another computer, or under another name
				return contract.KeepAnswer{}, contract.NewError(contract.CodeNotFound, stays)
			}
			return contract.KeepAnswer{}, NoProject(s, at)
		}
		if old, _, ok := k.find(spaceID, at); ok && old.By == nil { // a new folder at an old place stays here already
			return contract.KeepAnswer{State: contract.KeepKept, HubCopy: old.HubPath == at, Others: k.others()}, nil
		}
		if k.review(spaceID, at) { // before anything changes: only this computer knows of it
			return contract.KeepAnswer{State: contract.KeepRefused, Reason: contract.KeepReasonReview}, nil
		}
	}
	c := &click{fresh: !has, done: make(chan contract.KeepAnswer, 1)}
	k.mu.Lock()
	if f, has = k.own(spaceID, at); !has { // nobody else writes one of the owner's while mu is held
		f, err = k.Store.Keep(s.Path, keephere.Folder{SpaceID: spaceID, Path: at, HubPath: at, Since: k.n.clockNow().UnixMilli(), State: contract.KeepStopping})
		if f.ID == "" {
			k.mu.Unlock()
			return contract.KeepAnswer{}, err
		} // else only the mark is missing: the list holds alone, and the file sync writes the mark again
	}
	if f.State == contract.KeepKept {
		k.mu.Unlock()
		return k.answer(f), nil
	}
	if k.clicks[f.ID] == nil {
		k.clicks[f.ID] = c
	} else {
		c = k.clicks[f.ID] // two at once wait for one end
	}
	k.mu.Unlock()
	k.changed()
	k.wake()

	select {
	case a := <-c.done:
		c.done <- a
		return a, c.err
	case <-wait.Done():
	}
	k.mu.Lock()
	taken := c.taken
	if !taken && k.clicks[f.ID] == c {
		delete(k.clicks, f.ID)
	}
	why := k.whys[f.ID]
	k.mu.Unlock()
	if taken { // the no came in the last moment, and it ends as one
		select {
		case a := <-c.done:
			c.done <- a
			return a, c.err
		case <-ctx.Done():
		case <-time.After(k.Wait):
		}
	}
	return contract.KeepAnswer{State: contract.KeepStopping, Reason: why.Reason, DeviceName: why.Device}, nil
}

// NoProject is the answer to a click on a folder that is not on this disk.
func NoProject(s contract.LocalSpace, at string) error {
	in := "your workspace"
	if s.Path != "" {
		in = filepath.Base(s.Path)
	}
	return contract.NewError(contract.CodeNotFound, statustext.NoProject(at, in))
}

// own is the entry of the owner's own click on exactly this folder.
func (k *Keeper) own(spaceID, at string) (keephere.Folder, bool) {
	for _, f := range k.Store.List() {
		if f.By == nil && f.SpaceID == spaceID && contract.WideKey(f.Path) == contract.WideKey(at) {
			if g, ok := k.at(spaceID, at); ok && (g.ID == f.ID || g.By != nil) {
				return f, true
			}
		}
	}
	return keephere.Folder{}, false
}

func (k *Keeper) at(spaceID, rel string) (keephere.Folder, bool) {
	root, ok := k.root(spaceID)
	if !ok {
		return keephere.Folder{}, false
	}
	return k.Store.At(spaceID, root, rel)
}

// review reports whether a change at or below a path waits for the owner here. The reports of the file sync name none of a folder
// that is stopping, so it is asked itself.
func (k *Keeper) review(spaceID, at string) bool {
	s, ok := k.n.Syncer.(interface{ ReviewIn(ns, path string) bool })
	return ok && s.ReviewIn(spaceID, at)
}

// answer is the word on a folder that is kept.
func (k *Keeper) answer(f keephere.Folder) contract.KeepAnswer {
	return contract.KeepAnswer{State: contract.KeepKept, HubCopy: f.HubPath != "", Others: k.others()}
}

// others reports whether the owner has another device than this one. The hub says nothing when one comes, so while none is
// known it is asked, for at most hookFastPathMs.
func (k *Keeper) others() bool {
	me := k.n.DeviceID()
	known := func() bool {
		return slices.ContainsFunc(k.machines(), func(d contract.Device) bool { return d.DeviceID != me })
	}
	if known() {
		return true
	}
	select {
	case <-k.n.askDevices():
	case <-time.After(contract.HookFastPathMs * time.Millisecond):
	}
	return known()
}

// ends gives the person who waits for an entry its end.
func (k *Keeper) ends(id string, a contract.KeepAnswer, err error) {
	k.mu.Lock()
	c := k.clicks[id]
	delete(k.clicks, id)
	delete(k.whys, id)
	k.mu.Unlock()
	if c != nil {
		c.err = err
		c.done <- a
	}
	k.changed()
}

// run goes on with every click that is not at its end, and with what the router's list ended, until ctx ends: at the start, at
// each welcome, and every keepHereAgainMs.
func (k *Keeper) run(ctx context.Context) {
	for {
		wait := k.pass(ctx)
		t := k.n.cfg.Clock.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-k.woken:
			t.Stop()
		case <-t.C():
		}
	}
}

func (k *Keeper) pass(ctx context.Context) (next time.Duration) {
	next = k.Again
	k.mu.Lock()
	heard, list := k.heard, k.list()
	k.mu.Unlock()
	if heard { // what could not be written with the welcome, on a full disk
		k.take(ctx, list)
	}
	k.n.mu.Lock()
	unnamed := k.n.names == nil
	k.n.mu.Unlock()
	if heard && unnamed {
		k.n.Devices(ctx) // for the names of the servers, and for whether there is another machine at all
	}
	all := k.Store.List() // the copies of a folder first: they go by its entry
	slices.SortStableFunc(all, func(a, b keephere.Folder) int { return min(len(a.HubPath), 1) - min(len(b.HubPath), 1) })
	for _, f := range all {
		if ctx.Err() != nil {
			return next
		}
		switch {
		case k.Goes(f):
			k.lift(ctx, f)
		case f.By == nil && f.State == contract.KeepStopping:
			if again := k.stop(ctx, f.ID); again > 0 {
				next = min(next, again)
			}
		}
	}
	return next
}

// step is the turn of whoever closes the folder of an entry, or has the router open it.
type step struct {
	over chan struct{}
	cut  context.CancelFunc // ends a turn that only waits for what is on its way
}

// turn waits for the turn. Whoever has no cut of his own ends one that can be cut: "Sync again" does not wait for a long download too.
func (k *Keeper) turn(ctx context.Context, id string, cut context.CancelFunc) (*step, error) {
	for {
		k.mu.Lock()
		busy := k.steps[id]
		if busy == nil {
			s := &step{over: make(chan struct{}), cut: cut}
			k.steps[id] = s
			k.mu.Unlock()
			return s, nil
		}
		if cut == nil && busy.cut != nil {
			busy.cut()
		}
		k.mu.Unlock()
		select {
		case <-busy.over:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (k *Keeper) done(id string, s *step) {
	k.mu.Lock()
	delete(k.steps, id)
	k.mu.Unlock()
	close(s.over)
}

// stop brings a click one round further. again is when to look at it once more, 0: with the next round of all.
func (k *Keeper) stop(ctx context.Context, id string) (again time.Duration) {
	ctx, cancel := context.WithTimeout(ctx, max(k.Again, k.Wait))
	defer cancel()
	turn, err := k.turn(ctx, id, cancel)
	if err != nil {
		return 0
	}
	defer k.done(id, turn)
	k.mu.Lock() // the click writes the entry and then the mark: only with both does it go on
	f, ok := k.entry(id)
	k.mu.Unlock()
	if !ok || f.By != nil || f.State != contract.KeepStopping {
		return 0 // the way back, or the router's list, was faster
	}
	doubt := func(what string, err error) time.Duration {
		k.n.log.Debug("a project is not yet on this computer only", "step", what, "err", err)
		return 0
	}
	if err := k.n.Syncer.Keep(ctx, f.SpaceID, f.Path, contract.KeepStopping); err != nil {
		return doubt("stop", err)
	}
	if k.Quiet != nil {
		if err := k.Quiet(ctx); err != nil {
			return doubt("values", err)
		}
	}
	big := k.n.cfg.Data
	if big != nil {
		if err := big.Keep(ctx, f.SpaceID); err != nil {
			return doubt("big files", err)
		}
	}
	for range 5 { // each no for what is newer there is followed by a pull
		seq, err := k.n.Syncer.Settle(ctx, f.SpaceID)
		if err != nil {
			return doubt("settle", err)
		}
		known, coming, err := k.asks(ctx, f)
		switch {
		case err != nil:
			return doubt("ask", err)
		case !known:
			return k.kept(ctx, f.ID, func(f *keephere.Folder) { f.HubPath, f.Since = "", 0 })
		case coming:
			k.because(f.ID, KeepWhy{})
			return soon
		}
		if k.review(f.SpaceID, f.Path) {
			return k.refused(ctx, f, KeepWhy{Reason: contract.KeepReasonReview})
		}
		k.mu.Lock()
		turn.cut = nil // from here on "Sync again" waits for the router's answer
		k.mu.Unlock()
		if ctx.Err() != nil {
			return 0
		}
		res, err := k.hub.CloseFolder(ctx, f.SpaceID, f.ID, contract.KeepRequest{Path: f.HubPath, SeenSeq: seq})
		switch {
		case err == nil:
			k.mu.Lock()
			// The list that is newer than the answer has the last word: somebody opened the folder again meanwhile.
			_, row := k.rows[f.ID]
			open := k.heard && res.Rev < k.rev && !row
			if res.Rev >= k.rev {
				k.rev = res.Rev
				k.rows[f.ID] = contract.KeptFolder{ID: f.ID, SpaceID: f.SpaceID, Path: f.HubPath}
			}
			k.mu.Unlock()
			return k.kept(ctx, f.ID, func(f *keephere.Folder) {
				if open {
					f.HubPath = ""
				}
			})
		case contract.IsCode(err, contract.CodeConflict):
			k.mu.Lock()
			turn.cut = cancel
			k.mu.Unlock()
			continue
		case contract.IsCode(err, contract.CodeInvalidState):
			var no *contract.Error
			errors.As(err, &no)
			state, _ := no.Details["state"].(string)
			name, _ := no.Details["deviceName"].(string)
			return k.refused(ctx, f, KeepWhy{Reason: contract.KeepReason(state), Device: name})
		}
		return doubt("close", err)
	}
	return soon
}

// kept is the last step: from here on the rule holds both ways.
func (k *Keeper) kept(ctx context.Context, id string, fn func(f *keephere.Folder)) time.Duration {
	k.mu.Lock()
	f, err := k.Store.Change(id, "", func(f *keephere.Folder) { f.State = contract.KeepKept; fn(f) })
	k.mu.Unlock()
	if err != nil { // a full disk: the next round ends the same
		k.n.log.Warn("a project that stays on this computer was not written down", "code", string(contract.CodeOf(err)))
		return 0
	}
	if root, ok := k.root(f.SpaceID); ok { // a mark that a crash lost; the list holds without it
		_ = k.Store.Mark(f.ID, root, f.Path)
	}
	k.hold(ctx, f)
	k.ends(id, k.answer(f), nil)
	return 0
}

// hold has the file sync and the big files take the rule of an entry. One that does not run takes it from the list when it
// starts.
func (k *Keeper) hold(ctx context.Context, f keephere.Folder) {
	if err := k.n.Syncer.Keep(ctx, f.SpaceID, f.Path, f.State); err != nil {
		k.n.log.Debug("the file sync did not take the rule of a folder yet", "err", err)
	}
	if big := k.n.cfg.Data; big != nil {
		if err := big.Keep(ctx, f.SpaceID); err != nil {
			k.n.log.Debug("the big files did not take the rule of a folder yet", "err", err)
		}
	}
}

func (k *Keeper) because(id string, w KeepWhy) {
	k.mu.Lock()
	same := k.whys[id] == w
	if w == (KeepWhy{}) {
		delete(k.whys, id)
	} else {
		k.whys[id] = w
	}
	k.mu.Unlock()
	if !same {
		k.changed()
	}
}

// refused is a no: while the person waits, the click is taken back as if it had not been, else it is tried again.
func (k *Keeper) refused(ctx context.Context, f keephere.Folder, w KeepWhy) time.Duration {
	k.mu.Lock()
	c := k.clicks[f.ID]
	back := c != nil && c.fresh
	if back {
		c.taken = true
	}
	k.mu.Unlock()
	if back {
		if err := k.takeAway(ctx, f, true); err == nil {
			k.ends(f.ID, contract.KeepAnswer{State: contract.KeepRefused, Reason: w.Reason, DeviceName: w.Device}, nil)
			return 0
		}
	}
	k.because(f.ID, w)
	if c != nil {
		k.mu.Lock()
		delete(k.clicks, f.ID)
		k.mu.Unlock()
		c.done <- contract.KeepAnswer{State: contract.KeepStopping, Reason: w.Reason, DeviceName: w.Device}
	}
	return 0
}

// asks finds out whether the router has anything of a folder, and whether something of it is on its way here. No question
// names it.
func (k *Keeper) asks(ctx context.Context, f keephere.Folder) (known, coming bool, err error) {
	in := func(p string) bool { return within(p, f.HubPath) || within(p, f.Path) }
	known = k.n.Syncer.AtRouter(f.SpaceID, f.HubPath) || k.n.Syncer.AtRouter(f.SpaceID, f.Path)
	coming = k.n.Syncer.Coming(f.SpaceID, f.HubPath) || k.n.Syncer.Coming(f.SpaceID, f.Path)
	for _, a := range k.n.states() {
		for _, p := range slices.Compact([]string{f.HubPath, f.Path}) {
			has, comes, err := a.InFolder(ctx, f.SpaceID, p)
			if err != nil {
				return false, false, err
			}
			known, coming = known || has, coming || comes
		}
	}
	if big := k.n.cfg.Data; big != nil {
		coming = coming || len(big.Coming(f.SpaceID, f.HubPath)) > 0
	}
	if known {
		return known, coming, nil
	}
	projects, err := k.Projects(ctx)
	if err != nil {
		return false, false, err
	}
	known = slices.ContainsFunc(projects, func(p contract.Project) bool { return p.SpaceID == f.SpaceID && p.Root != "" && in(p.Root) })
	if values, err := k.hub.Values(ctx); err != nil {
		return false, false, err
	} else if slices.ContainsFunc(values.Files, func(v contract.ValuesFile) bool {
		return v.SpaceID == f.SpaceID && (len(v.Names) > 0 || v.Left != "") && in(path.Join(v.Root, v.Name))
	}) {
		known = true
	}
	data, err := k.hub.Data(ctx, f.SpaceID)
	if err != nil {
		return false, false, err
	}
	known = known || slices.ContainsFunc(data.Lines, func(l contract.DataLine) bool { return in(l.Path) })
	return known, coming, nil
}

// within reports whether p is at or below folder.
func within(p, folder string) bool {
	return folder != "" && (p == folder || strings.HasPrefix(p, folder+"/"))
}

// ---------------------------------------------------------------------------------------------
// The way back
// ---------------------------------------------------------------------------------------------

// errNoAnswer is what a person reads when the router did not open a folder: nothing changed.
func errNoAnswer() error { return contract.NewError(contract.CodeUnavailable, statustext.HubSilent) }

// SyncAgain is keep-here.md §7, after the person's yes. From the router's yes on the rest follows by itself, however long it takes: the
// answer comes at the end, or after keepHereWaitMs.
func (k *Keeper) SyncAgain(ctx context.Context, spaceID, at string) error {
	ctx, cancel := context.WithTimeout(ctx, k.Wait)
	defer cancel()
	f, err := k.open(ctx, spaceID, at)
	if err != nil {
		return err
	}
	k.ends(f.ID, contract.KeepAnswer{}, contract.NewError(contract.CodeInvalidState, "the project syncs again"))
	k.wake()
	for {
		k.mu.Lock()
		over := k.over
		k.mu.Unlock()
		if _, there := k.entry(f.ID, f.Path); !there {
			return nil
		}
		select {
		case <-over:
		case <-ctx.Done():
			return nil
		}
	}
}

// Private is the folder that "Sync again" at a path is about, by its path in the linked folder, and the other computer that keeps
// it; "" for this one. A question changes nothing, so a folder that is only held back until the marks were read is none: find would
// write it down as one that stays here.
func (k *Keeper) Private(spaceID, at string) (folder, by string, err error) {
	if in, ok := k.at(spaceID, at); ok && in.ID == "" {
		return "", "", contract.NewError(contract.CodeUnavailable, "Lunafold still looks which projects stay on one computer. Try again in a moment.")
	}
	f, old, ok := k.find(spaceID, at)
	if !ok || k.Goes(f) {
		return "", "", contract.NewError(contract.CodeNotFound, "This project is not kept on one computer.")
	}
	if f.By != nil {
		by = f.By.DeviceID
	}
	return cmp.Or(old, f.Path), by, nil
}

// open has the router open the folder at a path and writes down that it goes back: from then on the worker brings it to its end,
// also after a restart. It returns the entry that ends.
func (k *Keeper) open(ctx context.Context, spaceID, at string) (keephere.Folder, error) {
	f, _, ok := k.find(spaceID, at)
	if !ok {
		return f, contract.NewError(contract.CodeNotFound, "This project is not kept on one computer.")
	}
	turn, err := k.turn(ctx, f.ID, nil)
	if err != nil {
		return f, errNoAnswer()
	}
	defer k.done(f.ID, turn)
	f, old, ok := k.find(spaceID, at)
	if !ok || k.Goes(f) { // a click was taken back meanwhile, or it goes back already
		return f, nil
	}
	hub := f.HubPath
	if old != "" && old != hub {
		hub = "" // the router has the folder closed under another name, and that stays
	}
	if hub != "" {
		res, err := k.hub.OpenFolder(ctx, f.SpaceID, f.ID)
		if err != nil {
			k.n.log.Debug("the hub did not open a folder", "err", err)
			return f, errNoAnswer()
		}
		k.mu.Lock()
		k.rev = max(k.rev, res.Rev)
		delete(k.rows, f.ID)
		k.mu.Unlock()
	}
	if f.By != nil { // it goes since the router no longer has it in its list
		if _, err := k.Store.Change(f.ID, f.Path, func(f *keephere.Folder) { f.Clicked = true }); err != nil && !contract.IsCode(err, contract.CodeNotFound) {
			return f, err
		}
		return f, nil
	}
	root, ok := k.root(f.SpaceID)
	if !ok {
		return f, NoProject(contract.LocalSpace{}, at)
	}
	me := &keephere.Holder{DeviceID: k.n.DeviceID(), Name: "this computer"}
	k.mu.Lock()
	defer k.mu.Unlock()
	if old == "" { // with the path that the router had: a list without the row can have come before its answer
		k.opened[f.ID] = hub != ""
		return k.Store.Change(f.ID, f.Path, func(f *keephere.Folder) { f.By, f.HubPath = me, hub })
	}
	// The folder is elsewhere by now and stays private. Its old place gets an entry of its own, which goes.
	g, err := k.Store.Keep(root, keephere.Folder{SpaceID: f.SpaceID, Path: old, HubPath: hub, Since: f.Since, State: contract.KeepKept, By: me})
	if g.ID == "" {
		return f, err
	}
	_, err = k.Store.Change(f.ID, f.Path, func(f *keephere.Folder) {
		f.Was = slices.DeleteFunc(f.Was, func(p string) bool { return contract.WideKey(p) == contract.WideKey(old) })
		switch {
		case f.HubPath != old:
		case f.State == contract.KeepStopping:
			f.HubPath = f.Path // its click goes on where the folder is
		default:
			f.HubPath = ""
		}
	})
	return g, err
}

// Goes reports whether a folder is on its way back: the owner said "Sync again" for it here, or the router no longer has the folder of
// another computer in its list.
func (k *Keeper) Goes(f keephere.Folder) bool {
	if f.By == nil {
		return false
	}
	me := k.n.DeviceID()
	k.mu.Lock()
	defer k.mu.Unlock()
	_, closed := k.rows[f.ID]
	return f.By.DeviceID == me || k.heard && !closed
}

// find is the entry that "Sync again" at a path is about: the owner's own first. old is the place of it that the path names, when the
// folder itself is elsewhere by now.
func (k *Keeper) find(spaceID, at string) (f keephere.Folder, old string, ok bool) {
	root, _ := k.root(spaceID)
	in, ok := k.at(spaceID, at)
	if !ok {
		return f, "", false
	}
	if whole, ok := keephere.WholeOf(root, at); ok && whole != at { // a worktree goes with its repository, wherever that is now
		return in, "", true
	}
	if f, ok = k.own(spaceID, at); ok {
		return f, "", true
	}
	same := func(p string) bool { return contract.WideKey(p) == contract.WideKey(at) }
	list := k.Store.List()
	for _, by := range []bool{true, false} {
		for _, f := range list {
			if f.SpaceID != spaceID || (f.By != nil) != by {
				continue
			}
			if same(f.Path) {
				return f, "", true
			}
			if i := slices.IndexFunc(OldPlaces(f), same); i >= 0 {
				if by { // another computer's ends as a whole
					return f, "", true
				}
				return f, OldPlaces(f)[i], true
			}
		}
	}
	if same(in.Path) { // a mark that the list does not know yet
		if g, err := k.Store.Keep(root, in); err == nil {
			return g, "", true
		}
	}
	return keephere.Folder{}, "", false
}

// still tells what another entry than f keeps.
func (k *Keeper) still(f keephere.Folder) func(rel string) bool {
	var keys []string
	for _, o := range k.Store.List() {
		if o.SpaceID == f.SpaceID && (o.ID != f.ID || o.Path != f.Path) {
			for _, p := range append(OldPlaces(o), o.Path) {
				keys = append(keys, contract.WideKey(p))
			}
		}
	}
	return func(rel string) bool {
		key := contract.WideKey(rel)
		return slices.ContainsFunc(keys, func(p string) bool { return within(key, p) })
	}
}

// takeAway ends an entry with its marks, and the folder syncs again.
func (k *Keeper) takeAway(ctx context.Context, f keephere.Folder, own bool) error {
	root, ok := k.root(f.SpaceID)
	if !ok {
		return contract.NewError(contract.CodeNotFound, "the workspace is not on this device")
	}
	was := slices.DeleteFunc(OldPlaces(f), func(p string) bool { return p == f.HubPath })
	opened, theirs := f.HubPath, int64(0)
	if f.By == nil { // a click that is taken back: the router never closed the folder
		opened = ""
	} else if f.By.DeviceID != k.n.DeviceID() && !(f.Clicked && k.n.cfg.Role == contract.DeviceLaptop) {
		theirs = max(f.At, 1)
		for _, g := range k.Store.List() {
			if g.ID == f.ID && opened == "" { // a copy of the folder goes by the folder itself
				opened = g.HubPath
			}
		}
		opened = cmp.Or(opened, f.Path)
	}
	return k.n.Syncer.Lift(ctx, f.SpaceID, contract.Lift{Path: f.Path, HubPath: f.HubPath, Was: was, Own: own, Still: k.still(f),
		Opened: opened, Theirs: theirs, Accepted: f.Accepted,
		Accept: func() error {
			_, err := k.Store.Change(f.ID, f.Path, func(f *keephere.Folder) { f.Accepted = true })
			return err
		},
		Drop: func() error {
			k.mu.Lock() // else a list of the router that comes now writes the entry or its mark once more
			defer k.mu.Unlock()
			return k.Store.Drop(f.ID, root, f.Path)
		}})
}

// lift brings a folder that goes back to its end. It has no time limit: a try that is cut would begin a big file anew each time.
func (k *Keeper) lift(ctx context.Context, f keephere.Folder) {
	f, ok := k.entry(f.ID, f.Path)
	if !ok || !k.Goes(f) {
		return
	}
	k.mu.Lock()
	own := k.opened[f.ID]
	k.mu.Unlock()
	err := k.apart(f)
	for _, a := range k.n.states() {
		for _, p := range append(OldPlaces(f), f.Path) {
			if err == nil {
				err = a.Opens(ctx, f.SpaceID, p)
			}
		}
	}
	if err == nil {
		err = k.takeAway(ctx, f, own)
	}
	if err != nil {
		k.n.log.Info("a folder does not sync again yet", "code", string(contract.CodeOf(err)))
		return
	}
	k.mu.Lock()
	delete(k.opened, f.ID)
	close(k.over)
	k.over = make(chan struct{})
	k.mu.Unlock()
	k.changed()
}

// apart gives a new folder that stands at an old place of the owner's own entry one of its own: nobody said that it syncs.
func (k *Keeper) apart(f keephere.Folder) error {
	root, ok := k.root(f.SpaceID)
	if !ok || f.By.DeviceID != k.n.DeviceID() {
		return nil
	}
	for _, p := range OldPlaces(f) {
		if _, has := k.own(f.SpaceID, p); has || !Stands(root, p) {
			continue
		}
		k.mu.Lock()
		g, err := k.Store.Keep(root, keephere.Folder{SpaceID: f.SpaceID, Path: p, Since: f.Since, State: contract.KeepKept})
		k.mu.Unlock()
		if g.ID == "" {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------------------------------------
// The router's list
// ---------------------------------------------------------------------------------------------

// list is the last one that the router sent. k.mu is held.
func (k *Keeper) list() contract.KeptList {
	l := contract.KeptList{Rev: k.rev}
	for _, r := range k.rows {
		if r.DeviceID != "" { // else it is only the answer to this computer's own click
			l.Folders = append(l.Folders, r)
		}
	}
	return l
}

// hello is called before each hello.
func (k *Keeper) hello() {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.before = k.rev
}

// welcome is hear for the list of a welcome, which the router makes after the hello. A number below the one from before it says that the
// router's storage is an older one now: its lists count from there. Else nothing that it closes would be known here until a restart.
func (k *Keeper) welcome(ctx context.Context, l contract.KeptList) {
	k.mu.Lock()
	if l.Rev < k.before {
		k.rev = l.Rev
	}
	k.mu.Unlock()
	k.hear(ctx, l)
}

// hear takes a list of the router (keep-here.md §6). A rule that is new in it holds when hear returns; one that is gone from it
// ends in the background.
func (k *Keeper) hear(ctx context.Context, l contract.KeptList) {
	k.mu.Lock()
	if l.Rev < k.rev {
		k.mu.Unlock()
		return // older than the last one, or than an answer
	}
	k.heard, k.rev, k.rows = true, l.Rev, map[string]contract.KeptFolder{}
	for _, r := range l.Folders {
		k.rows[r.ID] = r
	}
	k.mu.Unlock()
	k.take(ctx, l)
	k.wake()
}

// take compares the list with the entries here, and with nothing else.
func (k *Keeper) take(ctx context.Context, l contract.KeptList) {
	var hold []keephere.Folder
	me := k.n.DeviceID()
	k.mu.Lock()
	if l.Rev < k.rev {
		k.mu.Unlock()
		return
	}
	lost := func(err error) {
		k.n.log.Warn("the list of folders that stay on one computer was not written", "code", string(contract.CodeOf(err)))
	}
	for _, f := range k.Store.List() {
		// This computer was set up again and has another id: a folder of its owner that came back after the list says so in its mark. On
		// a server such a mark says nothing: nobody clicks there, so the folder would never sync again.
		if root, here := k.root(f.SpaceID); here && k.n.cfg.Role == contract.DeviceLaptop && f.By != nil && f.By.DeviceID != me && k.Store.Mine(root, f) {
			if _, err := k.Store.Change(f.ID, f.Path, func(f *keephere.Folder) { f.By = nil }); err != nil {
				lost(err)
			}
		}
	}
	for _, r := range l.Folders {
		root, here := k.root(r.SpaceID)
		if !here || r.ID == "" || !lfsync.ValidPath(r.Path) {
			continue
		}
		list := slices.DeleteFunc(k.Store.List(), func(f keephere.Folder) bool { return f.ID != r.ID })
		if len(list) == 0 { // new, or this computer's own whose list and marks were lost
			f := keephere.Folder{ID: r.ID, SpaceID: r.SpaceID, Path: r.Path, HubPath: r.Path, Since: r.Since, State: contract.KeepKept}
			if r.DeviceID != me {
				f.By, f.At = &keephere.Holder{DeviceID: r.DeviceID, Name: r.DeviceName}, k.n.clockNow().UnixMilli()
			}
			if f, err := k.Store.Keep(root, f); f.ID != "" { // else only its mark is missing
				hold = append(hold, f)
			} else {
				lost(err)
			}
			continue
		}
		// The first of them is the folder itself, the others are copies that somebody made of it here.
		slices.SortStableFunc(list, func(a, b keephere.Folder) int {
			is := func(f keephere.Folder) int {
				switch r.Path {
				case f.HubPath:
					return 0
				case f.Path:
					return 1
				}
				return 2
			}
			return is(a) - is(b)
		})
		for i, old := range list {
			f, err := k.Store.Change(old.ID, old.Path, func(f *keephere.Folder) {
				f.State = contract.KeepKept
				if i == 0 {
					if f.HubPath = r.Path; f.Since == 0 { // it was made again from its mark
						f.Since = r.Since
					}
				}
				if f.By != nil {
					f.By = &keephere.Holder{DeviceID: f.By.DeviceID, Name: r.DeviceName}
				}
			})
			if err != nil {
				lost(err)
			} else if f.State != old.State || f.HubPath != old.HubPath || f.Since != old.Since || f.By != nil && old.By != nil && *f.By != *old.By {
				hold = append(hold, f)
			}
		}
	}
	for _, f := range k.Store.List() {
		gone := !slices.ContainsFunc(l.Folders, func(r contract.KeptFolder) bool { return r.ID == f.ID })
		if _, answered := k.rows[f.ID]; gone && !answered && f.By == nil && f.State == contract.KeepKept && f.HubPath != "" {
			// Another computer opened it. Here the path stays a place of this folder: what is gone below it is no delete there.
			if _, err := k.Store.Change(f.ID, f.Path, func(f *keephere.Folder) { f.Was, f.HubPath = append(f.Was, f.HubPath), "" }); err != nil {
				lost(err)
			}
		}
	}
	k.mu.Unlock()
	for _, f := range hold {
		// The entry holds since it was written: this only waits, not for long, for what was on its way.
		hctx, cancel := context.WithTimeout(ctx, soon)
		k.hold(hctx, f)
		cancel()
		if f.By == nil {
			k.ends(f.ID, k.answer(f), nil)
		}
	}
	if len(hold) > 0 {
		k.changed()
	}
}

// ---------------------------------------------------------------------------------------------
// The messages
// ---------------------------------------------------------------------------------------------

// states are the state syncs of the agents of this device.
func (n *Node) states() []contract.AgentStateSync {
	n.syncMu.Lock()
	defer n.syncMu.Unlock()
	out := []contract.AgentStateSync{n.Agent}
	for _, a := range n.more {
		out = append(out, a.state)
	}
	return out
}

// Keeps is Config.KeepHere at work; nil without it.
func (n *Node) Keeps() *Keeper { return n.keeps }

func (n *Node) handleKept() {
	k := n.keeps
	if k == nil {
		return
	}
	n.WS.Handle(contract.TypeFolderKept, func(ctx context.Context, msg contract.Message) (any, error) {
		m, ok := msg.(*contract.FolderKeptMsg)
		if !ok {
			return nil, contract.NewError(contract.CodeInvalidMessage, "unexpected message shape")
		}
		k.hear(ctx, m.KeptList)
		return nil, nil
	})
	n.WS.Handle(contract.TypeFolderKeep, func(ctx context.Context, msg contract.Message) (any, error) {
		m, ok := msg.(*contract.FolderKeepMsg)
		if !ok {
			return nil, contract.NewError(contract.CodeInvalidMessage, "unexpected message shape")
		}
		if n.cfg.Role != contract.DeviceLaptop || n.cfg.Book != nil { // with signed changes only a command there does it (trust.md §6.1)
			return nil, contract.NewError(contract.CodeNotSupported, "a project is kept with a command on that computer")
		}
		d := wsclient.NewDeferred()
		go func() {
			a, err := k.Keep(context.WithoutCancel(ctx), m.SpaceID, m.Path)
			if err != nil {
				d.Resolve(nil, err)
				return
			}
			d.Resolve(a, nil)
		}()
		return d, nil
	})
}
