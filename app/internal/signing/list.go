package signing

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// chained is one list with its hash, as the next one names it.
type chained struct {
	contract.MachineList
	hash string
}

// ReadList reads the text of a list and gives its hash: the SHA-256 of its signed bytes. It checks the form and not who
// signed it; that is for Take and Begin.
func ReadList(workspace string, s contract.Signed) (l contract.MachineList, hash string, err error) {
	c, _, err := readList(workspace, s)
	return c.MachineList, c.hash, err
}

func readList(workspace string, s contract.Signed) (chained, []byte, error) {
	var c chained
	if err := known(s.SignedHead); err != nil {
		return c, nil, err
	}
	if len(s.Text) > contract.TrustListMaxBytes {
		return c, nil, errors.New("list of machines: too long")
	}
	raw, err := contract.SignedBytes(contract.PurposeList, workspace, s.SignedHead, s.Text)
	if err != nil {
		return c, nil, err
	}
	if err := json.Unmarshal([]byte(s.Text), &c.MachineList); err != nil {
		return c, nil, fmt.Errorf("list of machines: %w", err)
	}
	if s.List != c.N {
		return c, nil, errors.New("list of machines: the number in front is another one")
	}
	c.hash = contract.SHA256Hex(raw)
	return c, raw, checkForm(c.MachineList)
}

var (
	hashForm = regexp.MustCompile(`^[0-9a-f]{64}$`)
	nameForm = regexp.MustCompile(fmt.Sprintf(`^[A-Za-z0-9 _-]{1,%d}$`, contract.DeviceNameMaxChars))
)

func isID(prefix, id string) bool {
	rest, ok := strings.CutPrefix(id, prefix)
	return ok && contract.IsULID(rest)
}

func isEd25519(key string) bool {
	b, err := b64.DecodeString(key)
	return err == nil && len(b) == ed25519.PublicKeySize
}

func isSeal(key string) bool {
	b, err := b64.DecodeString(key)
	if err != nil || !contract.IsSealKey(key) {
		return false
	}
	_, err = ecdh.P256().NewPublicKey(b)
	return err == nil
}

func isYes(y contract.MachineYes) bool {
	if y.Kind == contract.YesPassword {
		return y.ID == "" && isEd25519(y.Key)
	}
	b, err := b64.DecodeString(y.Key)
	if err != nil || y.Kind != contract.YesPasskey || y.ID == "" {
		return false
	}
	_, err = x509.ParsePKIXPublicKey(b)
	return err == nil
}

// checkForm is the form of trust.md §3.1. A field that this version does not know is ignored, and gives nothing.
func checkForm(l contract.MachineList) error {
	bad := func(what string) error { return fmt.Errorf("list of machines: %s", what) }
	if l.N < 1 || (l.N == 1) != (l.Before == "") || l.Before != "" && !hashForm.MatchString(l.Before) || l.At < 0 {
		return bad("its number or the list before")
	}
	seen := map[string]bool{}
	again := func(kind, v string) bool {
		was := seen[kind+v]
		seen[kind+v] = true
		return was
	}
	for _, s := range l.Spaces {
		if !isID("spc_", s.ID) || s.Name == "" || again("", s.ID) {
			return bad("a folder")
		}
	}
	if !isEd25519(l.Recovery.Sign) || !isSeal(l.Recovery.Seal) || again("key ", l.Recovery.Sign) || again("key ", l.Recovery.Seal) {
		return bad("the keys of the recovery code")
	}
	computers := 0
	for _, m := range l.Machines {
		switch {
		case !isID("dev_", m.ID) || again("", m.ID):
			return bad("an id")
		case !nameForm.MatchString(m.Name) || again("name ", strings.ToLower(m.Name)):
			return bad("a name")
		case !isEd25519(m.Day) || !isSeal(m.Seal) || again("key ", m.Day) || again("key ", m.Seal):
			return bad("the keys of a machine")
		case m.Values.All == (m.Values.Only != nil):
			return bad("the .env values of a machine")
		case m.Files != "" && m.Files != contract.FilesAll:
			return bad("the files of a machine")
		}
		switch m.Kind {
		case contract.KindComputer:
			computers++
			if m.Files != "" || m.Yes != nil && (!isYes(*m.Yes) || again("key ", m.Yes.Key)) {
				return bad("a computer")
			}
		case contract.KindServer:
			if m.Yes != nil || m.Folders != nil {
				return bad("a server")
			}
		default:
			return bad("the kind of a machine")
		}
	}
	if computers == 0 {
		return bad("no computer")
	}
	return nil
}

func find(l contract.MachineList, id string) (contract.Machine, bool) {
	i := slices.IndexFunc(l.Machines, func(m contract.Machine) bool { return m.ID == id })
	if i < 0 {
		return contract.Machine{}, false
	}
	return l.Machines[i], true
}

// CheckNext says whether next follows known, a list that the caller believes (trust.md §3.2).
func CheckNext(workspace string, known, next contract.Signed) error {
	c, err := first(workspace, known)
	if err != nil {
		return err
	}
	_, err = follow(workspace, []chained{c}, next)
	return err
}

// first checks a list that no other one is known before: the one that somebody vouched for. A first list of all is
// signed by the recovery key that it names itself.
func first(workspace string, s contract.Signed) (chained, error) {
	c, raw, err := readList(workspace, s)
	if err != nil {
		return c, err
	}
	if c.N == 1 && (s.With != contract.WithRecovery || s.By != contract.ByRecovery || verify(c.Recovery.Sign, raw, s.Sig) != nil) {
		return c, ErrSignature
	}
	return c, nil
}

