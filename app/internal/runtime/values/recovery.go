package values

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
)

// There is one copy of each file that only the recovery code opens (values.md §12.3). This is what opens them on a computer that
// came in with the code, and what keeps those of a computer that is about to be removed.

// recoveredDir is in this computer's folder of keys. It holds what the code opened, sealed again for this computer's own key,
// until each text is in its file.
const recoveredDir = "recovered"

// recovered is one file of that folder. There is one for each file and the computer that made it: whoever holds the router can show
// what a removed one wrote beside what another one did, and neither takes the place of the other.
type recovered struct {
	contract.ValuesText
	Maker string `json:"maker"`          // the computer that sealed it
	From  string `json:"from,omitempty"` // its name
}

// Recovered says what Recover found: counts and places, never a value.
type Recovered struct {
	Projects, Files int
	// Newest is the time of the latest edit among them, 0 for none: nobody else can say whether the router held a newer one back.
	Newest int64
	// Removed are the ids of the removed computers that sealed some of them.
	Removed []string
	Failed  []FailedCopy
	// Unsigned counts the copies that no computer of his ever signed: their places are words of the router.
	Unsigned int
}

// FailedCopy is a file whose copy for the recovery code is of no use, and why. A computer of his signed its place.
type FailedCopy struct {
	contract.ValuesFileRef
	Why string
}

// Recover opens every copy for the recovery code with the private half of its key, and keeps each sealed for this computer's own
// key. The files are written by the next Take, each once its folder is there. With an error not all of them were seen: nothing is
// lost, and the same call again goes on. It writes nothing of the code or of its key down.
//
// What a computer signed counts too when a list says that he lost it, and this computer signs it again, so that it counts for the next
// one (values.md §12.3).
func (c *Computer) Recover(ctx context.Context, sealPrivate string) (Recovered, error) {
	var r Recovered
	if c.Book == nil || c.Book.Me() == "" {
		return r, ErrNoList
	}
	_, public, err := readKey(c.keys())
	if err != nil {
		return r, err
	}
	var lost []string
	for _, m := range contract.LostSince(c.Book.Since(0, ""), c.Book.Me(), 0) {
		lost = append(lost, m.ID)
	}
	projects, book, met := map[contract.ValuesProject]bool{}, &asksOnce{Book: c.Book}, map[contract.ValuesFileRef]int64{}
	err = c.recoveryCopies(ctx, func(s contract.Signed) error {
		t, from, text, why := c.openRecovery(ctx, book, sealPrivate, s, lost)
		if why != "" {
			if from.ID == "" {
				r.Unsigned++
				return nil
			}
			if met[t.ValuesFileRef] = t.Version; !slices.ContainsFunc(r.Failed, func(f FailedCopy) bool { return f.ValuesFileRef == t.ValuesFileRef && f.Why == why }) {
				r.Failed = append(r.Failed, FailedCopy{t.ValuesFileRef, why})
			}
			return nil
		}
		again := slices.Contains(lost, s.By)
		if again {
			t.Was = cmp.Or(t.Was, s.By)
		}
		kept := recovered{t, cmp.Or(t.Was, from.ID), from.Name}
		if t.Was != "" {
			kept.From = nameOf(c.Book, t.Was)
		}
		kept.To = c.Book.Me()
		if kept.Sealed, err = contract.Seal(public, contract.EnvSealContext(c.DeploymentID, kept.To, t.ValuesFileRef, t.Version), text); err != nil {
			return err
		}
		if err := c.keepRecovered(kept); err != nil {
			return err
		}
		if again {
			if _, err := c.signAgain(ctx, t, nil); err != nil {
				return err
			}
		}
		met[t.ValuesFileRef], projects[t.ValuesProject] = t.Version, true
		r.Projects, r.Files, r.Newest = len(projects), r.Files+1, max(r.Newest, t.Edited)
		if t.Was != "" && !slices.Contains(r.Removed, t.Was) {
			r.Removed = append(r.Removed, t.Was)
		}
		return nil
	})
	return r, errors.Join(err, c.knows(ctx, met))
}

// knows notes which copies for the recovery code the person has heard of here: what they had is on this disk, or of no use to
// anybody. From then on this computer's own text may go over them (sendFile).
func (c *Computer) knows(ctx context.Context, met map[contract.ValuesFileRef]int64) error {
	if len(met) == 0 {
		return nil
	}
	l, err := c.look(ctx)
	if err != nil {
		return err
	}
	defer l.release()
	for i, f := range l.seen.Files {
		if version, ok := met[f.ValuesFileRef]; ok {
			l.seen.Files[i].Code, l.seen.Files[i].Held = version, ""
		}
	}
	return l.save()
}

