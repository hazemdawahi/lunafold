package values

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// thief is a router in the wrong hands as a computer hears it. Behind each lie of these tests the files, the texts and the names
// of a person are the ones from before, and nothing goes to anybody but the machines of the signed list. hacked_test.go has the
// same for a server.
type thief struct {
	hacked
	view  contract.ValuesView
	puts  []contract.PutValuesFileRequest
	put   func(contract.PutValuesFileRequest) contract.PutValuesFileResponse // nil: it stores all
	pages func(after string) (contract.RecoveryCopies, error)
}

func (h *thief) Values(context.Context) (contract.ValuesView, error) { return h.view, h.err }

func (h *thief) PutValuesFile(_ context.Context, req contract.PutValuesFileRequest) (res contract.PutValuesFileResponse, err error) {
	h.puts = append(h.puts, req)
	if h.err != nil {
		return res, h.err
	}
	if h.put != nil {
		return h.put(req), nil
	}
	for _, c := range req.Copies {
		t := textOf(c.Signed)
		res.Copies = append(res.Copies, contract.CopyResult{To: t.To, Status: contract.CopyStored, Version: t.Version})
	}
	return res, nil
}

func (h *thief) ForgetValues(context.Context, string, string, string) error { return h.err }
func (h *thief) ForgetValuesAll(context.Context, string, string) error      { return h.err }
func (h *thief) HaveValues(context.Context, contract.ValuesHaveRequest) error {
	return h.err
}

func (h *thief) RecoveryValues(_ context.Context, after string) (contract.RecoveryCopies, error) {
	if h.pages == nil {
		return contract.RecoveryCopies{}, h.err
	}
	return h.pages(after)
}

// victim is the second computer of a stage, with the first text of shop from the other one.
type victim struct {
	*stage
	c   *Computer
	hub *thief
	dev string // its linked folder
}

