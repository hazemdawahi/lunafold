package values

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// The router names a key for each machine, and one that somebody took over could name its own. So a computer seals only for
// a key that the owner's SSH read from the machine, or, where nothing was read, for one that his passkey signed for the
// project (values.md §3.3). The second is weaker: the router writes the text that he signs, and the prompt shows only the
// host. So a key that was read wins over every yes.

// pinsFile holds the keys that the owner's SSH read, in ~/.lunafold.
const pinsFile = "seal-keys.json"

// pin is a machine and the key that is its own.
type pin struct {
	SealKey  string `json:"sealKey"`
	DeviceID string `json:"deviceId"`
	Name     string `json:"name"`
	At       int64  `json:"at"`
}

// pins is seal-keys.json.
type pins struct {
	Version      int    `json:"version"` // 1
	DeploymentID string `json:"deploymentId"`
	Keys         []pin  `json:"keys"`
	// Removed are the ids of the machines and computers that the router called removed. They stay: an honest router never takes
	// that back, and one in foreign hands would get rid of a pin that way.
	Removed []string `json:"removed,omitempty"`
	// OwnerKeys are the owner's keys that this computer checked, the first one of each passkey (values.md §11.3).
	OwnerKeys []ownerPin `json:"ownerKeys,omitempty"`
}

// readPins are the pins of this deployment. A damaged file is an error: read as "no pins", a machine whose key changed
// would look like one that was never pinned, and the next pin would throw the others away.
func (c *Computer) readPins() (pins, error) {
	none := pins{Version: 1, DeploymentID: c.DeploymentID}
	path := filepath.Join(c.Dir, pinsFile)
	b, err := ownfile.Read(path)
	if errors.Is(err, fs.ErrNotExist) {
		return none, nil
	}
	var p pins
	if err == nil {
		err = json.Unmarshal(b, &p)
	}
	if err == nil && (p.Version != 1 || p.DeploymentID == "") {
		err = fmt.Errorf("version %d", p.Version)
	}
	if err != nil {
		return pins{}, fmt.Errorf("cannot read the servers' keys that this computer trusts (%w): remove %s, then run "+
			"`lunafold values trust` for each server again", err, path)
	}
	if p.DeploymentID != c.DeploymentID {
		return none, nil
	}
	return p, nil
}

func (c *Computer) savePins(p pins) error {
	b, err := contract.Marshal(p)
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(filepath.Join(c.Dir, pinsFile), b, 0o600)
}

// Trust pins sealKey, which the owner's own SSH read from a machine, for the one machine that the router lists with it.
func (c *Computer) Trust(ctx context.Context, sealKey string) (contract.Device, error) {
	// A text that is no key would stop the sending to every other machine later.
	if _, err := contract.Seal(sealKey, contract.SealContext{}, nil); err != nil {
		return contract.Device{}, errors.New("this server did not say a key of its own: check that it is up to date")
	}
	devices, err := c.API.Devices(ctx)
	if err != nil {
		return contract.Device{}, err
	}
	devices = slices.DeleteFunc(devices, func(d contract.Device) bool {
		return d.SealKey != sealKey || d.Kind != contract.DeviceMachine || d.RevokedAt != nil
	})
	switch len(devices) {
	case 0:
		return contract.Device{}, errors.New("your hub knows no machine with this server's key: check that the server is " +
			"connected, and that it and the hub are up to date")
	case 1:
	default:
		return contract.Device{}, errors.New("your hub lists more than one machine with this server's key: remove the one that is gone")
	}
	d := devices[0]
	if p, err := c.readPins(); err != nil || p.state(d) == KeyRemoved {
		return d, cmp.Or(err, errors.New("your hub said before that this server was removed, so nothing is sealed for it: remove it and connect it again"))
	}
	_, err = c.changePins(ctx, func(p *pins) {
		p.Keys = slices.DeleteFunc(p.Keys, func(k pin) bool { return k.DeviceID == d.DeviceID || k.SealKey == sealKey })
		p.Keys = append(p.Keys, pin{SealKey: sealKey, DeviceID: d.DeviceID, Name: d.Name, At: c.Now().UnixMilli()})
	})
	return d, err
}

// changePins reads the pins, changes and saves them, while no other process does: the daemon forgets a machine at the
// moment that a command pins another one.
func (c *Computer) changePins(ctx context.Context, change func(*pins)) (pins, error) {
	release, err := lock(ctx, filepath.Join(c.Dir, "state", "seal-keys.lock"))
	if err != nil {
		return pins{}, err
	}
	defer release()
	p, err := c.readPins()
	if err != nil {
		return pins{}, err
	}
	change(&p)
	return p, c.savePins(p)
}

