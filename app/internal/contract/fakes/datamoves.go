package fakes

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// DataMoves is the router's part of data-moves.md in memory: DataHub keeps the records, and this one the messages and the
// transfers. Its planner is as simple as can be: every device wants everything, and gets it when there is a straight path. It has
// no guard, no order, no pace and no limit. A device whose change met a conflict gets the version that it met in any case. When
// no device has the current version of a record any more, the next one that says its own is taken, and a record of which nobody
// has any copy is deleted.
type DataMoves struct {
	Hub *DataHub
	// Lose, when set, says what becomes of a call of a device: say, hold, report or moved.
	Lose func(deviceID, call string) DataLoss

	mu      sync.Mutex
	clock   contract.Clock
	news    chan struct{} // has one when there is something to plan
	members map[string]*DataMember
	rows    map[string]*dataRow
	// after is when a version may go to a device again that it did not get to, or that was whole there already.
	after map[dataAt]time.Time
	// was is where the copy of a device is of a data set that was moved, and the manifest it had then.
	was map[dataAt]dataWas
	// made has the manifest of each version that this router gave a number.
	made map[dataMade]string
	// cleared are the versions that a machine deleted: they do not go there again by themselves.
	cleared map[dataAt]int64
	all     bool // but they do after BringAll
	// wants are the versions that a device's own change met: it takes them first, whatever else says that it does not want them.
	wants map[dataAt]int64
}

// DataLoss is what becomes of a call.
type DataLoss int

const (
	DataHeard      DataLoss = iota
	DataUnheard             // the router did not hear it
	DataUnanswered          // it did, and its answer is lost
)

type dataAt struct {
	device string
	dataKey
}

type dataMade struct {
	dataKey
	version int64
}

// dataWas is where a device's copy of a moved data set still is, and until which version what is at that path is this copy.
type dataWas struct {
	path, manifestID string
	until            int64
}

// dataRow is a transfer that was told.
type dataRow struct {
	order    contract.DataTransferOrder
	state    contract.DataMoveState
	heard    time.Time       // when the receiver said something last
	took     map[string]bool // the devices that answered
	line     string
	receiver string
	gone     bool // the receiver deleted, dropped or moved this version since
}

// DataDevice is a device as the router tells it things.
type DataDevice interface {
	OnTransfer(ctx context.Context, o contract.DataTransferOrder) (contract.DataTransferResult, error)
	OnCancel(transferID string)
	OnChanged(c contract.DataChanged)
}

// DataMember is one device's connection to the router.
type DataMember struct {
	m      *DataMoves
	id     string
	kind   contract.DeviceKind
	spaces []string

	device DataDevice // nil: not connected
	report *contract.DataReport
	page   map[string]int64   // the versions of a hold that is not over
	told   map[dataKey]string // what data.changed told it on this connection
	// unknown are the copies that it has to say again since then.
	unknown map[dataKey]contract.DataHeldVersion
}

// NewDataMoves returns a router without devices; c may be nil (contract.SystemClock).
func NewDataMoves(c contract.Clock) *DataMoves {
	if c == nil {
		c = contract.SystemClock
	}
	return &DataMoves{Hub: NewDataHub(c), clock: c, news: make(chan struct{}, 1), members: map[string]*DataMember{}, rows: map[string]*dataRow{},
		after: map[dataAt]time.Time{}, was: map[dataAt]dataWas{}, made: map[dataMade]string{}, cleared: map[dataAt]int64{}, wants: map[dataAt]int64{}}
}

// Saved returns what gives the router the records of now back, as when its storage goes back to an older state. No device may be
// connected then.
func (m *DataMoves) Saved() (restore func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Hub.mu.Lock()
	defer m.Hub.mu.Unlock()
	sets := map[dataKey]*dataRecord{}
	for k, rec := range m.Hub.sets {
		sets[k] = &dataRecord{set: rec.set, held: maps.Clone(rec.held)}
	}
	was, made, cleared, wants := maps.Clone(m.was), maps.Clone(m.made), maps.Clone(m.cleared), maps.Clone(m.wants)
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.Hub.mu.Lock()
		defer m.Hub.mu.Unlock()
		m.Hub.sets, m.was, m.made, m.cleared, m.wants = sets, was, made, cleared, wants
		clear(m.rows)
		clear(m.after)
	}
}

