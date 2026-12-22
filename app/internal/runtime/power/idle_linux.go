//go:build linux

package power

import (
	"context"
	"strconv"
	"time"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
)

// systemIdle is what GNOME's window manager says on the session bus. KDE Plasma answers only on X11 and other desktops
// have no common call, so there, on a server and in WSL 2 only the terminals tell.
func systemIdle() (time.Duration, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), logindCallTimeout)
	defer cancel()
	conn, err := dbus.SessionBusPrivateNoAutoStartup(dbus.WithContext(ctx))
	if err != nil {
		return 0, false
	}
	defer conn.Close()
	if conn.Auth(nil) != nil || conn.Hello() != nil {
		return 0, false
	}
	var ms uint64
	if err := conn.Object("org.gnome.Mutter.IdleMonitor", "/org/gnome/Mutter/IdleMonitor/Core").
		CallWithContext(ctx, "org.gnome.Mutter.IdleMonitor.GetIdletime", dbus.FlagNoAutoStart).Store(&ms); err != nil {
		return 0, false
	}
	return time.Duration(ms) * time.Millisecond, true
}

// terminalIdle is the time since the terminal of the process pid gave it input: the access time of the terminal that is
// its standard input, which the kernel keeps to within 8 seconds.
func terminalIdle(pid int64) (time.Duration, bool) {
	var st unix.Stat_t
	if unix.Stat("/proc/"+strconv.FormatInt(pid, 10)+"/fd/0", &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFCHR {
		return 0, false
	}
	// 136 to 143: pseudoterminals; 4: the text consoles (Documentation/admin-guide/devices.txt).
	if major := unix.Major(st.Rdev); major != 4 && (major < 136 || major > 143) {
		return 0, false
	}
	return time.Since(time.Unix(st.Atim.Unix())), true
}
