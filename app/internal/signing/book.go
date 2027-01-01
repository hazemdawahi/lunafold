package signing

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// Book is what a machine knows of the others. It is safe for use by several goroutines.
type Book interface {
	// Me is this machine's id; "" while it is on no list.
	Me() string
	// List is the newest list that was taken; one with N 0: none.
	List() contract.MachineList
	// Take takes the lists that follow the one here (trust.md §3.2). An error leaves what is known.
	Take(lists []contract.Signed) error
	// Sign signs text for this machine with its day key.
	Sign(purpose contract.SignedPurpose, text string) (contract.Signed, error)
	// Check gives the machine that signed s, with its rights. A list is checked by Take alone.
	Check(purpose contract.SignedPurpose, s contract.Signed) (contract.Machine, error)
	// SignChange signs an entry over what had the stamp before; 0: nothing was known there. A delete is an entry with its
	// path and the kind "gone".
	SignChange(ns string, e contract.Entry, before int64) (contract.ChangeSigned, error)
	// CheckChange gives the machine that made a change (trust.md §3.6, 1 to 4). Its stamps are for the caller to compare.
	CheckChange(ns string, e contract.Entry, s contract.ChangeSigned) (contract.Machine, error)
}

// Asker gives the owner's yes on this computer (runtime/yes). It returns when he answered.
type Asker interface {
	Yes(ctx context.Context, purpose contract.SignedPurpose, text string) (contract.Signed, error)
}

// Disk is the Book of this machine, in the folder trust of its state folder. Several processes may use one folder: each
// sees a new list at its next question.
type Disk struct {
	stateDir, dir string
	// Hub is asked by Fresh, which only the hub's word cannot do harm with: what it gives is checked like all else.
	Hub Hub
	// Now is the clock; nil: the system's.
	Now func() time.Time

	// Folders is where the workspace lies on this computer, by the id of the space. It goes into each list that is made here
	// (trust.md §11.2); nil: what the list has stays.
	Folders map[string]string

	mu  sync.Mutex
	was *state
	two bool // the hub has another list than this machine: what the last Fresh saw

	refused atomic.Bool // the hub gives this machine no token, though its list names it: what the Keeper saw
}

var (
	_ Book                = (*Disk)(nil)
	_ contract.ChangeBook = (*Disk)(nil)
)

// Open is the Book of the machine with that state folder. It reads and makes nothing yet.
func Open(stateDir string) *Disk { return &Disk{stateDir: stateDir, dir: Dir(stateDir)} }

func (d *Disk) path(name string) string { return filepath.Join(d.dir, name) }

// kept is lists.json (trust.md §10.1).
type kept struct {
	V         int    `json:"v"`
	Workspace string `json:"workspace"`
	Me        string `json:"me"`
	// Lists are those that this machine took, the oldest first.
	Lists []contract.Signed `json:"lists"`
	// Unsent is the number of the first one, made on this computer, that the hub has not taken yet; 0: it has them all.
	Unsent int64 `json:"unsent,omitempty"`
	// Had is the number of the newest list that the hub had once, when it says that it lost some: none takes the place of those.
	Had int64 `json:"had,omitempty"`
	// Dropped are the machines that were taken off here. It only grows, whatever becomes of Lists.
	Dropped []dropped `json:"dropped,omitempty"`
	// Undone are lists of this computer that went nowhere, until the person has heard of it.
	Undone []Undone `json:"undone,omitempty"`
}

const keptVersion = 1

// unsent is where the lists begin that the hub has not taken; the length when it has them all.
func (k *kept) unsent() int {
	if i := slices.IndexFunc(k.Lists, func(l contract.Signed) bool { return k.Unsent != 0 && l.List >= k.Unsent }); i > 0 {
		return i
	}
	return len(k.Lists)
}

// state is what the two files said. Nobody changes one after it was made.
type state struct {
	files [2]os.FileInfo // lists.json and key, nil: not there
	kept  kept
	chain []chained
	key   ed25519.PrivateKey
	me    string
	place int
	// here is the newest list without the machines that were taken off here: whoever may count.
	here contract.MachineList
}

func (s *state) last() chained {
	if len(s.chain) == 0 {
		return chained{}
	}
	return s.chain[len(s.chain)-1]
}

