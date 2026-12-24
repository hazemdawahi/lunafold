package cli

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// `lunafold daemon start` (D-187): with the service installed it asks the service manager and
// waits for the socket; with a daemon running it does nothing, silently under --quiet (the shell
// line setup adds); a second `lunafold daemon` ends with the status the unit's
// RestartPreventExitStatus= names.
func TestDaemonStart(t *testing.T) {
	r := newRig(t, true)
	var mu sync.Mutex
	var asked []string
	r.command = func(_ context.Context, name string, args ...string) (string, error) {
		if name == "launchctl" || name == "systemctl" {
			mu.Lock()
			asked = append(asked, name+" "+strings.Join(args, " "))
			mu.Unlock()
			r.startDaemon(t)
			return "", nil
		}
		return "v22.22.0\n", nil
	}
	service := filepath.Join(r.home, ".config", "systemd", "user", "lunafold.service")
	if runtime.GOOS == "darwin" {
		service = filepath.Join(r.home, "Library", "LaunchAgents", launchdLabel+".plist")
	}
	if err := os.MkdirAll(filepath.Dir(service), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(service, []byte("installed by setup\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := r.run(t, "", "daemon", "start")
	if code != 0 || out != "daemon started\n" || len(asked) != 1 {
		t.Fatalf("daemon start: exit %d, out %q, err %q, service manager asked %q", code, out, errOut, asked)
	}
	code, out, errOut = r.run(t, "", "daemon", "start", "--quiet")
	if code != 0 || out+errOut != "" || len(asked) != 1 {
		t.Fatalf("daemon start --quiet with a daemon running: exit %d, out %q, err %q, asked %q", code, out, errOut, asked)
	}
	code, _, errOut = r.run(t, "", "daemon")
	if code != exitDaemonRunning || !strings.Contains(errOut, "already running") && !strings.Contains(errOut, "another lunafold daemon") {
		t.Fatalf("a second daemon: exit %d, err %q", code, errOut)
	}
	// Only a Windows PC has a supervisor (D-427); launchd and systemd keep the daemon elsewhere.
	if runtime.GOOS != "windows" {
		if code, _, errOut = r.run(t, "", "daemon", "--supervise"); code != exitUsage || !strings.Contains(errOut, "unexpected arguments") {
			t.Fatalf("daemon --supervise: exit %d, err %q", code, errOut)
		}
	}
}
