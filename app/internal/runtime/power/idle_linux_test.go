//go:build linux

package power

import (
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

type mutterStandIn struct{}

func (mutterStandIn) GetIdletime() (uint64, *dbus.Error) { return 90_000, nil }

// GNOME tells how long the keyboard and mouse were still; a session bus without it, or none, tells nothing.
func TestSystemIdleAsksGNOME(t *testing.T) {
	addr := privateBus(t)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", addr)
	if d, ok := systemIdle(); ok {
		t.Fatalf("no desktop on the bus: %v", d)
	}
	conn := dialBus(t, addr)
	if err := conn.Export(mutterStandIn{}, "/org/gnome/Mutter/IdleMonitor/Core", "org.gnome.Mutter.IdleMonitor"); err != nil {
		t.Fatal(err)
	}
	if rep, err := conn.RequestName("org.gnome.Mutter.IdleMonitor", dbus.NameFlagDoNotQueue); err != nil || rep != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("stand-in name: %v %v", rep, err)
	}
	if d, ok := systemIdle(); !ok || d != 90*time.Second {
		t.Fatalf("idle %v %v, want 90 s", d, ok)
	}
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/nonexistent/bus")
	if d, ok := systemIdle(); ok {
		t.Fatalf("no bus: %v", d)
	}
}
