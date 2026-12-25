package ports

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

const luna = 1000

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func link(t *testing.T, target, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

func sock(addr string, uid uint32, inode uint64) Socket {
	return Socket{Addr: netip.MustParseAddrPort(addr), UID: uid, Inode: inode}
}

// Lines of a real container: only sockets in state 0A count, with IPv4, IPv6 and mapped addresses.
func TestReadsProc(t *testing.T) {
	proc := t.TempDir()
	write(t, proc+"/net/tcp", `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:0BB8 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 48211 1 0000000000000000 100 0 0 10 0
   1: 00000000:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 48212 1 0000000000000000 100 0 0 10 0
   2: 020011AC:01BB 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 48213 1 0000000000000000 100 0 0 10 0
   3: 0100007F:0BB8 0100007F:9C40 01 00000000:00000000 00:00000000 00000000  1000        0 48214 1 0000000000000000 20 4 30 10 -1
   4: 0100007F:9C40 0100007F:0BB8 06 00000000:00000000 03:00001766 00000000     0        0 0 3 0000000000000000
`)
	write(t, proc+"/net/tcp6", `  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000000000000000000000000000:1435 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 48215 1 0000000000000000 100 0 0 10 0
   1: 00000000000000000000000001000000:0BB9 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 48216 1 0000000000000000 100 0 0 10 0
   2: 0000000000000000FFFF00000100007F:0BBA 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 48217 1 0000000000000000 100 0 0 10 0
`)
	got, err := procSockets(proc)
	want := []Socket{sock("127.0.0.1:3000", 1000, 48211), sock("0.0.0.0:8080", 0, 48212), sock("172.17.0.2:443", 1000, 48213),
		sock("[::]:5173", 1000, 48215), sock("[::1]:3001", 1000, 48216), sock("127.0.0.1:3002", 1000, 48217)}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%v\n got %v\nwant %v", err, got, want)
	}
	if err := os.Remove(proc + "/net/tcp6"); err != nil { // a kernel without IPv6
		t.Fatal(err)
	}
	if got, err := procSockets(proc); err != nil || len(got) != 3 {
		t.Fatalf("without tcp6: %v %v", got, err)
	}
	if _, err := procSockets(t.TempDir()); err == nil {
		t.Fatal("no table of sockets, and no error")
	}
}

