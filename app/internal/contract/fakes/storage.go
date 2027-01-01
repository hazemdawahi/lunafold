package fakes

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Storage is an in-memory contract.Storage: blobs, entries, change feed, history, recently
// deleted, locks and idempotency, with the state.md §4.2 check order (paths, idempotency, epochs,
// locks, all bases against the pre-commit state, structure, guard). Writes are made by one device;
// As returns a view of the same store acting as another device (IM-8). Modelled: epoch fencing of
// sessions/<sid>/** in agent namespaces (SetSessionLease, modes.md §5.3), the mass-delete guard
// summed over massDeleteWindowMs per writer (ResolveGuard), path syntax (state.md §5.1), never-synced
// paths in every namespace, the agent layout (top level and session rows), case folding in
// case-insensitive spaces (SetCaseInsensitive; the default), parent_not_dir, commitMaxAffectedEntries,
// idempotency per writer. Not modelled: protected paths (devices may write them), the mass-change and
// recent-other-writer guards, blob presence on commit. FailNext injects any error.
type Storage struct {
	mu       *sync.Mutex
	now      func() time.Time
	holder   contract.LockHolder
	blobs    map[string][]byte
	spaces   map[string]*nsState
	idem     map[string]idemRecord
	failures map[string][]error
	shared   *sharedState
}

// sharedState is shared by every As view, like blobs and namespaces.
type sharedState struct {
	newerOn       map[string]string // by path: NewerOn
	leases        map[string]fakeLease
	guards        map[string]*heldGuard
	deletes       map[string][]deleteMark // namespace + "\n" + writer id
	caseSensitive map[string]bool         // spaces set to caseInsensitive: false
	room          map[bool]*int64         // SetRoom
	roomBig       *int64                  // SetRoomBig: how much may be stored then
	now           map[string]bool         // UploadedNow
	data          *DataHub                // SetData
	knowsData     map[string]contract.DeviceKind
	sessionsOff   bool       // SetSessionsOff
	servers       []string   // SetSessionsOff
	signed        *SignedHub // SetSigned
	unchecked     bool       // SetUnchecked
}

type fakeLease struct {
	epoch                         int64
	holder, lastHolder, registrar string
}

type heldGuard struct {
	conf   contract.GuardConfirmation
	ns     string
	body   string
	req    contract.CommitRequest
	writer contract.LockHolder
}

// deleteMark is one commit of a writer in the guard window: the content ids of the file and
// symlink entries it deleted and put outside .git. A delete paired with a put of the same content
// by the same writer within the window is a move (state.md §9, CR-35).
type deleteMark struct {
	at            int64
	deleted, puts []string
}

var (
	_ contract.Storage    = (*Storage)(nil)
	_ contract.RoomTeller = (*Storage)(nil)
)

type nsState struct {
	head    int64
	entries map[string]contract.Entry
	log     []contract.ChangeRecord
	history map[string][]contract.HistoryVersion
	deleted map[string]contract.DeletedItem
	locks   map[string]contract.Lock
	gone    map[string]contract.SignedGone // the newest signed delete of each path, also under an entry
}

type idemRecord struct {
	body   string
	result contract.CommitResult
}

// NewStorage returns an empty store whose writes are made by deviceID/deviceName; now may be nil.
func NewStorage(deviceID, deviceName string, now func() time.Time) *Storage {
	if now == nil {
		now = time.Now
	}
	return &Storage{mu: &sync.Mutex{}, now: now, holder: contract.LockHolder{Kind: contract.HolderDevice, ID: deviceID, Name: deviceName},
		blobs: map[string][]byte{}, spaces: map[string]*nsState{}, idem: map[string]idemRecord{}, failures: map[string][]error{},
		shared: &sharedState{now: map[string]bool{}, leases: map[string]fakeLease{}, guards: map[string]*heldGuard{}, deletes: map[string][]deleteMark{},
			caseSensitive: map[string]bool{}, knowsData: map[string]contract.DeviceKind{}}}
}

// SetData gives the store the records of big files: every entry that it answers with says `data` where they say so, and a
// commit follows data-moves.md §4.5. nil: as a router that does not know them.
func (s *Storage) SetData(h *DataHub) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.shared.data = h
}

// KnowsData makes a writer a device with the capability `data`.
func (s *Storage) KnowsData(deviceID string, kind contract.DeviceKind) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.shared.knowsData[deviceID] = kind
}

// marked is e as an answer has it now. Only the entry of a file says data. s.mu is held.
func (s *Storage) marked(ns string, e contract.Entry) contract.Entry {
	e.Data = s.shared.data != nil && e.Kind == contract.EntryFile && s.shared.data.Marked(ns, e.Path)
	e.WasData = s.wasData(ns, e.Path, e.Version)
	if on := s.shared.newerOn[e.Path]; on != "" && e.Kind == contract.EntryFile {
		e.Data, e.DataOn = true, on
	}
	return e
}

// NewerOn has the answers say of the entry at p that the machine `on` has a newer version of it (data-moves.md §2.1), as a router
// in which the way for big files is asleep; "" ends that.
func (s *Storage) NewerOn(p, on string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.shared.newerOn == nil {
		s.shared.newerOn = map[string]string{}
	}
	s.shared.newerOn[p] = on
}

// wasData is the version with which a big file at p ended, when that was with version at of the path or before it; nil for none.
// s.mu is held.
func (s *Storage) wasData(ns, p string, at int64) *int64 {
	if s.shared.data != nil {
		if end, entry := s.shared.data.Ended(ns, p); end > 0 && at >= entry {
			return &end
		}
	}
	return nil
}

// bigFile reports a put of a device that knows big files where the current file is one, and the put does not say that it
// was made from this version (data-moves.md §4.5). s.mu is held.
func (s *Storage) bigFile(ns, p string, from *int64) bool {
	if _, knows := s.shared.knowsData[s.holder.ID]; !knows || s.shared.data == nil {
		return false
	}
	switch set, _ := s.shared.data.Get(ns, p); {
	case s.shared.data.live(ns, p):
		return from == nil || *from != set.Version
	case from != nil && set.Kind == contract.DataFileSet: // it was deleted since the device had that version
		if e, there := s.ns(ns).entries[p]; !there || s.marked(ns, e).Data {
			return true
		}
	}
	for i := range p {
		if p[i] == '/' && s.shared.data.live(ns, p[:i]) {
			return true
		}
	}
	return false
}

// committed tells the records what a commit made of the index. s.mu is held.
func (s *Storage) committed(ns string, rec contract.ChangeRecord) {
	if s.shared.data == nil {
		return
	}
	by, kind := "", contract.DeviceKind("")
	if k, knows := s.shared.knowsData[s.holder.ID]; knows {
		by, kind = s.holder.ID, k
	}
	for _, item := range rec.Items {
		now := dataEntry{}
		if item.Entry != nil {
			now = dataEntry{rec.Seq, item.Entry.Kind == contract.EntryFile}
		}
		s.shared.data.commit(by, kind, ns, item.Path, now)
	}
}

