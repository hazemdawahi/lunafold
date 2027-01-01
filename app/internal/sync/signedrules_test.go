package sync

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const (
	rulesNS        = "spc_01kdq0000000000000000000dd"
	rulesWorkspace = "dep_01kdq0000000000000000000aa"
)

var (
	errRuleUpdate, errRuleContent            = errors.New("update"), errors.New("content")
	errRuleWriter, errRuleList               = errors.New("writer"), errors.New("list")
	errRuleMayNot, errRuleSignature          = errors.New("may not"), errors.New("signature")
	ruleReasons                              = map[error]reason{errRuleUpdate: reasonFormat, errRuleContent: reasonContent, errRuleWriter: reasonUnknownWriter, errRuleList: reasonList, errRuleMayNot: reasonNotAllowed, errRuleSignature: reasonSignature}
	_                               signBook = (*ruleBook)(nil)
)

// ruleBook signs and checks with real keys, as the Book of package signing does.
type ruleBook struct {
	me   string
	list contract.MachineList
	keys map[string]ed25519.PrivateKey // of all machines, so that a test can sign as any
}

func ruleKey(id string) ed25519.PrivateKey {
	seed := sha256.Sum256([]byte(id))
	return ed25519.NewKeyFromSeed(seed[:])
}

func ruleMachine(id, name string, kind contract.MachineKind) contract.Machine {
	m := contract.Machine{ID: id, Name: name, Kind: kind, Day: base64.RawURLEncoding.EncodeToString(ruleKey(id).Public().(ed25519.PublicKey))}
	if kind == contract.KindServer {
		m.Files = contract.FilesAll
	}
	return m
}

const (
	devA, devB, devC = "dev_01kdq0000000000000000000a1", "dev_01kdq0000000000000000000b2", "dev_01kdq0000000000000000000c3"
	devGone          = "dev_01kdq0000000000000000000d4"
)

// ruleBooks are the Books of two computers and a server with files.
func ruleBooks() map[string]*ruleBook {
	list := contract.MachineList{N: 7, Machines: []contract.Machine{
		ruleMachine(devA, "MacBook Air", contract.KindComputer), ruleMachine(devB, "My PC", contract.KindComputer), ruleMachine(devC, "gpu-box", contract.KindServer),
	}}
	out := map[string]*ruleBook{}
	for _, id := range []string{devA, devB, devC, devGone} {
		out[id] = &ruleBook{me: id, list: contract.MachineList{N: list.N, Machines: slices.Clone(list.Machines)}}
	}
	return out
}

func (b *ruleBook) Me() string { return b.me }

func (b *ruleBook) Place() int { return slices.Index([]string{devA, devB, devC, devGone}, b.me) }

func (b *ruleBook) changeOf(ns string, e contract.Entry, before, stamp int64) (contract.SignedChange, error) {
	c := contract.SignedChange{Namespace: ns, Path: e.Path, Kind: contract.SignedChangeKind(e.Kind), Before: before, Stamp: stamp}
	switch c.Kind {
	case contract.ChangeGone:
		return c, nil
	case contract.ChangeDir:
		c.MtimeMs = e.MtimeMs
		return c, nil
	case contract.ChangeFile:
		size := int64(0)
		for _, p := range e.Chunks {
			size += p.Size
		}
		c.Content, c.Exec, c.Wal = contract.ContentID(e.Chunks), e.Exec, e.Wal
		if size != e.Size {
			return c, errRuleContent
		}
	case contract.ChangeSymlink:
		c.Content = contract.SymlinkContentID(e.Target)
	default:
		return c, errRuleUpdate
	}
	if c.Content != e.ContentID {
		return c, errRuleContent
	}
	c.MtimeMs, c.BytesFrom, c.Override, c.Result, c.Cut = e.MtimeMs, e.BytesFrom, e.NeverSyncOverride, e.Result, e.Cut
	return c, nil
}

func (b *ruleBook) SignChange(ns string, e contract.Entry, before, stamp int64) (contract.ChangeSigned, error) {
	c, err := b.changeOf(ns, e, before, stamp)
	if err != nil {
		return contract.ChangeSigned{}, err
	}
	s := contract.ChangeSigned{SignedHead: contract.SignedHead{Format: contract.SignedFormat, By: b.me, List: b.list.N}, Before: before, Stamp: stamp}
	raw, err := c.Bytes(rulesWorkspace, s.SignedHead)
	if err != nil {
		return s, err
	}
	s.Sig = base64.RawURLEncoding.EncodeToString(ed25519.Sign(ruleKey(b.me), raw))
	return s, nil
}

func (b *ruleBook) CheckChange(ns string, e contract.Entry, s contract.ChangeSigned) (contract.Machine, error) {
	if s.Format != contract.SignedFormat || s.Key != 0 {
		return contract.Machine{}, errRuleUpdate
	}
	if s.List > b.list.N {
		return contract.Machine{}, errRuleList
	}
	i := slices.IndexFunc(b.list.Machines, func(m contract.Machine) bool { return m.ID == s.By })
	if i < 0 {
		return contract.Machine{}, errRuleWriter
	}
	m := b.list.Machines[i]
	if m.Kind != contract.KindComputer && (m.Files != contract.FilesAll || e.NeverSyncOverride) {
		return contract.Machine{}, errRuleMayNot
	}
	c, err := b.changeOf(ns, e, s.Before, s.Stamp)
	if err != nil {
		return contract.Machine{}, err
	}
	raw, err := c.Bytes(rulesWorkspace, s.SignedHead)
	if err != nil {
		return contract.Machine{}, errRuleSignature
	}
	sig, err := base64.RawURLEncoding.DecodeString(s.Sig)
	key, _ := base64.RawURLEncoding.DecodeString(m.Day)
	if err != nil || !ed25519.Verify(key, raw, sig) {
		return contract.Machine{}, errRuleSignature
	}
	return m, nil
}

func (b *ruleBook) rules() signedRules {
	return signedRules{ns: rulesNS, book: b, why: func(err error) reason { return ruleReasons[err] }}
}

func ruleFile(p, text string) contract.Entry {
	sum := sha256.Sum256([]byte(text))
	chunks := []contract.Chunk{{SHA256: hex.EncodeToString(sum[:]), Size: int64(len(text))}}
	return contract.Entry{Path: p, Kind: contract.EntryFile, Size: int64(len(text)), Chunks: chunks, ContentID: contract.ContentID(chunks), MtimeMs: 1000}
}

func ruleDir(p string) contract.Entry { return contract.Entry{Path: p, Kind: contract.EntryDir} }

func ruleLink(p, target string) contract.Entry {
	return contract.Entry{Path: p, Kind: contract.EntrySymlink, Target: target, ContentID: contract.SymlinkContentID(target)}
}

// ruleSigned is a change as the hub gives it, signed by that machine. e with the kind gone: a delete.
func ruleSigned(t testing.TB, b *ruleBook, e contract.Entry, before, stamp int64) incoming {
	t.Helper()
	s, err := b.SignChange(rulesNS, e, before, stamp)
	if err != nil {
		t.Fatal(err)
	}
	in := incoming{Path: e.Path, Signed: &s}
	if contract.SignedChangeKind(e.Kind) != contract.ChangeGone {
		in.Entry = &e
	}
	return in
}

