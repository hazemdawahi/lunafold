package netcost

import (
	"context"

	"github.com/godbus/dbus/v5"
)

const (
	nmName  = "org.freedesktop.NetworkManager"
	nmPath  = dbus.ObjectPath("/org/freedesktop/NetworkManager")
	metered = "Metered"
)

// dial opens the bus on which NetworkManager is. A variable for the tests.
var dial = func() (*dbus.Conn, error) { return dbus.ConnectSystemBus() }

// follow asks NetworkManager whether the connection is metered, and again whenever it says that this changed.
func follow() bool {
	conn, err := dial()
	if err != nil {
		return false
	}
	changes := make(chan *dbus.Signal, 16)
	conn.Signal(changes)
	if err := conn.AddMatchSignal(dbus.WithMatchSender(nmName), dbus.WithMatchObjectPath(nmPath), dbus.WithMatchInterface("org.freedesktop.DBus.Properties")); err != nil {
		conn.Close()
		return false
	}
	go func() {
		defer says(false) // the bus is gone, so nobody can say
		says(ask(conn))
		for range changes {
			says(ask(conn))
		}
	}()
	return true
}

// ask reads NMMetered: 1 is yes, and 3 a guess that says yes, as for a phone's hotspot.
func ask(conn *dbus.Conn) bool {
	ctx, cancel := context.WithTimeout(context.Background(), firstWord)
	defer cancel()
	var v dbus.Variant
	if err := conn.Object(nmName, nmPath).CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0, nmName, metered).Store(&v); err != nil {
		return false
	}
	n, _ := v.Value().(uint32)
	return n == 1 || n == 3
}
