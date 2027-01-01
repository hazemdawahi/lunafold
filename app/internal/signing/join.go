package signing

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// How two computers find out that they talk to each other, and not to somebody in between (trust.md §4.2). The new one is
// bound to its keys by a hash before it sees the other one's random number, and shows its own number only after that.

// JoinSide is what the new computer sends of itself.
type JoinSide struct{ Day, Seal, Name string }

func joinHash(purpose contract.SignedPurpose, workspace, request string, parts ...string) ([sha256.Size]byte, error) {
	raw, err := contract.SignedBytes(purpose, workspace, contract.SignedHead{Format: contract.SignedFormat, By: request}, parts...)
	return sha256.Sum256(raw), err
}

// JoinNonce is 32 random bytes.
func JoinNonce() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // it never fails
	return b64.EncodeToString(b)
}

// JoinCommit is the hash that binds the new computer to its keys, its name and its nonce.
func JoinCommit(workspace, request string, n JoinSide, nonce string) (string, error) {
	h, err := joinHash(contract.PurposeJoinCommit, workspace, request, n.Day, n.Seal, n.Name, nonce)
	return fmt.Sprintf("%x", h), err
}

// JoinNumber is what both screens show: "739 815". listHash is the hash of the list that the other computer sent.
func JoinNumber(workspace, request string, n JoinSide, listHash, nonceNew, nonceOn string) (string, error) {
	h, err := joinHash(contract.PurposeJoinNumber, workspace, request, n.Day, n.Seal, n.Name, listHash, nonceNew, nonceOn)
	if err != nil {
		return "", err
	}
	mod := uint64(1)
	for range contract.TrustNumberDigits {
		mod *= 10
	}
	s := fmt.Sprintf("%0*d", contract.TrustNumberDigits, binary.BigEndian.Uint64(h[:8])%mod)
	return s[:len(s)/2] + " " + s[len(s)/2:], nil
}

// CheckReady checks the last word of the new computer with the day key that the number was made of.
func CheckReady(workspace, request, day string, s contract.Signed) error {
	if err := known(s.SignedHead); err != nil {
		return err
	}
	if s.By != request || s.List != 0 || s.With != contract.WithDay {
		return ErrSignature
	}
	raw, err := contract.SignedBytes(contract.PurposeJoinReady, workspace, s.SignedHead, s.Text)
	if err != nil {
		return ErrSignature
	}
	return verify(day, raw, s.Sig)
}

// NewKeys are the keys of a machine that comes in: new ones, also where old ones lie, for a copied disk may have those
// (trust.md §1). They lie beside the old ones, which count until Begin has a list with the new ones: a no, a cut or a hub that
// lies takes this machine nothing. A way in that was cut has its own once more.
func NewKeys(stateDir string) (*Keys, error) {
	d := Open(stateDir)
	unlock, err := d.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	return makeKeys(newOf(dayPath(stateDir)), newOf(sealPath(stateDir)))
}

// Gone: one of the lists names these keys and the newest does not, so they were taken off and never count again (trust.md §15.3). It is the
// hub's word alone, and new keys never harm.
func (k *Keys) Gone(workspace string, lists []contract.Signed) bool {
	was, is := false, false
	for _, s := range lists {
		l, _, err := ReadList(workspace, s)
		if err != nil {
			return false
		}
		is = slices.ContainsFunc(l.Machines, func(m contract.Machine) bool { return m.Day == k.Day() || m.Seal == k.Seal() })
		was = was || is
	}
	return was && !is
}