// Member adds a device with its spaces. It is not connected yet.
func (m *DataMoves) Member(id string, kind contract.DeviceKind, spaces ...string) *DataMember {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := &DataMember{m: m, id: id, kind: kind, spaces: spaces}
	m.members[id] = d
	return d
}

// Connect begins a connection. The caller tells the device.
func (d *DataMember) Connect(to DataDevice) {
	d.m.mu.Lock()
	defer d.m.mu.Unlock()
	d.device, d.report, d.page, d.told, d.unknown = to, nil, nil, map[dataKey]string{}, map[dataKey]contract.DataHeldVersion{}
	d.m.changed()
}

// Disconnect ends it. What runs goes on.
func (d *DataMember) Disconnect() {
	d.m.mu.Lock()
	defer d.m.mu.Unlock()
	d.device = nil
}

// changed asks for a plan. m.mu is held.
func (m *DataMoves) changed() {
	select {
	case m.news <- struct{}{}:
	default:
	}
}

// call runs one call of a device, or loses it.
func (d *DataMember) call(name string, fn func()) error {
	lost := contract.NewError(contract.CodeUnavailable, "the router is away")
	loss := DataHeard
	if d.m.Lose != nil {
		loss = d.m.Lose(d.id, name)
	}
	d.m.mu.Lock()
	defer d.m.mu.Unlock()
	if d.device == nil || loss == DataUnheard {
		return lost
	}
	fn()
	d.m.changed()
	if loss == DataUnanswered {
		return lost
	}
	return nil
}

// Say is data.say.
func (d *DataMember) Say(_ context.Context, changes []contract.DataChange) (answers []contract.DataAnswer, err error) {
	err = d.call("say", func() {
		for _, c := range changes {
			answers = append(answers, d.say(c))
		}
	})
	if err != nil {
		return nil, err
	}
	return answers, nil
}

func (d *DataMember) say(c contract.DataChange) contract.DataAnswer {
	m, at := d.m, c.Path
	if c.Op == contract.DataMove {
		at = c.From
	}
	was, _ := m.Hub.Get(c.SpaceID, at)
	holders := m.Hub.Holders(c.SpaceID, at)
	switch {
	case c.Op != contract.DataPut:
	case c.Base > was.Version: // the router gave that number, and its storage went back since
		if again := d.unknown[dataKey{c.SpaceID, at}]; again.Version == c.Base && again.ManifestID == c.ManifestID {
			c.Base-- // so its copy keeps the number
		}
		m.Hub.back(dataKey{c.SpaceID, at}, c.Base)
	case m.lost(was):
		c.Base = was.Version // nobody can take that version first
	}
	set, err := m.Hub.Say(d.id, d.kind, c)
	if set.DeletedAt == nil {
		m.made[dataMade{dataKey{set.SpaceID, set.Path}, set.Version}] = set.ManifestID
	}
	now, _ := m.Hub.Get(c.SpaceID, at)
	mine := dataAt{d.id, dataKey{c.SpaceID, at}}
	m.stays(mine)
	for k, from := range m.was { // its copy of a data set that was moved is another one now, or gone
		if k.device == d.id && k.spaceID == c.SpaceID && from.path == at {
			delete(m.was, k)
			m.Hub.hold(d.id, k.dataKey, 0)
		}
	}
	if c.Op != contract.DataPut {
		for _, r := range m.rows {
			if t := r.order.Transfer; t.To == d.id && t.Set.SpaceID == c.SpaceID && t.Set.Path == at && t.Set.Version <= c.Base {
				r.gone = true // its last word can come after this one
			}
		}
	}
	switch c.Op {
	case contract.DataDelete:
		if d.kind == contract.DeviceMachine && !m.all {
			m.cleared[mine] = now.Version
		}
	case contract.DataMove:
		if err == nil && now.Version != was.Version && now.DeletedAt != nil && set.Path == c.Path { // moved: the others follow
			for id, held := range holders {
				old := dataAt{id, dataKey{c.SpaceID, at}}
				from, ok := m.was[old]
				if !ok {
					if from.path, from.until = at, now.Version; held == was.Version { // an older one has other bytes: it cannot just be renamed
						from.manifestID = set.ManifestID
					}
				}
				delete(m.was, old)
				if id != d.id {
					m.was[dataAt{id, dataKey{c.SpaceID, c.Path}}] = from
				}
			}
		}
	}
	if now.DeletedAt != nil && now.Version != was.Version {
		for _, r := range m.rows {
			if s := r.order.Transfer.Set; s.SpaceID == c.SpaceID && s.Path == at {
				m.end(r, "")
			}
		}
	}
	if contract.IsCode(err, contract.CodeConflict) {
		for id := range m.members { // the others too: it can only come over one of them
			m.wants[dataAt{id, dataKey{c.SpaceID, c.Path}}] = set.Version
		}
	}
	m.Hub.ended(c.SpaceID)
	a := contract.DataAnswer{}
	if set.Version > 0 {
		a.Set = &set
	}
	if err != nil {
		a.Error = &contract.DataAnswerError{Code: contract.CodeOf(err), Message: err.Error()}
		var e *contract.Error
		a.Older = errors.As(err, &e) && e.Details["older"] == true
	}
	return a
}

