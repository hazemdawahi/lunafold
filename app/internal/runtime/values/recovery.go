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
)

// There is one copy of each file that only the recovery code opens (values.md §12.3). This is what opens them on a computer that
// came in with the code, and what keeps those of a computer that is about to be removed.

// recoveredDir is in this computer's folder of keys. It holds what the code opened, sealed again for this computer's own key,
// until each text is in its file.
const recoveredDir = "recovered"

// recovered is one file of that folder.
type recovered struct {
	contract.ValuesText
	From string `json:"from,omitempty"` // the name of the computer that sealed it
}

// Recovered says what Recover found: counts and places, never a value.
type Recovered struct {
	Projects, Files int
	// Newest is the time of the latest edit among them, 0 for none: nobody else can say whether the router held a newer one back.
	Newest int64
	// Removed are the ids of the removed computers that sealed some of them.
	Removed []string
	Failed  []FailedCopy
}

// FailedCopy is a file whose copy for the recovery code is of no use, and why. Its place is what the router said.
type FailedCopy struct {
	contract.ValuesFileRef
	Why string
}

// Recover opens every copy for the recovery code with the private half of its key, and keeps each sealed for this computer's own
// key. The files are written by the next Take, each once its folder is there. With an error not all of them were seen: nothing is
// lost, and the same call again goes on. It writes nothing of the code or of its key down.
func (c *Computer) Recover(ctx context.Context, sealPrivate string) (Recovered, error) {
	var r Recovered
	if c.Book == nil || c.Book.Me() == "" {
		return r, ErrNoList
	}
	_, public, err := readKey(c.keys())
	if err != nil {
		return r, err
	}
	projects, book := map[contract.ValuesProject]bool{}, &asksOnce{Book: c.Book}
	err = c.recoveryCopies(ctx, func(s contract.Signed) error {
		t, from, text, why := c.openRecovery(ctx, book, sealPrivate, s)
		if why != "" {
			r.Failed = append(r.Failed, FailedCopy{t.ValuesFileRef, why})
			return nil
		}
		kept := t
		kept.To = c.Book.Me()
		if kept.Sealed, err = contract.Seal(public, contract.EnvSealContext(c.DeploymentID, kept.To, t.ValuesFileRef, t.Version), text); err != nil {
			return err
		}
		if err := c.keepRecovered(recovered{kept, from.Name}); err != nil {
			return err
		}
		projects[t.ValuesProject] = true
		r.Projects, r.Files, r.Newest = len(projects), r.Files+1, max(r.Newest, t.Edited)
		if t.Was != "" && !slices.Contains(r.Removed, t.Was) {
			r.Removed = append(r.Removed, t.Was)
		}
		return nil
	})
	return r, err
}

// openRecovery checks a copy for the recovery code and opens it. why says what is wrong with it; its place stands in t all the same.
func (c *Computer) openRecovery(ctx context.Context, b Book, private string, s contract.Signed) (t contract.ValuesText, from contract.Machine, text []byte, why string) {
	t, from, err := signer(ctx, b, &s)
	if err != nil {
		var said contract.ValuesText // only for its place
		_ = json.Unmarshal([]byte(s.Text), &said)
		return said, from, nil, "no computer on your list signed it"
	}
	if t.To != contract.ToRecovery || t.Version < 1 || !isPlace(t.ValuesFileRef) {
		return t, from, nil, "it is no copy for the recovery code"
	}
	if text, err = openText(private, contract.EnvSealContext(c.DeploymentID, t.To, t.ValuesFileRef, t.Version), t.Sealed); err != nil {
		return t, from, nil, "it does not open with this code"
	}
	return t, from, text, ""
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
// what it signed counts for nothing then (values.md §12.6). It runs before the list without that computer is signed.
func (c *Computer) KeepOf(ctx context.Context, id string) error {
	if c.Book == nil || c.Book.Me() == "" {
		return ErrNoList
	}
	view, err := c.API.Values(ctx)
	if err != nil {
		return err
	}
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
			copied, err := c.sign(t, t.Version)
			if err != nil {
				return err
			}
			names := fileOf(view, t.ValuesFileRef).Names
			if names == nil {
				names = []string{}
			}
			res, err := c.API.PutValuesFile(ctx, contract.PutValuesFileRequest{ValuesFileRef: t.ValuesFileRef, Names: names, Copies: []contract.SealedCopy{copied}, Edited: &t.Edited})
			if err == nil && !slices.ContainsFunc(res.Copies, func(r contract.CopyResult) bool { return r.Status == contract.CopyStored }) {
				left++
			}
			return err
		})
		if err != nil {
			return err
		}
		if left == 0 {
			if bad > 0 {
				return fmt.Errorf("%d of them have no signature that counts, so they stay as they are", bad)
			}
			return nil
		}
	}
	return fmt.Errorf("%d .env files that only this computer sent could not be kept for your recovery code", left)
}

