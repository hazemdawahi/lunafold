package sync

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The machines of the tests of signed changes. A fakeBook signs with a hash that nobody but these machines makes, and refuses
// what package signing refuses, with an error for each reason.

const (
	fakeSpace = "spc_01kdq0000000000000000000dd"
	macID     = "dev_01kdq0000000000000000000a1"
	pcID      = "dev_01kdq0000000000000000000a2"
	boxID     = "dev_01kdq0000000000000000000b1"
)

var (
	errFakeList     = errors.New("a newer list")
	errFakeUnknown  = errors.New("not on the list")
	errFakeMayNot   = errors.New("may not")
	errFakeContent  = errors.New("other content")
	errFakeSigned   = errors.New("another signature")
	fakeWhy         = map[error]reason{errFakeList: reasonList, errFakeUnknown: reasonUnknownWriter, errFakeMayNot: reasonNotAllowed, errFakeContent: reasonContent, errFakeSigned: reasonSignature}
	fakeListOfThree = contract.MachineList{N: 1, Machines: []contract.Machine{
		{ID: macID, Name: "MacBook Air", Kind: contract.KindComputer, Day: "mac"},
		{ID: pcID, Name: "My PC", Kind: contract.KindComputer, Day: "pc"},
		{ID: boxID, Name: "gpu-box", Kind: contract.KindServer, Day: "box", Files: contract.FilesAll},
	}}
)

type fakeBook struct {
	me   string
	list contract.MachineList
}

func (b *fakeBook) Me() string { return b.me }

func (b *fakeBook) Place() int { return slices.Index([]string{macID, pcID, boxID}, b.me) }

func (b *fakeBook) machine(id string) (contract.Machine, error) {
	i := slices.IndexFunc(b.list.Machines, func(m contract.Machine) bool { return m.ID == id })
	if i < 0 {
		return contract.Machine{}, errFakeUnknown
	}
	return b.list.Machines[i], nil
}

func fakeSig(day string, raw []byte) string {
	h := sha256.Sum256(append([]byte(day+"\x00"), raw...))
	return hex.EncodeToString(h[:])
}

func fakeChange(ns string, e contract.Entry, before, stamp int64) contract.SignedChange {
	c := contract.SignedChange{Namespace: ns, Path: e.Path, Kind: contract.SignedChangeKind(e.Kind), Before: before, Stamp: stamp}
	if c.Kind != contract.ChangeGone {
		c.Content, c.Exec, c.MtimeMs, c.BytesFrom, c.Override, c.Result, c.Cut, c.Wal = e.ContentID, e.Exec, e.MtimeMs, e.BytesFrom, e.NeverSyncOverride, e.Result, e.Cut, e.Wal
	}
	return c
}

func (b *fakeBook) SignChange(ns string, e contract.Entry, before, stamp int64) (contract.ChangeSigned, error) {
	m, err := b.machine(b.me)
	if err != nil {
		return contract.ChangeSigned{}, err
	}
	s := contract.ChangeSigned{SignedHead: contract.SignedHead{Format: contract.SignedFormat, By: b.me, List: b.list.N}, Before: before, Stamp: stamp}
	raw, err := fakeChange(ns, e, before, stamp).Bytes("dep", s.SignedHead)
	s.Sig = fakeSig(m.Day, raw)
	return s, err
}

func (b *fakeBook) CheckChange(ns string, e contract.Entry, s contract.ChangeSigned) (contract.Machine, error) {
	if s.List > b.list.N {
		return contract.Machine{}, errFakeList
	}
	m, err := b.machine(s.By)
	if err != nil {
		return m, err
	}
	if !wholeEntry(e) && contract.SignedChangeKind(e.Kind) != contract.ChangeGone {
		return m, errFakeContent
	}
	raw, err := fakeChange(ns, e, s.Before, s.Stamp).Bytes("dep", s.SignedHead)
	if err != nil || s.Sig != fakeSig(m.Day, raw) {
		return m, errFakeSigned
	}
	return m, nil
}

func (b *fakeBook) Sign(purpose contract.SignedPurpose, text string) (contract.Signed, error) {
	m, err := b.machine(b.me)
	if err != nil {
		return contract.Signed{}, err
	}
	s := contract.Signed{SignedHead: contract.SignedHead{Format: contract.SignedFormat, By: b.me, List: b.list.N}, With: contract.WithDay, Text: text}
	if purpose == contract.PurposeDeletes {
		s.With = contract.WithYes
	}
	raw, err := contract.SignedBytes(purpose, "dep", s.SignedHead, text)
	s.Sig = fakeSig(m.Day+string(s.With), raw)
	return s, err
}

func (b *fakeBook) Check(purpose contract.SignedPurpose, s contract.Signed) (contract.Machine, error) {
	m, err := b.machine(s.By)
	if err != nil {
		return m, err
	}
	raw, err := contract.SignedBytes(purpose, "dep", s.SignedHead, s.Text)
	if err != nil || s.Sig != fakeSig(m.Day+string(s.With), raw) || (purpose == contract.PurposeDeletes) != (s.With == contract.WithYes) {
		return m, errFakeSigned
	}
	return m, nil
}

func (b *fakeBook) rules() signedRules {
	return signedRules{ns: fakeSpace, book: b, why: func(err error) reason { return fakeWhy[err] }}
}

// fakeFile is an entry of a file with this text.
func fakeFile(p, text string, version int64) contract.Entry {
	d := digestBytes([]byte(text))
	return contract.Entry{Path: p, Kind: contract.EntryFile, Version: version, Size: d.Size, Chunks: d.Chunks, ContentID: d.ContentID, MtimeMs: 1798599999000}
}

// signedBy is e, or the delete of e.Path, as machine id signed it.
func signedBy(t testing.TB, id string, list contract.MachineList, e contract.Entry, before, stamp int64) incoming {
	t.Helper()
	s, err := (&fakeBook{me: id, list: list}).SignChange(fakeSpace, e, before, stamp)
	if err != nil {
		t.Fatal(err)
	}
	it := incoming{Path: e.Path, Entry: &e, Signed: &s}
	if contract.SignedChangeKind(e.Kind) == contract.ChangeGone {
		it.Entry = nil
	}
	return it
}

func fakeStamps(t testing.TB, dir string) *stampBook {
	t.Helper()
	db, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.close() })
	return newStamps(db, fakeSpace)
}

func mustJSON(t testing.TB, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
