//go:build !windows

package portproc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/forwards"
)

// The test program is the process too: Command starts it with these arguments.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "daemon" && os.Args[2] == "ports" {
		ctx, _ := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
		if err := Serve(ctx, os.Stdin, os.Stdout, ServeOptions{}); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// bench is a daemon whose router answers at once.
type bench struct {
	*Ports
	t     *testing.T
	end   func() // of the daemon
	ended chan struct{}

	mu   sync.Mutex
	list []contract.Forward
	pids []int
}

func newBench(t *testing.T) *bench {
	t.Helper()
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b := &bench{t: t, ended: make(chan struct{})}
	start := Command(program, io.Discard)
	b.Ports = New(Config{RouterURL: "http://127.0.0.1:1", API: b, LogLevel: 12,
		Token: func(context.Context) (string, error) { return "token", nil },
		Start: func(ctx context.Context) (*Process, error) {
			run, err := start(ctx)
			if err == nil {
				b.mu.Lock()
				b.pids = append(b.pids, run.PID)
				b.mu.Unlock()
			}
			return run, err
		},
		Listening: func(_ context.Context, m *contract.ForwardListeningMsg) error {
			b.change(func() {
				for i := range b.list {
					if b.list[i].ForwardID == m.ForwardID {
						b.list[i].LocalPort, b.list[i].State = &m.LocalPort, contract.ForwardOpen
					}
				}
			})
			return nil
		}})
	ctx, cancel := context.WithCancel(context.Background())
	b.end = func() { cancel(); <-b.ended }
	go func() { defer close(b.ended); _ = b.Run(ctx) }()
	t.Cleanup(b.end)
	return b
}

// change changes the router's list, which it then sends.
func (b *bench) change(fn func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	fn()
	b.Set(contract.ForwardsChangedMsg{Forwards: append([]contract.Forward{}, b.list...)})
}

func (b *bench) CreateForward(_ context.Context, r contract.CreateForwardRequest) (fw contract.Forward, err error) {
	b.change(func() {
		for _, f := range b.list {
			if f.Port == r.Port {
				fw = f
				return
			}
		}
		fw = contract.Forward{ForwardID: "fwd_" + strconv.Itoa(r.Port), MachineID: "dev_m", Port: r.Port, State: contract.ForwardOpening}
		b.list = append(b.list, fw)
	})
	return fw, nil
}

func (b *bench) DeleteForward(context.Context, string) error { return nil }

// at is where the router says that a forward listens, 0: nowhere yet.
func (b *bench) at(port int) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, f := range b.list {
		if f.Port == port && f.LocalPort != nil {
			return *f.LocalPort
		}
	}
	return 0
}

// started is how many processes there were.
func (b *bench) started() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.pids)
}

func (b *bench) pid() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pids[len(b.pids)-1]
}

func (b *bench) open(port int) (at int) {
	b.t.Helper()
	fw, err := b.Open(context.Background(), port)
	if err != nil || fw.LocalPort == nil {
		b.t.Fatalf("open %d: %+v %v", port, fw, err)
	}
	return *fw.LocalPort
}

func (b *bench) eventually(what string, ok func() bool) {
	b.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			b.t.Fatalf("not within 30 s: %s", what)
		}
	}
}

// freePorts are ports with a free one after each, below those that the system gives out by itself.
func freePorts(t *testing.T) (a, b int) {
	t.Helper()
	for range 1000 {
		a, b = 10000+rand.IntN(8000), 18000+rand.IntN(8000)
		if forwards.Free(a) && forwards.Free(a+1) && forwards.Free(b) && forwards.Free(b+1) {
			return a, b
		}
	}
	t.Fatal("no free ports")
	return 0, 0
}

func listens(port int) bool {
	c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), 2*time.Second)
	if err == nil {
		_ = c.Close()
	}
	return err == nil
}

