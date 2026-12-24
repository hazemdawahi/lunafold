package values

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// deviceList is a router that answers GET /v1/devices only.
type deviceList struct {
	API
	devices []contract.Device
	err     error
}

func (l *deviceList) Devices(context.Context) ([]contract.Device, error) {
	return append([]contract.Device(nil), l.devices...), l.err
}

const trustDep = "dep_01m1kd33y8hkhye7qrcdejqwks"

// trusting is a computer of trustDep whose router lists these devices.
func trusting(t *testing.T, devices ...contract.Device) (*Computer, *deviceList) {
	t.Helper()
	hub := &deviceList{devices: devices}
	return &Computer{API: hub, Dir: t.TempDir(), DeploymentID: trustDep, DeviceID: "dev_mac", Now: func() time.Time { return time.UnixMilli(1000) }}, hub
}

func box(id, key string) contract.Device {
	return contract.Device{DeviceID: "dev_" + id, Kind: contract.DeviceMachine, Name: id, SealKey: key}
}

// newKey is the public half of a new key.
func newKey(t *testing.T) string {
	t.Helper()
	_, public, err := contract.NewSealKey()
	if err != nil {
		t.Fatal(err)
	}
	return public
}

func stateOf(t *testing.T, c *Computer, d contract.Device) KeyState {
	t.Helper()
	keys, err := c.readPins()
	if err != nil {
		t.Fatal(err)
	}
	return keys.state(d)
}

// values.md §3.3: the key that the server named over SSH is pinned for the one machine that the router lists with it.
func TestTrustPinsTheMachineOfThatKey(t *testing.T) {
	k1, k2, k3 := newKey(t), newKey(t), newKey(t)
	gone, laptop, a, b := box("gone", k1), box("mac", k1), box("a", k1), box("b", k2)
	gone.RevokedAt, laptop.Kind = new(int64), contract.DeviceLaptop
	c, hub := trusting(t, gone, laptop, a, b)
	if d, err := c.Trust(t.Context(), k1); err != nil || d.DeviceID != "dev_a" {
		t.Fatalf("trusted %+v %v", d, err)
	}
	file := filepath.Join(c.Dir, "seal-keys.json")
	text, err := os.ReadFile(file)
	if want := `{"version":1,"deploymentId":"` + trustDep + `","keys":[{"sealKey":"` + k1 + `","deviceId":"dev_a","name":"a","at":1000}]}`; err != nil || string(text) != want {
		t.Fatalf("the file holds %s %v", text, err)
	}
	if st, err := os.Stat(file); err != nil || st.Mode() != 0o600 && runtime.GOOS != "windows" {
		t.Fatalf("mode %v %v", st.Mode(), err)
	}
	if got := stateOf(t, c, b); got != KeyUnknown {
		t.Fatalf("a machine nobody asked: %s", got)
	}
	if _, err := c.Trust(t.Context(), k2); err != nil {
		t.Fatal(err)
	}
	if x, y, none := stateOf(t, c, a), stateOf(t, c, b), stateOf(t, c, box("a", "")); x != KeyKnown || y != KeyKnown || none != KeyNone {
		t.Fatalf("a second machine: %s and %s, and one without a key %s", x, y, none)
	}

	// Machine a has a new disk: nothing follows its new key until the owner asked the server again.
	a.SealKey = k3
	hub.devices = []contract.Device{a, b}
	if got := stateOf(t, c, a); got != KeyChanged {
		t.Fatalf("another key: %s", got)
	}
	if _, err := c.Trust(t.Context(), k3); err != nil {
		t.Fatal(err)
	}
	if x, y, old := stateOf(t, c, a), stateOf(t, c, b), stateOf(t, c, box("a", k1)); x != KeyKnown || y != KeyKnown || old != KeyChanged {
		t.Fatalf("after the new pin: %s, %s, and the old key %s", x, y, old)
	}
	// The server was added again, as another device with the same disk.
	again := box("again", k2)
	hub.devices = []contract.Device{a, again}
	if _, err := c.Trust(t.Context(), k2); err != nil {
		t.Fatal(err)
	}
	if x, old := stateOf(t, c, again), stateOf(t, c, b); x != KeyKnown || old != KeyUnknown {
		t.Fatalf("the same key under another id: %s, and the old id %s", x, old)
	}
}

