package values

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"sync"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Book is what this device knows of the others: the signed list of machines, and its own key (signing.Book). Which machine
// there is, with which key, and which projects' values it may have, stands there alone (values.md §12). What the router says
// about any of that is not asked for.
type Book interface {
	Me() string
	List() contract.MachineList
	Sign(purpose contract.SignedPurpose, text string) (contract.Signed, error)
	Check(purpose contract.SignedPurpose, s contract.Signed) (contract.Machine, error)
	// Fresh asks the router for the lists after the one that is known.
	Fresh(ctx context.Context) error
}

// ErrNoList: this device is on no list of machines, so nobody could check what it signs, and it can check nobody.
var ErrNoList = errors.New("this device is not on the list of your machines yet, so no environment values come or go")

var errUnsigned = errors.New("no computer of the list of machines signed it for this place")

// onList is a machine of the list; false: it is not on it.
func onList(b Book, id string) (contract.Machine, bool) {
	if b == nil || id == "" {
		return contract.Machine{}, false
	}
	l := b.List()
	i := slices.IndexFunc(l.Machines, func(m contract.Machine) bool { return m.ID == id })
	if i < 0 {
		return contract.Machine{}, false
	}
	return l.Machines[i], true
}

// counts is what a version that this machine keeps still counts for. One that no clock reaches counts only while the computer
// that signed it is on the list: else one that was removed leaves a file behind that nobody can send any more (values.md §12.2).
func counts(b Book, version int64, by string) int64 {
	if version > contract.StampClockMaxMs {
		if _, ok := onList(b, by); !ok {
			return 0
		}
	}
	return version
}

// may reports whether a machine may have a project's values: the list alone says it.
func may(m contract.Machine, p contract.ValuesProject) bool {
	return m.Values.All || slices.Contains(m.Values.Only, p)
}

// sealFor is one copy of a text for the holder of a key, signed by this computer (values.md §12.2).
func (c *Computer) sealFor(to contract.Device, ref contract.ValuesFileRef, version, replaces, edited int64, out []string, text []byte) (contract.SealedCopy, error) {
	sealed, err := contract.Seal(to.SealKey, contract.EnvSealContext(c.DeploymentID, to.DeviceID, ref, version), text)
	if err != nil {
		return contract.SealedCopy{}, err
	}
	return c.sign(contract.ValuesText{To: to.DeviceID, ValuesFileRef: ref, Version: version, Edited: edited, Out: out, Sealed: sealed}, replaces)
}

func (c *Computer) sign(t contract.ValuesText, replaces int64) (contract.SealedCopy, error) {
	b, err := contract.Marshal(t)
	if err != nil {
		return contract.SealedCopy{}, err
	}
	s, err := c.Book.Sign(contract.PurposeValues, string(b))
	return contract.SealedCopy{Signed: &s, Replaces: replaces}, err
}

// asksOnce is a Book that asks for newer lists once, however many copies name one that is not here.
type asksOnce struct {
	Book
	asked bool
	err   error
}

func (b *asksOnce) Fresh(ctx context.Context) error {
	if !b.asked {
		b.asked, b.err = true, b.Book.Fresh(ctx)
	}
	return b.err
}

// signer checks that a computer of the newest list signed a copy, and reads it only then. It asks for newer lists once: the
// signer can be on one that this device does not have yet.
func signer(ctx context.Context, b Book, s *contract.Signed) (t contract.ValuesText, from contract.Machine, err error) {
	if b == nil || s == nil || s.With != contract.WithDay {
		return t, from, errUnsigned
	}
	if from, err = b.Check(contract.PurposeValues, *s); err != nil && b.Fresh(ctx) == nil {
		from, err = b.Check(contract.PurposeValues, *s)
	}
	switch {
	case err != nil:
		return t, from, fmt.Errorf("%w: %w", errUnsigned, err)
	case from.Kind != contract.KindComputer || json.Unmarshal([]byte(s.Text), &t) != nil:
		return contract.ValuesText{}, from, errUnsigned
	}
	return t, from, nil
}

// checked is signer for a copy that this device asked for: it is for to, and for exactly this file.
func checked(ctx context.Context, b Book, s *contract.Signed, to string, ref contract.ValuesFileRef) (contract.ValuesText, contract.Machine, error) {
	t, from, err := signer(ctx, b, s)
	if err == nil && (t.To != to || t.ValuesFileRef != ref || t.Version < 1) {
		err = errUnsigned
	}
	return t, from, err
}

// unused are the files whose copy for this device did not check out. It is safe for use by several goroutines.
type unused struct {
	mu    sync.Mutex
	files []contract.ValuesFileRef
	told  int // how many of them the log has
}

func (c *Computer) notUsed() *unused {
	if c.unused == nil {
		c.unused = &unused{}
	}
	return c.unused
}

func (u *unused) add(f contract.ValuesFileRef) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if !slices.Contains(u.files, f) {
		u.files = append(u.files, f)
	}
}

func (u *unused) drop(f contract.ValuesFileRef) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if i := slices.Index(u.files, f); i >= 0 {
		u.files = slices.Delete(u.files, i, i+1)
		if i < u.told {
			u.told--
		}
	}
}

// tell calls each once for every file that is new since the last call.
func (u *unused) tell(each func(contract.ValuesFileRef)) {
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, f := range u.files[u.told:] {
		each(f)
	}
	u.told = len(u.files)
}

// line is what `lunafold status` says about them; "" without one.
func (u *unused) line() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.files) == 0 {
		return ""
	}
	first, rest := path.Join(u.files[0].Root, u.files[0].Name), ""
	if n := len(u.files) - 1; n > 0 {
		rest = fmt.Sprintf(" and %d more", n)
	}
	return "The .env values that your hub gave for " + first + rest + " were not used: no computer of yours signed them like that. Nothing here was changed."
}

// Unused is that line for a computer.
func (c *Computer) Unused() string { return c.notUsed().line() }