func ruleEdited(in incoming, entry func(e *contract.Entry), sign func(s *contract.ChangeSigned)) incoming {
	if entry != nil {
		e := *in.Entry
		e.Chunks = slices.Clone(e.Chunks)
		entry(&e)
		in.Entry = &e
	}
	if sign != nil {
		s := *in.Signed
		sign(&s)
		in.Signed = &s
	}
	return in
}

// Every reason of state.md §18.4, 1 to 5, and the rows of §18.15 that are about one change alone.
func TestSignedRulesCheck(t *testing.T) {
	books := ruleBooks()
	a, b, server, gone := books[devA], books[devB], books[devC], books[devGone]
	const p = "work/notes.md"
	good := ruleSigned(t, b, ruleFile(p, "hello"), 5, 9)
	link := ruleSigned(t, b, ruleLink(p, "../x"), 5, 9)
	del := ruleSigned(t, b, goneEntry(p), 5, 9)
	flip := func(s *contract.ChangeSigned) { s.Sig = strings.Repeat("A", len(s.Sig)) }
	other := func(b *ruleBook, by string) *ruleBook { return &ruleBook{me: by, list: b.list} }

	otherSpace := good
	{
		s, err := b.SignChange("spc_01kdq0000000000000000000ee", *good.Entry, 5, 9)
		if err != nil {
			t.Fatal(err)
		}
		otherSpace.Signed = &s
	}
	purpose := ruleEdited(good, nil, func(s *contract.ChangeSigned) {
		raw, err := contract.SignedBytes(contract.PurposeStart, rulesWorkspace, s.SignedHead, "{}")
		if err != nil {
			t.Fatal(err)
		}
		s.Sig = base64.RawURLEncoding.EncodeToString(ed25519.Sign(ruleKey(devB), raw))
	})
	workspace := ruleEdited(good, nil, func(s *contract.ChangeSigned) {
		c, _ := b.changeOf(rulesNS, *good.Entry, 5, 9)
		raw, err := c.Bytes("dep_01kdq0000000000000000000zz", s.SignedHead)
		if err != nil {
			t.Fatal(err)
		}
		s.Sig = base64.RawURLEncoding.EncodeToString(ed25519.Sign(ruleKey(devB), raw))
	})
	override := ruleFile(p, "hello")
	override.NeverSyncOverride = true
	newer := &ruleBook{me: devB, list: contract.MachineList{N: 8, Machines: b.list.Machines}}
	noFiles := &ruleBook{me: devA, list: contract.MachineList{N: 7, Machines: slices.Clone(a.list.Machines)}}
	noFiles.list.Machines[2].Files = ""

	for _, c := range []struct {
		name string
		in   incoming
		book *ruleBook
		why  reason
	}{
		{"a file of a computer", good, a, ""},
		{"a link", link, a, ""},
		{"a folder", ruleSigned(t, b, ruleDir(p), 0, 9), a, ""},
		{"a delete", del, a, ""},
		{"a file of a server with files", ruleSigned(t, server, ruleFile(p, "x"), 0, 9), a, ""},
		{"never sync, by a computer", ruleSigned(t, b, override, 0, 9), a, ""},
		{"a false deviceId beside a good signature", ruleEdited(good, func(e *contract.Entry) { e.DeviceID, e.DeviceName, e.Version = devA, "x", 99 }, nil), a, ""},
		// 1
		{"without a signature", incoming{Path: p, Entry: good.Entry}, a, reasonUnsigned},
		{"a delete without one", incoming{Path: p}, a, reasonUnsigned},
		{"a folder without one", incoming{Path: p, Entry: &contract.Entry{Path: p, Kind: contract.EntryDir}}, a, reasonUnsigned},
		// 2
		{"format 2", ruleEdited(good, nil, func(s *contract.ChangeSigned) { s.Format = 2 }), a, reasonFormat},
		{"a delete with format 2", ruleEdited(del, nil, func(s *contract.ChangeSigned) { s.Format = 2 }), a, reasonFormat},
		{"key 1", ruleEdited(good, nil, func(s *contract.ChangeSigned) { s.Key = 1 }), a, reasonFormat},
		{"an unknown kind", ruleEdited(good, func(e *contract.Entry) { e.Kind = "box" }, nil), a, reasonFormat},
		{"an unknown kind of an unknown writer", ruleEdited(good, func(e *contract.Entry) { e.Kind = "box" }, func(s *contract.ChangeSigned) { s.By = devGone }), a, reasonFormat},
		{"an entry with the kind of a delete", ruleEdited(good, func(e *contract.Entry) { e.Kind = "gone" }, nil), a, reasonFormat},
		// 3
		{"a machine that was removed", ruleSigned(t, gone, ruleFile(p, "x"), 0, 9), a, reasonUnknownWriter},
		{"signed with a newer list", ruleSigned(t, newer, ruleFile(p, "x"), 0, 9), a, reasonList},
		{"a new machine of a list that is held back", ruleSigned(t, &ruleBook{me: devGone, list: newer.list}, ruleFile(p, "x"), 0, 9), a, reasonList},
		// 4
		{"never sync, by a server", ruleSigned(t, server, override, 0, 9), a, reasonNotAllowed},
		{"a server without files", ruleSigned(t, server, ruleFile(p, "x"), 0, 9), noFiles, reasonNotAllowed},
		{"a delete of a server without files", ruleSigned(t, server, goneEntry(p), 0, 9), noFiles, reasonNotAllowed},
		{"a stamp that is not above before", ruleSigned(t, b, ruleFile(p, "x"), 9, 9), a, reasonNotAllowed},
		{"a server's stamp near the largest number", ruleSigned(t, server, ruleFile(p, "x"), 9, 2*contract.StampClockMaxMs+1), a, reasonNotAllowed},
		{"a server's delete with such a stamp", ruleSigned(t, server, goneEntry(p), 9, stampMax), a, reasonNotAllowed},
		{"a server's stamp of a clock that is far ahead", ruleSigned(t, server, ruleFile(p, "x"), 9, 2*contract.StampClockMaxMs), a, ""},
		{"a computer's, whatever it is", ruleSigned(t, b, ruleFile(p, "x"), 9, stampMax), a, ""},
		{"a stamp above every number", ruleSigned(t, b, ruleFile(p, "x"), 9, stampMax+1), a, reasonNotAllowed},
		// 5
		{"other pieces, contentId left", ruleEdited(good, func(e *contract.Entry) { e.Chunks[0].SHA256 = strings.Repeat("ab", 32) }, nil), a, reasonContent},
		{"another size", ruleEdited(good, func(e *contract.Entry) { e.Size++ }, nil), a, reasonContent},
		{"another target", ruleEdited(link, func(e *contract.Entry) { e.Target = "/etc" }, nil), a, reasonContent},
		{"other pieces with their contentId", ruleEdited(good, func(e *contract.Entry) { *e = ruleFile(p, "evil") }, nil), a, reasonSignature},
		{"exec", ruleEdited(good, func(e *contract.Entry) { e.Exec = true }, nil), a, reasonSignature},
		{"the time", ruleEdited(good, func(e *contract.Entry) { e.MtimeMs++ }, nil), a, reasonSignature},
		{"a time below 0", ruleEdited(good, func(e *contract.Entry) { e.MtimeMs = -1 }, nil), a, reasonSignature},
		{"bytesFrom", ruleEdited(good, func(e *contract.Entry) { e.BytesFrom = devC }, nil), a, reasonSignature},
		{"override", ruleEdited(good, func(e *contract.Entry) { e.NeverSyncOverride = true }, nil), a, reasonSignature},
		{"the path", ruleEdited(good, func(e *contract.Entry) { e.Path = "work/other.md" }, nil), a, reasonSignature},
		{"a good change at another path", incoming{Path: "work/other.md", Entry: good.Entry, Signed: good.Signed}, a, reasonSignature},
		{"a delete at another path", incoming{Path: "work/other.md", Signed: del.Signed}, a, reasonSignature},
		{"another space", otherSpace, a, reasonSignature},
		{"another workspace", workspace, a, reasonSignature},
		{"the purpose start", purpose, a, reasonSignature},
		{"a delete with the signature of a file", incoming{Path: p, Signed: good.Signed}, a, reasonSignature},
		{"a file with the signature of a delete", incoming{Path: p, Entry: good.Entry, Signed: del.Signed}, a, reasonSignature},
		{"another before", ruleEdited(good, nil, func(s *contract.ChangeSigned) { s.Before = 4 }), a, reasonSignature},
		{"another stamp", ruleEdited(good, nil, func(s *contract.ChangeSigned) { s.Stamp = 10 }), a, reasonSignature},
		{"an invented signature", ruleEdited(good, nil, flip), a, reasonSignature},
		{"an invented delete", ruleEdited(del, nil, flip), a, reasonSignature},
		{"a computer named as the writer of a server's", ruleEdited(ruleSigned(t, server, ruleFile(p, "x"), 0, 9), nil, func(s *contract.ChangeSigned) { s.By = devB }), a, reasonSignature},
		{"signed by one with the name of another", ruleSigned(t, other(a, devGone), ruleFile(p, "x"), 0, 9), a, reasonUnknownWriter},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := c.book.rules().check(c.in)
			if got.Why != c.why {
				t.Fatalf("reason %q, want %q", got.Why, c.why)
			}
			if (got.Why == "") != got.K.is() || got.Why == "" && (got.K.Stamp != c.in.Signed.Stamp || got.K.Gone != (c.in.Entry == nil) || got.By.ID != c.in.Signed.By) {
				t.Fatalf("K %+v by %q", got.K, got.By.ID)
			}
		})
	}

	kept := a.rules()
	kept.stays = func(q string) bool { return q == p }
	for name, c := range map[string]struct {
		in  incoming
		why reason
	}{
		"a computer":                  {good, reasonNotAllowed},
		"this computer itself":        {ruleSigned(t, a, ruleFile(p, "x"), 0, 9), reasonNotAllowed},
		"a delete":                    {del, reasonNotAllowed},
		"a server":                    {ruleSigned(t, server, ruleFile(p, "x"), 0, 9), reasonNotAllowed},
		"a false signature, too":      {ruleEdited(good, nil, flip), reasonNotAllowed},
		"a removed machine says that": {ruleSigned(t, gone, ruleFile(p, "x"), 0, 9), reasonUnknownWriter},
	} {
		if got := kept.check(c.in); got.Why != c.why {
			t.Errorf("a folder that stays here, %s: %q, want %q", name, got.Why, c.why)
		}
	}
	if got := (signedRules{ns: rulesNS, book: a, why: func(error) reason { return "" }}).check(ruleEdited(good, nil, flip)); got.Why != reasonList {
		t.Errorf("an error without a reason gives %q", got.Why)
	}
}