func TestTrustPinsNothingElse(t *testing.T) {
	k1 := newKey(t)
	noPoint := "BA" + strings.Repeat("A", 85) // of the right length, and on no curve
	for name, tc := range map[string]struct {
		key     string
		devices []contract.Device
		err     error
	}{
		"no machine has the key":             {key: newKey(t), devices: []contract.Device{box("a", k1)}},
		"two machines have it":               {key: k1, devices: []contract.Device{box("a", k1), box("b", k1)}},
		"no key, and a machine without one":  {key: "", devices: []contract.Device{box("older", "")}},
		"a text that is no key":              {key: noPoint, devices: []contract.Device{box("a", noPoint)}},
		"the router does not answer":         {key: k1, devices: []contract.Device{box("a", k1)}, err: errors.New("away")},
		"only a removed machine has the key": {key: k1, devices: []contract.Device{{DeviceID: "dev_a", Kind: contract.DeviceMachine, SealKey: k1, RevokedAt: new(int64)}}},
	} {
		c, hub := trusting(t, tc.devices...)
		hub.err = tc.err
		if d, err := c.Trust(t.Context(), tc.key); err == nil || d.DeviceID != "" {
			t.Errorf("%s: trusted %+v", name, d)
		}
		if files, _ := os.ReadDir(c.Dir); len(files) != 0 {
			t.Errorf("%s: wrote %v", name, files)
		}
	}
}

// Pins count for their own hub only, and a damaged file is an error that nothing writes over.
func TestTheFileOfPins(t *testing.T) {
	a := box("a", newKey(t))
	c, _ := trusting(t, a)
	file := filepath.Join(c.Dir, "seal-keys.json")
	other := *c
	other.DeploymentID = "dep_other"
	if _, err := other.Trust(t.Context(), a.SealKey); err != nil {
		t.Fatal(err)
	}
	if got := stateOf(t, c, a); got != KeyUnknown {
		t.Fatalf("a pin of another hub: %s", got)
	}
	if _, err := c.Trust(t.Context(), a.SealKey); err != nil {
		t.Fatal(err)
	}
	if text, _ := os.ReadFile(file); strings.Contains(string(text), "dep_other") || strings.Count(string(text), "sealKey") != 1 {
		t.Fatalf("the file holds %s", text)
	}
	for _, text := range []string{"", "{", `{"version":2,"deploymentId":"` + trustDep + `","keys":[]}`, `{"version":1,"keys":[]}`, `[]`} {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := c.readPins(); err == nil || !strings.Contains(err.Error(), file) {
			t.Errorf("%q read as pins: %v", text, err)
		}
		if _, err := c.Trust(t.Context(), a.SealKey); err == nil {
			t.Errorf("%q: trusted over it", text)
		}
		if now, _ := os.ReadFile(file); string(now) != text {
			t.Errorf("%q was replaced by %s", text, now)
		}
	}
}

// values.md §6.1: a yes lets a machine have a project's values when it is in its one form, for this hub, covers the
// project for this machine and key, and passes this device's check; without a check none does.
func TestAYesThatLetsAMachineHaveAProject(t *testing.T) {
	shop, me := contract.ValuesProject{SpaceID: "spc_1", Root: "shop"}, "dev_box"
	s := contract.ValuesYesStatement{Lunafold: "values-yes", V: 1, DeploymentID: trustDep, PasskeyID: "psk_1", Project: &shop, DeviceID: &me,
		Keys: []contract.YesKey{{DeviceID: me, SealKey: "k1"}}, At: 1, Nonce: "n"}
	good := contract.ValuesYes{Statement: s.Text()}
	spaced := contract.ValuesYes{Statement: strings.Replace(good.Statement, `"v":1`, `"v": 1`, 1)}
	no := func(contract.ValuesYes) error { return errors.New("forged") }
	yes := func(contract.ValuesYes) error { return nil }
	for name, tc := range map[string]struct {
		yeses   []contract.ValuesYes
		dep     string
		check   OwnerCheck
		project contract.ValuesProject
		key     string
		want    bool
	}{
		"as it should be":             {[]contract.ValuesYes{good}, trustDep, yes, shop, "k1", true},
		"without a check":             {[]contract.ValuesYes{good}, trustDep, nil, shop, "k1", false},
		"after one that says nothing": {[]contract.ValuesYes{spaced, good}, trustDep, yes, shop, "k1", true},
		"none":                        {nil, trustDep, yes, shop, "k1", false},
		"forged":                      {[]contract.ValuesYes{good}, trustDep, no, shop, "k1", false},
		"not in its one form":         {[]contract.ValuesYes{spaced}, trustDep, yes, shop, "k1", false},
		"another hub":                 {[]contract.ValuesYes{good}, "dep_other", yes, shop, "k1", false},
		"another project":             {[]contract.ValuesYes{good}, trustDep, yes, contract.ValuesProject{SpaceID: "spc_1", Root: "blog"}, "k1", false},
		"another key of the machine":  {[]contract.ValuesYes{good}, trustDep, yes, shop, "k2", false},
	} {
		if got := allowed(tc.yeses, tc.dep, tc.check, tc.project, me, tc.key); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
