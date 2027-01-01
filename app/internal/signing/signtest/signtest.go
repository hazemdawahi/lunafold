// Package signtest makes a workspace of machines with real keys and a real list, for the tests of what machines sign.
package signtest

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// The ids of every workspace of this package.
const (
	Workspace = "dep_01kdq0000000000000000000aa"
	SpaceID   = "spc_01kdq0000000000000000000dd"
)

var b64 = base64.RawURLEncoding

// Machine is one machine: its Book, and what a test needs besides.
type Machine struct {
	*signing.Disk
	ID string
	// Dir is its state folder.
	Dir string
	// Yes is the private half of a computer's yes key, one that a password would lock.
	Yes ed25519.PrivateKey
}

// World is a workspace.
type World struct {
	T    testing.TB
	M    []*Machine
	Code signing.RecoveryKey
}

// New makes a workspace with one machine of each kind, in order; the first is a computer. Every machine has the list of all
// of them. A server has files and no values.
func New(t testing.TB, kinds ...contract.MachineKind) *World {
	t.Helper()
	w := &World{T: t}
	var err error
	if w.Code, err = signing.NewCode().Keys(Workspace); err != nil {
		t.Fatal(err)
	}
	var list contract.MachineList
	list.At, list.Spaces = 1798500000000, []contract.ListSpace{{ID: SpaceID, Name: "dev"}}
	for _, kind := range kinds {
		_, m := w.Machine(kind)
		list.Machines = append(list.Machines, m)
	}
	first, err := w.Code.SignFirst(Workspace, list)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range w.M {
		if err := m.Begin(Workspace, first); err != nil {
			t.Fatal(err)
		}
	}
	return w
}

// Machine makes one more machine with its keys, on no list yet, and gives its line for a list.
func (w *World) Machine(kind contract.MachineKind) (*Machine, contract.Machine) {
	w.T.Helper()
	n := len(w.M) + 1
	m := &Machine{ID: fmt.Sprintf("dev_01kdq00000000000000000%04d", n), Dir: w.T.TempDir()}
	keys, err := signing.LoadKeys(m.Dir)
	if err != nil {
		w.T.Fatal(err)
	}
	m.Disk = signing.Open(m.Dir)
	line := contract.Machine{ID: m.ID, Name: fmt.Sprintf("%s-%d", kind, n), Kind: kind, Since: 1798500000000, Day: keys.Day(), Seal: keys.Seal()}
	if kind == contract.KindComputer {
		_, m.Yes, _ = ed25519.GenerateKey(rand.Reader)
		line.Yes = &contract.MachineYes{Kind: contract.YesPassword, Key: b64.EncodeToString(m.Yes.Public().(ed25519.PublicKey))}
		line.Folders = map[string]string{SpaceID: "/Users/ana/dev"}
		line.Values.All = true
	} else {
		line.Files, line.Values.Only = contract.FilesAll, []contract.ValuesProject{}
	}
	w.M = append(w.M, m)
	return m, line
}

// CopyDir makes to a copy of a state folder, as a copied disk has it.
func CopyDir(t testing.TB, to, from string) {
	t.Helper()
	err := errors.Join(os.CopyFS(to, os.DirFS(from)), filepath.WalkDir(to, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		} else if d.IsDir() {
			return os.Chmod(p, 0o700)
		}
		return os.Chmod(p, 0o600)
	}))
	if err != nil {
		t.Fatal(err)
	}
}

// Sign is the owner's yes of machine i, as runtime/yes gives it.
func (w *World) Sign(i int, purpose contract.SignedPurpose, text string) (contract.Signed, error) {
	h, raw, err := w.M[i].Bytes(purpose, text)
	return contract.Signed{SignedHead: h, With: contract.WithYes, Text: text, Sig: b64.EncodeToString(ed25519.Sign(w.M[i].Yes, raw))}, err
}

// Yes is a signing.Asker of machine i whose person always says yes.
func (w *World) Yes(i int) signing.Asker { return asker{w, i} }

type asker struct {
	w *World
	i int
}

func (a asker) Yes(_ context.Context, purpose contract.SignedPurpose, text string) (contract.Signed, error) {
	return a.w.Sign(a.i, purpose, text)
}

// Next makes the next list with one change and the yes of machine i. Nobody has it yet.
func (w *World) Next(i int, change func(*contract.MachineList)) contract.Signed {
	w.T.Helper()
	text, err := w.M[i].Next(change)
	if err != nil {
		w.T.Fatal(err)
	}
	s, err := w.Sign(i, contract.PurposeList, text)
	if err != nil {
		w.T.Fatal(err)
	}
	return s
}

// Change is Next, given to every machine that is on a list.
func (w *World) Change(i int, change func(*contract.MachineList)) contract.Signed {
	w.T.Helper()
	s := w.Next(i, change)
	for _, m := range w.M {
		if m.Me() == "" {
			continue
		}
		if err := m.Take([]contract.Signed{s}); err != nil {
			w.T.Fatal(err)
		}
	}
	return s
}