// forget drops the pins of machines that the owner removed, and remembers the ids of these and of his computers. Whoever has
// one could otherwise have it listed again and read what is sealed for it.
func (c *Computer) forget(ctx context.Context, p *pins, devices []contract.Device) (err error) {
	gone := func(p *pins, d contract.Device) bool {
		return (d.Kind == contract.DeviceMachine || d.Kind == contract.DeviceLaptop) && d.RevokedAt != nil && !slices.Contains(p.Removed, d.DeviceID)
	}
	if !slices.ContainsFunc(devices, func(d contract.Device) bool { return gone(p, d) }) {
		return nil
	}
	*p, err = c.changePins(ctx, func(p *pins) {
		for _, d := range devices {
			if gone(p, d) {
				p.Removed = append(p.Removed, d.DeviceID)
				p.Keys = slices.DeleteFunc(p.Keys, func(k pin) bool { return k.DeviceID == d.DeviceID })
			}
		}
	})
	return err
}

// vouched reports whether a yes of the owner names the key that the router lists for d: one that this computer checked and
// that is for this project (values.md §3.3). A yes for every project says nothing: the page never asks for one, so its text
// would be somebody else's. It counts only for a machine without a pin.
func (c *Computer) vouched(yeses []contract.ValuesYes, p contract.ValuesProject, d contract.Device) bool {
	return slices.ContainsFunc(yeses, func(y contract.ValuesYes) bool {
		s, err := contract.ParseValuesYesStatement(y.Statement)
		return err == nil && s.Project != nil && slices.Contains(s.Keys, contract.YesKey{DeviceID: d.DeviceID, SealKey: d.SealKey}) &&
			allowed([]contract.ValuesYes{y}, c.DeploymentID, c.Check, p, d.DeviceID, d.SealKey)
	})
}

// Doubtful are the machines whose key somebody has to look at (`lunafold doctor`): those of refused, and those for which a yes
// alone vouches.
func (c *Computer) Doubtful(ctx context.Context) ([]MachineReport, error) {
	p, err := c.readPins()
	if err != nil {
		return nil, err
	}
	devices, err := c.API.Devices(ctx)
	if err != nil {
		return nil, err
	}
	out := p.refused(devices)
	view, err := c.API.Values(ctx)
	if contract.IsCode(err, contract.CodeNotFound) {
		return out, nil // a router from before environment values
	}
	for _, d := range devices {
		if d.Kind == contract.DeviceMachine && d.RevokedAt == nil && p.state(d) == KeyUnknown && slices.ContainsFunc(view.Files, func(f contract.ValuesFile) bool {
			return c.vouched(view.Yeses, f.ValuesProject, d)
		}) {
			out = append(out, MachineReport{d.DeviceID, d.Name, KeySigned})
		}
	}
	return out, err
}

// refused are the machines for which nothing is sealed whatever the owner said: the router lists them with another key than
// the one read over SSH, or called them removed before.
func (p pins) refused(devices []contract.Device) (out []MachineReport) {
	for _, d := range devices {
		if state := p.state(d); d.RevokedAt == nil && (state == KeyChanged || state == KeyRemoved) {
			out = append(out, MachineReport{d.DeviceID, d.Name, state})
		}
	}
	return out
}

// KeyState says what this computer knows of a machine's key. It seals for one that is known or signed, and for no other.
type KeyState string

const (
	// KeyKnown: pinned.
	KeyKnown KeyState = "known"
	// KeySigned: without a pin, and named in a yes for the project that this computer checked.
	KeySigned KeyState = "signed"
	// KeyNone: the router has none of it: its Lunafold is older.
	KeyNone KeyState = "none"
	// KeyUnknown: nothing but the router says that this key is the machine's.
	KeyUnknown KeyState = "unknown"
	// KeyChanged: another one than the pinned key: a machine with a new disk, or somebody in its place (values.md §3.2).
	KeyChanged KeyState = "changed"
	// KeyRemoved: the router called the machine removed and lists it again.
	KeyRemoved KeyState = "removed"
)

// state is what this computer knows of the key that the router names for d.
func (p pins) state(d contract.Device) KeyState {
	i := slices.IndexFunc(p.Keys, func(k pin) bool { return k.DeviceID == d.DeviceID })
	switch {
	case slices.Contains(p.Removed, d.DeviceID):
		return KeyRemoved
	case d.SealKey == "":
		return KeyNone
	case i < 0:
		return KeyUnknown
	case p.Keys[i].SealKey != d.SealKey:
		return KeyChanged
	}
	return KeyKnown
}
