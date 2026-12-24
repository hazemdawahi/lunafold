package values

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// The router names a key for each machine, and one that somebody took over could name its own. So a computer seals only for
// a key that the owner's SSH read from the machine (values.md §3.3). A signature of his passkey vouches for none: the router
// writes the text that he signs, and the prompt shows only the host.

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
}

// readPins are the pins of this deployment. A damaged file is an error: read as "no pins", a machine whose key changed
// would look like one that was never pinned, and the next pin would throw the others away.
func (c *Computer) readPins() (pins, error) {
	none := pins{Version: 1, DeploymentID: c.DeploymentID}
	path := filepath.Join(c.Dir, pinsFile)
	b, err := os.ReadFile(path)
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
	p, err := c.readPins()
	if err != nil {
		return contract.Device{}, err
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
	p.Keys = slices.DeleteFunc(p.Keys, func(k pin) bool { return k.DeviceID == d.DeviceID || k.SealKey == sealKey })
	p.Keys = append(p.Keys, pin{SealKey: sealKey, DeviceID: d.DeviceID, Name: d.Name, At: c.Now().UnixMilli()})
	return d, c.savePins(p)
}

// forget drops the pins of machines that the owner removed. Whoever has such a machine could otherwise have it listed again
// and read what is sealed for it.
func (c *Computer) forget(p *pins, devices []contract.Device) error {
	n := len(p.Keys)
	p.Keys = slices.DeleteFunc(p.Keys, func(k pin) bool {
		return slices.ContainsFunc(devices, func(d contract.Device) bool { return d.DeviceID == k.DeviceID && d.RevokedAt != nil })
	})
	if len(p.Keys) == n {
		return nil
	}
	return c.savePins(*p)
}

// KeyState says what this computer knows of a machine's key. It seals for one that is known, and for no other.
type KeyState string

const (
	// KeyKnown: pinned.
	KeyKnown KeyState = "known"
	// KeyNone: the router has none of it: its Lunafold is older.
	KeyNone KeyState = "none"
	// KeyUnknown: nothing but the router says that this key is the machine's.
	KeyUnknown KeyState = "unknown"
	// KeyChanged: another one than the pinned key: a machine with a new disk, or somebody in its place (values.md §3.2).
	KeyChanged KeyState = "changed"
)

// state is what this computer knows of the key that the router names for d.
func (p pins) state(d contract.Device) KeyState {
	i := slices.IndexFunc(p.Keys, func(k pin) bool { return k.DeviceID == d.DeviceID })
	switch {
	case d.SealKey == "":
		return KeyNone
	case i < 0:
		return KeyUnknown
	case p.Keys[i].SealKey != d.SealKey:
		return KeyChanged
	}
	return KeyKnown
}