// SetCaseInsensitive sets a space's caseInsensitive flag (default true, state.md §5.3): case folding
// and the case-insensitive match of the never-synced list apply only while it is set.
func (s *Storage) SetCaseInsensitive(ns string, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.shared.caseSensitive[ns] = !on
}

func (s *Storage) caseInsensitive(ns string) bool {
	return strings.HasPrefix(ns, contract.IDPrefixSpace) && !s.shared.caseSensitive[ns]
}

// As returns a view of the same store whose commits and locks are made by another device.
func (s *Storage) As(deviceID, deviceName string) *Storage {
	v := *s
	v.holder = contract.LockHolder{Kind: contract.HolderDevice, ID: deviceID, Name: deviceName}
	v.failures = map[string][]error{}
	return &v
}

// SetSessionLease sets the lease that fences sessions/<sessionID>/** commits in agent namespaces
// (state.md §13.4, modes.md §5.3): holder "" = no lease held; registrar may write at epoch 0 while
// the session was never leased. Sessions without a lease set are not fenced.
func (s *Storage) SetSessionLease(sessionID string, epoch int64, holder, lastHolder, registrar string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.shared.leases[sessionID] = fakeLease{epoch: epoch, holder: holder, lastHolder: lastHolder, registrar: registrar}
}

// SetSessionsOff makes the store a router whose sessions of its own are off: CommitRequest.Seen counts then (state.md
// §13.4). servers are the ids of the devices that are no computers.
func (s *Storage) SetSessionsOff(servers ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.shared.sessionsOff, s.shared.servers = true, servers
}

// Guards returns every guard confirmation, held or resolved.
func (s *Storage) Guards() []contract.GuardConfirmation {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []contract.GuardConfirmation{}
	for _, h := range s.shared.guards {
		out = append(out, h.conf)
	}
	slices.SortFunc(out, func(a, b contract.GuardConfirmation) int { return strings.Compare(a.ConfirmationID, b.ConfirmationID) })
	return out
}

// ResolveGuard confirms a held commit (applied as its writer, bases re-checked; a failure gives
// state failed) or rejects it (state.md §9).
func (s *Storage) ResolveGuard(confirmationID string, confirm bool) (contract.GuardConfirmation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.shared.guards[confirmationID]
	if h == nil || h.conf.State != contract.GuardPending {
		return contract.GuardConfirmation{}, contract.NewError(contract.CodeNotFound, confirmationID)
	}
	if !confirm {
		h.conf.State = contract.GuardRejected
		return h.conf, nil
	}
	w := *s
	w.holder = h.writer
	res, err := w.commitLocked(h.ns, h.req, h.body, true)
	if err != nil {
		h.conf.State = contract.GuardFailed
		return h.conf, nil
	}
	h.conf.State, h.conf.ResolvedSeq = contract.GuardConfirmed, &res.Seq
	return h.conf, nil
}

// FailNext makes the next call of method (for example "Commit") return err.
func (s *Storage) FailNext(method string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures[method] = append(s.failures[method], err)
}

func (s *Storage) fail(method string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if q := s.failures[method]; len(q) > 0 {
		s.failures[method] = q[1:]
		return q[0]
	}
	return nil
}

func (s *Storage) ns(id string) *nsState {
	n := s.spaces[id]
	if n == nil {
		n = &nsState{entries: map[string]contract.Entry{}, history: map[string][]contract.HistoryVersion{},
			deleted: map[string]contract.DeletedItem{}, locks: map[string]contract.Lock{}, gone: map[string]contract.SignedGone{}}
		s.spaces[id] = n
	}
	return n
}

// AddBlob stores data and returns its SHA-256.
func (s *Storage) AddBlob(data []byte) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	sha := contract.SHA256Hex(data)
	s.blobs[sha] = bytes.Clone(data)
	return sha
}

// DropBlob removes a stored blob, as the router's GC does with one that nothing needs any more
// (state.md §7.4).
func (s *Storage) DropBlob(sha256 string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.blobs, sha256)
}

// SetRoom sets what Room tells of uploads that can wait and of those that cannot; nil is a router that tells none.
func (s *Storage) SetRoom(wait, now *int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.shared.room = map[bool]*int64{false: wait, true: now}
}

// Room implements contract.RoomTeller.
func (s *Storage) Room(now bool) (int64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if free := s.shared.room[now]; free != nil {
		return *free, true
	}
	return 0, false
}

// SetRoomBig sets what RoomBig tells now; what is stored after that takes of it. nil is a router that tells none.
func (s *Storage) SetRoomBig(free *int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.shared.roomBig = nil
	if free != nil {
		limit := *free + s.stored()
		s.shared.roomBig = &limit
	}
}

// stored is the size of all contents. s.mu is held.
func (s *Storage) stored() (n int64) {
	for _, b := range s.blobs {
		n += int64(len(b))
	}
	return n
}

// RoomBig implements contract.BigRoomTeller.
func (s *Storage) RoomBig() (int64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit := s.shared.roomBig; limit != nil {
		return max(0, *limit-s.stored()), true
	}
	return 0, false
}

// UploadedNow reports whether the last PutBlobs of the blob could not wait (contract.WithUpload); known is false when
// none stored it.
func (s *Storage) UploadedNow(sha256 string) (now, known bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now, known = s.shared.now[sha256]
	return now, known
}

// Blob returns a stored blob.
func (s *Storage) Blob(sha256 string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.blobs[sha256]
	return bytes.Clone(b), ok
}

// Head returns a namespace head seq.
func (s *Storage) Head(ns string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ns(ns).head
}

// Entry returns the current entry of a path.
func (s *Storage) Entry(ns, p string) (contract.Entry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.ns(ns).entries[p]
	return e, ok
}

// MissingBlobs returns the hashes not stored, in request order.
func (s *Storage) MissingBlobs(ctx context.Context, hashes []string) ([]string, error) {
	if err := s.fail("MissingBlobs"); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	missing := []string{}
	for _, h := range hashes {
		if _, ok := s.blobs[h]; !ok {
			missing = append(missing, h)
		}
	}
	return missing, ctx.Err()
}

// PutBlobs stores blobs after checking size and hash.
func (s *Storage) PutBlobs(ctx context.Context, blobs []contract.BlobSource) error {
	if err := s.fail("PutBlobs"); err != nil {
		return err
	}
	for _, b := range blobs {
		if err := ctx.Err(); err != nil {
			return err
		}
		// The HTTP client answers the same for a source that cannot be read as for one that changed.
		mismatch := func(message string) error {
			return contract.NewError(contract.CodeDigestMismatch, message).WithDetails(map[string]any{"sha256": b.SHA256})
		}
		r, err := b.Open()
		if err != nil { // the file is gone since it was hashed, as when git packs an object
			return mismatch(err.Error())
		}
		data, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			return mismatch(err.Error())
		}
		if int64(len(data)) != b.Size || contract.SHA256Hex(data) != b.SHA256 {
			return mismatch(b.SHA256)
		}
		s.mu.Lock()
		s.blobs[b.SHA256] = data
		s.shared.now[b.SHA256] = contract.UploadNow(ctx)
		s.mu.Unlock()
	}
	return nil
}