// rulePlace builds what is here for a test: the texts are of one path.
type rulePlace struct {
	t testing.TB
	r signedRules
	p string
}

func (w rulePlace) taken(in incoming) here {
	c := w.r.check(in)
	if c.Why != "" {
		w.t.Fatal(c.Why)
	}
	return here{Is: standsTaken, K: c.K, Content: contentOf(*in.Entry)}
}

func (w rulePlace) own(k known, text string) here {
	return here{Is: standsOwn, K: k, Content: contentOf(ruleFile(w.p, text))}
}

func (w rulePlace) checked(in ...incoming) (out []checked) {
	for _, i := range in {
		out = append(out, w.r.check(i))
	}
	return out
}

// say is a plan in one line: what a test compares.
func say(p signedPlan) string {
	var out []string
	for _, s := range p.Steps {
		w := map[deed]string{deedKnow: "know", deedLand: "land", deedBoth: "both", deedStays: "stays"}[s.Do]
		if s.In.Entry == nil {
			w += " gone"
		}
		w += fmt.Sprint(" ", s.In.K.Stamp)
		if s.Keep {
			w += " keep"
		}
		if s.Was.is() {
			w += fmt.Sprint(" was ", s.Was.Stamp)
		}
		out = append(out, w)
	}
	if p.Send {
		base := "absent"
		if p.Base.Version != nil {
			base = fmt.Sprint("v", *p.Base.Version)
		}
		out = append(out, fmt.Sprintf("send on %d %s", p.Before, base))
	}
	if p.Wait {
		out = append(out, "wait")
	}
	for _, n := range p.Not {
		out = append(out, "not "+string(n.Why))
	}
	return strings.Join(out, ", ")
}