// follow reads next and says whether it follows the last list of chain (trust.md §3.2 to §3.4).
func follow(workspace string, chain []chained, next contract.Signed) (chained, error) {
	last := chain[len(chain)-1]
	c, raw, err := readList(workspace, next)
	if err != nil {
		return c, err
	}
	byCode := next.With == contract.WithRecovery
	// The recovery code decides between two lists: its list has only to be higher, whatever it follows.
	if (c.Before != last.hash || c.N != last.N+1) && (!byCode || c.N <= last.N) {
		return c, ErrNotNext
	}
	switch {
	case byCode:
		if next.By != contract.ByRecovery || next.Yes != nil {
			return c, ErrSignature
		}
		err = verify(last.Recovery.Sign, raw, next.Sig)
	default:
		by, ok := find(last.MachineList, next.By)
		if !ok {
			return c, ErrNotOnList
		}
		if by.Kind != contract.KindComputer {
			return c, ErrMayNot
		}
		if err = verifySigner(by, raw, next); err == nil && next.With == contract.WithDay && !needsNoYes(last.MachineList, c.MachineList, by.ID) {
			err = ErrMayNot
		}
	}
	if err != nil {
		return c, err
	}
	if c.Recovery != last.Recovery {
		if err := verify(c.Recovery.Sign, raw, next.RecoverySig); err != nil {
			return c, err
		}
	}
	return c, sameKeys(chain, c, byCode)
}

// sameKeys: an id keeps its keys and its kind for good, and one that was taken off never comes back. Only a list by the
// recovery code may have one again: it can follow a list in which the machine never was off.
func sameKeys(chain []chained, c chained, byCode bool) error {
	last := chain[len(chain)-1].MachineList
	for _, old := range chain {
		for _, was := range old.Machines {
			for _, m := range c.Machines {
				same := m.ID == was.ID && m.Day == was.Day && m.Seal == was.Seal && m.Kind == was.Kind
				one := m.ID == was.ID || m.Day == was.Day || m.Seal == was.Seal
				if one && !same {
					return errors.New("list of machines: a machine has another key than before")
				}
				if _, still := find(last, was.ID); same && !still && !byCode {
					return errors.New("list of machines: a machine that was removed is there again")
				}
			}
		}
	}
	return nil
}

// needsNoYes says whether the day key of the computer by may sign the step from old to next (trust.md §3.3): the same
// machines, with less for some, and its own folders. Everything that gives needs a yes.
func needsNoYes(old, next contract.MachineList, by string) bool {
	if old.Recovery != next.Recovery || !slices.Equal(old.Spaces, next.Spaces) || len(old.Machines) != len(next.Machines) {
		return false
	}
	for _, was := range old.Machines {
		m, ok := find(next, was.ID)
		if !ok || !notMore(was, m) || was.ID != by && !maps.Equal(m.Folders, was.Folders) {
			return false
		}
		m.Files, m.Values, m.Folders = was.Files, was.Values, was.Folders
		if !reflect.DeepEqual(m, was) {
			return false
		}
	}
	return true
}

func notMore(was, m contract.Machine) bool {
	if m.Files != "" && m.Files != was.Files {
		return false
	}
	if was.Values.All {
		return true
	}
	return !m.Values.All && !slices.ContainsFunc(m.Values.Only, func(p contract.ValuesProject) bool { return !slices.Contains(was.Values.Only, p) })
}

// nextText is the text of the list after old, whose own text is oldText, with one change. What this version does not know
// in the old text stays as it is.
func nextText(oldText string, old chained, at int64, change func(*contract.MachineList)) (string, error) {
	var next contract.MachineList
	if err := json.Unmarshal([]byte(oldText), &next); err != nil { // a copy of its own, that change may write to
		return "", err
	}
	change(&next)
	next.N, next.Before, next.At = old.N+1, old.hash, max(at, 0)
	if err := checkForm(next); err != nil {
		return "", err
	}
	b, err := json.Marshal(next)
	if err != nil {
		return "", err
	}
	var had, has map[string]any
	if err := errors.Join(decode(oldText, &had), decode(string(b), &has)); err != nil {
		return "", err
	}
	keepUnknown(had, has, reflect.TypeFor[contract.MachineList]())
	byID := map[any]map[string]any{}
	for _, m := range items(had["machines"]) {
		byID[m["id"]] = m
	}
	for _, m := range items(has["machines"]) {
		keepUnknown(byID[m["id"]], m, reflect.TypeFor[contract.Machine]())
	}
	b, err = json.Marshal(has)
	return string(b), err
}

func decode(text string, into *map[string]any) error {
	d := json.NewDecoder(strings.NewReader(text))
	d.UseNumber()
	return d.Decode(into)
}

func items(v any) (out []map[string]any) {
	list, _ := v.([]any)
	for _, i := range list {
		if m, ok := i.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// keepUnknown copies the fields of had that t has no name for.
func keepUnknown(had, has map[string]any, t reflect.Type) {
	names := map[string]bool{}
	for i := range t.NumField() {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		names[name] = true
	}
	for k, v := range had {
		if !names[k] {
			has[k] = v
		}
	}
}