// Hold is data.hold.
func (d *DataMember) Hold(_ context.Context, h contract.DataHold) (r contract.DataHoldResult, err error) {
	err = d.call("hold", func() {
		var mine []contract.DataHeldVersion
		for _, s := range d.m.Hub.All(h.SpaceID) {
			if v, ok := d.m.Hub.Holders(h.SpaceID, s.Path)[d.id]; ok {
				at := cmp.Or(d.m.was[dataAt{d.id, dataKey{h.SpaceID, s.Path}}].path, s.Path) // where its copy still is
				mine = append(mine, contract.DataHeldVersion{Path: at, Version: v, ManifestID: d.m.made[dataMade{dataKey{h.SpaceID, at}, v}]})
			}
		}
		slices.SortFunc(mine, func(a, b contract.DataHeldVersion) int { return cmp.Compare(a.Path, b.Path) })
		if h.Held == nil {
			d.page = map[string]int64{}
			r.More = int64(len(mine)) != h.Count || contract.DataHoldDigest(mine) != h.Digest ||
				slices.ContainsFunc(mine, func(v contract.DataHeldVersion) bool { s, _ := d.m.Hub.Get(h.SpaceID, v.Path); return d.m.lost(s) })
			return
		}
		if d.page == nil {
			return // the rest of one that began on another connection
		}
		for _, v := range h.Held {
			d.page[v.Path] = v.Version
			if d.m.follows(d.id, h.SpaceID, v) {
				continue
			}
			k := dataKey{h.SpaceID, v.Path}
			set, _ := d.m.Hub.Get(h.SpaceID, v.Path)
			held := d.m.Hub.Holders(h.SpaceID, v.Path)[d.id]
			switch made := d.m.made[dataMade{k, v.Version}]; {
			case v.Version > set.Version, made != v.ManifestID, // its storage went back
				d.m.Hub.deletedAlone(k), v.Version < set.Version && set.DeletedAt == nil && (d.m.lost(set) || set.ManifestID == v.ManifestID),
				v.Version < held && held == set.Version && set.Home == d.id: // it made that version and did not hear so
				r.Unknown = append(r.Unknown, v.Path)
				d.unknown[k] = v
				if v.Version == set.Version {
					d.m.made[dataMade{k, d.m.Hub.renumber(k)}] = set.ManifestID // this device takes it over its own
				}
			default:
				if v.Version < set.Version {
					d.m.stays(dataAt{d.id, k}) // a file of its own is here, beside its copy of what was moved here
				}
				d.m.Hub.hold(d.id, k, v.Version)
			}
		}
		if r.More = !h.Last; r.More {
			return
		}
		for _, s := range d.m.Hub.All(h.SpaceID) {
			at := dataAt{d.id, dataKey{h.SpaceID, s.Path}}
			if was, ok := d.m.was[at]; ok && d.page[was.path] > 0 && d.page[was.path] < was.until {
				continue // it has not followed the move yet
			}
			delete(d.m.was, at)
			if d.page[s.Path] == 0 {
				d.m.Hub.hold(d.id, at.dataKey, 0)
			}
		}
		d.m.Hub.ended(h.SpaceID)
	})
	return r, err
}