// OtherNewKeys are NewKeys, and none of a way in before.
func OtherNewKeys(stateDir string) (*Keys, error) {
	for _, p := range []string{dayPath(stateDir), sealPath(stateDir)} {
		if err := os.Remove(newOf(p)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	return NewKeys(stateDir)
}

// newOf is where the key of a way in that is not over lies.
func newOf(path string) string { return path + ".new" }

// takeNew puts the new keys in the place of the old ones, the day key last: while it is still there, read goes on with this.
func takeNew(stateDir string) error {
	for _, p := range []string{sealPath(stateDir), dayPath(stateDir)} {
		if err := ownfile.Replace(newOf(p), p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return unreadable(newOf(p))
		}
	}
	return nil
}

// ServerKeys are those of a server: the ones of its list, or else new ones. Those on a copy of another server's disk are that one's.
func ServerKeys(stateDir string) (*Keys, error) {
	if d := Open(stateDir); d.Me() != "" && d.CopyOf().ID == "" {
		return LoadKeys(stateDir)
	}
	return NewKeys(stateDir)
}

// RenewKeys makes a server forget both keys and make new ones: a computer that removed it says over the owner's SSH that it was
// taken off, and it has not heard of it (trust.md §17). It counts itself as removed from then on, and waits for a list.
func RenewKeys(stateDir string) (*Keys, error) {
	d := Open(stateDir)
	s, err := d.load()
	if err != nil {
		return nil, err
	}
	if m, on := find(s.here, s.me); on {
		if err := d.change(func(k *kept) {
			k.Dropped = append(slices.Clone(k.Dropped), dropped{ID: m.ID, Name: m.Name, Day: m.Day, Seal: m.Seal})
		}); err != nil {
			return nil, err
		}
	}
	if err := DropKeys(stateDir); err != nil {
		return nil, err
	}
	return ServerKeys(stateDir)
}

// Bound is what this computer bound itself to when it answered a computer that wants to join (trust.md §15.3).
type Bound struct {
	Request string `json:"request"`
	// Commit is the one that Nonce answers. Whoever knows Nonce could make another one whose number is the same.
	Commit string          `json:"commit"`
	List   contract.Signed `json:"list"`
	Nonce  string          `json:"nonce"`
	At     int64           `json:"at"`
	// Alone: no person had opened the question.
	Alone bool `json:"alone,omitempty"`
}

const joinFile = "join.json"

// ErrOtherCommit: this computer answered this request already, and the request had another commit then.
var ErrOtherCommit = errors.New("what the other computer sent changed after this one answered")

// BindJoin binds this computer to its newest list and a random number for the commit of one request, once: a second call has the
// same, and one with another commit gets none. alone: nobody opened the question, and that is for one request in
// joinRequestTtlMs only; ok says whether.
func (d *Disk) BindJoin(request, commit string, alone bool, at int64) (b Bound, ok bool, err error) {
	list, err := d.Newest()
	if err != nil {
		return b, false, err
	}
	unlock, err := d.lock()
	if err != nil {
		return b, false, err
	}
	defer unlock()
	var kept struct {
		V     int     `json:"v"`
		Joins []Bound `json:"joins"`
	}
	raw, err := ownfile.Read(d.path(joinFile))
	if err == nil {
		err = json.Unmarshal(raw, &kept)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return b, false, unreadable(d.path(joinFile))
	}
	kept.V = 1
	// A clock that goes back a moment forgets nothing: else the same request would get a second number.
	kept.Joins = slices.DeleteFunc(kept.Joins, func(o Bound) bool { return max(at-o.At, o.At-at) >= contract.JoinRequestTtlMs })
	busy := false
	for _, o := range kept.Joins {
		if o.Request == request && o.Commit != commit {
			return b, false, ErrOtherCommit
		}
		if o.Request == request {
			return o, true, nil
		}
		busy = busy || o.Alone
	}
	if alone && busy {
		return b, false, nil
	}
	b = Bound{Request: request, Commit: commit, List: list, Nonce: JoinNonce(), At: at, Alone: alone}
	kept.Joins = append(kept.Joins, b)
	text, err := json.Marshal(kept)
	if err != nil {
		return b, false, err
	}
	return b, true, config.WriteFileAtomic(d.path(joinFile), text, 0o600)
}

// Newest is the newest list as it was signed, for a computer that lets another one in.
func (d *Disk) Newest() (contract.Signed, error) {
	s, err := d.mine()
	if err != nil {
		return contract.Signed{}, err
	}
	return s.kept.Lists[len(s.kept.Lists)-1], nil
}

// Has says whether a list is one of those that this machine took.
func (d *Disk) Has(l contract.Signed) bool { return d.holds(l) }

// Was is the id that this computer has in l, the hub's list, from before it comes in anew; "": none. The computer that lets it
// in takes that one off in the same list (trust.md §15.2). A copied disk names none: that machine goes on. Nor does one whose id
// has another day key there: a recovery gave it to the computer that took this one's place.
func (d *Disk) Was(l contract.MachineList) string {
	s, err := d.load()
	if err != nil || s.kept.Me == "" || d.copied(s) {
		return ""
	}
	day := "" // its own, of the first list that names it
	for _, c := range slices.Backward(s.chain) {
		if m, on := find(c.MachineList, s.kept.Me); on {
			day = m.Day
		}
	}
	for _, l := range []contract.MachineList{s.last().MachineList, l} {
		if m, on := find(l, s.kept.Me); !on || m.Day != day {
			return ""
		}
	}
	return s.kept.Me
}

// ErrNotFirst: another computer made the first list of this workspace a moment before.
var ErrNotFirst = errors.New("another computer began a moment before")

// BeginFirst is Begin for list 1 of this computer. It is on the disk before the hub hears of it, so that a run that is cut
// goes on with the same code.
func (d *Disk) BeginFirst(workspace string, l contract.Signed) error {
	if err := d.Begin(workspace, l); err != nil {
		return err
	}
	return d.change(func(k *kept) { k.Unsent = 1 })
}

// SendFirst gives the hub list 1, when it is still to be sent. ErrNotFirst: this list and its code count for nothing, and
// lists.json is gone.
func (d *Disk) SendFirst(ctx context.Context, put func(context.Context, contract.Signed) error) error {
	s, err := d.load()
	if err != nil || s.kept.Unsent != 1 {
		return err
	}
	if err := put(ctx, s.kept.Lists[0]); contract.IsCode(err, contract.CodeConflict) {
		return errors.Join(ErrNotFirst, d.unbegin())
	} else if err != nil {
		return err
	}
	return d.change(func(k *kept) { k.Unsent = 0 })
}

// unbegin takes list 1 of this computer back: nobody else ever took it. Its keys stay.
func (d *Disk) unbegin() error {
	unlock, err := d.lock()
	if err != nil {
		return err
	}
	defer unlock()
	s, err := d.load()
	if err != nil {
		return err
	}
	if len(s.chain) != 1 || s.kept.Unsent != 1 {
		return errors.New("the first list of machines is known already")
	}
	if len(s.kept.Dropped) > 0 { // nothing empties it
		return d.save(kept{Dropped: s.kept.Dropped})
	}
	if err := os.Remove(d.path(listsFile)); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (d *Disk) change(f func(*kept)) error {
	unlock, err := d.lock()
	if err != nil {
		return err
	}
	defer unlock()
	s, err := d.load()
	if err != nil {
		return err
	}
	k := s.kept
	f(&k)
	return d.save(k)
}
