package cli

import (
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
)

// portsBackend is a daemon with this list and these answers.
type portsBackend struct {
	control.Backend
	status  contract.PortsStatus
	forward contract.Forward
	err     error
}

func (b *portsBackend) Status(context.Context) contract.DaemonStatus {
	return contract.DaemonStatus{DeviceID: "dev_me"}
}
func (b *portsBackend) Ports(context.Context) (contract.PortsStatus, error) { return b.status, b.err }
func (b *portsBackend) OpenPort(context.Context, int) (contract.Forward, error) {
	return b.forward, b.err
}
func (b *portsBackend) ClosePort(context.Context, int) error { return b.err }

func TestPortsCommand(t *testing.T) {
	r, b := newRig(t, true), &portsBackend{}
	l, err := control.Listen(config.PathsIn(filepath.Join(r.home, ".lunafold")).Socket)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = (&control.Server{Backend: b}).Serve(ctx, l) }()
	want := func(wantCode int, wantOut string, args ...string) {
		t.Helper()
		if contract.HostOS() == contract.OSWindows { // a PC opens none (D-529), and the list names no command for it
			wantOut = regexp.MustCompile(`lunafold ports open \d+`).ReplaceAllString(wantOut, "-")
		}
		if code, out, errOut := r.run(t, "", append([]string{"ports"}, args...)...); code != wantCode || out+errOut != wantOut {
			t.Errorf("ports %s: exit %d\n%s%s\nwant exit %d\n%s", strings.Join(args, " "), code, out, errOut, wantCode, wantOut)
		}
	}
	at := func(p int) *int { return &p }
	program := func(p int, name, cwd string) contract.ListeningPort {
		space := "spc_1"
		item := contract.ListeningPort{Port: p, Program: &name, SpaceID: &space, Cwd: &cwd}
		if name == "" {
			item.Program = nil
		}
		if cwd == "-" {
			item.SpaceID, item.Cwd = nil, nil
		}
		return item
	}
	mine := func(port int, local *int, state contract.ForwardState) contract.Forward {
		return contract.Forward{ForwardID: "fwd_1", MachineID: "dev_1", DeviceID: "dev_me", Port: port, LocalPort: local, State: state}
	}
	theirs := mine(8000, at(8000), contract.ForwardOpen)
	theirs.DeviceID = "dev_other_laptop"

	b.status = contract.PortsStatus{Machines: []contract.MachinePorts{
		{DeviceID: "dev_1", Name: "build-box", Online: true, Ports: []contract.ListeningPort{program(3000, "node", "my-app/web"), program(8000, "python3.13", ""),
			program(5000, "", "a\x1b[2Jb"), program(6379, "redis-server", "my-app"), program(41234, "node", "my-app"), program(5432, "postgres", "-"),
			program(9000, "", "-")}},
		{DeviceID: "dev_2", Name: "gpu-box"},
		{DeviceID: "dev_3", Name: "old-box", Online: true},
		{DeviceID: "dev_4", Name: "new-box", Online: true, Ports: []contract.ListeningPort{}},
	}, Forwards: []contract.Forward{mine(3000, at(3001), contract.ForwardOpen), theirs, mine(4000, nil, contract.ForwardWaiting)}}
	want(0, `build-box
  3000  node        my-app/web  http://localhost:3001
  8000  python3.13  .           lunafold ports open 8000
  5000  -           a?[2Jb      lunafold ports open 5000
  4000  not listening yet
  also listening: 6379 redis-server, 41234 node, 5432 postgres, 9000
gpu-box (offline)
old-box does not show its ports yet. If that stays, it needs an update.
new-box
  nothing listens
`)
	if code, out, _ := r.run(t, "", "ports", "--json"); code != 0 || !strings.HasPrefix(out, `{"machines":[{"deviceId":"dev_1",`) || !strings.Contains(out, `"program":"postgres"`) {
		t.Errorf("json: %d %s", code, out)
	}
	b.status.Forwards = append(b.status.Forwards, mine(5432, at(5432), contract.ForwardOpen)) // asked for: now it is a line of its own
	b.status.Machines = b.status.Machines[:1]
	if _, out, _ := r.run(t, "", "ports"); !strings.Contains(out, "  5432  postgres    -           http://localhost:5432\n") {
		t.Errorf("an opened database:\n%s", out)
	}

	b.forward = mine(3000, at(3000), contract.ForwardOpen)
	want(0, "http://localhost:3000\n", "open", "3000")
	b.forward = mine(3000, at(3001), contract.ForwardOpen)
	want(0, "http://localhost:3001\nPort 3000 is in use on this computer.\n", "open", "3000")
	b.forward = mine(80, at(1024), contract.ForwardOpen)
	want(0, "http://localhost:1024\nPort 80 is not free for you on this computer.\n", "open", "80")
	b.forward = mine(3000, nil, contract.ForwardOpening) // the daemon waited for its listener in vain
	want(0, "Port 3000 opens at http://localhost:3000 in a moment.\n", "open", "3000")
	var own net.Listener // a program of this computer, on a port that the system gives to nobody else
	p := 0
	for err = io.EOF; err != nil; {
		p = 10000 + rand.IntN(8000)
		own, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
	}
	b.forward = mine(p, nil, contract.ForwardWaiting)
	port := strconv.Itoa(p)
	inUse := "Port " + port + " is in use on this computer: `lunafold ports` shows the address then.\n"
	want(0, "Nothing listens on port "+port+" of build-box yet. It opens when a program does.\n"+inUse, "open", port)
	b.status.Machines[0].Online = false
	want(0, "build-box is offline. Port "+port+" opens when a program listens there.\n"+inUse, "open", port)
	_ = own.Close()
	want(0, "build-box is offline. Port "+port+" opens at http://localhost:"+port+" when a program listens there.\n", "open", port)
	b.status.Machines[0].Online = true
	want(0, "Nothing listens on port "+port+" of build-box yet. It opens at http://localhost:"+port+" when a program does.\n", "open", port)
	until := time.Now().Add(time.Hour)
	ms := until.UnixMilli()
	b.status.PausedUntil = &ms
	paused := "Paused until " + until.Format("15:04") + ": the rest of today's free Cloudflare requests is for sync.\n"
	b.forward = mine(3000, at(3000), contract.ForwardOpen)
	want(0, "http://localhost:3000\n"+paused, "open", "3000")
	b.status.Machines = nil
	want(0, "no machine\n"+paused)
	past := time.Now().Add(-time.Hour).UnixMilli()
	b.status.PausedUntil = &past
	want(0, "no machine\n")

	want(0, "Port 3000 is closed.\n", "close", "3000")
	b.err = contract.NewError(contract.CodeNotFound, "port 3000 is not open")
	want(1, "Port 3000 is not open.\n", "close", "3000")
	b.err = contract.NewError(contract.CodeNotSupported, "Your hub needs an update before it can open ports.")
	want(1, "lunafold: Your hub needs an update before it can open ports.\n", "open", "3000")
	want(1, "lunafold: Your hub needs an update before it can open ports.\n")
	b.err = contract.NewError(contract.CodeMachineNotConfigured, "this deployment has no machine")
	want(1, "lunafold: this deployment has no machine (machine_not_configured)\n", "open", "3000")
	for _, args := range [][]string{{"open"}, {"open", "x"}, {"open", "0"}, {"close", "65536"}, {"shut", "3000"}, {"open", "3000", "--json"}, {"open", "1", "2"}, {"--yes"}} {
		if code, _, _ := r.run(t, "", append([]string{"ports"}, args...)...); code != exitUsage {
			t.Errorf("ports %v: exit %d", args, code)
		}
	}
	cancel()
	b.err = nil
	if code, _, errOut := r.run(t, "", "runner", "port-labels"); code != exitError || strings.Contains(errOut, "LUNAFOLD_") {
		t.Errorf("the helper without input: %d %s", code, errOut)
	}
	served := exitOK
	if contract.HostOS() == contract.OSWindows { // a server runs Linux: no part of the runner starts on a PC
		served = exitError
	}
	e, out, _ := r.env("[1]", "runner", "port-labels")
	if code := Run(context.Background(), e); code != served || out.Len() != 0 {
		t.Errorf("the helper for a socket that nobody has: %d %s", code, out)
	}
}