// back makes version the last one that a data set had: the router gave the number, and its storage is older than that.
func (h *DataHub) back(k dataKey, version int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	rec := h.sets[k]
	if rec == nil {
		rec = &dataRecord{set: contract.DataSet{DeletedAt: new(int64)}, held: map[string]int64{}}
		h.sets[k] = rec
	}
	rec.set.Version, rec.set.ManifestID = version, ""
}

// renumber gives the current version of a data set the next number: its own was given to other bytes as well.
func (h *DataHub) renumber(k dataKey) int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	rec := h.sets[k]
	for id, v := range rec.held {
		if v == rec.set.Version {
			rec.held[id]++
		}
	}
	rec.set.Version++
	return rec.set.Version
}

// lost reports a data set of whose current version no device has a copy: who had it deleted it, and others have an older one.
func (m *DataMoves) lost(s contract.DataSet) bool {
	for _, v := range m.Hub.Holders(s.SpaceID, s.Path) {
		if v == s.Version {
			return false
		}
	}
	return s.Version > 0 && s.DeletedAt == nil
}

// ended marks the data sets as deleted of which no device has any copy.
func (h *DataHub) ended(spaceID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for k, rec := range h.sets {
		if k.spaceID == spaceID && len(rec.held) == 0 && rec.set.DeletedAt == nil {
			at := h.clock.Now().UnixMilli()
			rec.set.Version++
			rec.set.ChangedAt, rec.set.DeletedAt, rec.alone = at, &at, true
		}
	}
}

// stays ends that a device's copy at an old path is of the data set at. It is one of a deleted data set there from now on, which
// the device hears next.
func (m *DataMoves) stays(at dataAt) {
	was, ok := m.was[at]
	if !ok {
		return
	}
	delete(m.was, at)
	if m.Hub.Holders(at.spaceID, was.path)[at.device] == 0 {
		m.Hub.hold(at.device, dataKey{at.spaceID, was.path}, max(was.until-1, 1))
	}
}

// follows reports whether the copy that a device has at a path is of a data set that was moved.
func (m *DataMoves) follows(deviceID, spaceID string, v contract.DataHeldVersion) bool {
	for at, was := range m.was {
		if at.device == deviceID && at.spaceID == spaceID && was.path == v.Path && v.Version < was.until {
			return true
		}
	}
	return false
}

// hold notes that a device holds a version, 0 for none.
func (h *DataHub) hold(deviceID string, k dataKey, version int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if rec := h.sets[k]; rec == nil {
		return
	} else if version == 0 {
		delete(rec.held, deviceID)
	} else {
		rec.held[deviceID] = version
	}
}

// Report is data.report.
func (d *DataMember) Report(_ context.Context, r contract.DataReport) error {
	return d.call("report", func() {
		d.report = &r
		for id, row := range d.m.rows {
			t := row.order.Transfer
			gives := t.From == d.id && row.state != contract.DataMoving // it has given all
			if row.took[d.id] && !gives && !slices.Contains(r.Transfers, id) {
				d.m.end(row, "")
			}
		}
	})
}

// Moved is data.moved.
func (d *DataMember) Moved(_ context.Context, w contract.DataMoved) error {
	var unknown error
	err := d.call("moved", func() {
		row := d.m.rows[w.TransferID]
		if row == nil {
			if w.State == contract.DataPlaced {
				unknown = contract.NewError(contract.CodeNotFound, "no such transfer: say what is here")
			}
			return
		}
		t := row.order.Transfer
		if row.receiver == d.id {
			row.state, row.heard = w.State, d.m.clock.Now()
		}
		switch w.State {
		case contract.DataPlaced:
			if !row.gone && d.m.Hub.Holders(t.Set.SpaceID, t.Set.Path)[d.id] < t.Set.Version { // else it has changed it since, and this word comes late
				d.m.Hub.Holds(d.id, t.Set)
			}
			delete(d.m.rows, w.TransferID)
		case contract.DataFailed:
			d.m.end(row, d.id)
		}
	})
	if err != nil {
		return err
	}
	return unknown
}

// end ends a transfer on both sides, but not on the device that said so, and lets it wait. m.mu is held.
func (m *DataMoves) end(row *dataRow, by string) {
	t := row.order.Transfer
	delete(m.rows, t.TransferID)
	m.after[dataAt{t.To, dataKey{t.Set.SpaceID, t.Set.Path}}] = m.clock.Now().Add(contract.DataRetryMs * time.Millisecond)
	for _, id := range []string{t.From, t.To} {
		if d := m.members[id].device; d != nil && id != by {
			d := d
			go d.OnCancel(t.TransferID) // the device can be in a call of this router
		}
	}
}