// openRecovery checks a copy for the recovery code and opens it. why says what is wrong with it. from is who signed it, also when it
// counts for nothing since he removed that computer before; without one nothing of t may be shown.
func (c *Computer) openRecovery(ctx context.Context, b Book, private string, s contract.Signed, lost []string) (t contract.ValuesText, from contract.Machine, text []byte, why string) {
	t, from, err := signer(ctx, b, &s)
	if err != nil {
		var counts bool
		if t, from, counts = signedBefore(c.Book, s, lost); !counts {
			return t, from, nil, statustext.Safe(from.Name) + " signed it, which you removed before"
		}
	}
	if t.To != contract.ToRecovery || t.Version < 1 || !isPlace(t.ValuesFileRef) {
		return t, from, nil, "it is no copy for the recovery code"
	}
	if text, err = openText(private, contract.EnvSealContext(c.DeploymentID, t.To, t.ValuesFileRef, t.Version), t.Sealed); err != nil {
		return t, from, nil, "it does not open with this code"
	}
	return t, from, text, ""
}

// signedBefore reads a copy of a computer that is off the list. counts: it is one of lost. from is empty when no computer of his
// signed it.
func signedBefore(b Book, s contract.Signed, lost []string) (t contract.ValuesText, from contract.Machine, counts bool) {
	from, err := b.CheckLeft(contract.PurposeValues, s, []string{s.By})
	if err != nil || s.With != contract.WithDay || from.Kind != contract.KindComputer || json.Unmarshal([]byte(s.Text), &t) != nil {
		return contract.ValuesText{}, contract.Machine{}, false
	}
	return t, from, slices.Contains(lost, s.By)
}

// recoveryCopies calls each for every copy that the router has for the recovery code.
func (c *Computer) recoveryCopies(ctx context.Context, each func(contract.Signed) error) error {
	after := ""
	for range contract.ValueFilesMax + 1 { // a router that never comes to an end holds nobody up for good
		page, err := c.API.RecoveryValues(ctx, after)
		if err != nil {
			return err
		}
		for _, s := range page.Copies {
			if err := each(s); err != nil {
				return err
			}
		}
		if page.Next == "" {
			return nil
		}
		if len(page.Copies) == 0 || page.Next == after {
			break
		}
		after = page.Next
	}
	return errors.New("your hub does not come to the end of the .env values that it has")
}

// KeepOf signs again, as they are, the copies for the recovery code that the computer id signed: it is about to be removed, and
// what it signed counts for nothing then (values.md §12.6). It runs before the list without that computer is signed. others are the
// files here whose text there is of another edit: they stay under its name, and the person hears how they come.
func (c *Computer) KeepOf(ctx context.Context, id string) (others []string, err error) {
	if c.Book == nil || c.Book.Me() == "" {
		return nil, ErrNoList
	}
	view, err := c.API.Values(ctx)
	if err != nil {
		return nil, err
	}
	seen, came := c.readSeen(), c.cameHere()
	book, left, bad := &asksOnce{Book: c.Book}, 0, 0
	for range 2 { // that computer can seal one more meanwhile
		left, bad = 0, 0
		err := c.recoveryCopies(ctx, func(s contract.Signed) error {
			if s.By != id {
				return nil
			}
			t, _, err := signer(ctx, book, &s)
			if err != nil || t.To != contract.ToRecovery || t.Version < 1 || !isPlace(t.ValuesFileRef) {
				bad++ // nobody could use it before either
				return nil
			}
			t.Was = cmp.Or(t.Was, id)
			there := fileOf(view, t.ValuesFileRef)
			if f, at := seen.file(t.ValuesFileRef), shown(t.ValuesFileRef); f.Text != "" && t.Was == id && !slices.Contains(others, at) && !f.isEdit(forCode(there), came.of(t.ValuesFileRef)) {
				others = append(others, at)
			}
			stored, err := c.signAgain(ctx, t, there.Names)
			if err == nil && !stored {
				left++
			}
			return err
		})
		if err != nil {
			return others, err
		}
		if left == 0 {
			if bad > 0 {
				return others, fmt.Errorf("%d of them have no signature that counts, so they stay as they are", bad)
			}
			return others, nil
		}
	}
	return others, fmt.Errorf("%d .env files that only this computer sent could not be kept for your recovery code", left)
}

// signAgain puts this computer's signature on a copy for the recovery code that t.Was sealed; stored is false when another copy came
// meanwhile.
func (c *Computer) signAgain(ctx context.Context, t contract.ValuesText, names []string) (stored bool, err error) {
	copied, err := c.sign(t, t.Version)
	if err != nil {
		return false, err
	}
	if names == nil {
		names = []string{}
	}
	res, err := c.API.PutValuesFile(ctx, contract.PutValuesFileRequest{ValuesFileRef: t.ValuesFileRef, Names: names, Copies: []contract.SealedCopy{copied}, Edited: &t.Edited})
	return slices.ContainsFunc(res.Copies, func(r contract.CopyResult) bool { return r.Status == contract.CopyStored }), err
}

