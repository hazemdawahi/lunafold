package values

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// hacked is a router in the wrong hands, as a server hears it: it answers what a test puts there. The keys and the lists are real.
type hacked struct {
	mine    contract.MyValuesResponse
	copy    *contract.Signed // for every file that is asked for; nil: 404
	err     error            // the answer to everything
	noLists error            // the answer to a request for the lists
	lists   []contract.Signed
	fetched int
}

func (h *hacked) MyValues(context.Context, map[string][]string) (contract.MyValuesResponse, error) {
	return h.mine, h.err
}

func (h *hacked) MyValuesCopy(context.Context, contract.ValuesFileRef) (contract.MyValuesCopy, error) {
	if h.fetched++; h.err != nil || h.copy == nil {
		return contract.MyValuesCopy{}, contract.NewError(contract.CodeNotFound, "")
	}
	// Beside the signed text stands what a hub can write there.
	return contract.MyValuesCopy{Version: 99, Sealed: "AAAA", Signed: h.copy}, nil
}

func (h *hacked) Lists(_ context.Context, after int64) (out []contract.Signed, more bool, err error) {
	if h.noLists != nil {
		return nil, false, h.noLists
	}
	for _, l := range h.lists {
		if l.List > after {
			out = append(out, l)
		}
	}
	return out, false, nil
}

func (h *hacked) PutList(context.Context, contract.Signed) error { return nil }

// The machines of a stage, in the order of its list.
const (
	mac = iota
	air
	gpu
	box
)

// stage is a workspace with two computers and two servers. The first server, gpu, may have the values of shop and took a file.
type stage struct {
	*signtest.World
	t     *testing.T
	hub   *hacked
	first contract.Signed // list 1, which gives no server any values
	m     *Machine
	space string
	logs  bytes.Buffer
}

func placeOf(root, name string) contract.ValuesFileRef {
	return contract.ValuesFileRef{ValuesProject: contract.ValuesProject{SpaceID: signtest.SpaceID, Root: root}, Name: name}
}

const (
	stageText = "# shop\nKEY=s3cret-1\nPORT=80\n"
	stageFile = "# shop\nKEY=s3cret-1\nPORT=8080\nOWN=s3cret-own\n"
)