// BringAll is the owner who asks for every file on every device: also a machine gets back what it deleted (data-moves.md §8).
func (m *DataMoves) BringAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	clear(m.cleared)
	m.all = true
	m.changed()
}

// Transfers are the transfers that were told and are not over.
func (m *DataMoves) Transfers() []contract.DataTransferOrder {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []contract.DataTransferOrder
	for _, id := range slices.Sorted(maps.Keys(m.rows)) {
		out = append(out, m.rows[id].order)
	}
	return out
}

// Run plans until ctx ends: when something changed, and once in dataRetryMs.
func (m *DataMoves) Run(ctx context.Context) {
	for ctx.Err() == nil {
		for _, tell := range m.plan() {
			tell(ctx)
		}
		t := m.clock.NewTimer(contract.DataRetryMs * time.Millisecond)
		select {
		case <-m.news:
		case <-t.C():
		case <-ctx.Done():
		}
		t.Stop()
	}
}

// plan makes the transfers that can begin, and returns what the devices are told.
func (m *DataMoves) plan() (tell []func(context.Context)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.clock.Now()
	for _, row := range m.rows {
		if d := m.members[row.receiver]; row.state != contract.DataMoving && row.order.Together != nil { // it waits for the rest of its folder, or for a program
			s := row.order.Transfer.Set
			if t := m.together(d, s, m.Hub.All(s.SpaceID)); t == nil || t.ID != row.order.Together.ID {
				m.end(row, "") // the folder is another one by now, so it is told again
				delete(m.after, dataAt{d.id, dataKey{s.SpaceID, s.Path}})
			}
		}
		if m.members[row.receiver].device != nil && row.state == contract.DataMoving && now.Sub(row.heard) >= contract.DataStandstillMs*time.Millisecond {
			m.end(row, "")
		}
	}
	for _, id := range slices.Sorted(maps.Keys(m.members)) {
		d := m.members[id]
		if d.device == nil || d.report == nil {
			continue
		}
		for _, spaceID := range d.spaces {
			var news []contract.DataNews
			all := m.Hub.All(spaceID)
			for _, s := range all {
				k := dataKey{spaceID, s.Path}
				if n, ok := m.newsFor(d, k, s); ok {
					if d.told[k] != n.Set.ManifestID+n.From {
						d.told[k] = n.Set.ManifestID + n.From
						news = append(news, n)
					}
				} else if order, line, ok := m.order(d, k, s, all); ok {
					row := &dataRow{order: order, state: contract.DataMoving, heard: now, took: map[string]bool{}, line: line, receiver: id}
					m.rows[order.Transfer.TransferID] = row
					tell = append(tell, func(ctx context.Context) { m.tell(ctx, row) })
				}
			}
			if len(news) > 0 {
				to := d.device
				tell = append(tell, func(context.Context) {
					for page := range slices.Chunk(news, contract.DataSayMax) {
						to.OnChanged(contract.DataChanged{Sets: page})
					}
				})
			}
		}
	}
	return tell
}

// newsFor is what data.changed says to d of a data set.
func (m *DataMoves) newsFor(d *DataMember, k dataKey, s contract.DataSet) (contract.DataNews, bool) {
	held, holds := m.Hub.Holders(k.spaceID, k.path)[d.id]
	if !holds || held == s.Version {
		delete(d.told, k)
		return contract.DataNews{}, false
	}
	at := dataAt{d.id, k}
	switch was, moved := m.was[at]; {
	case s.DeletedAt != nil && !moved:
		return contract.DataNews{Set: s}, true
	case s.DeletedAt == nil && moved && was.manifestID == s.ManifestID:
		return contract.DataNews{Set: s, From: was.path}, true
	case moved:
		m.stays(at) // what is there now needs bytes, or is gone
		m.Hub.hold(d.id, k, 0)
		m.changed()
	}
	return contract.DataNews{}, false
}

