package joining

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// Server is a server that the owner let in.
type Server struct {
	DeviceID string               `json:"deviceId"`
	Name     string               `json:"name"`
	Files    bool                 `json:"files"`
	Send     contract.RunnerTrust `json:"send"`
}

// AddServer asks whether a server gets the whole folder and signs the list with it. free is its room, nil: not known; need
// how big the folder is, below 0: the hub did not say. A server that is on the list with the folder is asked about no second time.
func (c *Computer) AddServer(ctx context.Context, k contract.RunnerKeys, name string, free *int64, need int64) (s Server, err error) {
	asked := false
	defer func() {
		if err = stopOf(err); asked { // else there is no page
			err = c.ended(s.Name+" is on your list of machines.", err)
		}
	}()
	if k.V != 1 {
		return s, &Stop{"update", "Lunafold on that server is newer or older than on this computer.", "update Lunafold here: " + again + "@latest"}
	}
	if name == "" {
		name = k.Hostname
	}
	name = plainName(name)
	_ = c.Disk.Fresh(ctx) // without an answer it goes on with the list here
	ws := c.Disk.Workspace()
	if k.Workspace != "" && k.Workspace != ws {
		return s, &Stop{"other_hub", name + " belongs to another workspace of Lunafold. It was not added.", "take Lunafold off that server first"}
	}
	if off, err := c.Disk.Dropped(contract.MachineList{Machines: []contract.Machine{{Day: k.Day, Seal: k.Seal}}}); err != nil {
		return s, err
	} else if len(off) > 0 {
		return s, &Stop{CodeDropped, name + " was removed here and has not heard of it yet. It was not added.", "add it again when it is on"}
	}
	at := func(l contract.MachineList) int {
		return slices.IndexFunc(l.Machines, func(m contract.Machine) bool {
			return m.Kind == contract.KindServer && m.Day == k.Day && m.Seal == k.Seal
		})
	}
	find := func() (contract.Machine, bool) {
		l := c.Disk.List()
		i := at(l)
		if i < 0 {
			return contract.Machine{}, false
		}
		return l.Machines[i], true
	}
	m, there := find()
	if !there || m.Files != contract.FilesAll {
		no := "It was not added."
		if there {
			name, no = m.Name, "It gets none of your files."
		} else {
			name = freeName(c.Disk.List(), name)
		}
		var lines []string
		if need < 0 {
			lines = append(lines, "The size of your folder is not known now.")
		} else if free != nil && need > 0 {
			if *free < need {
				return s, &Stop{CodeRoom, fmt.Sprintf("%s has %s free, and your folder needs %s. %s", name, statustext.Size(*free), statustext.Size(need), no), "make room there, then add it again"}
			}
			lines = append(lines, fmt.Sprintf("Your folder is %s. %s has %s free.", statustext.Size(need), name, statustext.Size(*free)))
		}
		now := c.clocks().now()
		id := contract.NewID("dev_", now)
		asked = true
		if err := c.Ask.Change(ctx, c.Disk, yes.Question{Lines: lines}, func(l *contract.MachineList) error {
			if i := at(*l); i >= 0 {
				l.Machines[i].Files = contract.FilesAll
				return nil
			}
			l.Machines = append(l.Machines, contract.Machine{ID: id, Name: freeName(*l, name), Kind: contract.KindServer, Since: now.UnixMilli(),
				Day: k.Day, Seal: k.Seal, Files: contract.FilesAll, Values: contract.ValuesScope{Only: []contract.ValuesProject{}}})
			return nil
		}); err != nil {
			return s, err
		}
		if m, there = find(); !there {
			return s, signing.ErrMoved // another computer took it off again in the same moment
		}
	}
	if c.Disk.Unsent() {
		c.Say(m.Name + " is on your list, but your cloud account has not taken the list yet. It connects as soon as it has.")
	}
	newest, err := c.Disk.Newest()
	if err != nil {
		return s, err
	}
	return Server{DeviceID: m.ID, Name: m.Name, Files: m.Files == contract.FilesAll, Send: contract.RunnerTrust{Workspace: ws, Device: m.ID, List: newest}}, nil
}

// Why a server does not take a list.
var (
	ErrNotMe = errors.New("not_me")
	ErrForm  = errors.New("form")
	// ErrOlder: it has this very list and a newer one, so the computer that sent it goes by an old state.
	ErrOlder = errors.New("older")
)

// CodeDropped: the server still has the keys with which it was removed here. `lunafold runner keys --new` makes new ones.
const CodeDropped = "dropped"

// TakeList is `lunafold runner trust`: whoever has root on this server says over SSH whom it follows. It takes no chain on
// trust from anybody else.
func TakeList(stateDir string, text []byte) error {
	d := signing.Open(stateDir)
	var in contract.RunnerTrust
	if json.Unmarshal(text, &in) != nil {
		return ErrForm
	}
	l, _, err := signing.ReadList(in.Workspace, in.List)
	if err != nil {
		return ErrForm
	}
	keys, err := signing.ServerKeys(stateDir)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(l.Machines, func(m contract.Machine) bool {
		return m.ID == in.Device && m.Day == keys.Day() && m.Kind == contract.KindServer
	}) {
		return ErrNotMe
	}
	if newest, err := d.Newest(); err == nil && d.Workspace() == in.Workspace && d.Has(in.List) && newest.List > in.List.List {
		return ErrOlder
	}
	if err := d.Begin(in.Workspace, in.List); errors.Is(err, signing.ErrNotOnList) {
		return ErrNotMe
	} else if err != nil {
		return err
	}
	return config.WriteFileAtomic(toldPath(stateDir), []byte(time.Now().Format(time.RFC3339Nano)+"\n"), 0o600)
}

// Told is another text after each TakeList that went well, also with a list that is here already; "" before the first. A server
// that the hub refused for good starts again by it (machine.md §1.5).
func Told(stateDir string) string {
	b, _ := os.ReadFile(toldPath(stateDir))
	return string(b)
}

func toldPath(stateDir string) string { return filepath.Join(signing.Dir(stateDir), "told") }