// GetBlob returns a blob or a range of it.
func (s *Storage) GetBlob(ctx context.Context, sha256 string, r *contract.ByteRange) (io.ReadCloser, error) {
	if err := s.fail("GetBlob"); err != nil {
		return nil, err
	}
	s.mu.Lock()
	data, ok := s.blobs[sha256]
	may := s.mayRead()
	s.mu.Unlock()
	if may != nil {
		return nil, may
	}
	if !ok {
		return nil, contract.NewError(contract.CodeNotFound, "blob "+sha256)
	}
	if r != nil {
		if r.Offset >= int64(len(data)) {
			return nil, contract.NewError(contract.CodeRangeNotSatisfiable, "")
		}
		end := int64(len(data))
		if r.Length > 0 && r.Offset+r.Length < end {
			end = r.Offset + r.Length
		}
		data = data[r.Offset:end]
	}
	return io.NopCloser(bytes.NewReader(bytes.Clone(data))), ctx.Err()
}

func limitOr(limit, def int) int {
	if limit <= 0 || limit > def {
		return def
	}
	return limit
}

// Index returns entries (with chunks) ordered by path bytes.
func (s *Storage) Index(ctx context.Context, ns string, opts contract.IndexOptions) (contract.IndexPage, error) {
	if err := s.fail("Index"); err != nil {
		return contract.IndexPage{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.mayRead(); err != nil {
		return contract.IndexPage{}, err
	}
	n := s.ns(ns)
	page := contract.IndexPage{AsOfSeq: n.head, Entries: []contract.Entry{}}
	limit := limitOr(opts.Limit, contract.PageMax)
	within := contract.NewWithin(opts.Within, s.caseInsensitive(ns))
	list, signed := s.machines()
	last := ""
	for _, p := range n.indexed() {
		e, there := n.entries[p]
		if !within.Has(p, !there || e.Kind == contract.EntryDir) || !strings.HasPrefix(p, opts.Prefix) || (opts.Cursor != "" && p <= opts.Cursor) {
			continue
		}
		if len(page.Entries)+len(page.Gone) == limit {
			page.NextCursor = &last
			break
		}
		if last = p; there {
			page.Entries = append(page.Entries, s.marked(ns, e))
			if g, is := n.gone[p]; is && signed && e.Signed != nil && !slices.ContainsFunc(list.Machines, func(m contract.Machine) bool { return m.ID == e.Signed.By }) {
				page.Gone = append(page.Gone, g) // nobody counts that entry: its machine left
			}
		} else {
			page.Gone = append(page.Gone, n.gone[p])
		}
	}
	return page, ctx.Err()
}

// Changes returns change records after since (Compact is ignored). Unlike the router, it ends no page at the delete of a project's
// folder (server-projects.md §2): the device has to stop there by itself.
func (s *Storage) Changes(ctx context.Context, ns string, since int64, opts contract.ChangesOptions) (contract.ChangesPage, error) {
	if err := s.fail("Changes"); err != nil {
		return contract.ChangesPage{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.mayRead(); err != nil {
		return contract.ChangesPage{}, err
	}
	n := s.ns(ns)
	page := contract.ChangesPage{Head: n.head, Changes: []contract.ChangeRecord{}, NextSince: since}
	limit := limitOr(opts.Limit, contract.PageMax)
	within := contract.NewWithin(opts.Within, s.caseInsensitive(ns))
	read := 0
	for _, rec := range n.log {
		if rec.Seq <= since {
			continue
		}
		if read == limit {
			page.HasMore = true
			break
		}
		read++
		page.NextSince = rec.Seq
		all := len(rec.Items)
		rec.Items = slices.DeleteFunc(slices.Clone(rec.Items), func(it contract.ChangeItem) bool {
			return !within.Has(it.Path, it.Entry == nil || it.Entry.Kind == contract.EntryDir)
		})
		if len(rec.Items) < all {
			rec.Message = nil
		}
		if len(rec.Items) == 0 && opts.Within != nil {
			continue
		}
		for i, item := range rec.Items {
			if item.MovedFrom != nil && !within.Has(*item.MovedFrom, true) {
				rec.Items[i].MovedFrom = nil
			}
			if item.Entry == nil {
				rec.Items[i].WasData = s.wasData(ns, item.Path, rec.Seq)
				continue
			}
			e := s.marked(ns, *item.Entry)
			rec.Items[i].Entry = &e
		}
		page.Changes = append(page.Changes, rec)
	}
	return page, ctx.Err()
}

type change struct {
	item    contract.ChangeItem
	histOp  contract.HistoryOp
	removed *contract.Entry
}

func conflictErr(conflicts []map[string]any) error {
	list := make([]any, len(conflicts))
	for i, c := range conflicts {
		list[i] = c
	}
	return contract.NewError(contract.CodeConflict, "base preconditions failed").WithDetails(map[string]any{"conflicts": list})
}

func baseOK(cur *contract.Entry, b *contract.Base) bool {
	switch {
	case b == nil || b.Any:
		return true
	case b.Absent:
		return cur == nil
	case b.Version != nil:
		return cur != nil && cur.Version == *b.Version
	case b.Etag != "":
		return cur != nil && cur.Etag != nil && *cur.Etag == b.Etag
	}
	return false
}

func subtree(entries map[string]contract.Entry, root string) []string {
	var out []string
	for p := range entries {
		if p == root || strings.HasPrefix(p, root+"/") {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

func itemOp(e contract.Entry) contract.CommitOp {
	if e.Kind == contract.EntryDir {
		return contract.OpMkdir
	}
	return contract.OpPut
}

// Commit applies a commit atomically.
func (s *Storage) Commit(ctx context.Context, ns string, req contract.CommitRequest) (contract.CommitResult, error) {
	if err := s.fail("Commit"); err != nil {
		return contract.CommitResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return contract.CommitResult{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	body, err := contract.Marshal(req)
	if err != nil {
		return contract.CommitResult{}, contract.NewError(contract.CodeBadRequest, err.Error())
	}
	return s.commitLocked(ns, req, string(body), false)
}

func (s *Storage) commitLocked(ns string, req contract.CommitRequest, body string, confirmed bool) (contract.CommitResult, error) {
	if len(req.Changes) == 0 || len(req.Changes) > contract.CommitMaxChanges {
		return contract.CommitResult{}, contract.NewError(contract.CodeInvalidRequest, "changes: 1..commitMaxChanges")
	}
	if err := cmp.Or(signedForm(req.Changes), checkOverlaps(req.Changes), s.checkSigned(req.Changes), s.checkPaths(ns, req)); err != nil {
		return contract.CommitResult{}, err
	}
	key := s.holder.ID + "\n" + ns + "\n" + req.IdempotencyKey
	if rec, ok := s.idem[key]; ok {
		if rec.body != body {
			return contract.CommitResult{}, contract.NewError(contract.CodeIdempotencyMismatch, "")
		}
		return rec.result, nil
	}
	if err := s.checkEpochs(ns, req); err != nil {
		return contract.CommitResult{}, err
	}
	n := s.ns(ns)
	var opts contract.CommitOptions
	if req.Options != nil {
		opts = *req.Options
	}
	force := opts.Force != nil && *opts.Force
	autoParents := opts.AutoParents != nil && *opts.AutoParents
	now := s.now().UnixMilli()
	files, signs := req.Changes, []contract.Change(nil)
	if isSign := func(c contract.Change) bool { return c.Op == contract.OpSign }; slices.ContainsFunc(files, isSign) {
		files = slices.DeleteFunc(slices.Clone(files), isSign)
		signs = slices.DeleteFunc(slices.Clone(req.Changes), func(c contract.Change) bool { return !isSign(c) })
	}
	if err := s.checkLocks(n, files, opts.LockTokens, force, now); err != nil {
		return contract.CommitResult{}, err
	}
	var conflicts []map[string]any
	for _, c := range slices.Concat(files, signs) {
		check := func(p string, b *contract.Base) {
			var cur *contract.Entry
			if e, ok := n.entries[p]; ok {
				cur = &e
			}
			big := (c.Op == contract.OpPut || c.Op == contract.OpMkdir) && s.bigFile(ns, p, c.FromData)
			unseen, gone := s.unseen(n, ns, c, cur)
			if (!baseOK(cur, b) || big || unseen) && !s.shared.unchecked {
				item := map[string]any{"path": p, "expected": b, "current": withoutChunks(cur)}
				if gone != nil {
					item["gone"] = gone
				}
				if big {
					item["data"] = true
				}
				conflicts = append(conflicts, item)
			}
		}
		switch c.Op {
		case contract.OpMove, contract.OpCopy:
			check(c.From, c.Base)
			to := c.ToBase
			if to == nil {
				to = contract.BaseAbsent()
			}
			check(c.To, to)
		default:
			check(c.Path, c.Base)
		}
	}
	if len(conflicts) > 0 {
		return contract.CommitResult{}, conflictErr(conflicts)
	}
	seq := n.head + 1
	work := maps.Clone(n.entries)
	space := strings.HasPrefix(ns, contract.IDPrefixSpace)
	fold := s.caseInsensitive(ns)
	var results []contract.CommitResultItem
	var changes []change
	affected := int64(0)
	for _, c := range files {
		res, ch, err := s.apply(work, c, seq, now, autoParents, fold)
		if err != nil {
			return contract.CommitResult{}, err
		}
		results = append(results, res)
		changes = append(changes, ch...)
		affected += res.Affected
	}
	again, signed, err := s.signAgain(n, work, signs)
	if err != nil {
		return contract.CommitResult{}, err
	}
	results = append(results, again...)
	if affected > contract.CommitMaxAffectedEntries {
		return contract.CommitResult{}, contract.NewError(contract.CodeTooLarge, "the commit touches too many entries").WithDetails(map[string]any{
			"limitName": "commitMaxAffectedEntries", "limit": contract.CommitMaxAffectedEntries, "actual": affected})
	}
	if space {
		if err := s.guard(ns, n, req, body, opts, changes, now, confirmed); err != nil {
			return contract.CommitResult{}, err
		}
	}
	rec := contract.ChangeRecord{Seq: seq, CommittedAt: now, DeviceID: s.holder.ID, DeviceName: s.holder.Name, Message: req.Message}
	for _, ch := range changes {
		rec.Items = append(rec.Items, ch.item)
		n.history[ch.item.Path] = append(n.history[ch.item.Path], contract.HistoryVersion{Seq: seq, Op: ch.histOp,
			Entry: ch.item.Entry, Signed: ch.item.Signed, DeviceID: s.holder.ID, DeviceName: s.holder.Name, CommittedAt: now, Message: req.Message})
		switch {
		case ch.histOp == contract.HistoryDelete && ch.removed != nil:
			n.deleted[ch.item.Path] = contract.DeletedItem{Path: ch.item.Path, DeletedSeq: seq, DeletedAt: now,
				DeviceName: s.holder.Name, LastEntry: *ch.removed, Signed: ch.item.Signed}
		case ch.item.Entry != nil:
			delete(n.deleted, ch.item.Path)
		}
	}
	rec.Items = append(rec.Items, signed...)
	n.keepGone(rec.Items)
	n.entries, n.head = work, seq
	n.log = append(n.log, rec)
	s.committed(ns, rec)
	for i, r := range results {
		results[i].Entry, results[i].Previous = withoutChunks(r.Entry), withoutChunks(r.Previous)
	}
	result := contract.CommitResult{Seq: seq, CommittedAt: now, Results: results}
	s.idem[key] = idemRecord{body: body, result: result}
	return result, nil
}

var sessionIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// agentTop and sessionRows are the agent layout of state.md §13.2 (top level and session rows).
var (
	agentTop = map[string]bool{"sessions": true, "memory": true, "agent-memory": true, "plans": true, "tasks": true,
		"config": true, "tooling": true, "history": true, "conflicts": true}
	sessionRows = map[string]bool{"transcript.jsonl": true, "dir": true, "file-history": true, "uploads": true,
		"scratchpad": true, "dev-mods": true}
)

func changePaths(c contract.Change) []string {
	var out []string
	for _, p := range []string{c.Path, c.From, c.To} {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func agentPathOK(p string) bool {
	segs := strings.Split(p, "/")
	if !agentTop[segs[0]] {
		return false
	}
	if segs[0] != "sessions" || len(segs) == 1 {
		return true
	}
	return sessionIDPattern.MatchString(segs[1]) && (len(segs) == 2 || sessionRows[segs[2]])
}

// validPath applies the path syntax of state.md §5.1.
func validPath(p string) bool {
	if p == "" || len(p) > contract.PathMaxBytes || !utf8.ValidString(p) || !norm.NFC.IsNormalString(p) {
		return false
	}
	for seg := range strings.SplitSeq(p, "/") {
		if seg == "" || seg == "." || seg == ".." || len(seg) > contract.SegmentMaxBytes ||
			strings.ContainsFunc(seg, func(r rune) bool { return r < 0x20 || r == 0x7f || r == '\\' }) {
			return false
		}
	}
	return true
}

// checkPaths applies the path syntax (§5.1), the agent layout (agent namespaces, §13.2) and the
// never-synced list (§10.3, §14.5: every namespace, case-insensitively in case-insensitive spaces;
// neverSyncOverride counts only in spaces).
func (s *Storage) checkPaths(ns string, req contract.CommitRequest) error {
	agent := strings.HasPrefix(ns, contract.IDPrefixAgentNamespace)
	fold := s.caseInsensitive(ns)
	for _, c := range req.Changes {
		for _, p := range changePaths(c) {
			if !validPath(p) {
				return contract.NewError(contract.CodeInvalidPath, p).WithDetails(map[string]any{"path": p})
			}
			if agent && !agentPathOK(p) {
				return contract.NewError(contract.CodeInvalidAgentPath, p).WithDetails(map[string]any{"path": p})
			}
		}
		target := c.Path
		if c.Op == contract.OpMove || c.Op == contract.OpCopy {
			target = c.To
		}
		if c.Op != contract.OpDelete && contract.IsNeverSyncedIn(target, fold) && (agent || !c.NeverSyncOverride) && !s.shared.unchecked {
			return contract.NewError(contract.CodeNeverSyncedPath, target).WithDetails(map[string]any{"path": target})
		}
	}
	return nil
}

// checkOverlaps applies state.md §4.1 as the router does (422 invalid_request, reason
// overlapping_changes): a path appears in at most one change, and no other change lies below a
// recursive delete, a move's source or the target of a move or copy. A delete without recursive
// covers only its own path, so a directory's entries and then the directory are one commit.
func checkOverlaps(changes []contract.Change) error {
	seen := map[string]bool{}
	var paths, subtrees []string
	for _, c := range changes {
		switch c.Op {
		case contract.OpMove, contract.OpCopy:
			paths = append(paths, c.From, c.To)
			subtrees = append(subtrees, c.To)
			if c.Op == contract.OpMove {
				subtrees = append(subtrees, c.From)
			}
		default:
			paths = append(paths, c.Path)
			if c.Op == contract.OpDelete && c.Recursive != nil && *c.Recursive {
				subtrees = append(subtrees, c.Path)
			}
		}
	}
	overlap := false
	for _, p := range paths {
		overlap = overlap || seen[p]
		seen[p] = true
	}
	for _, root := range subtrees {
		for _, p := range paths {
			overlap = overlap || strings.HasPrefix(p, root+"/")
		}
	}
	if !overlap {
		return nil
	}
	return contract.NewError(contract.CodeInvalidRequest, "invalid commit: changes overlapping_changes").
		WithDetails(map[string]any{"field": "changes", "reason": "overlapping_changes"})
}

// checkEpochs fences sessions/<sid>/** writes in agent namespaces (modes.md §5.3 rules a–c, without
// instances; Seen, state.md §13.4).
func (s *Storage) checkEpochs(ns string, req contract.CommitRequest) error {
	if !strings.HasPrefix(ns, contract.IDPrefixAgentNamespace) {
		return nil
	}
	me := s.holder.ID
	for _, c := range req.Changes {
		for _, p := range changePaths(c) {
			segs := strings.SplitN(p, "/", 3)
			if len(segs) < 2 || segs[0] != "sessions" {
				continue
			}
			l, ok := s.shared.leases[segs[1]]
			if seen, says := req.Seen[segs[1]]; says && l.holder == "" && s.shared.sessionsOff && !slices.Contains(s.shared.servers, me) {
				path := "sessions/" + segs[1] + "/transcript.jsonl"
				var cur *contract.Entry
				var stored int64
				if e, here := s.ns(ns).entries[path]; here {
					cur, stored = &e, e.Version
				}
				if stored != seen {
					expected := contract.BaseVersion(seen)
					if seen == 0 {
						expected = contract.BaseAbsent()
					}
					return conflictErr([]map[string]any{{"path": path, "expected": expected, "current": withoutChunks(cur)}})
				}
				continue
			}
			if !ok {
				continue
			}
			writer := l.holder == me || (l.holder == "" && (l.lastHolder == me ||
				(l.epoch == 0 && l.lastHolder == "" && l.registrar == me)))
			if req.Epochs[segs[1]] != l.epoch || !writer {
				var holder any
				if l.holder != "" {
					holder = l.holder
				}
				return contract.NewError(contract.CodeStaleEpoch, segs[1]).WithDetails(map[string]any{
					"sessionId": segs[1], "currentEpoch": l.epoch, "holderDeviceId": holder})
			}
		}
	}
	return nil
}

func isGitPath(p string) bool { return strings.HasPrefix(p, ".git/") || strings.Contains(p, "/.git/") }

// guard holds a commit that carries clientGuard, or whose file and symlink deletes (destination
// subtrees replaced by move or copy included, .git/** excluded), summed with the writer's earlier
// deletes within massDeleteWindowMs, pass max(massDeleteMinFiles, massDeletePercent of the files outside .git).
// A delete paired with a put of the same content by the writer within the window is a move.
func (s *Storage) guard(ns string, n *nsState, req contract.CommitRequest, body string, opts contract.CommitOptions, changes []change, now int64, confirmed bool) error {
	var deleted, puts, sample []string
	for _, ch := range changes {
		if isGitPath(ch.item.Path) {
			continue
		}
		if ch.histOp == contract.HistoryDelete && ch.removed != nil && ch.removed.Kind != contract.EntryDir {
			deleted = append(deleted, ch.removed.ContentID)
			if len(sample) < 20 {
				sample = append(sample, ch.item.Path)
			}
		}
		if e := ch.item.Entry; e != nil && e.Kind != contract.EntryDir && (ch.histOp == contract.HistoryPut || ch.histOp == contract.HistoryCopyIn) {
			puts = append(puts, e.ContentID)
		}
	}
	count := int64(len(deleted))
	wkey := ns + "\n" + s.holder.ID
	gone, put := map[string]int64{}, map[string]int64{}
	tally := func(m deleteMark) {
		for _, id := range m.deleted {
			gone[id]++
		}
		for _, id := range m.puts {
			put[id]++
		}
	}
	// sum is every delete in the window (the count a guard reports); unpaired leaves the moves out
	// (what trips the server threshold).
	sum := count
	var kept []deleteMark
	for _, m := range s.shared.deletes[wkey] {
		if m.at > now-contract.MassDeleteWindowMs {
			kept = append(kept, m)
			tally(m)
			sum += int64(len(m.deleted))
		}
	}
	tally(deleteMark{deleted: deleted, puts: puts})
	var unpaired int64
	for id, k := range gone {
		unpaired += max(0, k-put[id])
	}
	var tracked int64
	for p, e := range n.entries {
		if e.Kind != contract.EntryDir && !isGitPath(p) {
			tracked++
		}
	}
	threshold := max(int64(contract.MassDeleteMinFiles), (int64(contract.MassDeletePercent)*tracked+99)/100)
	_, client := opts.ClientGuard.Get()
	list, _ := s.machines()
	me := s.machine(list)
	own := me != nil && me.Kind == contract.KindComputer && !client // its many deletes wait there, before it signs them (state.md §18.7)
	if confirmed || own || (!client && (count == 0 || unpaired <= threshold)) {
		if count > 0 || len(puts) > 0 {
			s.shared.deletes[wkey] = append(kept, deleteMark{at: now, deleted: deleted, puts: puts})
		}
		return nil
	}
	for _, h := range s.shared.guards {
		if h.ns == ns && h.body == body && h.writer == s.holder && h.conf.State == contract.GuardPending {
			return guardErr(h.conf)
		}
	}
	reason := contract.GuardServerThreshold
	if client {
		reason = contract.GuardClientBatchThreshold
	}
	conf := contract.GuardConfirmation{ConfirmationID: contract.NewID(contract.IDPrefixConfirmation, s.now()), Namespace: ns,
		Principal: contract.Principal{Kind: contract.PrincipalDevice, ID: s.holder.ID, Name: s.holder.Name}, Reason: reason,
		DeleteCount: sum, TrackedCount: tracked, Threshold: threshold, SamplePaths: sample, State: contract.GuardPending,
		CreatedAt: now, ExpiresAt: now + contract.GuardConfirmationTtlDays*86400000}
	s.shared.guards[conf.ConfirmationID] = &heldGuard{conf: conf, ns: ns, body: body, req: req, writer: s.holder}
	return guardErr(conf)
}

func guardErr(conf contract.GuardConfirmation) error {
	details := map[string]any{}
	if b, err := contract.Marshal(conf); err == nil {
		_ = json.Unmarshal(b, &details)
	}
	return contract.NewError(contract.CodeMassDeleteGuard, "the commit deletes too many files and waits for confirmation").WithDetails(details)
}

// foldConflict returns an existing path other than p and skip whose fold equals p's (state.md §5.3).
func foldConflict(work map[string]contract.Entry, p, skip string) string {
	f := strings.ToLower(p)
	for q := range work {
		if q != p && q != skip && strings.ToLower(q) == f {
			return q
		}
	}
	return ""
}

func caseErr(p, existing string) error {
	return contract.NewError(contract.CodeCaseConflict, p).WithDetails(map[string]any{"path": p, "existingPath": existing})
}

func (s *Storage) newEntry(from contract.Entry, p string, seq, now int64) contract.Entry {
	e := from
	e.Path, e.Version, e.CommittedAt, e.DeviceID, e.DeviceName = p, seq, now, s.holder.ID, s.holder.Name
	return e
}

func (s *Storage) parents(work map[string]contract.Entry, p string, seq, now int64, auto, fold bool) ([]change, error) {
	dir := path.Dir(p)
	if dir == "." {
		return nil, nil
	}
	if e, ok := work[dir]; ok {
		if e.Kind != contract.EntryDir {
			return nil, contract.NewError(contract.CodeParentNotDir, dir+" is not a directory").WithDetails(map[string]any{"path": p, "blockingPath": dir})
		}
		return nil, nil
	}
	if !auto {
		return nil, contract.NewError(contract.CodeParentMissing, dir).WithDetails(map[string]any{"path": p})
	}
	if q := foldConflict(work, dir, ""); fold && q != "" {
		return nil, caseErr(dir, q)
	}
	out, err := s.parents(work, dir, seq, now, auto, fold)
	if err != nil {
		return nil, err
	}
	e := s.newEntry(contract.Entry{Kind: contract.EntryDir, MtimeMs: now}, dir, seq, now)
	work[dir] = e
	return append(out, change{item: contract.ChangeItem{Path: dir, Op: contract.OpMkdir, Entry: &e}, histOp: contract.HistoryMkdir}), nil
}

func (s *Storage) apply(work map[string]contract.Entry, c contract.Change, seq, now int64, auto, fold bool) (contract.CommitResultItem, []change, error) {
	res := contract.CommitResultItem{Op: c.Op, Path: c.Path}
	var out []change
	prev := func(p string) *contract.Entry {
		if e, ok := work[p]; ok {
			return &e
		}
		return nil
	}
	switch c.Op {
	case contract.OpPut, contract.OpMkdir:
		old := prev(c.Path)
		isDir := c.Op == contract.OpMkdir
		if old != nil && (old.Kind == contract.EntryDir) != isDir {
			return res, nil, contract.NewError(contract.CodeConflict, "cannot replace a directory by a file or vice versa").WithDetails(map[string]any{"path": c.Path})
		}
		if q := foldConflict(work, c.Path, ""); old == nil && fold && q != "" {
			return res, nil, caseErr(c.Path, q)
		}
		ps, err := s.parents(work, c.Path, seq, now, auto, fold)
		if err != nil {
			return res, nil, err
		}
		out = append(out, ps...)
		e := contract.Entry{Kind: contract.EntryDir, Signed: c.Signed}
		if c.MtimeMs != nil {
			e.MtimeMs = *c.MtimeMs
		}
		if !isDir {
			e.Kind, e.Chunks, e.CRC32, e.ContentID, e.Target, e.ConflictOf = c.Kind, c.Chunks, c.CRC32, c.ContentID, c.Target, c.ConflictOf
			e.NeverSyncOverride, e.Result, e.Cut, e.Wal = c.NeverSyncOverride, c.Result, c.Cut, c.Wal
			if c.BytesFrom != s.holder.ID || c.Signed != nil {
				e.BytesFrom = c.BytesFrom
			}
			if c.Size != nil {
				e.Size = *c.Size
			}
			if c.Exec != nil {
				e.Exec = *c.Exec
			}
			etag := contract.ETag(c.ContentID)
			e.Etag = &etag
		}
		e = s.newEntry(e, c.Path, seq, now)
		work[c.Path] = e
		hist := contract.HistoryPut
		if isDir {
			hist = contract.HistoryMkdir
		}
		out = append(out, change{item: contract.ChangeItem{Path: c.Path, Op: itemOp(e), Entry: &e}, histOp: hist})
		res.Entry, res.Previous, res.Affected = &e, old, 1
	case contract.OpDelete:
		old := prev(c.Path)
		if old == nil {
			return res, nil, contract.NewError(contract.CodeNotFound, c.Path).WithDetails(map[string]any{"path": c.Path})
		}
		paths := subtree(work, c.Path)
		recursive := c.Recursive != nil && *c.Recursive
		if len(paths) > 1 && !recursive {
			return res, nil, contract.NewError(contract.CodeDirNotEmpty, c.Path).WithDetails(map[string]any{"path": c.Path})
		}
		// A recursive delete with seenSeq leaves the entries written after it and the directories
		// above them (state.md §4.1); kept lists those with nothing that stays below (§4.3).
		stay, above := map[string]bool{}, map[string]bool{}
		if recursive && c.SeenSeq != nil {
			for _, p := range paths {
				if work[p].Version <= *c.SeenSeq {
					continue
				}
				for a := p; !stay[a]; a = path.Dir(a) {
					stay[a] = true
					if a == c.Path {
						break
					}
					above[path.Dir(a)] = true
				}
			}
		}
		var kept []string
		for _, p := range paths {
			if stay[p] {
				if !above[p] {
					kept = append(kept, p)
				}
				continue
			}
			removed := work[p]
			delete(work, p)
			item := contract.ChangeItem{Path: p, Op: contract.OpDelete}
			if p == c.Path {
				item.Signed = c.Signed
			}
			out = append(out, change{item: item, histOp: contract.HistoryDelete, removed: &removed})
			res.Affected++
		}
		res.Previous = old
		if len(kept) > 0 {
			res.Entry = old
			res.Kept = &contract.KeptEntries{Count: int64(len(kept)), Paths: kept[:min(len(kept), contract.KeptPathsMax)]}
		}
	case contract.OpMove, contract.OpCopy:
		old := prev(c.From)
		if old == nil {
			return res, nil, contract.NewError(contract.CodeNotFound, c.From).WithDetails(map[string]any{"path": c.From})
		}
		if c.To == c.From || strings.HasPrefix(c.To, c.From+"/") {
			return res, nil, contract.NewError(contract.CodeInvalidRequest, "destination inside source")
		}
		ps, err := s.parents(work, c.To, seq, now, auto, fold)
		if err != nil {
			return res, nil, err
		}
		out = append(out, ps...)
		replaced := prev(c.To)
		skip := ""
		if c.Op == contract.OpMove {
			skip = c.From
		}
		if q := foldConflict(work, c.To, skip); replaced == nil && fold && q != "" {
			return res, nil, caseErr(c.To, q)
		}
		for _, p := range subtree(work, c.To) {
			removed := work[p]
			delete(work, p)
			out = append(out, change{item: contract.ChangeItem{Path: p, Op: contract.OpDelete}, histOp: contract.HistoryDelete, removed: &removed})
		}
		paths := subtree(work, c.From)
		for _, p := range paths {
			src := work[p]
			np := c.To + strings.TrimPrefix(p, c.From)
			e := s.newEntry(src, np, seq, now)
			if c.Op == contract.OpMove && c.MtimeMs != nil && p == c.From {
				e.MtimeMs = *c.MtimeMs
			}
			work[np] = e
			from := p
			item := contract.ChangeItem{Path: np, Op: itemOp(e), Entry: &e}
			hist := contract.HistoryCopyIn
			if c.Op == contract.OpMove {
				delete(work, p)
				item.MovedFrom = &from
				hist = contract.HistoryMoveIn
				out = append(out, change{item: contract.ChangeItem{Path: p, Op: contract.OpDelete}, histOp: contract.HistoryMoveOut})
			}
			out = append(out, change{item: item, histOp: hist})
		}
		e := work[c.To]
		res.Path, res.Entry, res.Previous, res.Affected = c.To, &e, replaced, int64(len(paths))
	default:
		return res, nil, contract.NewError(contract.CodeInvalidRequest, fmt.Sprintf("unknown op %q", c.Op))
	}
	return res, out, nil
}

func overlaps(a string, aInf bool, b string, bInf bool) bool {
	return a == b || (aInf && (a == "" || strings.HasPrefix(b, a+"/"))) || (bInf && (b == "" || strings.HasPrefix(a, b+"/")))
}

func (s *Storage) checkLocks(n *nsState, changes []contract.Change, tokens []string, force bool, now int64) error {
	for _, l := range n.locks {
		if l.ExpiresAt <= now || l.Informational || force || l.Holder == s.holder || (l.Token != nil && slices.Contains(tokens, *l.Token)) {
			continue
		}
		for _, c := range changes {
			for _, p := range []string{c.Path, c.From, c.To} {
				if p != "" && overlaps(l.Path, l.Depth == contract.DepthInfinity, p, true) {
					hidden := l
					hidden.Token = nil
					return contract.NewError(contract.CodeLocked, p).WithDetails(map[string]any{"path": p, "lock": hidden})
				}
			}
		}
	}
	return nil
}

// Locks lists active locks under prefix; tokens of other holders are hidden.
func (s *Storage) Locks(ctx context.Context, ns, prefix string) ([]contract.Lock, error) {
	if err := s.fail("Locks"); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().UnixMilli()
	out := []contract.Lock{}
	for _, id := range slices.Sorted(maps.Keys(s.ns(ns).locks)) {
		l := s.ns(ns).locks[id]
		if l.ExpiresAt > now && strings.HasPrefix(l.Path, prefix) {
			if l.Holder != s.holder {
				l.Token = nil
			}
			out = append(out, l)
		}
	}
	return out, ctx.Err()
}

func uuidV4() string {
	var b [16]byte
	if _, err := io.ReadFull(rand.Reader, b[:]); err != nil {
		panic(err)
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// AcquireLock takes an advisory lock for this device (state.md §11.2 compatibility).
func (s *Storage) AcquireLock(ctx context.Context, ns string, req contract.CreateLockRequest) (contract.Lock, error) {
	if err := s.fail("AcquireLock"); err != nil {
		return contract.Lock{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.ns(ns)
	now := s.now()
	depth, scope := req.Depth, req.Scope
	if depth == "" {
		depth = contract.DepthZero
	}
	if scope == "" {
		scope = contract.LockExclusive
	}
	informational := req.Reason == contract.LockReasonEditing || (req.Informational != nil && *req.Informational)
	timeout := int64(contract.FileLockDefaultTtlS)
	if req.TimeoutS != nil {
		timeout = min(*req.TimeoutS, contract.FileLockMaxTtlS)
	}
	if !informational {
		for _, l := range n.locks {
			if l.ExpiresAt > now.UnixMilli() && !l.Informational &&
				overlaps(l.Path, l.Depth == contract.DepthInfinity, req.Path, depth == contract.DepthInfinity) &&
				(l.Scope == contract.LockExclusive || scope == contract.LockExclusive) {
				hidden := l
				hidden.Token = nil
				return contract.Lock{}, contract.NewError(contract.CodeLocked, req.Path).WithDetails(map[string]any{"lock": hidden})
			}
		}
	}
	token := "urn:uuid:" + uuidV4()
	var baseEtag *string
	if e, ok := n.entries[req.Path]; ok && e.Etag != nil {
		v := *e.Etag
		baseEtag = &v
	}
	l := contract.Lock{LockID: contract.NewID(contract.IDPrefixLock, now), Token: &token, Namespace: ns, Path: req.Path,
		Depth: depth, Scope: scope, Kind: contract.LockAdvisory, Reason: req.Reason, Informational: informational,
		Holder: s.holder, TimeoutS: timeout, CreatedAt: now.UnixMilli(), ExpiresAt: now.UnixMilli() + timeout*1000,
		BaseEtag: baseEtag}
	n.locks[l.LockID] = l
	return l, ctx.Err()
}

func (s *Storage) ownLock(ns, lockID string) (*nsState, contract.Lock, error) {
	n := s.ns(ns)
	l, ok := n.locks[lockID]
	if !ok || l.ExpiresAt <= s.now().UnixMilli() {
		return n, l, contract.NewError(contract.CodeNotFound, lockID)
	}
	if l.Holder != s.holder {
		return n, l, contract.NewError(contract.CodeForbidden, "not the holder")
	}
	return n, l, nil
}

// RefreshLock extends one of this device's locks.
func (s *Storage) RefreshLock(ctx context.Context, ns, lockID string, req contract.RefreshLockRequest) (contract.Lock, error) {
	if err := s.fail("RefreshLock"); err != nil {
		return contract.Lock{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n, l, err := s.ownLock(ns, lockID)
	if err != nil {
		return contract.Lock{}, err
	}
	if req.TimeoutS != nil {
		l.TimeoutS = min(*req.TimeoutS, contract.FileLockMaxTtlS)
	}
	l.ExpiresAt = s.now().UnixMilli() + l.TimeoutS*1000
	n.locks[lockID] = l
	return l, ctx.Err()
}

// ReleaseLock deletes one of this device's locks; devices cannot force.
func (s *Storage) ReleaseLock(ctx context.Context, ns, lockID string, force bool) error {
	if err := s.fail("ReleaseLock"); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if force {
		return contract.NewError(contract.CodeForbidden, "force needs an owner principal")
	}
	n, _, err := s.ownLock(ns, lockID)
	if err != nil {
		return err
	}
	delete(n.locks, lockID)
	return ctx.Err()
}

// History returns the versions of a path, newest first.
func (s *Storage) History(ctx context.Context, ns string, opts contract.HistoryOptions) (contract.HistoryPage, error) {
	if err := s.fail("History"); err != nil {
		return contract.HistoryPage{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	versions := s.ns(ns).history[opts.Path]
	page := contract.HistoryPage{Versions: []contract.HistoryVersion{}}
	limit := limitOr(opts.Limit, contract.HistoryPageMax)
	for i := len(versions) - 1; i >= 0; i-- {
		v := versions[i]
		if opts.BeforeSeq > 0 && v.Seq >= opts.BeforeSeq {
			continue
		}
		if len(page.Versions) == limit {
			next := page.Versions[len(page.Versions)-1].Seq
			page.NextBeforeSeq = &next
			break
		}
		v.Entry = withoutChunks(v.Entry)
		page.Versions = append(page.Versions, v)
	}
	return page, ctx.Err()
}

// withoutChunks is e as the router lists it: in the history, in a conflict and in the answer to a commit.
func withoutChunks(e *contract.Entry) *contract.Entry {
	if e == nil {
		return nil
	}
	out := *e
	out.Chunks = nil
	return &out
}

// EntryAt is the entry at p, with its chunks, as it was right after commit atSeq.
func (s *Storage) EntryAt(ctx context.Context, ns, p string, atSeq int64) (contract.Entry, error) {
	if err := s.fail("EntryAt"); err != nil {
		return contract.Entry{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.mayRead(); err != nil {
		return contract.Entry{}, err
	}
	versions := s.ns(ns).history[p]
	for i := len(versions) - 1; i >= 0; i-- {
		if v := versions[i]; v.Seq <= atSeq && v.Entry != nil {
			return *v.Entry, ctx.Err()
		} else if v.Seq <= atSeq {
			break
		}
	}
	return contract.Entry{}, contract.NewError(contract.CodeNotFound, fmt.Sprintf("%s at %d", p, atSeq))
}

// Restore puts back the version of a file at seq (to req.To when set) as a new commit.
func (s *Storage) Restore(ctx context.Context, ns string, req contract.RestoreRequest) (contract.CommitResult, error) {
	if err := s.fail("Restore"); err != nil {
		return contract.CommitResult{}, err
	}
	s.mu.Lock()
	if _, on := s.machines(); on {
		s.mu.Unlock()
		return contract.CommitResult{}, forbidden("list") // nobody's route (auth.md §13.2)
	}
	var found *contract.Entry
	for _, v := range s.ns(ns).history[req.Path] {
		if v.Seq <= req.Seq && v.Entry != nil {
			found = v.Entry
		}
	}
	s.mu.Unlock()
	if found == nil || found.Kind == contract.EntryDir {
		return contract.CommitResult{}, contract.NewError(contract.CodeNotFound, fmt.Sprintf("%s at %d", req.Path, req.Seq))
	}
	to := req.Path
	if req.To != "" {
		to = req.To
	}
	base := req.Base
	if base == nil {
		base = contract.BaseAny()
	}
	size, exec := found.Size, found.Exec
	put := contract.Change{Op: contract.OpPut, Path: to, Base: base, Kind: found.Kind, Size: &size, Chunks: found.Chunks,
		CRC32: found.CRC32, ContentID: found.ContentID, Exec: &exec, MtimeMs: &found.MtimeMs, Target: found.Target,
		BytesFrom: cmp.Or(found.BytesFrom, found.DeviceID)}
	auto := true
	return s.Commit(ctx, ns, contract.CommitRequest{IdempotencyKey: req.IdempotencyKey, Changes: []contract.Change{put},
		Options: &contract.CommitOptions{AutoParents: &auto}})
}

// Deleted lists recently deleted paths under prefix.
func (s *Storage) Deleted(ctx context.Context, ns string, opts contract.DeletedOptions) (contract.DeletedPage, error) {
	if err := s.fail("Deleted"); err != nil {
		return contract.DeletedPage{}, err
	}
	if strings.HasSuffix(opts.Prefix, "/") {
		return contract.DeletedPage{}, contract.Errorf(contract.CodeInvalidPath, "prefix %q", opts.Prefix)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	page := contract.DeletedPage{Items: []contract.DeletedItem{}}
	n := s.ns(ns)
	for _, p := range slices.Sorted(maps.Keys(n.deleted)) {
		in := opts.Prefix == "" || p == opts.Prefix || strings.HasPrefix(p, opts.Prefix+"/")
		if in && (opts.Cursor == "" || p > opts.Cursor) {
			it := n.deleted[p]
			if !opts.Chunks {
				it.LastEntry = *withoutChunks(&it.LastEntry)
			}
			page.Items = append(page.Items, it)
		}
	}
	slices.SortStableFunc(page.Items, func(a, b contract.DeletedItem) int { return cmp.Compare(b.DeletedSeq, a.DeletedSeq) }) // as the router
	return page, ctx.Err()
}