// Whoever frees a port by killing what has it gets the port, and the daemon goes on (D-524): the forwards take other
// numbers. Asked for again, the forward goes back to its own.
func TestAKillFreesThePort(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGKILL, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			b := newBench(t)
			first, second := freePorts(t)
			if a, c := b.open(first), b.open(second); a != first || c != second {
				t.Fatalf("they listen on %d and %d, not on %d and %d", a, c, first, second)
			}
			if n := b.started(); n != 1 || b.pid() == os.Getpid() {
				t.Fatalf("%d processes, the last is %d and the daemon %d", n, b.pid(), os.Getpid())
			}
			if err := syscall.Kill(b.pid(), sig); err != nil {
				t.Fatal(err)
			}
			b.eventually("both forwards listen elsewhere", func() bool { return b.at(first) == first+1 && b.at(second) == second+1 })
			own, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(first))
			if err != nil {
				t.Fatalf("the port is not free: %v", err)
			}
			if !listens(first+1) || !listens(second+1) {
				t.Error("a forward does not listen where it says")
			}
			_ = own.Close()
			if at := b.open(first); at != first {
				t.Errorf("opened again it listens on %d", at)
			}
			if at := b.at(second); at != second+1 {
				t.Errorf("the other forward moved to %d too", at)
			}
		})
	}
}

// fails is the input of a process that takes nothing more.
type fails struct{ with error }

func (f fails) Write([]byte) (int, error) { return 0, f.with }

// The router's list can come in the moment in which somebody kills the process. It does not count as ended by the daemon then, or
// the forwards would take the port again that he wants. One that is stuck is ended.
func TestAListForAProcessThatIsGone(t *testing.T) {
	for with, want := range map[error]bool{syscall.EPIPE: false, os.ErrClosed: false, io.ErrClosedPipe: false, os.ErrDeadlineExceeded: true} {
		ended := false
		h := New(Config{})
		h.peer, h.end = newPeer(nil, fails{&os.PathError{Op: "write", Path: "|1", Err: with}}), func() { ended = true }
		h.Set(contract.ForwardsChangedMsg{Forwards: []contract.Forward{{ForwardID: "fwd_1"}}})
		if ended != want {
			t.Errorf("%v: ended by the daemon: %v", with, ended)
		}
	}
}

// A process that fails by itself comes back with the same ports: nobody wanted them.
func TestACrashKeepsThePorts(t *testing.T) {
	b := newBench(t)
	port, _ := freePorts(t)
	b.open(port)
	first := b.pid()
	b.eventually("the router knows it", func() bool { return b.at(port) == port })
	if err := syscall.Kill(first, syscall.SIGQUIT); err != nil { // Go ends with status 2, as after a panic
		t.Fatal(err)
	}
	b.eventually("another process has the port", func() bool { return b.pid() != first && listens(port) })
	if at := b.at(port); at != port {
		t.Errorf("the forward listens on %d now", at)
	}
}

// A process that takes no message any more must not hold up the daemon: it is replaced.
func TestAStuckProcessIsReplaced(t *testing.T) {
	b := newBench(t)
	port, _ := freePorts(t)
	b.open(port)
	first := b.pid()
	if err := syscall.Kill(first, syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	b.eventually("another process has the port", func() bool {
		since := time.Now()
		b.change(func() {})
		if took := time.Since(since); took > 10*time.Second {
			t.Fatalf("one message held up the daemon for %s", took)
		}
		return b.pid() != first && listens(port)
	})
	if at := b.at(port); at != port {
		t.Errorf("the forward listens on %d now", at)
	}
}

// Without a forward there is no process, and none outlives the daemon.
func TestWhenAProcessRuns(t *testing.T) {
	b := newBench(t)
	b.change(func() {})
	b.Drop()
	if err := b.Close(context.Background(), 3000); !contract.IsCode(err, contract.CodeNotFound) {
		t.Errorf("close: %v", err)
	}
	if n := b.started(); n != 0 {
		t.Fatalf("%d processes for nothing", n)
	}
	port, _ := freePorts(t)
	b.open(port)
	b.end()
	if err := syscall.Kill(b.pid(), 0); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("the process outlives the daemon: %v", err)
	}
	if !forwards.Free(port) {
		t.Error("the port is not free")
	}
}

// Who waits for a process that cannot start gets an answer.
func TestAProcessThatCannotStart(t *testing.T) {
	h := New(Config{Start: Command("/nowhere/lunafold", nil)})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = h.Run(ctx) }()
	short, done := context.WithTimeout(ctx, 3*time.Second)
	defer done()
	if _, err := h.Open(short, 3000); err == nil {
		t.Error("a port without a process")
	}
}