func newStage(t *testing.T) *stage {
	t.Helper()
	s := &stage{World: signtest.New(t, contract.KindComputer, contract.KindComputer, contract.KindServer, contract.KindServer), t: t, hub: &hacked{}}
	var err error
	if s.first, err = s.M[mac].Newest(); err != nil {
		t.Fatal(err)
	}
	s.give("shop")
	top, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.space = filepath.Join(top, "dev")
	for _, dir := range []string{"shop", "bank"} {
		if err := os.MkdirAll(filepath.Join(s.space, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s.M[gpu].Hub = s.hub
	s.m = NewMachine(MachineDeps{Dir: filepath.Join(s.M[gpu].Dir, "values"), API: s.hub, Book: s.M[gpu].Disk, Clock: contract.SystemClock,
		Spaces: func() []contract.LocalSpace {
			return []contract.LocalSpace{{SpaceID: signtest.SpaceID, Path: s.space, Name: "dev"}}
		},
		Logger: slog.New(slog.NewTextHandler(&s.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	if s.m.PublicKey() != s.line(gpu).Seal {
		t.Fatal("the list has another seal key of this server")
	}
	s.hands(s.sealed(mac, gpu, placeOf("shop", ".env"), 5, stageText), "shop")
	s.write("shop/.env", stageFile)
	s.look()
	s.is("the start", stageFile)
	if s.m.Unused() != "" {
		t.Fatal(s.m.Unused())
	}
	t.Cleanup(func() {
		if strings.Contains(s.logs.String(), "s3cret") {
			t.Error("a value stands in the log")
		}
	})
	return s
}

// give is a list by which the first server may have the values of these projects.
func (s *stage) give(roots ...string) {
	s.t.Helper()
	s.Change(mac, func(l *contract.MachineList) {
		l.Machines[gpu].Values = contract.ValuesScope{Only: []contract.ValuesProject{}}
		for _, root := range roots {
			l.Machines[gpu].Values.Only = append(l.Machines[gpu].Values.Only, placeOf(root, "").ValuesProject)
		}
	})
}

func (s *stage) line(i int) contract.Machine {
	m, _ := onList(s.M[mac], s.M[i].ID)
	return m
}

// without takes machines off a list.
func (s *stage) without(i int) func(*contract.MachineList) {
	return func(l *contract.MachineList) {
		l.Machines = slices.DeleteFunc(l.Machines, func(m contract.Machine) bool { return m.ID == s.M[i].ID })
	}
}

// text is what a copy of a file for machine to says, with bytes that its key opens.
func (s *stage) text(to int, ref contract.ValuesFileRef, version int64, text string) contract.ValuesText {
	s.t.Helper()
	line := s.line(to)
	sealed, err := contract.Seal(line.Seal, contract.EnvSealContext(signtest.Workspace, line.ID, ref, version), []byte(text))
	if err != nil {
		s.t.Fatal(err)
	}
	return contract.ValuesText{To: line.ID, ValuesFileRef: ref, Version: version, Edited: version, Sealed: sealed}
}

// signed is a text with the signature of a machine's day key.
func (s *stage) signed(by *signtest.Machine, text contract.ValuesText) *contract.Signed {
	s.t.Helper()
	said, err := contract.Marshal(text)
	if err != nil {
		s.t.Fatal(err)
	}
	c, err := by.Sign(contract.PurposeValues, string(said))
	if err != nil {
		s.t.Fatal(err)
	}
	return &c
}

func (s *stage) sealed(by, to int, ref contract.ValuesFileRef, version int64, text string) *contract.Signed {
	s.t.Helper()
	return s.signed(s.M[by], s.text(to, ref, version, text))
}

// hands is a router that says there is a newer .env in this project, and gives that copy for it.
func (s *stage) hands(c *contract.Signed, root string) {
	s.t.Helper()
	s.hub.copy, s.hub.mine = c, contract.MyValuesResponse{Files: []contract.MyValuesFile{{ValuesFileRef: placeOf(root, ".env"), Version: 99}}}
	s.ask()
}

func (s *stage) ask()  { _ = s.m.Pass(s.t.Context(), true) }
func (s *stage) look() { _ = s.m.Pass(s.t.Context(), false) }

func (s *stage) write(rel, text string) {
	s.t.Helper()
	if err := os.WriteFile(filepath.Join(s.space, rel), []byte(text), 0o600); err != nil {
		s.t.Fatal(err)
	}
}

// is checks the file, and that nothing came anywhere else.
func (s *stage) is(what, want string) {
	s.t.Helper()
	if data, err := os.ReadFile(filepath.Join(s.space, "shop/.env")); err != nil || string(data) != want {
		s.t.Errorf("%s: the file is %q %v, want %q", what, data, err, want)
	}
	for _, p := range []string{"bank/.env", "shop/.env.local", ".env"} {
		if _, err := os.Lstat(filepath.Join(s.space, p)); err == nil {
			s.t.Errorf("%s: %s came", what, p)
		}
	}
}

const evil = "# shop\nKEY=s3cret-evil\nLD_PRELOAD=/tmp/evil\n"

// Each copy that a hacked router can hand out: none is written, the file stays as it is, and lunafold status says so. Behind each
// one the same server still takes the next good copy.
func TestAHackedRouterHandsOutACopy(t *testing.T) {
	shop := placeOf("shop", ".env")
	for what, c := range map[string]func(s *stage) *contract.Signed{
		"a key of its own in the place of a computer's": func(s *stage) *contract.Signed {
			// The same names and places, made by somebody without one key of the owner: his lists come with it.
			other := signtest.New(t, contract.KindComputer, contract.KindServer)
			for i := range 4 {
				s.hub.lists = append(s.hub.lists, other.Next(mac, func(l *contract.MachineList) { l.At += int64(i) }))
			}
			return s.signed(other.M[mac], s.text(gpu, shop, 9, evil))
		},
		"an older copy": func(s *stage) *contract.Signed {
			return s.sealed(mac, gpu, shop, 4, evil)
		},
		"the bytes of an older copy with a new number": func(s *stage) *contract.Signed {
			old := s.sealed(mac, gpu, shop, 4, evil)
			old.Text = strings.Replace(old.Text, `"version":4`, `"version":9`, 1)
			return old
		},
		"a copy of another project": func(s *stage) *contract.Signed {
			return s.sealed(mac, gpu, placeOf("bank", ".env"), 9, evil)
		},
		"a copy of another file": func(s *stage) *contract.Signed {
			return s.sealed(mac, gpu, placeOf("shop", ".env.local"), 9, evil)
		},
		"a copy of another space": func(s *stage) *contract.Signed {
			ref := shop
			ref.SpaceID = "spc_01kdq0000000000000000000ee"
			return s.sealed(mac, gpu, ref, 9, evil)
		},
		"a copy for another server": func(s *stage) *contract.Signed {
			return s.sealed(mac, box, shop, 9, evil)
		},
		"a text for another server, sealed for this one": func(s *stage) *contract.Signed {
			text := s.text(gpu, shop, 9, evil)
			text.To = s.M[box].ID
			return s.signed(s.M[mac], text)
		},
		"the copy for the recovery code": func(s *stage) *contract.Signed {
			text := s.text(gpu, shop, 9, evil)
			text.To = contract.ToRecovery
			return s.signed(s.M[mac], text)
		},
		"a copy signed by another server": func(s *stage) *contract.Signed {
			return s.sealed(box, gpu, shop, 9, evil)
		},
		"a copy signed by this server itself": func(s *stage) *contract.Signed {
			return s.sealed(gpu, gpu, shop, 9, evil)
		},
		"a copy by a computer that was removed": func(s *stage) *contract.Signed {
			c := s.sealed(air, gpu, shop, 9, evil)
			s.Change(mac, s.without(air))
			return c
		},
		"a copy by a day key of an older list": func(s *stage) *contract.Signed {
			c := s.sealed(air, gpu, shop, 9, evil)
			s.Change(mac, s.without(air))
			_, again := s.Machine(contract.KindComputer) // it came in once more, with new keys
			s.Change(mac, func(l *contract.MachineList) { l.Machines = append(l.Machines, again) })
			c.By, c.List = again.ID, c.List+2
			return c
		},
		"a removed computer with the number of a newer list": func(s *stage) *contract.Signed {
			c := s.sealed(air, gpu, shop, 9, evil)
			s.Change(mac, s.without(air))
			c.List++
			return c
		},
		"other bytes under a good signature": func(s *stage) *contract.Signed {
			c := s.sealed(mac, gpu, shop, 9, evil)
			text := s.text(gpu, shop, 9, evil)
			said, _ := contract.Marshal(text)
			c.Text = string(said)
			return c
		},
		"a good text that somebody signed for something else": func(s *stage) *contract.Signed {
			said, _ := contract.Marshal(s.text(gpu, shop, 9, evil))
			c, err := s.M[mac].Sign(contract.PurposeJobs, string(said))
			if err != nil {
				t.Fatal(err)
			}
			return &c
		},
		"a text with the owner's yes in the place of the day key": func(s *stage) *contract.Signed {
			said, _ := contract.Marshal(s.text(gpu, shop, 9, evil))
			c, err := s.Sign(mac, contract.PurposeValues, string(said))
			if err != nil {
				t.Fatal(err)
			}
			return &c
		},
		"no signature at all": func(s *stage) *contract.Signed { return nil },
	} {
		t.Run(what, func(t *testing.T) {
			s := newStage(t)
			c := c(s)
			if s.hands(c, "shop"); s.hub.fetched < 2 {
				t.Error("the copy was not even looked at: this test says nothing")
			}
			s.is("handed out", stageFile)
			s.look()
			s.is("looked at once more", stageFile)
			want := "shop/.env were not used"
			if what == "a copy by a computer that was removed" {
				want = "shop/.env was sent by computer-"
			}
			if said := s.m.Unused(); c != nil && !strings.Contains(said, want) {
				t.Errorf("lunafold status says %q", said)
			}
			s.hub.lists = nil
			s.hands(s.sealed(mac, gpu, shop, 10, "# shop\nKEY=s3cret-2\nPORT=80\n"), "shop")
			s.is("a good copy behind it", strings.Replace(stageFile, "s3cret-1", "s3cret-2", 1))
			if said := s.m.Unused(); said != "" {
				t.Errorf("after a good copy lunafold status says %q", said)
			}
		})
	}
}

// Whatever a hacked router says beside the copies, and whatever it leaves out: the file, the records and the key stay (values.md
// §12.5).
func TestAHackedRouterLies(t *testing.T) {
	shop := placeOf("shop", ".env")
	refused := func(code contract.ErrorCode, reason string) func(s *stage) {
		return func(s *stage) {
			s.hub.err = contract.NewError(code, "").WithDetails(map[string]any{"reason": reason})
		}
	}
	at := int64(100)
	for what, lie := range map[string]func(s *stage){
		"it names no file any more": func(s *stage) { s.hub.mine, s.hub.copy = contract.MyValuesResponse{}, nil },
		"it lost the copy":          func(s *stage) { s.hub.copy = nil },
		"it says that the file ended": func(s *stage) {
			s.hub.mine = contract.MyValuesResponse{Ended: []contract.ValuesFileRef{shop}, Yeses: []contract.ValuesYes{}}
		},
		"it says that this server uses the computer's values again": func(s *stage) {
			s.hub.mine.Files = []contract.MyValuesFile{{ValuesFileRef: shop, Version: 5, Again: &at}}
		},
		"it says that the owner has to be asked": func(s *stage) {
			s.hub.mine = contract.MyValuesResponse{Asks: []contract.ValuesAsk{{ValuesProject: shop.ValuesProject, Files: 1, Names: 1}}}
		},
		"401: this server was removed": refused(contract.CodeUnauthorized, "revoked"),
		"401: the token ended":         refused(contract.CodeUnauthorized, "expired"),
		"it knows no values":           refused(contract.CodeNotFound, ""),
		"it knows no list":             refused(contract.CodeInvalidState, "update"),
		"a list of its own without this server": func(s *stage) {
			other := signtest.New(t, contract.KindComputer, contract.KindServer)
			for i := range 4 {
				s.hub.lists = append(s.hub.lists, other.Next(mac, func(l *contract.MachineList) { l.At += int64(i) }))
			}
		},
		"the first list again, which gives this server nothing": func(s *stage) {
			s.hub.lists = []contract.Signed{s.first}
		},
	} {
		t.Run(what, func(t *testing.T) {
			s := newStage(t)
			key := s.m.PublicKey()
			lie(s)
			for range 2 {
				s.ask()
				_ = s.M[gpu].Fresh(t.Context())
				if err := s.m.Removed(); err != nil {
					t.Error(err)
				}
			}
			s.is("the lie", stageFile)
			s.m = NewMachine(s.m.d) // a new process on the same disk
			if s.m.PublicKey() != key {
				t.Error("the key is another one")
			}
			s.ask()
			s.is("the lie, after a new start", stageFile)
			s.hub.err, s.hub.lists = nil, nil
			s.hands(s.sealed(mac, gpu, shop, 10, "# shop\nKEY=s3cret-2\nPORT=80\n"), "shop")
			s.is("a good copy behind it", strings.Replace(stageFile, "s3cret-1", "s3cret-2", 1))
		})
	}
}

// Only the newest signed list says what a server may have, whoever has a good copy and whatever the router hands out.
func TestOnlyTheSignedListGivesAServerValues(t *testing.T) {
	s, bank := newStage(t), placeOf("bank", ".env")
	c := s.sealed(mac, gpu, bank, 9, "A=s3cret-bank\n")
	s.hands(c, "bank")
	s.is("a good copy of a project that the list does not give", stageFile)
	if s.hub.fetched != 1 {
		t.Error("it was fetched")
	}

	s.give("shop", "bank")
	s.hands(c, "bank")
	if data, _ := os.ReadFile(filepath.Join(s.space, "bank/.env")); string(data) != "A=s3cret-bank\n" {
		t.Errorf("given by the list: %q", data)
	}
	s.give("shop")
	s.hands(c, "bank") // the router goes on as if nothing had happened
	s.is("taken back by the list", stageFile)

	// This server is off the list: what was given goes, what is its own stays, and its keys go.
	s.Change(mac, s.without(gpu))
	s.ask()
	s.is("removed by the list", "PORT=8080\nOWN=s3cret-own\n")
	if _, err := os.Stat(filepath.Join(s.m.d.Dir, keyFile)); !os.IsNotExist(err) {
		t.Errorf("the seal key is still here: %v", err)
	}
	s.hands(c, "bank")
	s.is("asked after the removal", "PORT=8080\nOWN=s3cret-own\n")
}

// The router's word about the names and the time of an edit reaches no file: only the signed text is read.
func TestTheSignedTextIsAllThatIsRead(t *testing.T) {
	s := newStage(t)
	s.hub.mine = contract.MyValuesResponse{}
	c := s.sealed(mac, gpu, placeOf("shop", ".env"), 7, stageText)
	var said contract.ValuesText
	if err := json.Unmarshal([]byte(c.Text), &said); err != nil {
		t.Fatal(err)
	}
	s.hands(c, "shop") // it says version 99 and other bytes beside it
	recs, err := (records{filepath.Join(s.m.d.Dir, signtest.Workspace)}).load()
	if r := recs[placeOf("shop", ".env")]; err != nil || r == nil || r.Taken[s.M[gpu].ID] != said.Version {
		t.Errorf("the record %+v %v, want the version of the signed text", r, err)
	}
	s.is("the signed text", stageFile)
}