// order is the transfer that brings a data set to d, when d wants it and it can begin.
func (m *DataMoves) order(d *DataMember, k dataKey, s contract.DataSet, all []contract.DataSet) (o contract.DataTransferOrder, line string, ok bool) {
	at := dataAt{d.id, k}
	holders := m.Hub.Holders(k.spaceID, k.path)
	leaves := s.ConflictOf != nil && holders[d.id] == 0 || m.cleared[at] == s.Version // whoever has a conflict copy gets its next version
	if s.DeletedAt != nil || leaves && m.wants[at] != s.Version || holders[d.id] == s.Version || m.clock.Now().Before(m.after[at]) {
		return o, "", false
	}
	for _, row := range m.rows {
		if t := row.order.Transfer; t.To == d.id && t.Set.SpaceID == k.spaceID && t.Set.Path == k.path {
			return o, "", false // a version that is on its way is not ended by a newer one
		}
	}
	for _, from := range slices.Sorted(maps.Keys(holders)) {
		giver := m.members[from]
		if holders[from] != s.Version || giver == nil || giver.device == nil || giver.report == nil || !reaches(giver, d) && !reaches(d, giver) {
			continue
		}
		background := d.kind == contract.DeviceLaptop
		line = strings.Join(slices.Sorted(slices.Values([]string{from, d.id})), " ")
		if background {
			line += " background"
		}
		busy := false
		for _, row := range m.rows {
			busy = busy || row.line == line && row.state == contract.DataMoving
		}
		if busy {
			continue
		}
		return contract.DataTransferOrder{Transfer: m.Hub.Transfer(s, from, d.id), Background: background, Asked: m.all, Together: m.together(d, s, all)}, line, true
	}
	return o, "", false
}

func reaches(laptop, machine *DataMember) bool {
	return laptop.kind == contract.DeviceLaptop && machine.kind == contract.DeviceMachine &&
		slices.ContainsFunc(laptop.report.Reach, func(r contract.DataReach) bool { return r.DeviceID == machine.id })
}

// together is the input folder that a data set appears with the first time, nil for none (data-moves.md §6).
func (m *DataMoves) together(d *DataMember, s contract.DataSet, all []contract.DataSet) *contract.DataTogether {
	folder := contract.DataFolderIn("", s)
	if folder == "" || !contract.IsInputFolder(folder) {
		return nil
	}
	var members []contract.DataSet
	for _, o := range all {
		if o.DeletedAt != nil || o.ConflictOf != nil || contract.DataFolderIn("", o) != folder {
			continue
		}
		if _, has := m.Hub.Holders(o.SpaceID, o.Path)[d.id]; has || m.cleared[dataAt{d.id, dataKey{o.SpaceID, o.Path}}] == o.Version {
			return nil
		}
		members = append(members, o)
	}
	if len(members) < 2 {
		return nil
	}
	return &contract.DataTogether{ID: contract.DataTogetherID(members), Path: folder, Count: int64(len(members))}
}

// tell tells the machine of a transfer, and the laptop once the machine has it.
func (m *DataMoves) tell(ctx context.Context, row *dataRow) {
	t := row.order.Transfer
	sides := []string{t.From, t.To}
	m.mu.Lock()
	slices.SortStableFunc(sides, func(a, b string) int { return cmp.Compare(m.members[b].kind, m.members[a].kind) }) // machine, laptop
	m.mu.Unlock()
	for _, id := range sides {
		m.mu.Lock()
		device := m.members[id].device
		here := m.rows[t.TransferID] == row
		m.mu.Unlock()
		if !here {
			return
		}
		var r contract.DataTransferResult
		err := error(contract.NewError(contract.CodeUnavailable, "the device is gone"))
		if device != nil {
			answer, stop := context.WithTimeout(ctx, contract.DataAnswerMs*time.Millisecond)
			r, err = device.OnTransfer(answer, row.order)
			stop()
		}
		m.mu.Lock()
		switch {
		case err != nil:
			m.end(row, "")
		case r.Whole: // no transfer; the device says with data.hold when it is in place
			delete(m.rows, t.TransferID)
			m.after[dataAt{t.To, dataKey{t.Set.SpaceID, t.Set.Path}}] = m.clock.Now().Add(contract.DataRetryMs * time.Millisecond)
			if other := m.members[t.From].device; other != nil && id == t.To {
				go other.OnCancel(t.TransferID)
			}
		default:
			row.took[id] = true
		}
		m.mu.Unlock()
		if err != nil || r.Whole {
			return
		}
	}
}