// Every row of the table of state.md §18.5, and what follows it there.
func TestSignedRulesTable(t *testing.T) {
	books := ruleBooks()
	a, b, server := books[devA], books[devB], books[devC]
	const p = "work/notes.md"
	w := rulePlace{t, a.rules(), p}
	file := func(text string, before, stamp int64) incoming {
		e := ruleFile(p, text)
		e.Version = stamp + 1000 // the hub's own number
		return ruleSigned(t, b, e, before, stamp)
	}
	gone := func(before, stamp int64) incoming { return ruleSigned(t, b, goneEntry(p), before, stamp) }
	byServer := func(text string, before, stamp int64) incoming {
		return ruleSigned(t, server, ruleFile(p, text), before, stamp)
	}
	goneByServer := func(before, stamp int64) incoming { return ruleSigned(t, server, goneEntry(p), before, stamp) }
	dir := func(before, stamp int64) incoming { return ruleSigned(t, b, ruleDir(p), before, stamp) }
	at100 := w.taken(ruleSigned(t, a, ruleFile(p, "here"), 50, 100))
	dir100 := w.taken(ruleSigned(t, a, ruleDir(p), 50, 100))
	gone100 := here{K: w.checked(gone(50, 100))[0].K}
	lost := here{K: at100.K, Content: at100.Content, Lost: true}
	deleted := here{K: at100.K, Content: at100.Content}
	never := w.own(known{}, "mine")
	changed := w.own(at100.K, "mine")
	servers := at100
	servers.OfServer = true
	edited := changed
	edited.Base = at100.Content
	anew := w.own(gone100.K, "mine")
	sentK := w.checked(ruleSigned(t, a, ruleFile(p, "sent"), 100, 150))[0].K
	sent := w.own(at100.K, "written since")
	sent.Sent = sentK.Sum
	ownGone := ruleSigned(t, a, goneEntry(p), 100, 180)
	deletedSent := deleted
	deletedSent.Sent = w.checked(ownGone)[0].K.Sum
	again := ruleSigned(t, a, ruleFile(p, "here"), 100, 180)
	sentAgain := at100
	sentAgain.Sent = w.checked(again)[0].K.Sum
	dirAgain := ruleSigned(t, a, ruleDir(p), 100, 180)
	dirSent := dir100
	dirSent.Sent = w.checked(dirAgain)[0].K.Sum
	badSig := func(in incoming) incoming {
		return ruleEdited(in, nil, func(s *contract.ChangeSigned) { s.Sig = strings.Repeat("A", 86) })
	}
	format := func(in incoming) incoming {
		return ruleEdited(in, nil, func(s *contract.ChangeSigned) { s.Format = 2 })
	}
	heldBack := func(in incoming) incoming {
		return ruleEdited(in, nil, func(s *contract.ChangeSigned) { s.List = 8 })
	}

	for _, c := range []struct {
		name  string
		h     here
		items []incoming
		want  string
	}{
		// A file, link or folder with K.
		{"before is K", at100, []incoming{file("b", 100, 200)}, "land 200"},
		{"before is above K, and the way was not shown", at100, []incoming{file("b", 150, 200)}, "land 200 keep"},
		{"the way was shown", at100, []incoming{file("x", 100, 150), file("b", 150, 200)}, "land 200"},
		{"a hole in the way", at100, []incoming{file("x", 100, 150), file("b", 170, 200)}, "land 200 keep"},
		{"a hole in front of the way", at100, []incoming{file("x", 120, 150), file("b", 150, 200)}, "land 200 keep"},
		{"a step that does not check out is no step", at100, []incoming{badSig(file("x", 100, 150)), file("b", 150, 200)}, "land 200 keep, not signature"},
		{"it changed here since", changed, []incoming{file("b", 100, 200)}, "both 200"},
		{"the same content, newer", at100, []incoming{file("here", 100, 200)}, "know 200"},
		{"the same content, whose writer never saw it", at100, []incoming{file("here", 0, 200)}, "know 200"},
		{"the same content after a hidden step", at100, []incoming{file("here", 150, 200)}, "know 200"},
		{"there and back again", at100, []incoming{file("x", 100, 150), file("here", 150, 200)}, "know 200"},
		{"deleted and made again", at100, []incoming{gone(100, 150), file("b", 150, 200)}, "land 200"},
		{"signed again", at100, []incoming{file("here", 100, 101)}, "know 101"},
		// K says that its writer knew 50. So a text of 40 or 50 is one that it replaced, and one of 90 is a text that it never saw, as when the clock
		// of that writer was ahead. Until D-1626 that one was not used either, and went away on every computer where it lay.
		{"older", at100, []incoming{file("old", 0, 40)}, "send on 100 v1040, not older"},
		{"the very one that K replaced", at100, []incoming{file("old", 0, 50)}, "send on 100 v1050, not older"},
		{"older, and the writer of what is here never saw it", at100, []incoming{file("theirs", 0, 90)}, "both 90 was 100"},
		{"that, and the same text is here", at100, []incoming{file("here", 0, 90)}, "send on 100 v1090, not older"},
		{"the very one", at100, []incoming{ruleSigned(t, a, ruleFile(p, "here"), 50, 100)}, ""},
		{"the same moment on two machines", at100, []incoming{file("b", 50, 100)}, "both 100 was 100"},
		{"neither saw the other", at100, []incoming{file("b", 50, 200)}, "both 200 was 100"},
		{"neither saw the other, a link", at100, []incoming{ruleSigned(t, b, ruleLink(p, "x"), 0, 200)}, "both 200 was 100"},
		{"a folder takes the place of a file it saw", at100, []incoming{dir(100, 200)}, "land 200"},
		{"folder and folder", dir100, []incoming{dir(0, 200)}, "know 200"},
		{"a file takes the place of a folder it never saw", dir100, []incoming{file("b", 0, 200)}, "both 200 was 100"},
		{"nothing of a folder is kept", dir100, []incoming{file("b", 150, 200)}, "land 200"},
		{"a delete that saw it", at100, []incoming{gone(100, 200)}, "land gone 200"},
		{"a delete after a hidden step", at100, []incoming{gone(150, 200)}, "land gone 200 keep"},
		{"a delete that never saw it", at100, []incoming{gone(50, 200)}, "stays gone 200, send on 200 absent"},
		{"deleted, and the delete signed again", at100, []incoming{gone(100, 150), gone(150, 200)}, "land gone 200"},
		{"an old delete", at100, []incoming{gone(50, 90)}, "send on 100 absent, not older"},
		// What a computer wrote and a server replaces or deletes is kept first.
		{"a server writes over a computer's", at100, []incoming{byServer("b", 100, 200)}, "land 200 keep"},
		{"a server deletes a computer's", at100, []incoming{goneByServer(100, 200)}, "land gone 200 keep"},
		{"a server writes over a server's", servers, []incoming{byServer("b", 100, 200)}, "land 200"},
		{"a computer writes over a computer's, then a server over that", at100, []incoming{file("x", 100, 150), byServer("b", 150, 200)}, "land 200"},
		{"a server signs the same text, then deletes it", at100, []incoming{byServer("here", 100, 150), goneByServer(150, 200)}, "land gone 200 keep"},
		{"a server writes twice over a computer's", at100, []incoming{byServer("x", 100, 150), byServer("b", 150, 200)}, "land 200 keep"},
		{"a server's text goes back to the computer's", at100, []incoming{byServer("x", 100, 150), byServer("here", 150, 200)}, "know 200"},
		{"a server writes over a computer's, then a computer over that", at100, []incoming{byServer("x", 100, 150), file("b", 150, 200)}, "land 200 keep"},
		{"a server deletes a computer's and makes it anew", at100, []incoming{goneByServer(100, 150), byServer("b", 150, 200)}, "land 200 keep"},
		{"a computer deletes it, and a server makes it anew", at100, []incoming{gone(100, 150), byServer("b", 150, 200)}, "land 200"},
		{"a server that never saw it", at100, []incoming{byServer("b", 50, 200)}, "both 200 was 100"},
		{"a server's delete, and a folder", dir100, []incoming{goneByServer(100, 200)}, "land gone 200"},
		// A file that this device never sent.
		{"never sent, the same", w.own(known{}, "b"), []incoming{file("b", 0, 200)}, "know 200"},
		{"never sent, another", never, []incoming{file("b", 0, 200)}, "both 200"},
		{"never sent, a delete", never, []incoming{gone(0, 200)}, "stays gone 200, send on 200 absent"},
		{"it changed here since, a delete", changed, []incoming{gone(100, 200)}, "stays gone 200, send on 200 absent"},
		{"made again here after a delete, and an old one comes", anew, []incoming{file("old", 0, 90)}, "send on 100 v1090, not older"},
		{"made again here after a delete, and elsewhere", anew, []incoming{file("b", 100, 200)}, "both 200"},
		{"it changed here since, and the text before it is only signed again", edited, []incoming{file("here", 100, 200)}, "know 200, send on 200 v1200"},
		{"that, and then another one", edited, []incoming{file("here", 100, 150), file("b", 150, 200)}, "both 200"},
		{"it changed here since, and elsewhere", edited, []incoming{file("b", 100, 200)}, "both 200"},
		// Nothing here, and K is a delete.
		{"made anew", gone100, []incoming{file("b", 100, 200)}, "land 200"},
		{"made anew by one that knew of no delete", gone100, []incoming{file("b", 0, 200)}, "land 200"},
		// The delete says that its writer knew 50. So a text of 90 is no old version of what it deleted: nobody who deleted has seen it, as when
		// that one's clock was ahead and the hub's storage went back. Until D-1589 it was not used, for as long as the clock had been ahead.
		// The hub forgot that delete, and its writer had seen both: it goes up again (D-1701).
		{"an old version of a deleted file", gone100, []incoming{file("old", 0, 40)}, "send on 100 v1040, not older"},
		{"the very text that was deleted", gone100, []incoming{file("old", 0, 50)}, "send on 100 v1050, not older"},
		{"a text that the delete did not see", gone100, []incoming{file("new", 50, 90)}, "land 90"},
		{"two of them, one on top of the other", gone100, []incoming{file("new", 50, 80), file("newer", 80, 90)}, "land 90"},
		{"an older delete", gone100, []incoming{gone(50, 90)}, "not older"},
		{"it landed, and the hub shows that delete", here{Is: standsTaken, K: gone100.K, Content: contentOf(ruleFile(p, "new"))}, []incoming{gone(50, 100)}, "send on 100 absent"},
		{"one of which nobody knows what it saw", here{K: known{Stamp: 100, By: gone100.K.By, Gone: true, Sum: gone100.K.Sum}}, []incoming{file("new", 50, 90)}, "not older"},
		{"the same moment as the delete", gone100, []incoming{file("old", 0, 100)}, "not older"},
		{"a newer delete", gone100, []incoming{gone(0, 200)}, "know gone 200"},
		// Nothing here, and K is an entry that the disk lost.
		{"lost, the very one", lost, []incoming{ruleSigned(t, a, ruleFile(p, "here"), 50, 100)}, "land 100"},
		{"lost, a newer one", lost, []incoming{file("b", 100, 200)}, "land 200"},
		{"lost, another one of the same moment", lost, []incoming{file("b", 0, 100)}, "land 100"},
		{"lost, an older one", lost, []incoming{file("old", 0, 40)}, "not older"},
		{"lost, and one that its writer never saw", lost, []incoming{file("theirs", 0, 90)}, "land 90"},
		{"lost, and nothing at the hub", lost, nil, ""},
		// Nothing here, nothing known.
		{"new", here{}, []incoming{file("b", 0, 200)}, "land 200"},
		{"new, with a past", here{}, []incoming{file("b", 150, 200)}, "land 200"},
		{"a delete of what never was here", here{}, []incoming{gone(150, 200)}, "know gone 200"},
		{"made and deleted meanwhile", here{}, []incoming{file("b", 0, 150), gone(150, 200)}, "know gone 200"},
		// Deleted here, and not sent yet.
		{"deleted here, the hub has it as it was", deleted, []incoming{ruleSigned(t, a, ruleFile(p, "here"), 50, 100)}, "send on 100 v0"},
		{"deleted here, a newer text comes", deleted, []incoming{file("b", 100, 200)}, "land 200"},
		{"deleted here, signed again there", deleted, []incoming{file("here", 100, 200)}, "know 200, send on 200 v1200"},
		{"deleted here, another text of the same moment", deleted, []incoming{file("b", 0, 100)}, "land 100"},
		{"deleted here, the same text of the same moment", deleted, []incoming{file("here", 0, 100)}, "know 100, send on 100 v1100"},
		{"deleted here and there", deleted, []incoming{gone(100, 200)}, "know gone 200"},
		{"deleted here, the hub shows an older one", deleted, []incoming{file("old", 0, 40)}, "send on 100 v1040, not older"},
		{"deleted here, and the hub shows one that nobody saw", deleted, []incoming{file("theirs", 0, 90)}, "land 90"},
		// Neither of two of one pull saw the other: the first one has to be here before it can be kept.
		{"two of one pull", at100, []incoming{file("x", 100, 150), file("b", 100, 200)}, "land 150, both 200 was 150"},
		{"two of one pull, a delete", at100, []incoming{file("x", 100, 150), gone(100, 200)}, "land 150, stays gone 200, send on 200 absent"},
		{"two of one pull, none here", here{}, []incoming{file("x", 0, 150), file("b", 0, 200)}, "land 150, both 200 was 150"},
		{"two of one pull, and back to the first one", at100, []incoming{file("x", 100, 150), file("b", 100, 200), file("x", 200, 250)}, "land 150, know 250"},
		{"a new text, a delete that never saw it, the text again, and a delete", here{}, []incoming{file("x", 0, 150), gone(100, 200), file("x", 200, 250), gone(250, 300)}, "land 150, land gone 300"},
		{"what is here becomes a copy, then two more steps", at100, []incoming{file("x", 0, 150), file("b", 150, 200)}, "both 200 was 100"},
		{"a delete that stays, then a new text", at100, []incoming{gone(50, 150), file("b", 150, 200)}, "both 200"},
		// This device's own change comes back, and its answer was lost.
		{"its own, and it wrote since", sent, []incoming{ruleSigned(t, a, ruleFile(p, "sent"), 100, 150)}, "know 150, send on 150 v0"},
		{"its own delete after a text that it never saw", deletedSent, []incoming{file("b", 100, 150), ownGone}, "land 150, stays gone 180, send on 180 absent"},
		{"that, and the text goes up on top of it", deletedSent, []incoming{file("b", 100, 150), ownGone, file("b", 180, 200)}, "land 150, know 200"},
		{"its own, then one on top of it", sentAgain, []incoming{again, file("b", 180, 200)}, "know 180, land 200"},
		{"its own, then a server's on top of it", sentAgain, []incoming{again, byServer("b", 180, 200)}, "know 180, land 200 keep"},
		{"its own folder, then a server's delete", dirSent, []incoming{dirAgain, goneByServer(180, 200)}, "know 180, land gone 200"},
		{"its own delete, then a new text", deletedSent, []incoming{ownGone, file("b", 180, 200)}, "know gone 180, land 200"},
		{"its own delete, and nothing else", deletedSent, []incoming{ownGone}, "know gone 180"},
		{"its own after a delete that never saw it", sentAgain, []incoming{gone(100, 150), again}, "know 180"},
		{"its own older text after another's", sent, []incoming{file("b", 100, 120), ruleSigned(t, a, ruleFile(p, "sent"), 100, 150)}, "both 120, both 150 was 120"},
		{"its own, then another's", sent, []incoming{ruleSigned(t, a, ruleFile(p, "sent"), 100, 150), file("b", 150, 200)}, "both 200"},
		// The hub shows less than this device knows.
		{"nothing there", at100, nil, "send on 100 absent"},
		{"nothing there, deleted here", gone100, nil, ""},
		{"one that does not check out", at100, []incoming{badSig(file("evil", 100, 1<<40))}, "send on 100 v1099511628776, not signature"},
		{"an invented delete", at100, []incoming{badSig(gone(100, 1<<40))}, "send on 100 absent, not signature"},
		{"unsigned", at100, []incoming{{Path: p, Entry: &contract.Entry{Path: p, Kind: contract.EntryDir, Version: 3}}}, "send on 100 v3, not unsigned"},
		{"one that does not check out, and nothing here", here{}, []incoming{badSig(file("evil", 0, 200))}, "not signature"},
		{"an old one in the middle says nothing", at100, []incoming{file("old", 0, 40), file("b", 100, 200)}, "land 200"},
		{"one that nobody saw in the middle, and one on top of what is here", at100, []incoming{file("theirs", 0, 90), file("b", 100, 200)}, "both 200 keep was 100"},
		{"what is here becomes a copy, then a delete of both", at100, []incoming{file("b", 50, 200), gone(200, 250)}, "both 200 was 100, land gone 250"},
		// What this program does not know, or cannot know yet.
		{"format 2", at100, []incoming{format(file("b", 100, 200))}, "wait, not format"},
		{"format 2, and a change here", changed, []incoming{format(file("b", 100, 200))}, "wait, not format"},
		{"a delete of format 2", at100, []incoming{format(gone(100, 200))}, "wait, not format"},
		{"format 2, then one that it can read", at100, []incoming{format(file("x", 100, 150)), file("b", 150, 200)}, "land 200 keep, not format"},
		{"a list that is held back", at100, []incoming{heldBack(file("b", 100, 200))}, "wait, not list"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := say(w.r.plan(c.h, w.checked(c.items...), true)); got != c.want {
				t.Fatalf("got  %s\nwant %s", got, c.want)
			}
		})
	}

	for _, c := range []struct {
		h    here
		in   incoming
		want bool
	}{
		{at100, byServer("b", 100, 200), true}, {at100, file("b", 100, 200), false}, {servers, file("b", 100, 200), false},
		{at100, byServer("here", 100, 200), false}, {servers, byServer("here", 100, 200), true}, {servers, file("here", 100, 200), false}, {never, byServer("mine", 0, 200), false},
	} {
		if got := w.r.plan(c.h, w.checked(c.in), true).Steps[0]; got.OfServer != c.want {
			t.Errorf("%s after a server's or not: %v", say(signedPlan{Steps: []step{got}}), got.OfServer)
		}
	}

	// A device's own change with a lost answer, after K moved past it, does not bring K down.
	past := at100
	past.Sent = w.checked(ruleSigned(t, a, ruleFile(p, "sent"), 50, 90))[0].K.Sum
	if got := say(w.r.plan(past, w.checked(ruleSigned(t, a, ruleFile(p, "sent"), 50, 90)), true)); got != "send on 100 v0, not older" {
		t.Errorf("its own older one: %s", got)
	}

	// While more of the feed is on the way, the last change says nothing of what the hub has.
	if got := say(w.r.plan(at100, w.checked(file("old", 0, 40)), false)); got != "" {
		t.Errorf("an old one in the middle of a feed: %s", got)
	}
	if got := say(w.r.plan(at100, nil, false)); got != "" {
		t.Errorf("no change in a feed: %s", got)
	}

	// A machine that was lost at 150 saw nothing that came later, whatever it says. What it wrote itself it saw, though its clock was ahead, and so
	// did whoever signs that again.
	at200, its200 := w.taken(ruleSigned(t, a, ruleFile(p, "here"), 50, 200)), w.taken(file("its own", 50, 200))
	its200.Until = 150
	lostOne := func(in incoming) checked { return w.r.check(in).ofLost(150) }
	for _, c := range []struct {
		name string
		h    here
		c    checked
		want string
	}{
		{"on top of a text from before", at100, lostOne(file("b", 100, 300)), "land 300"},
		{"on top of a later one", at200, lostOne(file("b", 200, 300)), "both 300 was 200"},
		{"a delete of one from before", at100, lostOne(gone(100, 300)), "land gone 300 keep"},
		{"a delete of a later one", at200, lostOne(gone(200, 300)), "stays gone 300, send on 300 absent"},
		{"on top of its own", its200, lostOne(file("b", 200, 300)), "land 300"},
		{"its own, signed again", its200, w.r.check(file("b", 150, 300)), "land 300"},
	} {
		if got := say(w.r.plan(c.h, []checked{c.c}, true)); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}

	// Exec makes another content, but not on a disk that has none.
	exec := ruleFile(p, "here")
	exec.Exec = true
	if got := say(w.r.plan(at100, w.checked(ruleSigned(t, b, exec, 0, 200)), true)); got != "both 200 was 100" {
		t.Errorf("exec: %s", got)
	}
	pc := at100
	pc.NoExec = true
	if got := say(w.r.plan(pc, w.checked(ruleSigned(t, b, exec, 0, 200)), true)); got != "know 200" {
		t.Errorf("exec on Windows: %s", got)
	}
}