func (c *Computer) recoveredFile(r recovered) string {
	ref := r.ValuesFileRef
	ref.Name += "\x00" + r.Maker
	return records{filepath.Join(c.keys(), recoveredDir)}.file(ref)
}

// keepRecovered writes one down, unless a newer one of that file and computer is there from a run that was cut.
func (c *Computer) keepRecovered(r recovered) error {
	p := c.recoveredFile(r)
	var was recovered
	if data, err := ownfile.Read(p); err == nil && json.Unmarshal(data, &was) == nil && was.To == r.To && was.Version > r.Version {
		return nil
	}
	data, err := contract.Marshal(r)
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(p, data, 0o600)
}

// Opened is how many files the recovery code opened whose text is not in its place yet.
func (c *Computer) Opened() int {
	all, _ := c.readRecovered()
	return len(all)
}

// readRecovered are the files of the folder: those of a longer root first, and of one file what a removed computer made last. One
// that cannot be read stays where it is.
func (c *Computer) readRecovered() (all []recovered, err error) {
	dir := filepath.Join(c.keys(), recoveredDir)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	for _, e := range entries {
		var r recovered
		if data, err := ownfile.Read(filepath.Join(dir, e.Name())); err == nil && json.Unmarshal(data, &r) == nil && c.recoveredFile(r) == filepath.Join(dir, e.Name()) {
			all = append(all, r)
		}
	}
	slices.SortStableFunc(all, func(a, b recovered) int {
		return cmp.Or(cmp.Compare(len(b.Root), len(a.Root)), cmp.Compare(a.Was, b.Was))
	})
	return all, err
}

// takeRecovered writes what the recovery code opened. It changes no value that is here: a file gets the names that it lacks, and a
// text with another value lies beside it (Beside), as does all that a removed computer made. What is kept goes only when its text is
// on the disk. One that is left as it was stays kept, and the owner's terminal names it.
func (c *Computer) takeRecovered(ctx context.Context, private string, projects []contract.Project, spaces []contract.LocalSpace, fail func(error)) (came []Came, err error) {
	all, err := c.readRecovered()
	if err != nil || len(all) == 0 {
		return nil, err
	}
	l, err := c.look(ctx)
	if err != nil {
		return nil, err
	}
	defer l.release()
	h, stays := c.cameHere(), map[contract.ValuesFileRef]bool{}
	for _, r := range all {
		if ctx.Err() != nil {
			return came, ctx.Err()
		}
		ref := r.ValuesFileRef
		space, ok := placeIn(spaces, ref)
		if !ok || outside(spaces, ref) || stays[ref] {
			continue
		}
		if placed := placed(space, ref, projects); !placed() {
			c.waits = append(c.waits, placed)
			continue
		}
		stays[ref] = true // until it went well: what a removed computer made comes after it
		text, err := openText(private, contract.EnvSealContext(c.DeploymentID, r.To, ref, r.Version), r.Sealed)
		if err != nil {
			fail(err)
			continue
		}
		was, beside := h.of(ref), false
		if cur, st := c.text(onDisk(space, ref), false); st != nil && r.Was != "" {
			if beside = brings(cur, text); !beside {
				delete(stays, ref)
				if err := os.Remove(c.recoveredFile(r)); err != nil {
					fail(err)
				}
				continue
			}
		} else {
			done, wrote, err := l.bring(space, given{text: text, from: r.From, version: r.Version, edited: max(min(r.Edited, c.Now().UnixMilli()), 1), out: r.Out, adds: true}, was)
			if err != nil {
				fail(err)
				continue
			}
			if wrote {
				came = append(came, done)
			}
			beside = len(done.Differ) > 0 || done.Why == WhyOpen || done.Why == WhyOpenText
			done.Differ = nil
			done.Taken, done.Far, done.By = was.Taken, was.Far, was.By // a copy for this computer itself has versions of its own
			h.drop(ref)
			h.Files = append(h.Files, done)
			if err := errors.Join(c.saveHere(h), l.save()); err != nil {
				return came, err
			}
			if done.Why != "" && !beside {
				continue
			}
		}
		if beside {
			at, err := c.writeBeside(space, ref, r.From, text)
			if err != nil {
				fail(err)
				continue
			}
			came = append(came, Came{ValuesFileRef: at, From: r.From})
		}
		delete(stays, ref)
		if err := os.Remove(c.recoveredFile(r)); err != nil {
			fail(err)
		}
	}
	return came, nil
}

// isPlace reports whether the place of an environment file has the form of one.
func isPlace(f contract.ValuesFileRef) bool {
	_, ok := placeIn([]contract.LocalSpace{{SpaceID: f.SpaceID}}, f)
	return ok && strings.HasPrefix(f.SpaceID, "spc_")
}