func newVictim(t *testing.T) *victim {
	t.Helper()
	v := &victim{stage: newStage(t), hub: &thief{}}
	top, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	v.dev = filepath.Join(top, "dev")
	for _, dir := range []string{"own", "dev/shop", "dev/bank"} {
		if err := os.MkdirAll(filepath.Join(top, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	me := v.M[air]
	state := filepath.Join(top, "own", "state")
	if err := os.CopyFS(state, os.DirFS(me.Dir)); err != nil {
		t.Fatal(err)
	}
	me.Dir, me.Disk = state, signing.Open(state)
	me.Hub = v.hub
	v.start()
	v.gives(v.sealed(mac, air, placeOf("shop", ".env"), 5, stageText))
	v.takes()
	v.holds("the start", stageText)
	if said := v.c.Unused(); said != "" {
		t.Fatal(said)
	}
	return v
}

// start is a new process on the same disk.
func (v *victim) start() {
	v.c = &Computer{API: v.hub, Book: v.M[air].Disk, Dir: filepath.Dir(v.M[air].Dir), DeploymentID: signtest.Workspace, DeviceID: v.M[air].ID, Now: time.Now}
}

// gives is a router that says there is a newer .env in shop, and gives that copy for it.
func (v *victim) gives(c *contract.Signed) {
	v.hub.copy, v.hub.mine = c, contract.MyValuesResponse{Files: []contract.MyValuesFile{{ValuesFileRef: placeOf("shop", ".env"), Version: 99}}}
}

func (v *victim) projects() (all []contract.Project) {
	for _, root := range []string{"shop", "bank"} {
		all = append(all, contract.Project{SpaceID: signtest.SpaceID, Root: root, Kind: contract.ProjectFolder, State: contract.ProjectPresent})
	}
	return all
}

func (v *victim) spaces() []contract.LocalSpace {
	return []contract.LocalSpace{{SpaceID: signtest.SpaceID, Path: v.dev, Name: "dev"}}
}

func (v *victim) takes() { _, _ = v.c.Take(v.t.Context(), v.projects(), v.spaces()) }
func (v *victim) sends() { _, _ = v.c.SendAll(v.t.Context(), v.projects(), v.spaces()) }

func (v *victim) holds(what, want string) {
	v.t.Helper()
	if data, err := os.ReadFile(filepath.Join(v.dev, "shop/.env")); err != nil || string(data) != want {
		v.t.Errorf("%s: the file is %q %v, want %q", what, data, err, want)
	}
	for _, p := range []string{"bank/.env", "shop/.env.local", ".env"} {
		if _, err := os.Lstat(filepath.Join(v.dev, p)); err == nil {
			v.t.Errorf("%s: %s came", what, p)
		}
	}
}

// edits is the person who writes the file a while ago.
func (v *victim) edits(text string) {
	v.t.Helper()
	p, at := filepath.Join(v.dev, "shop/.env"), time.Now().Add(-time.Hour)
	if err := errors.Join(os.WriteFile(p, []byte(text), 0o600), os.Chtimes(p, at, at)); err != nil {
		v.t.Fatal(err)
	}
}

// went checks every copy that left this computer since from: it is for a machine of the list or the code, with the key of the
// list, signed by this computer, of a time and a number of its own clock, and no name stands in it as taken out. The server and the
// code get theirs in any case; the other computer only when the router does not say that it has the file.
func (v *victim) went(what string, from time.Time) {
	v.t.Helper()
	var to []string
	code, err := v.Code.SealPrivate()
	if err != nil {
		v.t.Fatal(err)
	}
	for _, p := range v.hub.puts {
		for _, c := range p.Copies {
			if by, err := v.M[mac].Check(contract.PurposeValues, *c.Signed); err != nil || by.ID != v.M[air].ID {
				v.t.Errorf("%s: a copy by %q: %v", what, by.ID, err)
			}
			t, private := textOf(c.Signed), code
			for _, m := range v.M {
				if m.ID == t.To {
					key, _ := os.ReadFile(filepath.Join(m.Dir, "values", "key"))
					private = strings.TrimSpace(string(key))
				}
			}
			if text, err := openText(private, contract.EnvSealContext(signtest.Workspace, t.To, t.ValuesFileRef, t.Version), t.Sealed); err != nil || !strings.Contains(string(text), "OWN=s3cret-own") {
				v.t.Errorf("%s: %s cannot open what it got: %v", what, t.To, err)
			}
			now := time.Now().UnixMilli()
			if t.Version < from.UnixMilli() || t.Version > now+100 || t.Edited > now || t.Edited < from.Add(-2*time.Hour).UnixMilli() || len(t.Out) > 0 {
				v.t.Errorf("%s: a copy with version %d, edited %d, out %q at %d", what, t.Version, t.Edited, t.Out, now)
			}
			if !slices.Contains(to, t.To) {
				to = append(to, t.To)
			}
		}
		if s := fmt.Sprintf("%+v", p); strings.Contains(s, "s3cret") {
			v.t.Errorf("%s: a value went out readable", what)
		}
	}
	to = slices.DeleteFunc(to, func(id string) bool { return id == v.M[mac].ID })
	if want := []string{v.M[gpu].ID, contract.ToRecovery}; !slices.Equal(slices.Sorted(slices.Values(to)), want) {
		v.t.Errorf("%s: copies for %q, want %q", what, to, want)
	}
}

// Each copy that such a router can hand out to a computer: none is written, the file stays, lunafold status names it, and the next
// good copy is taken all the same.
func TestAThiefHandsACopyToAComputer(t *testing.T) {
	shop := placeOf("shop", ".env")
	with := func(change func(v *victim, t *contract.ValuesText)) func(*victim) *contract.Signed {
		return func(v *victim) *contract.Signed {
			text := v.text(air, shop, 9, evil)
			change(v, &text)
			return v.signed(v.M[mac], text)
		}
	}
	for what, c := range map[string]func(v *victim) *contract.Signed{
		"another key in the place of a computer's": func(v *victim) *contract.Signed {
			other := signtest.New(t, contract.KindComputer, contract.KindComputer)
			for i := range 4 {
				v.hub.lists = append(v.hub.lists, other.Next(mac, func(l *contract.MachineList) { l.At += int64(i) }))
			}
			return v.signed(other.M[mac], v.text(air, shop, 9, evil))
		},
		"no copy": func(v *victim) *contract.Signed { return nil },
		"an older copy": func(v *victim) *contract.Signed {
			return v.sealed(mac, air, shop, 4, evil)
		},
		"the copy of now once more": func(v *victim) *contract.Signed {
			return v.sealed(mac, air, shop, 5, evil)
		},
		"an older copy with a new number": func(v *victim) *contract.Signed {
			old := v.sealed(mac, air, shop, 4, evil)
			old.Text = strings.Replace(old.Text, `"version":4`, `"version":9`, 1)
			return old
		},
		"a copy of another project": func(v *victim) *contract.Signed {
			return v.sealed(mac, air, placeOf("bank", ".env"), 9, evil)
		},
		"a copy of another file": func(v *victim) *contract.Signed {
			return v.sealed(mac, air, placeOf("shop", ".env.local"), 9, evil)
		},
		"a copy for another machine": func(v *victim) *contract.Signed {
			return v.sealed(mac, gpu, shop, 9, evil)
		},
		"a text for another machine, sealed for this one": with(func(v *victim, t *contract.ValuesText) { t.To = v.M[gpu].ID }),
		"the copy for the recovery code":                  with(func(v *victim, t *contract.ValuesText) { t.To = contract.ToRecovery }),
		"a copy without a version":                        with(func(v *victim, t *contract.ValuesText) { t.Version = 0 }),
		"bytes of another version":                        with(func(v *victim, t *contract.ValuesText) { t.Version = 8 }),
		"a copy signed by a server": func(v *victim) *contract.Signed {
			return v.sealed(gpu, air, shop, 9, evil)
		},
		"a copy by a computer that was removed": func(v *victim) *contract.Signed {
			c := v.sealed(mac, air, shop, 9, evil)
			v.Change(air, func(l *contract.MachineList) { l.Machines = slices.Delete(l.Machines, mac, mac+1) })
			return c
		},
		"a copy by the day key of an older list": func(v *victim) *contract.Signed {
			c := v.sealed(mac, air, shop, 9, evil)
			_, anew := v.Machine(contract.KindComputer) // the same computer set up anew: another id, another key
			v.Change(air, func(l *contract.MachineList) { l.Machines = append(slices.Delete(l.Machines, mac, mac+1), anew) })
			c.By, c.List = anew.ID, v.M[air].List().N
			return c
		},
		"a good text that was signed for something else": func(v *victim) *contract.Signed {
			said, _ := contract.Marshal(v.text(air, shop, 9, evil))
			c, err := v.M[mac].Sign(contract.PurposeJobs, string(said))
			if err != nil {
				t.Fatal(err)
			}
			return &c
		},
		"the owner's yes in the place of the day key": func(v *victim) *contract.Signed {
			said, _ := contract.Marshal(v.text(air, shop, 9, evil))
			c, err := v.Sign(mac, contract.PurposeValues, string(said))
			if err != nil {
				t.Fatal(err)
			}
			return &c
		},
	} {
		t.Run(what, func(t *testing.T) {
			v := newVictim(t)
			c := c(v)
			v.gives(c)
			before := v.hub.fetched
			for range 2 {
				v.takes()
				v.holds("handed out", stageText)
			}
			if v.hub.fetched == before {
				t.Error("the copy was not even looked at: this test says nothing")
			}
			want := "shop/.env were not used"
			if what == "a copy by a computer that was removed" {
				want = "shop/.env was sent by computer-"
			}
			if said := v.c.Unused(); c != nil && !strings.Contains(said, want) || strings.Contains(said, "s3cret") {
				t.Errorf("lunafold status says %q", said)
			}
			v.start()
			v.takes()
			v.holds("after a new start", stageText)
			if v.M[air].List().Machines[0].ID != v.M[mac].ID {
				return // the other computer has nothing more to say
			}
			v.hub.lists = nil
			v.gives(v.sealed(mac, air, shop, 10, "# shop\nKEY=s3cret-2\n"))
			v.takes()
			v.holds("a good copy behind it", "# shop\nKEY=s3cret-2\n# From computer-1 (Lunafold)\nPORT=80\n")
			if said := v.c.Unused(); said != "" {
				t.Errorf("after a good copy lunafold status says %q", said)
			}
		})
	}
}

// Each answer that a computer reads, with a lie in it. The file that the person changed stays as it is, no name leaves it, and
// what goes out goes to the machines of the signed list alone.
func TestAThiefLiesToAComputer(t *testing.T) {
	shop, far := placeOf("shop", ".env"), time.Now().Add(1000*time.Hour).UnixMilli()
	one, huge := int64(1), int64(1)<<52
	honest := func(v *victim) contract.ValuesFile {
		return contract.ValuesFile{ValuesFileRef: shop, Names: []string{"KEY", "PORT"}, By: v.M[mac].ID, At: 6, Edited: &one,
			On: []contract.ValuesOn{{DeviceID: v.M[mac].ID, At: 6, Edited: &one}, {DeviceID: v.M[air].ID, At: 6, Edited: &one}}}
	}
	refused := func(code contract.ErrorCode, reason string) func(v *victim) {
		return func(v *victim) {
			v.hub.err = contract.NewError(code, "").WithDetails(map[string]any{"reason": reason})
		}
	}
	const all, none = true, false
	for what, lie := range map[string]struct {
		do    func(v *victim)
		sends bool // it goes on with its own work
	}{
		"nothing is there": {func(v *victim) {}, all},
		"the file here lacks every name, and has none": {func(v *victim) {
			f := honest(v)
			f.Names, f.On[1].Lacks, f.On[1].At, f.On[1].Edited = []string{}, []string{"KEY", "PORT", "OWN"}, far, &far
			v.hub.view.Files = []contract.ValuesFile{f}
		}, all},
		"the file is of a time to come": {func(v *victim) {
			f := honest(v)
			f.At, f.Edited, f.On[0].At, f.On[0].Edited = far, &far, far, &far
			v.hub.view.Files = []contract.ValuesFile{f}
		}, all},
		"its clock is in the year 1970": {func(v *victim) { v.hub.view.Now, v.hub.view.Files = &one, []contract.ValuesFile{honest(v)} }, all},
		"its clock is far ahead":        {func(v *victim) { v.hub.view.Now, v.hub.view.Files = &far, []contract.ValuesFile{honest(v)} }, all},
		"the numbers are used up": {func(v *victim) {
			f := honest(v)
			for _, to := range []string{contract.ToRecovery, v.M[gpu].ID, v.M[mac].ID} {
				f.Copies = append(f.Copies, contract.ValuesCopy{To: to, Version: huge, By: v.M[mac].ID})
			}
			v.hub.view.Files = []contract.ValuesFile{f}
			v.hub.put = func(req contract.PutValuesFileRequest) (res contract.PutValuesFileResponse) {
				for _, c := range req.Copies {
					res.Copies = append(res.Copies, contract.CopyResult{To: textOf(c.Signed).To, Status: contract.CopyStale, Version: huge})
				}
				return res
			}
		}, all},
		"other machines, and keys of its own": {func(v *victim) {
			_, key, err := contract.NewSealKey()
			if err != nil {
				t.Fatal(err)
			}
			f := honest(v)
			f.Copies = []contract.ValuesCopy{{To: "dev_01kdq0000000000000000099zz", SealKey: &key, By: v.M[mac].ID}, {To: v.M[gpu].ID, SealKey: &key, By: v.M[mac].ID, Edited: &one}}
			v.hub.view.Files = []contract.ValuesFile{f}
			v.hub.view.Computers = []contract.ValuesComputer{{DeviceID: v.M[mac].ID, SealKey: &key}, {DeviceID: "dev_01kdq0000000000000000099zz", SealKey: &key}}
		}, all},
		"what it stored, it did not": {func(v *victim) {
			v.hub.put = func(req contract.PutValuesFileRequest) contract.PutValuesFileResponse {
				return contract.PutValuesFileResponse{Copies: []contract.CopyResult{{To: "nobody", Status: contract.CopyStored, Version: huge}, {To: v.M[gpu].ID, Status: contract.CopyNoKey}}}
			}
		}, all},
		"the project ended": {func(v *victim) { v.hub.mine = contract.MyValuesResponse{Ended: []contract.ValuesFileRef{shop}} }, none},
		"places that nobody has": {func(v *victim) {
			v.hub.copy, v.hub.mine = v.sealed(mac, air, shop, 9, evil), contract.MyValuesResponse{Ended: []contract.ValuesFileRef{placeOf("..", ".env"), {}}}
			for _, ref := range []contract.ValuesFileRef{placeOf("../dev/shop", ".env"), placeOf("shop", "../bank/.env"), placeOf("shop", "a.txt"), placeOf("/", ".env"), {}} {
				v.hub.mine.Files = append(v.hub.mine.Files, contract.MyValuesFile{ValuesFileRef: ref, Version: 99})
			}
		}, all},
		"numbers that are none": {func(v *victim) {
			v.hub.copy = v.sealed(mac, air, shop, 4, evil)
			v.hub.mine.Files = []contract.MyValuesFile{{ValuesFileRef: shop, Version: -1}, {ValuesFileRef: shop, Version: huge}}
		}, all},
		"401: this computer was removed": {refused(contract.CodeUnauthorized, "revoked"), none},
		"it knows no values":             {refused(contract.CodeNotFound, ""), none},
		"it may not":                     {refused(contract.CodeForbidden, ""), none},
		"it knows no list":               {refused(contract.CodeInvalidState, "update"), none},
		"a list of its own without this computer": {func(v *victim) {
			other := signtest.New(t, contract.KindComputer, contract.KindServer)
			for i := range 4 {
				v.hub.lists = append(v.hub.lists, other.Next(mac, func(l *contract.MachineList) { l.At += int64(i) }))
			}
		}, all},
	} {
		t.Run(what, func(t *testing.T) {
			v := newVictim(t)
			from := time.Now().Truncate(time.Millisecond)
			v.edits(stageFile)
			v.hub.mine, v.hub.copy = contract.MyValuesResponse{}, nil
			lie.do(v)
			for range 2 {
				v.takes()
				v.sends()
				_ = v.M[air].Fresh(t.Context())
				v.holds("the lie", stageFile)
			}
			v.start()
			v.takes()
			v.sends()
			v.holds("the lie, after a new start", stageFile)
			if lie.sends {
				v.went("the lie", from)
			}
			if v.M[air].Me() == "" || len(v.M[air].List().Machines) != 4 {
				t.Fatal("it took a list that nobody signed")
			}
			v.hub.err, v.hub.lists, v.hub.view, v.hub.put = nil, nil, contract.ValuesView{}, nil
			v.gives(v.sealed(mac, air, shop, 10, "KEY=s3cret-2\nNEW=s3cret-new\n"))
			v.takes()
			v.holds("a good copy behind it", stageFile+"# From computer-1 (Lunafold)\nNEW=s3cret-new\n")
			v.hub.puts, from = nil, time.Now().Truncate(time.Millisecond)
			v.edits(stageFile + "LAST=s3cret-last\n")
			v.sends()
			for _, p := range v.hub.puts {
				for _, c := range p.Copies {
					if s := textOf(c.Signed); s.Version > time.Now().UnixMilli()+100 {
						t.Errorf("a lie went into version %d", s.Version)
					}
				}
			}
			if len(v.hub.puts) == 0 {
				t.Error("its next edit goes to nobody")
			}
		})
	}
}

// A router that says a project went from its place, and gives an old copy for that place afterwards: the number that was taken
// there counts for good (values.md §12.2). The next good copy is added to what lies there.
func TestAnOldCopyBehindAnEnd(t *testing.T) {
	v := newVictim(t)
	shop := placeOf("shop", ".env")
	v.hub.mine = contract.MyValuesResponse{Ended: []contract.ValuesFileRef{shop}}
	v.takes()
	v.start()
	for _, version := range []int64{1, 4, 5} {
		v.gives(v.sealed(mac, air, shop, version, evil))
		v.takes()
		v.holds(fmt.Sprintf("version %d", version), stageText)
	}
	v.gives(v.sealed(mac, air, shop, 6, "KEY=s3cret-2\nNEW=s3cret-new\n"))
	v.takes()
	v.holds("a newer one", "KEY=s3cret-2\nNEW=s3cret-new\n# From another computer (Lunafold)\nPORT=80\n")
}

// A computer without a list signs nothing, takes nothing and asks nobody.
func TestWithoutAListNoValueMoves(t *testing.T) {
	v := newVictim(t)
	v.c.Book = signing.Open(t.TempDir())
	v.gives(v.sealed(mac, air, placeOf("shop", ".env"), 9, evil))
	v.hub.puts = nil
	if _, err := v.c.SendAll(t.Context(), v.projects(), v.spaces()); !errors.Is(err, ErrNoList) || len(v.hub.puts) > 0 {
		t.Errorf("sent %d, %v", len(v.hub.puts), err)
	}
	v.takes()
	v.holds("without a list", stageText)
	if _, err := v.c.Recover(t.Context(), "x"); !errors.Is(err, ErrNoList) {
		t.Errorf("recover: %v", err)
	}
	if _, err := v.c.KeepOf(t.Context(), v.M[mac].ID); !errors.Is(err, ErrNoList) {
		t.Errorf("keep: %v", err)
	}
}

// recovery is a copy for the recovery code by one of the machines.
func (v *victim) recovery(by int, ref contract.ValuesFileRef, version int64, text string) contract.Signed {
	v.t.Helper()
	sealed, err := contract.Seal(v.Code.Public().Seal, contract.EnvSealContext(signtest.Workspace, contract.ToRecovery, ref, version), []byte(text))
	if err != nil {
		v.t.Fatal(err)
	}
	return *v.signed(v.M[by], contract.ValuesText{To: contract.ToRecovery, ValuesFileRef: ref, Version: version, Edited: version, Sealed: sealed})
}

// onePage gives one copy at a time.
func onePage(copies ...contract.Signed) func(string) (contract.RecoveryCopies, error) {
	return func(after string) (page contract.RecoveryCopies, err error) {
		i := 0
		if after != "" {
			_, err = fmt.Sscan(after, &i)
		}
		if i < len(copies) {
			page.Copies = copies[i : i+1]
			if i+1 < len(copies) {
				page.Next = fmt.Sprint(i + 1)
			}
		}
		return page, err
	}
}

func (v *victim) kept() []string {
	entries, _ := os.ReadDir(filepath.Join(v.M[air].Dir, "values", recoveredDir))
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// The recovery code brings back what computers of the list signed, and nothing else; the rest is named. A cut at any step
// loses nothing, and what cannot be written stays kept (values.md §12.3).
func TestTheCodeBringsTheValuesBack(t *testing.T) {
	v := newVictim(t)
	v.gives(nil)
	v.hub.mine = contract.MyValuesResponse{}
	if err := os.Remove(filepath.Join(v.dev, "shop/.env")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(filepath.Dir(v.M[air].Dir), "state", hereFile)); err != nil {
		t.Fatal(err)
	}
	private, err := v.Code.SealPrivate()
	if err != nil {
		t.Fatal(err)
	}
	other := signtest.New(t, contract.KindComputer)
	stranger := v.recovery(mac, placeOf("a", ".env"), 7, evil)
	stranger = *v.signed(other.M[mac], textOf(&stranger))
	wrongCode := v.recovery(mac, placeOf("b", ".env"), 7, evil)
	broken := textOf(&wrongCode)
	broken.Sealed = v.text(gpu, placeOf("b", ".env"), 7, evil).Sealed
	bad := []contract.Signed{stranger, v.recovery(gpu, placeOf("c", ".env"), 7, evil), v.recovery(mac, placeOf("../d", ".env"), 7, evil),
		*v.sealed(mac, air, placeOf("e", ".env"), 7, evil), *v.signed(v.M[mac], broken)}
	good := []contract.Signed{v.recovery(mac, placeOf("shop", ".env"), 1798600000000, stageText), v.recovery(mac, placeOf("later", ".env"), 1798600000001, "L=s3cret-later\n")}
	copies := slices.Concat(bad, good)

	// The line breaks at the last page: what came so far is kept, and the same call goes on.
	whole := onePage(copies...)
	v.hub.pages = func(after string) (contract.RecoveryCopies, error) {
		if after == fmt.Sprint(len(copies)-1) {
			return contract.RecoveryCopies{}, contract.NewError(contract.CodeUnavailable, "")
		}
		return whole(after)
	}
	if came, err := v.c.Recover(t.Context(), private); err == nil || came.Files != 1 || len(v.kept()) != 1 {
		t.Fatalf("a cut: %+v %v, kept %q", came, err, v.kept())
	}
	v.hub.pages = whole
	v.start()
	came, err := v.c.Recover(t.Context(), private)
	if err != nil || came.Files != 2 || came.Projects != 2 || came.Newest != 1798600000001 || came.Unsigned != 2 || len(came.Failed) != len(bad)-2 {
		t.Fatalf("%+v %v", came, err)
	}
	for i, root := range []string{"../d", "e", "b"} { // those of a stranger and of a server are only counted: their places are words of the router
		if f := came.Failed[i]; f.Root != root || f.Why == "" {
			t.Errorf("%d: %+v, want one of %s", i, f, root)
		}
	}
	for _, name := range v.kept() {
		p := filepath.Join(v.M[air].Dir, "values", recoveredDir, name)
		data, err := os.ReadFile(p)
		if err != nil || strings.Contains(string(data), "s3cret") || strings.Contains(string(data), private) {
			t.Errorf("%s holds something readable, %v", name, err)
		}
		if st, err := os.Stat(p); err != nil || runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", name, st, err)
		}
	}

	// Nothing is written on a computer that others can read, and each file once its folder is there.
	if _, err := v.c.take(t.Context(), v.projects(), v.spaces(), true); err != nil || len(v.kept()) != 2 {
		t.Fatalf("others can read this computer: kept %q, %v", v.kept(), err)
	}
	v.start()
	v.takes()
	v.holds("back", stageText)
	if n := len(v.kept()); n != 1 {
		t.Fatalf("%d are kept", n)
	}
	last := v.kept()[0]
	data, err := os.ReadFile(filepath.Join(v.M[air].Dir, "values", recoveredDir, last))
	if err != nil {
		t.Fatal(err)
	}
	later := filepath.Join(v.dev, "later")
	if err := os.Mkdir(later, 0o755); err != nil {
		t.Fatal(err)
	}
	link := symlink(t, "nowhere", filepath.Join(later, ".env"))
	if link { // it stays as it is, and the text stays kept
		v.takes()
		if len(v.kept()) != 1 || !slices.ContainsFunc(v.c.Kept(v.spaces()), func(c Came) bool { return c.Root == "later" && c.Why != "" }) {
			t.Errorf("behind a link: kept %q, the terminal has %+v", v.kept(), v.c.Kept(v.spaces()))
		}
		if err := os.Remove(filepath.Join(later, ".env")); err != nil {
			t.Fatal(err)
		}
	}
	for what, cut := range map[string]bool{"its folder came": false, "a stop between the file and the end": true} {
		if cut {
			if err := os.WriteFile(filepath.Join(v.M[air].Dir, "values", recoveredDir, last), data, 0o600); err != nil {
				t.Fatal(err)
			}
			v.start()
		}
		v.takes()
		if text, err := os.ReadFile(filepath.Join(later, ".env")); err != nil || string(text) != "L=s3cret-later\n" || len(v.kept()) != 0 {
			t.Errorf("%s: %q %v, kept %q", what, text, err, v.kept())
		}
	}

	// A file that is here is the person's: what the code brings is added to it. The value that differs was dropped once, and this
	// computer then sealed its own text over the only copy that had it. Now the whole text lies beside the file before that.
	third, at := filepath.Join(v.dev, "third/.env"), time.Now().Add(-time.Hour)
	if err := errors.Join(os.Mkdir(filepath.Dir(third), 0o755), os.WriteFile(third, []byte("T=s3cret-mine\n"), 0o600), os.Chtimes(third, at, at)); err != nil {
		t.Fatal(err)
	}
	v.hub.pages = onePage(v.recovery(mac, placeOf("third", ".env"), 1798600000000, "T=s3cret-old\nU=s3cret-u\n"))
	if _, err := v.c.Recover(t.Context(), private); err != nil {
		t.Fatal(err)
	}
	v.takes()
	if text, err := os.ReadFile(third); err != nil || string(text) != "T=s3cret-mine\n# From computer-1 (Lunafold)\nU=s3cret-u\n" || len(v.kept()) != 0 {
		t.Errorf("with a file of his own: %q %v, kept %q", text, err, v.kept())
	}
	if text, err := os.ReadFile(third + ".from-computer-1"); err != nil || string(text) != "T=s3cret-old\nU=s3cret-u\n" {
		t.Errorf("beside it: %q %v", text, err)
	}

	// A router that never comes to an end holds nobody up for good.
	v.hub.pages = func(after string) (contract.RecoveryCopies, error) {
		return contract.RecoveryCopies{Copies: bad[:1], Next: after + "x"}, nil
	}
	if _, err := v.c.Recover(t.Context(), private); err == nil {
		t.Error("it came to an end")
	}
}

// Before a computer is removed the one that says so signs its copies for the recovery code again, as they are. It lends its
// signature to nothing that did not check out (values.md §12.6).
func TestWhatOnlyARemovedComputerHadStays(t *testing.T) {
	v := newVictim(t)
	other := signtest.New(t, contract.KindComputer)
	his := v.recovery(mac, placeOf("only", ".env"), 1798600000000, "ONLY=s3cret-only\n")
	forged := v.recovery(mac, placeOf("forged", ".env"), 7, evil)
	forged = *v.signed(other.M[mac], textOf(&forged))
	changed := v.recovery(mac, placeOf("only", ".env"), 7, "x")
	changed.Text = strings.Replace(changed.Text, `"version":7`, `"version":1798600000009`, 1)
	mine := v.recovery(air, placeOf("shop", ".env"), 1798600000000, stageText)
	copies := []contract.Signed{forged, changed, *v.sealed(mac, gpu, placeOf("shop", ".env"), 7, evil), mine, his}
	v.hub.pages, v.hub.puts = onePage(copies...), nil
	private, err := v.Code.SealPrivate()
	if err != nil {
		t.Fatal(err)
	}

	stale := true // the other one seals one more just now
	v.hub.put = func(req contract.PutValuesFileRequest) contract.PutValuesFileResponse {
		status := contract.CopyStored
		if stale {
			stale, status = false, contract.CopyStale
		}
		return contract.PutValuesFileResponse{Copies: []contract.CopyResult{{To: contract.ToRecovery, Status: status}}}
	}
	// Those that did not check out stay as they are, and the person hears of them. The removal goes on (joining.Remove).
	if _, err := v.c.KeepOf(t.Context(), v.M[mac].ID); err == nil || err.Error() != "3 of them have no signature that counts, so they stay as they are" {
		t.Fatal(err)
	}
	if len(v.hub.puts) != 2 || len(v.hub.puts[1].Copies) != 1 {
		t.Fatalf("%d requests: %+v", len(v.hub.puts), v.hub.puts)
	}
	again := v.hub.puts[1].Copies[0]
	is, was := textOf(again.Signed), textOf(&his)
	if again.Signed.By != v.M[air].ID || again.Replaces != was.Version || is.Was != v.M[mac].ID || is.Sealed != was.Sealed || is.Version != was.Version || is.Edited != was.Edited {
		t.Fatalf("signed again: %+v of %+v", is, was)
	}

	v.Change(air, func(l *contract.MachineList) { l.Machines = slices.Delete(l.Machines, mac, mac+1) })
	v.hub.pages = onePage(his)
	if came, err := v.c.Recover(t.Context(), private); err != nil || came.Files != 0 || len(came.Failed) != 1 || came.Failed[0].Why != "computer-1 signed it, which you removed before" {
		t.Errorf("the copy as the removed one signed it: %+v %v", came, err)
	}
	v.hub.pages = onePage(*again.Signed)
	if came, err := v.c.Recover(t.Context(), private); err != nil || came.Files != 1 || !slices.Equal(came.Removed, []string{v.M[mac].ID}) {
		t.Errorf("the one that was signed again: %+v %v", came, err)
	}
	if err := os.Mkdir(filepath.Join(v.dev, "only"), 0o755); err != nil {
		t.Fatal(err)
	}
	v.takes()
	if data, err := os.ReadFile(filepath.Join(v.dev, "only/.env")); err != nil || string(data) != "ONLY=s3cret-only\n" {
		t.Errorf("it is back as %q %v", data, err)
	}

	// Removed again later, the first name stays.
	v.hub.puts, v.hub.put = nil, nil
	v.hub.pages = onePage(*again.Signed)
	if _, err := v.c.KeepOf(t.Context(), v.M[air].ID); err != nil || len(v.hub.puts) != 1 || textOf(v.hub.puts[0].Copies[0].Signed).Was != v.M[mac].ID {
		t.Errorf("signed once more: %+v %v", v.hub.puts, err)
	}
}