// ended says whether a day key stood in a list and does not stand in the newest one.
func (s *state) ended(day string) bool {
	has := func(c chained) bool { return byDay(c.MachineList, day) != "" }
	return slices.ContainsFunc(s.chain, has) && !has(s.last())
}

func byDay(l contract.MachineList, day string) string {
	for _, m := range l.Machines {
		if m.Day == day {
			return m.ID
		}
	}
	return ""
}

// load is what the files say now. They are read again only when one of them is another one. An error means that nothing
// signed may be used and nothing signed: it never means that there is no list.
func (d *Disk) load() (*state, error) {
	var files [2]os.FileInfo
	for i, p := range []string{d.path(listsFile), dayPath(d.stateDir)} {
		info, err := os.Stat(p)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, unreadable(p)
		}
		if err == nil {
			files[i] = info
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.was != nil && sameFile(files[0], d.was.files[0]) && sameFile(files[1], d.was.files[1]) {
		return d.was, nil
	}
	s, err := d.read()
	if err != nil {
		return nil, err
	}
	s.files = files // looked at before reading: a file that changed meanwhile is read once more at the next question
	d.was = s
	return s, nil
}

func sameFile(a, b os.FileInfo) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

func (d *Disk) read() (*state, error) {
	s := &state{}
	var err error
	if s.key, err = readDay(dayPath(d.stateDir)); err != nil {
		return nil, err
	}
	b, err := ownfile.Read(d.path(listsFile))
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil || json.Unmarshal(b, &s.kept) != nil {
		return nil, unreadable(d.path(listsFile))
	}
	if s.kept.V > keptVersion {
		return nil, ErrUpdate
	}
	if s.kept.V != keptVersion || len(s.kept.Lists) == 0 && len(s.kept.Dropped) == 0 {
		return nil, unreadable(d.path(listsFile))
	}
	for _, l := range s.kept.Lists {
		c, _, err := readList(s.kept.Workspace, l)
		if err != nil {
			return nil, unreadable(d.path(listsFile))
		}
		s.chain = append(s.chain, c)
	}
	s.here = s.last().MachineList
	s.here.Machines = without(s.here.Machines, s.kept.Dropped)
	// Begin was cut after its list was on the disk: the new keys count, and take the place of the old ones now.
	if m, on := find(s.last().MachineList, s.kept.Me); on && (s.key == nil || m.Day != public(s.key)) {
		if key, err := readDay(newOf(dayPath(d.stateDir))); err != nil {
			return nil, err
		} else if key != nil && m.Day == public(key) {
			if err := takeNew(d.stateDir); err != nil {
				return nil, err
			}
			s.key = key
		}
	}
	if s.key != nil {
		s.me = byDay(s.here, public(s.key))
	}
	s.place = placeOf(s.chain, s.me)
	return s, nil
}

// placeOf is how many machines came onto these lists before the one with this id.
func placeOf(chain []chained, id string) int {
	before := map[string]bool{}
	for _, l := range chain {
		for _, m := range l.Machines {
			if m.ID == id {
				return len(before)
			}
			before[m.ID] = true
		}
	}
	return 0 // on none it signs nothing
}

// lock keeps the other processes of this machine from writing here.
func (d *Disk) lock() (unlock func(), err error) {
	if err := config.PrivateDir(d.dir); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(d.path(lockFile), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := flock(f); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

// save writes k, whole or not at all. Nothing here counts before it is on the disk.
func (d *Disk) save(k kept) error {
	k.V = keptVersion
	b, err := json.Marshal(k)
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(d.path(listsFile), b, 0o600)
}

func (d *Disk) now() int64 {
	if d.Now != nil {
		return d.Now().UnixMilli()
	}
	return time.Now().UnixMilli()
}

// Me is "" as well when a file of the folder cannot be read: Problem says so.
func (d *Disk) Me() string {
	s, err := d.load()
	if err != nil {
		return ""
	}
	return s.me
}

func (d *Disk) List() contract.MachineList {
	s, err := d.load()
	if err != nil {
		return contract.MachineList{}
	}
	return s.here
}

func (d *Disk) Place() int {
	s, err := d.load()
	if err != nil {
		return 0 // nothing can be signed then
	}
	return s.place
}

// Workspace is the id that every signature here is for; "" without a list.
func (d *Disk) Workspace() string {
	s, err := d.load()
	if err != nil {
		return ""
	}
	return s.kept.Workspace
}

// Begun says whether this machine ever had a list, also one that cannot be read now. Then no word of the hub alone takes
// anything away here.
func (d *Disk) Begun() bool {
	s, err := d.load()
	return err != nil || len(s.chain) > 0
}

// Removed: this machine was on a list, and the newest one that it took does not name it. Only a signed list says so, or the
// owner's own computer over SSH (RenewKeys).
func (d *Disk) Removed() bool {
	s, err := d.load()
	return err == nil && s.kept.Me != "" && len(s.chain) > 0 && !slices.ContainsFunc(s.here.Machines, func(m contract.Machine) bool { return m.ID == s.kept.Me })
}

// Problem is the one thing about the keys and the lists that a person has to know, for `lunafold status`; nil: none.
func (d *Disk) Problem() error {
	s, err := d.load()
	switch {
	case err != nil:
		return err
	case s.me == "":
		return ErrNoList
	case d.twoLists():
		return ErrTwoLists
	}
	return nil
}

func (d *Disk) twoLists() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.two
}

// mine is what the files say, for a machine that is on its newest list. Any other one refuses everything.
func (d *Disk) mine() (*state, error) {
	s, err := d.load()
	if err == nil && s.me == "" {
		err = ErrNoList
	}
	return s, err
}

// Bytes is the head and the bytes that a signature of this machine over text covers, for the day key and for the yes key.
// A list has its own number in front, everything else that of the newest list here.
func (d *Disk) Bytes(purpose contract.SignedPurpose, text string) (contract.SignedHead, []byte, error) {
	s, err := d.mine()
	if err != nil {
		return contract.SignedHead{}, nil, err
	}
	h, err := s.head(purpose, text)
	if err != nil {
		return h, nil, err
	}
	raw, err := contract.SignedBytes(purpose, s.kept.Workspace, h, text)
	return h, raw, err
}

// now is the head of what this machine signs. It names the newest list that the hub has taken: nobody else could check one
// that counts here alone (trust.md §2.1).
func (s *state) now() contract.SignedHead {
	at := s.chain[s.kept.unsent()-1]
	return contract.SignedHead{Format: contract.SignedFormat, By: s.me, List: at.N, Chain: contract.ListChain(at.hash)}
}

func (s *state) head(purpose contract.SignedPurpose, text string) (contract.SignedHead, error) {
	if purpose != contract.PurposeList {
		return s.now(), nil
	}
	h := contract.SignedHead{Format: contract.SignedFormat, By: s.me}
	var l struct {
		N int64 `json:"n"`
	}
	err := json.Unmarshal([]byte(text), &l)
	h.List = l.N
	return h, err
}

func (d *Disk) Sign(purpose contract.SignedPurpose, text string) (contract.Signed, error) {
	s, err := d.mine()
	if err != nil {
		return contract.Signed{}, err
	}
	if purpose == contract.PurposeList {
		return contract.Signed{}, ErrMayNot // every list needs a yes (trust.md §3.3)
	}
	h, err := s.head(purpose, text)
	if err != nil {
		return contract.Signed{}, err
	}
	return signText(s.key, contract.WithDay, purpose, s.kept.Workspace, h, text)
}

// Beside puts the day key's signature beside a passkey's yes (trust.md §2.1). s has its head, its text and Yes already.
func (d *Disk) Beside(purpose contract.SignedPurpose, s contract.Signed) (contract.Signed, error) {
	m, err := d.mine()
	if err != nil {
		return s, err
	}
	raw, err := contract.SignedBytes(purpose, m.kept.Workspace, s.SignedHead, s.Text)
	if err != nil {
		return s, err
	}
	s.Sig = b64.EncodeToString(ed25519.Sign(m.key, raw))
	return s, nil
}

// signerOf gives the machine of the list that a head names.
func (s *state) signerOf(h contract.SignedHead) (contract.Machine, error) {
	if err := known(h); err != nil {
		return contract.Machine{}, err
	}
	other := func(c chained) bool { return c.N == h.List && contract.ListChain(c.hash) != h.Chain }
	if h.List > s.last().N || slices.ContainsFunc(s.chain, other) {
		return contract.Machine{}, ErrNewerList
	}
	m, ok := find(s.here, h.By)
	if !ok {
		return m, ErrNotOnList
	}
	return m, nil
}

func (d *Disk) Check(purpose contract.SignedPurpose, sg contract.Signed) (contract.Machine, error) {
	return d.CheckLeft(purpose, sg, nil)
}

// CheckLeft is Check, also for a machine of ids that is on the newest list no more: it has the kind and the keys that the last list with it
// says. It is for the values that a machine sealed before the person lost it (contract.LostSince), and never for a command.
func (d *Disk) CheckLeft(purpose contract.SignedPurpose, sg contract.Signed, ids []string) (contract.Machine, error) {
	s, err := d.mine()
	if err != nil {
		return contract.Machine{}, err
	}
	m, err := s.signerOf(sg.SignedHead)
	if errors.Is(err, ErrNotOnList) && slices.Contains(ids, sg.By) {
		if purpose != contract.PurposeValues {
			return contract.Machine{}, ErrMayNot
		}
		m, err = s.ever(sg.By), nil
	}
	if err != nil {
		return contract.Machine{}, err
	}
	with := contract.WithDay
	switch purpose {
	case contract.PurposeStart, contract.PurposeStop, contract.PurposeValues:
		if m.Kind != contract.KindComputer {
			return contract.Machine{}, ErrMayNot
		}
	case contract.PurposeDeletes, contract.PurposeHere:
		with = contract.WithYes
	case contract.PurposeAnswer, contract.PurposeJobs, contract.PurposeJoinReady:
	default: // a list is for Take, a change for CheckChange, and the others are no signature between machines
		return contract.Machine{}, ErrMayNot
	}
	if sg.With != with {
		return contract.Machine{}, ErrMayNot
	}
	raw, err := contract.SignedBytes(purpose, s.kept.Workspace, sg.SignedHead, sg.Text)
	if err != nil {
		return contract.Machine{}, ErrSignature
	}
	if err := verifySigner(m, raw, sg); err != nil {
		return contract.Machine{}, err
	}
	return m, nil
}

func (d *Disk) SignChange(ns string, e contract.Entry, before int64) (contract.ChangeSigned, error) {
	now := min(d.now(), contract.StampClockMaxMs)
	stamp := now
	if stamp <= before {
		stamp = before + 1 + now%1000 // so two clocks behind do not make one number (state.md §18.1)
	}
	return d.SignChangeAt(ns, e, before, stamp)
}

// SignChangeAt is SignChange with the stamp of the caller: a database and its -wal have one.
func (d *Disk) SignChangeAt(ns string, e contract.Entry, before, stamp int64) (contract.ChangeSigned, error) {
	s, err := d.mine()
	if err != nil {
		return contract.ChangeSigned{}, err
	}
	c, err := changeOf(ns, e, before, stamp)
	if err != nil {
		return contract.ChangeSigned{}, err
	}
	out := contract.ChangeSigned{
		SignedHead: s.now(), Before: c.Before, Stamp: c.Stamp,
	}
	raw, err := c.Bytes(s.kept.Workspace, out.SignedHead)
	if err != nil {
		return contract.ChangeSigned{}, err
	}
	out.Sig = b64.EncodeToString(ed25519.Sign(s.key, raw))
	return out, nil
}

func (d *Disk) CheckChange(ns string, e contract.Entry, sg contract.ChangeSigned) (contract.Machine, error) {
	s, err := d.mine()
	if err != nil {
		return contract.Machine{}, err
	}
	m, err := s.signerOf(sg.SignedHead)
	if err != nil {
		return contract.Machine{}, err
	}
	if m.Kind != contract.KindComputer && (m.Files != contract.FilesAll || e.NeverSyncOverride || !strings.HasPrefix(ns, "spc_")) {
		return contract.Machine{}, ErrMayNot
	}
	if m.Kind == contract.KindServer && sg.Stamp > 2*contract.StampClockMaxMs {
		return contract.Machine{}, ErrMayNot // else a server could lock a path with a number that nobody gets above
	}
	c, err := changeOf(ns, e, sg.Before, sg.Stamp)
	if err != nil {
		return contract.Machine{}, err
	}
	raw, err := c.Bytes(s.kept.Workspace, sg.SignedHead)
	if err != nil {
		return contract.Machine{}, ErrSignature
	}
	if err := verify(m.Day, raw, sg.Sig); err != nil {
		return contract.Machine{}, err
	}
	return m, nil
}

// Begin makes lists the ones that this machine follows, in the place of any others. The caller vouches for the first of
// them: this computer made it, both computers showed the same number, the recovery code signed it, or it came over the
// owner's own SSH (trust.md §4). The others follow it, and the last one names this machine's day key. Nothing that only
// the hub says may lead here.
func (d *Disk) Begin(workspace string, lists ...contract.Signed) error {
	unlock, err := d.lock()
	if err != nil {
		return err
	}
	defer unlock()
	s, err := d.load()
	if err != nil {
		return err
	}
	key, seal := s.key, sealPath(d.stateDir)
	fresh, err := readDay(newOf(dayPath(d.stateDir)))
	if err != nil {
		return err
	}
	if key == nil && fresh == nil || len(lists) == 0 || !isID("dep_", workspace) {
		return ErrNoList
	}
	c, err := first(workspace, lists[0])
	if err != nil {
		return err
	}
	chain, off := []chained{c}, s.kept.Dropped
	for _, l := range lists[1:] {
		if c, err = follow(workspace, chain, l); err != nil {
			return err
		}
		off = drop(off, chain[len(chain)-1], c)
		chain = append(chain, c)
	}
	if fresh != nil && byDay(c.MachineList, public(fresh)) != "" {
		key, seal = fresh, newOf(seal)
	} else if key == nil {
		return ErrNotOnList
	}
	sealed, err := readSeal(seal)
	if err != nil {
		return err
	}
	me := byDay(c.MachineList, public(key))
	if m, _ := find(c.MachineList, me); me == "" || m.Seal != sealed {
		return ErrNotOnList
	}
	if me == s.me && s.kept.Workspace == workspace && slices.ContainsFunc(s.chain, func(o chained) bool { return o.hash == c.hash }) {
		if m, _ := find(c.MachineList, me); m.Kind == contract.KindServer && c.hash != s.last().hash {
			return ErrOlder
		}
		return nil // it is here already, and maybe a newer one
	}
	for _, o := range off {
		if slices.ContainsFunc(c.Machines, o.is) {
			return &DroppedError{o.Name}
		}
	}
	if err := d.save(kept{Workspace: workspace, Me: me, Lists: lists, Dropped: off}); err != nil {
		return err
	}
	d.mu.Lock()
	d.two = false // that was about the lists of before
	d.mu.Unlock()
	_, err = d.load() // the new keys take the place of the old ones
	return err
}

func (d *Disk) Take(lists []contract.Signed) error { return d.take(lists, false) }

// Add takes a list that was signed on this computer just now. It counts here at once, and Fresh gives it to the hub.
func (d *Disk) Add(l contract.Signed) error { return d.take([]contract.Signed{l}, true) }

// undo takes the list n, which the hub never takes, and those after it away again. Not when one of them takes a machine
// away: nobody undoes a removal by saying no (trust.md §11.3).
func (d *Disk) undo(n int64) error {
	unlock, err := d.lock()
	if err != nil {
		return err
	}
	defer unlock()
	s, err := d.load()
	if err != nil {
		return err
	}
	at := slices.IndexFunc(s.chain, func(c chained) bool { return c.N == n })
	if at < 1 || at < s.kept.unsent() {
		return nil
	}
	for i := at; i < len(s.chain); i++ {
		for _, m := range s.chain[i-1].Machines {
			if _, still := find(s.chain[i].MachineList, m.ID); !still {
				return nil
			}
		}
	}
	k := s.kept
	k.throw(s.chain, at)
	k.Lists = k.Lists[:at:at]
	if at == s.kept.unsent() {
		k.Unsent = 0
	}
	return d.save(k)
}

// resend notes that the hub has nothing after the list n of the chain here: its storage went back (trust.md §11.3).
func (d *Disk) resend(n int64) error {
	unlock, err := d.lock()
	if err != nil {
		return err
	}
	defer unlock()
	s, err := d.load()
	if err != nil {
		return err
	}
	at := slices.IndexFunc(s.chain, func(c chained) bool { return c.N > n })
	if at < 1 || s.me == "" || at >= s.kept.unsent() {
		return nil
	}
	if m, _ := find(s.last().MachineList, s.me); m.Kind != contract.KindComputer {
		return nil
	}
	k := s.kept
	k.Had = max(k.Had, s.chain[k.unsent()-1].N)
	k.Unsent = s.chain[at].N
	return d.save(k)
}

func (d *Disk) take(lists []contract.Signed, own bool) error {
	if len(lists) == 0 {
		return nil
	}
	unlock, err := d.lock()
	if err != nil {
		return err
	}
	defer unlock()
	s, err := d.load()
	if err != nil {
		return err
	}
	if len(s.chain) == 0 {
		return ErrNoList
	}
	k, chain := s.kept, slices.Clone(s.chain)
	k.Lists = slices.Clone(k.Lists)
	var bad error
	changed := false
	for _, l := range lists {
		c, err := follow(k.Workspace, chain, l)
		here := slices.IndexFunc(chain, func(o chained) bool { return o.hash != "" && o.hash == c.hash })
		if here >= 0 { // it is here already, and when this computer made it, the hub has it now
			if !own && k.unsent() <= here {
				k.Unsent, changed = l.List+1, true
				if here == len(chain)-1 {
					k.Unsent = 0
				}
			}
			continue
		}
		if cut := k.unsent(); err != nil && !own && cut < len(chain) && chain[cut].N > k.Had {
			// The hub took another computer's list in the place of the one made here, which nobody else has seen (trust.md §11.3).
			other, e := follow(k.Workspace, chain[:cut], l)
			if e == nil {
				e = comesBack(k.Dropped, chain[cut-1], other)
			}
			if e == nil {
				k.throw(chain, cut)
				k.Lists, chain, c, err = k.Lists[:cut], chain[:cut], other, nil
			}
		}
		if err == nil {
			err = comesBack(k.Dropped, chain[len(chain)-1], c)
		}
		if err == nil {
			k.Dropped = drop(k.Dropped, chain[len(chain)-1], c)
			if own && c.Recovery != chain[len(chain)-1].Recovery {
				k.madeCode()
			}
			k.Lists, chain, changed, bad = append(k.Lists, l), append(chain, c), true, nil
			switch {
			case !own:
				k.Unsent = 0
			case k.Unsent == 0:
				k.Unsent = c.N
			}
			continue
		}
		if !errors.Is(bad, ErrTwoLists) { // what comes after another list does not follow the ones here either
			bad = err
		}
		var back *DroppedError
		if !own && c.N > 0 && (errors.As(err, &back) || forks(k.Workspace, chain, c, l)) {
			bad = ErrTwoLists
		}
	}
	if !changed {
		return bad
	}
	if s.me != "" {
		k.Me = s.me
	}
	if err := d.save(k); err != nil {
		return err
	}
	if s.key != nil && s.me != "" && byDay(chain[len(chain)-1].MachineList, public(s.key)) == "" {
		_ = os.Remove(dayPath(d.stateDir)) // a signed list took this machine off. LoadKeys uses the key no more either
	}
	return bad
}

// forks says whether l follows one of the lists here, beside the one that followed it here: a good list, and not a word of
// the hub's own.
func forks(workspace string, chain []chained, c chained, l contract.Signed) bool {
	i := slices.IndexFunc(chain, func(o chained) bool { return o.hash == c.Before })
	if i < 0 {
		return false
	}
	_, err := follow(workspace, chain[:i+1], l)
	return err == nil
}

// Next is the text of the list after the newest one here, with one change: for the owner's yes, or for Sign where trust.md
// §3.3 asks for none. What this version does not know in it stays as it is.
func (d *Disk) Next(change func(*contract.MachineList)) (string, error) {
	s, err := d.mine()
	if err != nil {
		return "", err
	}
	return nextText(s.kept.Lists[len(s.kept.Lists)-1].Text, s.last(), d.now(), func(l *contract.MachineList) {
		for i := range l.Machines {
			if m := &l.Machines[i]; m.ID == s.me && m.Kind == contract.KindComputer && d.Folders != nil {
				m.Folders = maps.Clone(d.Folders)
			}
		}
		change(l)
		l.Machines = without(l.Machines, s.kept.Dropped)
	})
}