// The helper's walk through /proc: the program's file, also after it was replaced, the folder, and of processes that
// share a socket the oldest.
func TestLabelsFromProc(t *testing.T) {
	proc := t.TempDir()
	for pid, fd := range map[string]string{"200": "socket:[11]", "30": "socket:[11]", "31": "socket:[12]", "self": "socket:[13]", "40": "/dev/null"} {
		link(t, fd, proc+"/"+pid+"/fd/5")
	}
	link(t, "/usr/local/bin/node", proc+"/30/exe")
	link(t, "/work/x/my-app/web", proc+"/30/cwd")
	link(t, "/opt/new/python3.13 (deleted)", proc+"/31/exe")
	link(t, "/work/x/gone (deleted)", proc+"/31/cwd")
	link(t, "/bin/late", proc+"/200/exe")
	got := procLabels(proc, []uint64{11, 12, 13})
	want := map[uint64]Label{11: {"node", "/work/x/my-app/web"}, 12: {"python3.13", "/work/x/gone"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

// A port counts when a connection to 127.0.0.1 or ::1 on it reaches a program of the agents' user: the socket that takes
// the connection decides, so one of root's is never listed, not even beside one of theirs.
func TestOnlyWhatTheAgentsListenOn(t *testing.T) {
	for _, c := range []struct {
		name    string
		sockets []Socket
		want    []string
	}{
		{"loopback", []Socket{sock("127.0.0.1:1", luna, 1)}, []string{"127.0.0.1:1"}},
		{"every address", []Socket{sock("0.0.0.0:1", luna, 1)}, []string{"127.0.0.1:1"}},
		{"every address of both kinds", []Socket{sock("[::]:1", luna, 1)}, []string{"127.0.0.1:1", "[::1]:1"}},
		{"IPv6 loopback", []Socket{sock("[::1]:1", luna, 1)}, []string{"[::1]:1"}},
		{"another loopback address", []Socket{sock("127.0.0.2:1", luna, 1)}, nil},
		{"one of the network", []Socket{sock("172.17.0.2:1", luna, 1), sock("[fd00::2]:1", luna, 1)}, nil},
		{"root's", []Socket{sock("127.0.0.1:1", 0, 1), sock("[::1]:1", 0, 2)}, nil},
		{"root's before theirs", []Socket{sock("0.0.0.0:1", luna, 1), sock("127.0.0.1:1", 0, 2)}, nil},
		{"theirs before root's", []Socket{sock("0.0.0.0:1", 0, 1), sock("127.0.0.1:1", luna, 2)}, []string{"127.0.0.1:1"}},
		{"root's on IPv4, theirs on IPv6 only", []Socket{sock("0.0.0.0:1", 0, 1), sock("[::]:1", luna, 2)}, []string{"[::1]:1"}},
		{"shared with root", []Socket{sock("127.0.0.1:1", luna, 1), sock("127.0.0.1:1", 0, 2)}, nil},
	} {
		w := New(Config{UID: luna})
		at, _ := w.byAddress(c.sockets).reach(luna, 1)
		var got []string
		for _, a := range at {
			got = append(got, a.String())
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// bench is a Watcher whose sockets, names and time the test decides.
type bench struct {
	*Watcher
	clock   *fakes.Clock
	sockets []Socket
	reports atomic.Int64
	labels  func([]uint64) (map[uint64]Label, error)
	asked   atomic.Int64
}

func newBench(t *testing.T, spaces ...contract.LocalSpace) *bench {
	b := &bench{clock: fakes.NewClock(time.Unix(1_800_000_000, 0))}
	b.Watcher = New(Config{UID: luna, Clock: b.clock, Spaces: func() []contract.LocalSpace { return spaces }, Report: func() { b.reports.Add(1) },
		Read: func() ([]Socket, error) { return b.sockets, nil },
		Labels: func(_ context.Context, inodes []uint64) (map[uint64]Label, error) {
			b.asked.Add(1)
			if b.labels == nil {
				return nil, nil
			}
			return b.labels(inodes)
		}})
	return b
}

// next is the next read of the sockets, with what the helper says about it.
func (b *bench) next(sockets ...Socket) {
	b.clock.Advance(ms(contract.PortScanIntervalMs))
	b.sockets = sockets
	b.scan(context.Background())
	b.tasks.Wait()
}

// forward opens port on some laptop.
func (b *bench) forward(port int) {
	b.Set(contract.ForwardsChangedMsg{Forwards: []contract.Forward{{Port: port}}})
}

func (b *bench) numbers() string {
	if b.List() == nil {
		return "nil"
	}
	out := []string{}
	for _, p := range b.List() {
		out = append(out, strconv.Itoa(p.Port))
	}
	return strings.Join(out, " ")
}

// A port counts after two reads in a row, and a server that restarts within portGoneAfterMs stays listed: the list, and
// so the laptop's port, does not flicker.
func TestTheListIsSteady(t *testing.T) {
	b, web := newBench(t), sock("127.0.0.1:3000", luna, 1)
	b.forward(3000)
	want := func(when, numbers string, reports int64) {
		t.Helper()
		if got := b.numbers(); got != numbers || b.reports.Load() != reports {
			t.Fatalf("%s: list %q and %d reports, want %q and %d", when, got, b.reports.Load(), numbers, reports)
		}
	}
	want("before any read", "nil", 0)
	b.next()
	want("after one read", "nil", 0)
	b.next(web)
	want("the first read that shows it", "", 1)
	b.next()
	b.next(web)
	want("not twice in a row", "", 1)
	b.next(web)
	want("twice in a row", "3000", 2)
	b.next() // it restarts: 3, 6 and 9 seconds away
	b.next()
	b.next()
	b.next(sock("127.0.0.1:3000", luna, 2))
	want("after a restart", "3000", 2)
	b.next()
	b.next()
	b.next()
	want("gone for 9 seconds", "3000", 2)
	b.next()
	want("gone for 12 seconds", "", 3)
}

// A server that crashes in a loop sends at most portReportsMax statuses ahead in portReportWindowMs; the list itself, which
// the regular status takes, is always right.
func TestACrashLoopCostsLittle(t *testing.T) {
	b, inode := newBench(t), uint64(0)
	b.forward(3000)
	b.next()
	b.next()
	loop := func(span time.Duration) (changes int) {
		was := b.numbers()
		for end := b.clock.Now().Add(span); b.clock.Now().Before(end); {
			inode++
			for i := range 7 {
				if i < 2 {
					b.next(sock("127.0.0.1:3000", luna, inode))
				} else {
					b.next()
				}
				if now := b.numbers(); now != was {
					changes, was = changes+1, now
				}
			}
		}
		return changes
	}
	changes := loop(ms(contract.PortReportWindowMs) - time.Minute)
	if got := b.reports.Load(); got != contract.PortReportsMax || changes <= contract.PortReportsMax {
		t.Fatalf("%d reports for %d changes, want %d", got, changes, contract.PortReportsMax)
	}
	loop(24*time.Hour - ms(contract.PortReportWindowMs))
	if got := b.reports.Load(); got > 24*12*contract.PortReportsMax {
		t.Fatalf("%d reports in a day", got)
	}
}

// Tests and tools open ports without end. Those send no status ahead and use up none of the few there are: the port of an
// app, and one that somebody opened, goes out at once, or as soon as portReportWindowMs has room again.
func TestAppsAreReportedFirst(t *testing.T) {
	b := newBench(t, contract.LocalSpace{SpaceID: "spc_a", Path: "/work/x"})
	database, app := sock("127.0.0.1:5432", luna, 1), sock("127.0.0.1:3000", luna, 2)
	b.labels = func(inodes []uint64) (map[uint64]Label, error) {
		found := map[uint64]Label{}
		for _, inode := range inodes {
			found[inode] = Label{"node", "/work/x/my-app"}
		}
		found[1] = Label{"postgres", "/var/lib/postgresql"}
		return found, nil
	}
	reads := func(n int, sockets ...Socket) {
		for range n {
			b.next(sockets...)
		}
	}
	want := func(when string, n int64) {
		t.Helper()
		if got := b.reports.Load(); got != n {
			t.Fatalf("%s: %d reports, want %d", when, got, n)
		}
	}
	reads(2)
	want("the first list", 1)
	for i := range 50 {
		reads(2, database, sock(fmt.Sprintf("127.0.0.1:%d", contract.PortSystemFirst+i), luna, uint64(100+i)))
	}
	want("tests beside a database", 1)
	b.forward(5432)
	reads(1, database)
	want("a port that somebody opened", 2)
	reads(2, database, app)
	want("an app", 3)
	loop := func() { // the app crashes in a loop, and stays away
		for range contract.PortReportsMax {
			reads(2, database, app)
			reads(5, database)
		}
	}
	const window = int(contract.PortReportWindowMs / contract.PortScanIntervalMs)
	loop()
	want("a crash loop", 1+contract.PortReportsMax)
	reads(window, database)
	want("the last change of the loop", 2+contract.PortReportsMax)
	loop()
	reported := b.reports.Load()
	b.List() // the regular status
	reads(window, database)
	want("a change that the regular status showed", reported)
}

// Names come from the helper, once for each socket, and the folder counts inside a space only: the space with the longest
// root. Those with a folder come first, then the lowest numbers, at most portsListMax.
func TestNamesAndOrder(t *testing.T) {
	b := newBench(t, contract.LocalSpace{SpaceID: "spc_a", Path: "/work/x"}, contract.LocalSpace{SpaceID: "spc_b", Path: "/work/x/inner/"},
		contract.LocalSpace{SpaceID: "spc_c", Path: "/work"})
	names := map[uint64]Label{1: {"node", "/work/x/my-app/web"}, 2: {"python3.13", "/work/x/inner"}, 3: {"postgres", "/var/lib/postgresql"},
		4: {"node", "/workshop"}, 5: {"lunafold", "/work/x"}}
	b.labels = func(inodes []uint64) (map[uint64]Label, error) { return names, nil }
	all := []Socket{sock("127.0.0.1:5432", luna, 3), sock("127.0.0.1:8000", luna, 2), sock("[::]:3000", luna, 1), sock("127.0.0.1:2000", luna, 4),
		sock("127.0.0.1:3001", luna, 5)}
	b.cfg.Own = "lunafold" // both ends on one computer
	for range 5 {
		b.next(all...)
	}
	raw, _ := json.Marshal(b.List())
	want := `[{"port":3000,"program":"node","spaceId":"spc_a","cwd":"my-app/web"},{"port":8000,"program":"python3.13","spaceId":"spc_b","cwd":""},` +
		`{"port":2000,"program":"node","spaceId":null,"cwd":null},{"port":5432,"program":"postgres","spaceId":null,"cwd":null}]`
	if string(raw) != want {
		t.Errorf("list\n%s\nwant\n%s", raw, want)
	}
	if n := b.asked.Load(); n != 1 {
		t.Errorf("the helper ran %d times for sockets it had named", n)
	}
	for i := range 100 {
		all = append(all, sock(fmt.Sprintf("127.0.0.1:%d", 4000+i), luna, uint64(100+i)))
	}
	b.next(all...)
	b.next(all...)
	if l := b.List(); len(l) != contract.PortsListMax || l[0].Port != 3000 || l[1].Port != 8000 || l[2].Port != 2000 || l[3].Port != 4000 || l[63].Port != 4060 {
		t.Errorf("%d ports: %v", len(l), b.numbers())
	}
	b.forward(4099)
	b.next(all...)
	if l := b.List(); len(l) != contract.PortsListMax || l[62].Port != 4059 || l[63].Port != 4099 {
		t.Errorf("with the last one forwarded %d ports: %v", len(l), b.numbers())
	}
}

// Whatever a helper in the hands of an agent says, it changes names at most: never which ports are listed.
func TestALyingHelperChangesNamesOnly(t *testing.T) {
	space := contract.LocalSpace{SpaceID: "spc_a", Path: "/work/x"}
	ours := newBench(t, space) // a server: no name hides a program there
	ours.labels = func([]uint64) (map[uint64]Label, error) { return map[uint64]Label{1: {"lunafold", "/work/x"}}, nil }
	for range 3 {
		ours.next(sock("127.0.0.1:3000", luna, 1))
	}
	if l := ours.List(); len(l) != 1 || l[0].Program == nil || *l[0].Program != "lunafold" {
		t.Errorf("a program with our name: %v", l)
	}
	for name, l := range map[string]Label{
		"control characters": {"no\x1b[2Jde", "/work/x/a\x1b[2J"},
		"markup":             {"<b>node</b>", "/work/x/a\\b"},
		"a way out":          {"no de", "/work/x/../../etc"},
		"not clean":          {"", "/work/x//a/./b"},
		"relative":           {"naïve", "work/x"},
		"no text":            {"\xff\xfe", "/work/x/\xff"},
		"too long":           {strings.Repeat("é", 40), "/work/x/" + strings.Repeat("a", contract.PathMaxBytes+1)},
	} {
		b := newBench(t, space)
		b.labels = func(inodes []uint64) (map[uint64]Label, error) {
			return map[uint64]Label{inodes[0]: l, 999: {"ghost", "/work/x"}}, nil
		}
		b.next(sock("127.0.0.1:3000", luna, 1), sock("127.0.0.1:22", 0, 2))
		b.next(sock("127.0.0.1:3000", luna, 1), sock("127.0.0.1:22", 0, 2))
		if l := b.List(); len(l) != 1 || l[0] != (contract.ListeningPort{Port: 3000}) {
			raw, _ := json.Marshal(l)
			t.Errorf("%s: %s", name, raw)
		}
	}
	b := newBench(t, space)
	b.labels = func([]uint64) (map[uint64]Label, error) { return nil, errors.New("killed") }
	for range 20 {
		b.next(sock("127.0.0.1:3000", luna, 1))
	}
	if b.numbers() != "3000" || b.asked.Load() != contract.PortLabelTries {
		t.Errorf("a helper that fails: list %q after %d runs, want %d", b.numbers(), b.asked.Load(), contract.PortLabelTries)
	}
	long := newBench(t, space)
	long.labels = func([]uint64) (map[uint64]Label, error) {
		return map[uint64]Label{1: {strings.Repeat("a", 40), "/work/x"}}, nil
	}
	long.next(sock("127.0.0.1:3000", luna, 1))
	long.next(sock("127.0.0.1:3000", luna, 1))
	if p := long.List()[0].Program; p == nil || *p != strings.Repeat("a", 32) {
		t.Errorf("a long name: %v", p)
	}
}

// Dial takes a fresh look: it reaches what listens at this moment, on IPv4 or IPv6 loopback, and nobody else's.
func TestDialReachesTheAgentsProgramsOnly(t *testing.T) {
	four, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer four.Close()
	six, err := net.Listen("tcp", "[::1]:0")
	if err != nil {
		t.Skip("no IPv6 loopback here")
	}
	defer six.Close()
	b, ctx := newBench(t), context.Background()
	p4, p6 := four.Addr().(*net.TCPAddr).Port, six.Addr().(*net.TCPAddr).Port
	b.sockets = []Socket{sock(four.Addr().String(), luna, 1), sock(fmt.Sprintf("[::]:%d", p6), luna, 2), sock("127.0.0.1:1", luna, 3)}
	for port, at := range map[int]string{p4: "127.0.0.1", p6: "::1"} { // the second is a socket for IPv6 only: 127.0.0.1 refuses
		c, err := b.Dial(ctx, port)
		if err != nil {
			t.Fatalf("port %d: %v", port, err)
		}
		if got := c.RemoteAddr().(*net.TCPAddr).IP.String(); got != at {
			t.Errorf("port %d dialed at %s, want %s", port, got, at)
		}
		_ = c.Close()
	}
	for _, port := range []int{1, 2, 0, -1, 70000} {
		if _, err := b.Dial(ctx, port); !contract.IsCode(err, contract.CodeNotFound) {
			t.Errorf("port %d: %v", port, err)
		}
	}
	b.sockets = []Socket{sock(four.Addr().String(), 0, 1)}
	if _, err := b.Dial(ctx, p4); !contract.IsCode(err, contract.CodeNotFound) {
		t.Errorf("root's socket: %v", err)
	}
	if c, err := four.(*net.TCPListener).AcceptTCP(); err != nil {
		t.Fatal(err)
	} else {
		_ = c.Close()
	}
	_ = four.(*net.TCPListener).SetDeadline(time.Now().Add(100 * time.Millisecond))
	if _, err := four.Accept(); err == nil {
		t.Error("root's socket was dialed")
	}
}

// A program that lsof is asked about can end before lsof looks. What it says of the others still counts: without it no
// program on a busy Mac would get its folder.
func TestLsofWithAProgramThatEnded(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("lsof stands in for /proc on a Mac only")
	}
	ended := exec.Command("/usr/bin/true")
	if err := ended.Run(); err != nil {
		t.Fatal(err)
	}
	here, err := os.Getwd()
	if err == nil {
		here, err = filepath.EvalSymlinks(here)
	}
	if err != nil {
		t.Fatal(err)
	}
	files, err := lsof("-d", "cwd", "-p", fmt.Sprintf("%d,%d", os.Getpid(), ended.Process.Pid), "-Fpn")
	if err != nil || len(files) != 1 || files[0]['p'] != strconv.Itoa(os.Getpid()) || files[0]['n'] != here {
		t.Fatalf("%v %v, want the folder %s of this process", files, err, here)
	}
	if files, err := lsof("-d", "cwd", "-p", strconv.Itoa(ended.Process.Pid), "-Fpn"); err != nil || len(files) != 0 {
		t.Fatalf("for a program that ended alone: %v %v", files, err)
	}
	if _, err := lsof("--no-such-option"); err == nil {
		t.Fatal("an lsof that fails gave no error")
	}
}

// The real thing on this system, /proc or lsof: a program that listens is found with its name and folder.
func TestFindsARealProgram(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("no python3 here")
	}
	if !hasProc() && runtime.GOOS != "darwin" {
		t.Skip("neither /proc nor lsof")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir+"/my-app/web", 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("python3", "-c", `import socket, sys, time
s = socket.socket(); s.bind(("127.0.0.1", 0)); s.listen(); print(s.getsockname()[1], flush=True); time.sleep(60)`)
	cmd.Dir = dir + "/my-app/web"
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	var port int
	if _, err := fmt.Fscan(out, &port); err != nil {
		t.Fatal(err)
	}
	clock := fakes.NewClock(time.Now())
	w := New(Config{UID: uint32(os.Getuid()), Clock: clock, Report: func() {}, Spaces: func() []contract.LocalSpace {
		return []contract.LocalSpace{{SpaceID: "spc_a", Path: dir}}
	}, Labels: func(_ context.Context, inodes []uint64) (map[uint64]Label, error) {
		ask, _ := json.Marshal(inodes)
		var answer bytes.Buffer
		if err := LabelsMain(bytes.NewReader(ask), &answer); err != nil {
			return nil, err
		}
		found := map[uint64]Label{}
		for dec := json.NewDecoder(&answer); dec.More(); {
			var l labelled
			if err := dec.Decode(&l); err != nil {
				return nil, err
			}
			found[l.Inode] = l.Label
		}
		return found, nil
	}})
	for range 2 {
		w.scan(context.Background())
		w.tasks.Wait()
		clock.Advance(ms(contract.PortScanIntervalMs))
	}
	i := slices.IndexFunc(w.List(), func(p contract.ListeningPort) bool { return p.Port == port })
	if i < 0 {
		t.Fatalf("port %d is not in the list", port)
	}
	p := w.List()[i]
	if p.Program == nil || !strings.HasPrefix(strings.ToLower(*p.Program), "python") || p.SpaceID == nil || *p.SpaceID != "spc_a" || *p.Cwd != "my-app/web" {
		raw, _ := json.Marshal(p)
		t.Fatalf("found as %s", raw)
	}
	c, err := w.Dial(context.Background(), port)
	if err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
}
