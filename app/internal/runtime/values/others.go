package values

import (
	"context"
	"errors"
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
)

// A computer that is on seals the environment files of the linked folder for the owner's other computers and for his own
// keys (values.md §10.2, §11.3). The router lists them, and it could list one of its own. So this computer checks each time
// that a passkey it keeps signed exactly this key.

// ownerPin is an owner's key that this computer checked.
type ownerPin struct {
	PasskeyID string `json:"passkeyId"`
	SealKey   string `json:"sealKey"`
	At        int64  `json:"at"`
}

// computers are the owner's other computers whose key a yes names that this computer checked. One that it cannot check it
// tells the router of, once for each yes: the owner is asked again then, with a passkey that every computer knows.
func (l *look) computers(ctx context.Context) (out []contract.Device) {
	c := l.c
	if c.Signed == nil {
		return nil
	}
	for _, v := range l.view.Computers {
		if v.DeviceID == c.DeviceID || v.Apart != "" || v.Yes == nil || v.SealKey == nil || !l.computer(v.DeviceID) {
			continue
		}
		key, passkey, err := contract.ComputerYesKey(*v.Yes, v.DeviceID)
		if err != nil || key != *v.SealKey {
			continue
		}
		if err := c.Signed(v.Yes.Statement, passkey, v.Yes.ClientDataJSON, v.Yes.AuthenticatorData, v.Yes.Signature); err != nil {
			about := v.DeviceID + " " + key + " " + v.Yes.YesID
			if !c.told[about] && !slices.Contains(v.RefusedBy, c.DeviceID) && c.API.RefuseValues(ctx, v.DeviceID, key) == nil {
				if c.told == nil {
					c.told = map[string]bool{}
				}
				c.told[about] = true
			}
			continue
		}
		d := contract.Device{DeviceID: v.DeviceID, Name: v.DeviceID, SealKey: key}
		if i := slices.IndexFunc(l.devices, func(o contract.Device) bool { return o.DeviceID == v.DeviceID }); i >= 0 {
			d.Name = l.devices[i].Name
		}
		out = append(out, d)
	}
	return out
}

// computer reports whether a device can be one of the owner's computers at all: he did not remove it, and it is no server.
func (l *look) computer(id string) bool {
	return !slices.Contains(l.pins.Removed, id) && !slices.ContainsFunc(l.pins.Keys, func(k pin) bool { return k.DeviceID == id }) &&
		!slices.ContainsFunc(l.devices, func(d contract.Device) bool { return d.DeviceID == id && d.Kind != contract.DeviceLaptop })
}

// ownerKeys are the owner's keys that computers seal for, each as a device with the id of its passkey. The first key of a
// passkey that this computer checked counts for good.
func (l *look) ownerKeys(ctx context.Context) (out []contract.Device) {
	c := l.c
	if c.Signed == nil {
		return nil
	}
	pinned := func(p pins, k contract.OwnerKey) (known, same bool) {
		i := slices.IndexFunc(p.OwnerKeys, func(o ownerPin) bool { return o.PasskeyID == k.PasskeyID })
		return i >= 0, i >= 0 && p.OwnerKeys[i].SealKey == k.SealKey
	}
	for _, k := range l.view.OwnerKeys {
		if !k.Named() || c.Signed(k.Statement, k.PasskeyID, k.ClientDataJSON, k.AuthenticatorData, k.Signature) != nil {
			continue
		}
		known, same := pinned(l.pins, k)
		if !known {
			p, err := c.changePins(ctx, func(p *pins) {
				if known, _ := pinned(*p, k); !known {
					p.OwnerKeys = append(p.OwnerKeys, ownerPin{k.PasskeyID, k.SealKey, c.Now().UnixMilli()})
				}
			})
			if err != nil {
				continue // the next look tries again
			}
			l.pins = p
			_, same = pinned(p, k)
		}
		if same {
			out = append(out, contract.Device{DeviceID: k.PasskeyID, SealKey: k.SealKey})
		}
	}
	return out
}

// have tells the router of the files here that it has from another computer and not from this one, so that the count is true
// (values.md §10.5): what is in each, and which stay out here as they do there.
func (l *look) have(ctx context.Context, found []project) error {
	if !l.counted() {
		return nil
	}
	var files []contract.ValuesHere
	for _, v := range l.view.Files {
		if v.By == l.c.DeviceID || onOf(v, l.c.DeviceID) != nil {
			continue
		}
		for _, p := range found {
			if p.Project != v.ValuesProject {
				continue
			}
			if i := slices.IndexFunc(p.found, func(f envfile.Found) bool { return f.Name == v.Name }); i >= 0 && len(v.Names) > 0 {
				edited := l.edited(v.ValuesFileRef)
				files = append(files, contract.ValuesHere{ValuesFileRef: v.ValuesFileRef, Names: envfile.Listed(p.found[i].Names), Edited: &edited})
			} else if v.Left != "" && slices.ContainsFunc(p.Left, func(f envfile.Left) bool { return f.Name == v.Name && f.Why != WhyPast && f.Why != WhyWriting }) {
				files = append(files, contract.ValuesHere{ValuesFileRef: v.ValuesFileRef})
			}
		}
	}
	return l.tellHave(ctx, files, nil)
}

// tellHave says what is on this disk, and for which places this computer is done with what was there before.
func (l *look) tellHave(ctx context.Context, files []contract.ValuesHere, ended []contract.ValuesFileRef) (failed error) {
	for len(files) > 0 {
		n := 0 // as many as one request may name, and it stays far below the size of one with their names
		for size := 0; n < min(len(files), contract.ValueHaveFilesMax) && size < contract.JsonBodyMaxBytes/2; n++ {
			data, _ := contract.Marshal(files[n])
			size += len(data)
		}
		if err := l.c.API.HaveValues(ctx, contract.ValuesHaveRequest{Files: files[:n]}); err != nil {
			failed = errors.Join(failed, err)
		} else {
			for _, f := range files[:n] {
				if f.Names != nil {
					l.seen.file(f.ValuesFileRef).Told = told(f.Names)
				}
			}
		}
		files = files[n:]
	}
	for part := range slices.Chunk(ended, contract.ValueHaveFilesMax) {
		failed = errors.Join(failed, l.c.API.HaveValues(ctx, contract.ValuesHaveRequest{Files: []contract.ValuesHere{}, Ended: part}))
	}
	return failed
}