// Git's objects have no K: what they are called says what is in them.
func TestSignedRulesGitObject(t *testing.T) {
	for _, p := range []string{"work/.git/objects/ab/" + strings.Repeat("c", 38), "work/.git/modules/lib/objects/ab/" + strings.Repeat("c", 38)} {
		testSignedRulesGitObject(t, p)
	}
}

func testSignedRulesGitObject(t *testing.T, p string) {
	books := ruleBooks()
	w := rulePlace{t, books[devA].rules(), p}
	at := here{Is: standsTaken, Content: contentOf(ruleFile(p, "object"))}
	for _, c := range []struct {
		name string
		h    here
		in   []incoming
		want string
	}{
		{"it is not here", here{}, []incoming{ruleSigned(t, books[devB], ruleFile(p, "object"), 0, 9)}, "land 9"},
		{"it is here in other bytes", at, []incoming{ruleSigned(t, books[devB], ruleFile(p, "packed otherwise"), 5, 9)}, "know 9"},
		{"it comes back", here{}, []incoming{ruleSigned(t, books[devB], goneEntry(p), 5, 9), ruleSigned(t, books[devB], ruleFile(p, "object"), 0, 9)}, "land 9"},
		{"its delete is for git's rules, and nothing is kept", at, []incoming{ruleSigned(t, books[devB], goneEntry(p), 5, 9)}, "land gone 9"},
		{"an invented one", here{}, []incoming{{Path: p, Entry: &contract.Entry{Path: p, Kind: contract.EntryFile}}}, "not unsigned"},
	} {
		if got := say(w.r.plan(c.h, w.checked(c.in...), true)); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
	// A server's delete of one: a computer keeps it and sends nothing, another server carries it out.
	byServer := w.checked(ruleSigned(t, books[devC], goneEntry(p), 0, 9))
	if got := say(w.r.plan(at, byServer, true)); got != "" {
		t.Errorf("a server deletes an object of a computer: %s", got)
	}
	w.r.server = true
	if got := say(w.r.plan(at, byServer, true)); got != "land gone 9" {
		t.Errorf("a server deletes an object of a server: %s", got)
	}
}

// Git's own files (a branch, HEAD, the index) go by the same table; no old value comes back.
func TestSignedRulesGitRef(t *testing.T) {
	books := ruleBooks()
	const p = "work/.git/refs/heads/main"
	w := rulePlace{t, books[devA].rules(), p}
	at := w.taken(ruleSigned(t, books[devA], ruleFile(p, "commit 2"), 50, 100))
	for _, c := range []struct {
		in   incoming
		want string
	}{
		{ruleSigned(t, books[devB], ruleFile(p, "commit 1"), 0, 50), "send on 100 v0, not older"},
		{ruleSigned(t, books[devB], ruleFile(p, "commit 3"), 100, 200), "land 200"},
		{ruleSigned(t, books[devB], ruleFile(p, "their commit"), 50, 200), "both 200 was 100"},
	} {
		if got := say(w.r.plan(at, w.checked(c.in), true)); got != c.want {
			t.Errorf("got %s, want %s", got, c.want)
		}
	}
}

// The rows of state.md §18.15 that take more than one step or more than one machine.
func TestSignedRulesHackedHub(t *testing.T) {
	const p = "work/notes.md"
	file := func(b *ruleBook, text string, before, stamp int64) incoming {
		return ruleSigned(t, b, ruleFile(p, text), before, stamp)
	}

	// Until D-1626 the one with the newer text made no copy and only sent its own again. That was too little: when a third one had signed the older
	// text again meanwhile, it went away. Now each keeps both, and the texts have two different names.
	t.Run("each of two computers gets only its own change, and later both", func(t *testing.T) {
		books := ruleBooks()
		ours, theirs := file(books[devA], "A wrote", 100, 201), file(books[devB], "B wrote", 100, 202)
		names := map[string]string{}
		for me, mine := range map[string]incoming{devA: ours, devB: theirs} {
			w := rulePlace{t, books[me].rules(), p}
			other := theirs
			if me == devB {
				other = ours
			}
			h := w.taken(mine)
			plan := w.r.plan(h, w.checked(other), true)
			if len(plan.Steps) != 1 {
				t.Fatalf("%s: %s", me, say(plan))
			}
			s := plan.Steps[0]
			if s.Do != deedBoth || s.Was != h.K {
				t.Fatalf("%s: %s", me, say(plan))
			}
			names[me], _ = copyName(p, s.Was, books[me].list, func(string) (bool, bool) { return false, false })
		}
		if names[devA] == "" || names[devB] == "" || names[devA] == names[devB] {
			t.Fatalf("copies: %v", names)
		}
		// A third machine that took A's first makes the very same copy.
		w := rulePlace{t, books[devC].rules(), p}
		plan := w.r.plan(w.taken(ours), w.checked(theirs), true)
		if n, _ := copyName(p, plan.Steps[0].Was, books[devC].list, func(string) (bool, bool) { return false, false }); n != names[devA] {
			t.Fatalf("two names for one copy: %q and %q", n, names[devA])
		}
	})

	t.Run("a removed machine left an entry that nobody took, and the next writer goes on", func(t *testing.T) {
		books := ruleBooks()
		left := ruleEdited(file(books[devGone], "left", 100, 500), func(e *contract.Entry) { e.Version = 44 }, nil)
		w := rulePlace{t, books[devA].rules(), p}
		h := w.own(w.taken(file(books[devA], "x", 0, 100)).K, "mine")
		if got := say(w.r.plan(h, w.checked(left), true)); got != "send on 100 v44, not unknown_writer" {
			t.Fatal(got)
		}
	})

	t.Run("a 409 names an invented entry or delete with a high stamp", func(t *testing.T) {
		books := ruleBooks()
		w := rulePlace{t, books[devA].rules(), p}
		h := w.own(w.taken(file(books[devA], "x", 0, 100)).K, "mine")
		for _, in := range []incoming{
			ruleEdited(file(books[devB], "evil", 0, 1<<50), nil, func(s *contract.ChangeSigned) { s.Stamp++ }),
			ruleEdited(ruleSigned(t, books[devB], goneEntry(p), 0, 1<<50), nil, func(s *contract.ChangeSigned) { s.Stamp++ }),
		} {
			plan := w.r.plan(h, w.checked(in), true)
			if len(plan.Steps) != 0 || !plan.Send || plan.Before != 100 {
				t.Fatal(say(plan))
			}
		}
	})

	t.Run("A's change is hidden from B until B wrote twice", func(t *testing.T) {
		books := ruleBooks()
		w := rulePlace{t, books[devA].rules(), p}
		h := w.taken(file(books[devA], "A wrote", 100, 201))
		for _, second := range []incoming{file(books[devB], "B 2", 202, 203), ruleSigned(t, books[devB], goneEntry(p), 202, 203)} {
			plan := w.r.plan(h, w.checked(second), true)
			if len(plan.Steps) != 1 || !plan.Steps[0].Keep || plan.Steps[0].Do != deedLand {
				t.Fatal(say(plan))
			}
		}
		// With the first one shown as well, B never saw what is here, and that is a copy beside it.
		if got := say(w.r.plan(h, w.checked(file(books[devB], "B 1", 100, 202), file(books[devB], "B 2", 202, 203)), true)); got != "both 203 was 201" {
			t.Fatal(got)
		}
	})

	t.Run("the hub's storage goes back a day", func(t *testing.T) {
		books := ruleBooks()
		w := rulePlace{t, books[devA].rules(), p}
		h := w.taken(file(books[devB], "today", 100, 200))
		if got := say(w.r.plan(h, w.checked(file(books[devB], "yesterday", 0, 100)), true)); got != "send on 200 v0, not older" {
			t.Fatal(got)
		}
		if got := say(w.r.plan(h, nil, true)); got != "send on 200 absent" {
			t.Fatal(got)
		}
	})
}

// What belongs together: state.md §18.11. TestSignedPairs asks the engine the same, and what it does then.
func TestSignedRulesPair(t *testing.T) {
	at := func(by string, stamp int64) known { return known{Stamp: stamp, By: by, Sum: "s"} }
	gone := func(by string, stamp int64) known { return known{Stamp: stamp, By: by, Gone: true, Sum: "g"} }
	has := func(k known) walSeen { return walSeen{k: k} }
	for _, c := range []struct {
		name    string
		db, wal known
		hub     walSeen
		want    string
	}{
		{"both", at(devB, 200), at(devA, 100), has(at(devB, 200)), ""},
		{"both, new here", at(devB, 200), known{}, has(at(devB, 200)), ""},
		{"never one", at(devB, 200), known{}, walSeen{}, ""},
		{"none since a delete", at(devB, 200), gone(devA, 100), walSeen{}, ""},
		{"deleted with it", at(devB, 200), at(devA, 100), has(gone(devB, 200)), ""},
		{"deleted before it", at(devB, 200), at(devA, 50), has(gone(devA, 100)), ""},
		{"deleted after it", at(devB, 200), at(devB, 200), has(gone(devA, 300)), halfOther},
		{"no word of it", at(devB, 200), at(devA, 100), walSeen{}, halfMissing},
		{"no word of it, and the database is the same", at(devB, 200), at(devB, 200), walSeen{}, halfMissing},
		{"one that does not count", at(devB, 200), known{}, walSeen{not: true}, halfNot},
		{"one before it", at(devB, 200), known{}, has(at(devA, 100)), halfOther},
		{"one after it", at(devB, 200), at(devA, 100), has(at(devB, 300)), halfOther},
		{"one stamp of two machines", at(devB, 200), at(devA, 100), has(at(devC, 200)), halfOther},
	} {
		if got := pairOf(c.db, c.wal, c.hub); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// What this device sends: state.md §18.1.
func TestSignedRulesSign(t *testing.T) {
	books := ruleBooks()
	r := books[devA].rules()
	other := books[devB].rules()
	const now = 1_800_000_000_000
	back := func(p signedPut) checked { // as another machine gets it from an honest hub
		in := incoming{Path: p.Change.Path, Signed: &p.Signed}
		if p.Change.Op != contract.OpDelete {
			e := contract.Entry{Path: p.Change.Path, Kind: p.Change.Kind, Chunks: p.Change.Chunks, ContentID: p.Change.ContentID, Target: p.Change.Target,
				MtimeMs: *p.Change.MtimeMs, BytesFrom: p.Change.BytesFrom, NeverSyncOverride: p.Change.NeverSyncOverride, Result: p.Change.Result, Cut: p.Change.Cut}
			if p.Change.Op == contract.OpMkdir {
				e.Kind = contract.EntryDir
			}
			if p.Change.Size != nil {
				e.Size = *p.Change.Size
			}
			if p.Change.Exec != nil {
				e.Exec = *p.Change.Exec
			}
			in.Entry = &e
		}
		return other.check(in)
	}
	one := func(c contract.Change, before int64) signedPut {
		t.Helper()
		out, err := r.sign(now, []contract.Change{c}, []int64{before})
		if err != nil {
			t.Fatal(err)
		}
		if got := back(out[0]); got.Why != "" || got.K != out[0].K || got.By.ID != devA || out[0].Signed.Before != before {
			t.Fatalf("%s %s: %q, K %+v and %+v", c.Op, c.Path, got.Why, got.K, out[0].K)
		}
		return out[0]
	}

	chunks := ruleFile("a", "text").Chunks
	put := contract.PutFile("a", contract.BaseAbsent(), chunks, "", now+5000, true)
	put.BytesFrom = devA
	got := one(put, 0)
	if got.Signed.Stamp != now || *got.Change.MtimeMs != now || got.Change.BytesFrom != "" {
		t.Errorf("a file: %+v", got)
	}
	put.BytesFrom = devC
	put.MtimeMs = new(int64)
	*put.MtimeMs = -7
	put.NeverSyncOverride = true
	put.Result, put.Cut = true, true
	if got = one(put, now-1); got.Change.BytesFrom != devC || *got.Change.MtimeMs != 0 || got.Signed.Stamp != now {
		t.Errorf("a file: %+v", got)
	}
	exec := true
	link := contract.PutSymlink("l", contract.BaseAbsent(), "../x", 5)
	link.Exec = &exec
	if got, err := r.signable(&link, now); err != nil || got.Exec {
		t.Errorf("exec of a link is signed: %v", err)
	}
	link.Exec = nil
	one(link, 3)
	one(contract.Mkdir("d", contract.BaseAbsent(), 5), 3)
	if got = one(contract.Delete("a", contract.BaseVersion(4), false), 77); !got.K.Gone {
		t.Errorf("a delete: %+v", got.K)
	}

	// A clock that is behind.
	if got = one(put, now+10); got.Signed.Stamp <= now+10 || got.Signed.Stamp > now+10+1000+contract.StampPlaces {
		t.Errorf("stamp %d on %d", got.Signed.Stamp, now+10)
	}
	for _, c := range [][3]int64{{100, 0, 100}, {100, 99, 100}, {100, 100, 201}, {105, 100_000, 100_106}, {-5, 0, 1},
		{9e15, 5, contract.StampClockMaxMs}, {9e15, contract.StampClockMaxMs, contract.StampClockMaxMs + 1}} {
		if got := nextStamp(c[0], c[1]); got != c[2] {
			t.Errorf("nextStamp(%d, %d) = %d, want %d", c[0], c[1], got, c[2])
		}
	}
	if a, b := nextStamp(1_800_000_000_123, 9e15), nextStamp(1_800_000_000_124, 9e15); a == b {
		t.Error("two machines whose clocks are behind sign one stamp")
	}
	// Two machines never give one number, whatever their clocks say and whatever each of them knows.
	numbers := map[int64]int{}
	for place := range contract.StampPlaces {
		for clock := int64(1_800_000_000_000); clock < 1_800_000_000_070; clock++ {
			for _, before := range []int64{0, clock - 1, clock, clock + 1, clock + 3_000_000} {
				got := ownStamp(nextStamp(clock, before), place)
				if low := nextStamp(clock, before); got < low || got >= low+contract.StampPlaces || got <= before {
					t.Fatalf("the clock says %d, on %d, at place %d: stamp %d", clock, before, place, got)
				}
				if other, given := numbers[got]; given && other != place {
					t.Fatalf("the machines at places %d and %d give one stamp, %d", other, place, got)
				}
				numbers[got] = place
			}
		}
	}

	// A database and its -wal, also the delete of an empty one, go up with one stamp.
	pair, err := r.sign(now, []contract.Change{contract.PutFile("x.db", contract.BaseVersion(1), chunks, "", 5, false), contract.Delete("x.db-wal", contract.BaseVersion(1), false)},
		[]int64{now + 100, 50})
	if err != nil || !belongs(pair[0].K, pair[1].K) || pair[0].Signed.Stamp <= now+100 || pair[1].Signed.Before != 50 {
		t.Errorf("a pair: %+v, %v", pair, err)
	}

	// One change names one path, and is what it says.
	bad := contract.PutFile("a", contract.BaseAbsent(), chunks, "", 5, false)
	bad.ContentID = strings.Repeat("0", 64)
	for name, c := range map[string]contract.Change{
		"move": contract.Move("a", "b", contract.BaseAny(), nil), "copy": contract.Copy("a", "b", nil, nil),
		"recursive": contract.Delete("d", contract.BaseAny(), true), "other content": bad,
	} {
		if out, err := r.sign(now, []contract.Change{c}, []int64{0}); err == nil || out != nil {
			t.Errorf("%s is signed", name)
		}
	}
	if _, err := r.sign(now, []contract.Change{put}, nil); err == nil {
		t.Error("a change without its before is signed")
	}
}

func TestSignedRulesEachDelete(t *testing.T) {
	var got []string
	for _, c := range eachDelete(map[string]int64{"d": 1, "d/a": 2, "d/a/x": 3, "d/a.txt": 4, "d/b": 5, "d/a/x/y": 6}) {
		if c.Op != contract.OpDelete || c.Recursive != nil || c.Base.Version == nil {
			t.Fatalf("%+v", c)
		}
		got = append(got, fmt.Sprint(c.Path, " ", *c.Base.Version))
	}
	for i, p := range got {
		for _, q := range got[i+1:] {
			if strings.HasPrefix(strings.Fields(q)[0], strings.Fields(p)[0]+"/") {
				t.Fatalf("%s goes before what is in it: %q", p, got)
			}
		}
	}
	if len(got) != 6 {
		t.Fatalf("%q", got)
	}
}

func TestSignedRulesCopyName(t *testing.T) {
	list := ruleBooks()[devA].list
	k := known{Stamp: 1_798_600_000_123, By: devC}
	none := func(string) (bool, bool) { return false, false }
	cp, there := copyName("work/plan.md", k, list, none)
	if want := "work/plan (conflict from gpu-box 2026-12-30 030640).md"; cp != want || there {
		t.Fatalf("%q, %v", cp, there)
	}
	if got, there := copyName("work/plan.md", k, list, func(q string) (bool, bool) { return q == cp, true }); got != cp || !there {
		t.Errorf("the copy is there already: %q, %v", got, there)
	}
	if got, there := copyName("work/plan.md", k, list, func(q string) (bool, bool) { return q == cp, false }); !strings.HasSuffix(got, " 2).md") || there {
		t.Errorf("another text is there: %q, %v", got, there)
	}
	if got, _ := copyName("work/plan.md", known{Stamp: 5, By: devGone}, list, none); !strings.Contains(got, "(conflict from removed machine 1970-01-01") {
		t.Errorf("a machine that is off the list: %q", got)
	}
}
