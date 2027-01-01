package values

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
)

// Book is what this device knows of the others: the signed list of machines, and its own key (signing.Book). Which machine
// there is, with which key, and which projects' values it may have, stands there alone (values.md §12). What the router says
// about any of that is not asked for.
type Book interface {
	Me() string
	List() contract.MachineList
	Sign(purpose contract.SignedPurpose, text string) (contract.Signed, error)
	Check(purpose contract.SignedPurpose, s contract.Signed) (contract.Machine, error)
	// CheckLeft is Check for one of the machines ids that is off the list by now, as the last list that names it says.
	CheckLeft(purpose contract.SignedPurpose, s contract.Signed, ids []string) (contract.Machine, error)
	// Since are the lists after number n, the oldest first; 0 and "" for all that are known.
	Since(n int64, hash string) []contract.TakenList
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

// nameOf is what a machine is called on the newest list that names it, "" when none does.
func nameOf(b Book, id string) string {
	if m, ok := onList(b, id); ok {
		return m.Name
	}
	if b != nil {
		for _, l := range slices.Backward(b.Since(0, "")) {
			for _, m := range l.Machines {
				if m.ID == id {
					return m.Name
				}
			}
		}
	}
	return ""
}

// leftBy is the name of the computer that signed exactly this copy and is off the list by now, "" when it is no such copy. Nothing in
// it is used: it is only for the words, which else would say that no computer of his signed it (values.md §12.2).
func leftBy(b Book, s *contract.Signed, to string, ref contract.ValuesFileRef) string {
	if b == nil || s == nil {
		return ""
	}
	if _, on := onList(b, s.By); on {
		return "" // whatever is wrong with the copy, it is not that somebody removed the computer
	}
	var t contract.ValuesText
	m, err := b.CheckLeft(contract.PurposeValues, *s, []string{s.By})
	if err != nil || m.Kind != contract.KindComputer || json.Unmarshal([]byte(s.Text), &t) != nil || t.To != to || t.ValuesFileRef != ref {
		return ""
	}
	return m.Name
}

// counts is the highest version that this machine keeps of a file. far, which was ahead of its clock, counts only while the computer
// that signed it is on the list: else one that was removed leaves a file behind that nobody can send any more (values.md §12.2).
func counts(b Book, version, far int64, by string) int64 {
	if _, ok := onList(b, by); ok {
		return max(version, far)
	}
	return version
}

// isFar reports whether a version is ahead of this machine's clock: nobody else can send one above it for now.
func isFar(version, now int64) bool { return version > now+contract.TrustClockSlackMs }

// may reports whether a machine may have a project's values: the list alone says it.
func may(m contract.Machine, p contract.ValuesProject) bool {
	return m.Values.All || slices.Contains(m.Values.Only, p)
}

// sealFor is one copy of a text for the holder of a key, signed by this computer (values.md §12.2).
func (c *Computer) sealFor(to contract.Device, ref contract.ValuesFileRef, version, replaces, edited int64, of *seenFile, text []byte) (contract.SealedCopy, error) {
	sealed, err := contract.Seal(to.SealKey, contract.EnvSealContext(c.DeploymentID, to.DeviceID, ref, version), text)
	if err != nil {
		return contract.SealedCopy{}, err
	}
	return c.sign(contract.ValuesText{To: to.DeviceID, ValuesFileRef: ref, Version: version, Edited: edited, Out: of.Out, Found: of.Found, Sealed: sealed}, replaces)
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

// silent reports whether the router gave no lists at all: then nobody can say that a copy is wrong. Lists that do not check out are
// an answer.
func (b *asksOnce) silent() bool {
	return routerapi.Unreachable(b.err) || contract.IsCode(b.err, contract.CodeUnavailable) || contract.IsCode(b.err, contract.CodeRateLimited)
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
	files []unusedFile
	told  int // how many of them the log has
}

type unusedFile struct {
	contract.ValuesFileRef
	// known: this device has a file of that name, or a computer signed it. Else only the router names it, in words of its own.
	known bool
	by    string // the name of the computer that signed the copy and was removed since, "" for none
}

func (c *Computer) notUsed() *unused {
	if c.unused == nil {
		c.unused = &unused{}
	}
	return c.unused
}

func (u *unused) add(f contract.ValuesFileRef, known bool, by string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	is := unusedFile{f, known || by != "", by}
	if i := u.find(f); i >= 0 {
		u.files[i] = is
	} else {
		u.files = append(u.files, is)
	}
}

func (u *unused) find(f contract.ValuesFileRef) int {
	return slices.IndexFunc(u.files, func(o unusedFile) bool { return o.ValuesFileRef == f })
}

func (u *unused) drop(f contract.ValuesFileRef) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if i := u.find(f); i >= 0 {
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
		each(f.ValuesFileRef)
	}
	u.told = len(u.files)
}

// line is what `lunafold status` says about them; "" without one. why is about those that nobody signed, and way how those of a
// removed computer come all the same.
func (u *unused) line(why, way string) string {
	u.mu.Lock()
	defer u.mu.Unlock()
	var strange, removed []unusedFile
	for _, f := range u.files {
		if f.by == "" {
			strange = append(strange, f)
		} else {
			removed = append(removed, f)
		}
	}
	var lines []string
	if len(strange) > 0 {
		at := "a file that is not here"
		if f := strange[0]; f.known {
			at = shown(f.ValuesFileRef)
		}
		lines = append(lines, "The .env values that your hub gave for "+at+more(len(strange))+" were not used: "+why+" Nothing here was changed.")
	}
	if len(removed) > 0 {
		lines = append(lines, shown(removed[0].ValuesFileRef)+more(len(removed))+" was sent by "+statustext.Safe(removed[0].by)+", which you removed, so it was not used. "+way)
	}
	return strings.Join(lines, " ")
}

// shown is a file's place in a line for a person: a name can hold signs that a terminal acts on.
func shown(f contract.ValuesFileRef) string { return statustext.Safe(path.Join(f.Root, f.Name)) }

func more(n int) string {
	if n < 2 {
		return ""
	}
	return fmt.Sprintf(" and %d more", n-1)
}

// Unused is that line for a computer.
func (c *Computer) Unused() string {
	return c.notUsed().line("no computer of yours signed them like that, or they are older than what is here.", "To bring it: lunafold yes --code")
}
