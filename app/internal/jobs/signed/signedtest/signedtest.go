// Package signedtest is a workspace of machines with real keys for the tests of signed commands. No program imports it.
package signedtest

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"sync"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

const workspace = "dep_01KDQ0000000000000000000AA"

// World are the lists as the hub has them. A Book learns of a new one only through Fresh.
type World struct {
	mu   sync.Mutex
	list contract.MachineList
	away error
}

func key(id string) ed25519.PrivateKey {
	seed := sha256.Sum256([]byte("test " + id))
	return ed25519.NewKeyFromSeed(seed[:])
}

// New is a workspace whose first list names these machines.
func New(machines ...contract.Machine) *World {
	w := &World{}
	w.Change(func(l *contract.MachineList) { l.Machines = machines })
	return w
}

// Computer and Server are machines for New.
func Computer(id, name string) contract.Machine {
	return contract.Machine{ID: id, Name: name, Kind: contract.KindComputer}
}

func Server(id, name string) contract.Machine {
	return contract.Machine{ID: id, Name: name, Kind: contract.KindServer, Files: contract.FilesAll}
}

// Change makes the next list.
func (w *World) Change(change func(*contract.MachineList)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.list.Machines = slices.Clone(w.list.Machines)
	change(&w.list)
	w.list.N++
}

// Remove takes a machine off the list.
func (w *World) Remove(id string) {
	w.Change(func(l *contract.MachineList) {
		l.Machines = slices.DeleteFunc(l.Machines, func(m contract.Machine) bool { return m.ID == id })
	})
}

// Away is what the hub answers from now on when somebody asks for lists, nil for the lists.
func (w *World) Away(err error) { w.mu.Lock(); defer w.mu.Unlock(); w.away = err }

// Book is that of one machine, with the list of now.
func (w *World) Book(id string) *Book {
	w.mu.Lock()
	defer w.mu.Unlock()
	return &Book{w: w, id: id, list: w.list}
}

// Book is a signed.Book.
type Book struct {
	w  *World
	id string

	mu   sync.Mutex
	list contract.MachineList
}

// Forget is a machine without a list.
func (b *Book) Forget() { b.mu.Lock(); defer b.mu.Unlock(); b.list = contract.MachineList{} }

func (b *Book) Me() string {
	if !slices.ContainsFunc(b.List().Machines, func(m contract.Machine) bool { return m.ID == b.id }) {
		return ""
	}
	return b.id
}

func (b *Book) List() contract.MachineList { b.mu.Lock(); defer b.mu.Unlock(); return b.list }

// chain is what a head says of a list.
func chain(l contract.MachineList) string {
	raw, _ := json.Marshal(l)
	return contract.ListChain(fmt.Sprintf("%x", sha256.Sum256(raw)))
}

func (b *Book) Sign(purpose contract.SignedPurpose, text string) (contract.Signed, error) {
	list := b.List()
	s := contract.Signed{SignedHead: contract.SignedHead{Format: contract.SignedFormat, By: b.id, List: list.N, Chain: chain(list)}, With: contract.WithDay, Text: text}
	raw, err := contract.SignedBytes(purpose, workspace, s.SignedHead, text)
	if err == nil {
		s.Sig = base64.RawURLEncoding.EncodeToString(ed25519.Sign(key(b.id), raw))
	}
	return s, err
}

func (b *Book) Check(purpose contract.SignedPurpose, s contract.Signed) (contract.Machine, error) {
	list := b.List()
	switch {
	case s.Format != contract.SignedFormat || s.Key != 0:
		return contract.Machine{}, signing.ErrUpdate
	case list.N == 0:
		return contract.Machine{}, signing.ErrNoList
	case s.List > list.N || s.List == list.N && s.Chain != chain(list):
		return contract.Machine{}, signing.ErrNewerList
	}
	i := slices.IndexFunc(list.Machines, func(m contract.Machine) bool { return m.ID == s.By })
	if i < 0 {
		return contract.Machine{}, signing.ErrNotOnList
	}
	if order := purpose == contract.PurposeStart || purpose == contract.PurposeStop; order && list.Machines[i].Kind != contract.KindComputer {
		return contract.Machine{}, signing.ErrMayNot
	}
	raw, err := contract.SignedBytes(purpose, workspace, s.SignedHead, s.Text)
	sig, bad := base64.RawURLEncoding.DecodeString(s.Sig)
	if err != nil || bad != nil || !ed25519.Verify(key(s.By).Public().(ed25519.PublicKey), raw, sig) {
		return contract.Machine{}, signing.ErrSignature
	}
	return list.Machines[i], nil
}

func (b *Book) Fresh(context.Context) error {
	b.w.mu.Lock()
	list, away := b.w.list, b.w.away
	b.w.mu.Unlock()
	b.mu.Lock()
	defer b.mu.Unlock()
	if away == nil && b.list.N > 0 { // one without a list believes none that the hub shows
		b.list = list
	}
	return away
}
