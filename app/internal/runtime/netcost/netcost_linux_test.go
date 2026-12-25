package netcost

import (
	"bufio"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

// manager plays NetworkManager's one property.
type manager struct{ metered atomic.Uint32 }

func (m *manager) Get(iface, name string) (dbus.Variant, *dbus.Error) {
	if iface != nmName || name != metered {
		return dbus.Variant{}, dbus.MakeFailedError(dbus.ErrMsgUnknownMethod)
	}
	return dbus.MakeVariant(m.metered.Load()), nil
}

// NetworkManager's word counts, and each change of it, on a bus of the test's own.
func TestNetworkManager(t *testing.T) {
	if _, err := exec.LookPath("dbus-daemon"); err != nil {
		t.Skip("dbus-daemon is not installed")
	}
	bus := exec.Command("dbus-daemon", "--session", "--nofork", "--print-address")
	out, err := bus.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := bus.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Process.Kill(); _ = bus.Wait() })
	addr, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	addr = strings.TrimSpace(addr)
	nm, err := dbus.Connect(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer nm.Close()
	m := new(manager)
	m.metered.Store(1)
	if err := nm.Export(m, nmPath, "org.freedesktop.DBus.Properties"); err != nil {
		t.Fatal(err)
	}
	if _, err := nm.RequestName(nmName, dbus.NameFlagDoNotQueue); err != nil {
		t.Fatal(err)
	}

	old := dial
	dial = func() (*dbus.Conn, error) { return dbus.Connect(addr) }
	t.Cleanup(func() { dial = old })
	heard := make(chan bool, 16)
	defer OnChange(func(now bool) { heard <- now })()
	if !follow() {
		t.Fatal("no bus")
	}
	expect := func(want bool) {
		t.Helper()
		select {
		case got := <-heard:
			if got != want {
				t.Errorf("heard %v, want %v", got, want)
			}
		case <-time.After(30 * time.Second):
			t.Fatalf("heard nothing, want %v", want)
		}
	}
	expect(true)
	for _, c := range []struct {
		says uint32
		want bool
	}{{2, false}, {3, true}, {4, false}, {1, true}, {0, false}, {1, true}} {
		m.metered.Store(c.says)
		if err := nm.Emit(nmPath, "org.freedesktop.DBus.Properties.PropertiesChanged", nmName, map[string]dbus.Variant{metered: dbus.MakeVariant(c.says)}, []string{}); err != nil {
			t.Fatal(err)
		}
		expect(c.want)
	}
	_ = bus.Process.Kill() // nobody can say any more
	expect(false)
}