func (c *Computer) recoveredFile(ref contract.ValuesFileRef) string {
	return records{filepath.Join(c.keys(), recoveredDir)}.file(ref)
}

// keepRecovered writes one down, unless a newer one of that file is there from a run that was cut.
func (c *Computer) keepRecovered(r recovered) error {
	p := c.recoveredFile(r.ValuesFileRef)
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

// readRecovered are the files of the folder, those of a longer root first. One that cannot be read stays where it is.
func (c *Computer) readRecovered() (all []recovered, err error) {
	dir := filepath.Join(c.keys(), recoveredDir)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	for _, e := range entries {
		var r recovered
		if data, err := ownfile.Read(filepath.Join(dir, e.Name())); err == nil && json.Unmarshal(data, &r) == nil && c.recoveredFile(r.ValuesFileRef) == filepath.Join(dir, e.Name()) {
			all = append(all, r)
		}
	}
	slices.SortStableFunc(all, func(a, b recovered) int { return cmp.Compare(len(b.Root), len(a.Root)) })
	return all, err
}

// takeRecovered writes what the recovery code opened, as any text that comes from another computer (values.md §10.5). What is kept
// goes only when its text is in the file. One that is left as it was stays kept, and the owner's terminal names it.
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
	h := c.cameHere()
	for _, r := range all {
		if ctx.Err() != nil {
			return came, ctx.Err()
		}
		ref := r.ValuesFileRef
		space, ok := placeIn(spaces, ref)
		if !ok || outside(spaces, ref) {
			continue
		}
		if placed := placed(space, ref, projects); !placed() {
			c.waits = append(c.waits, placed)
			continue
		}
		text, err := openText(private, contract.EnvSealContext(c.DeploymentID, r.To, ref, r.Version), r.Sealed)
		if err != nil {
			c.notUsed().add(ref)
			fail(err)
			continue
		}
		was := h.of(ref)
		done, wrote, err := l.bring(space, given{text: text, from: r.From, version: r.Version, edited: max(min(r.Edited, c.Now().UnixMilli()), 1), out: r.Out}, was)
		if err != nil {
			fail(err)
			continue
		}
		if wrote {
			came = append(came, done)
		}
		done.Taken, done.By = was.Taken, was.By // a copy for this computer itself has versions of its own
		h.drop(ref)
		h.Files = append(h.Files, done)
		if err := errors.Join(c.saveHere(h), l.save()); err != nil {
			return came, err
		}
		if done.Why == "" {
			if err := os.Remove(c.recoveredFile(ref)); err != nil {
				fail(err)
			}
		}
	}
	return came, nil
}

// isPlace reports whether the place of an environment file has the form of one.
func isPlace(f contract.ValuesFileRef) bool {
	_, ok := placeIn([]contract.LocalSpace{{SpaceID: f.SpaceID}}, f)
	return ok && strings.HasPrefix(f.SpaceID, "spc_")
}
