package datapipe

import (
	"context"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// PipeOptions are what a Pipe needs.
type PipeOptions struct {
	Host  Host
	Self  string // this laptop's deviceId
	Store contract.DataStore
	// Background is for transfers that nobody waits for: on a Mac, ssh then runs in the background state, which leaves the
	// network and the processor to everything else.
	Background bool
	Start      func(name string, args ...string) (io.ReadWriteCloser, error) // nil: a child process
	Clock      contract.Clock                                                // nil: the real one
	Logger     *slog.Logger                                                  // nil: none
}

// Pipe is the laptop's end: one ssh to one machine, and one transfer after another on it.
type Pipe struct {
	o    PipeOptions
	busy chan struct{} // held by the Run that goes on

	mu   sync.Mutex
	conn *conn // the open connection, nil for none
}

// NewPipe starts nothing: the first Run does.
func NewPipe(o PipeOptions) *Pipe {
	if o.Clock == nil {
		o.Clock = contract.SystemClock
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.Start == nil {
		o.Start = child(o.Logger)
	}
	return &Pipe{o: o, busy: make(chan struct{}, 1)}
}

// Run does a transfer that this laptop gives or takes. nil: the version is whole on the side that takes it. A connection
// that is lost is opened again while each one brings something (data.md §6.7). An error means that this path does not work
// now: what came is saved, and a pipe that does not open is over within dataPipeOpenMs. A machine may read its disk for long
// before it asks for a piece, so how long a transfer may stand still is for ctx to say.
func (p *Pipe) Run(ctx context.Context, t contract.DataTransfer) error {
	if (t.From == p.o.Self) == (t.To == p.o.Self) {
		return contract.NewError(contract.CodeInvalidRequest, "data pipe: a transfer of other devices")
	}
	select {
	case p.busy <- struct{}{}:
		defer func() { <-p.busy }()
	case <-ctx.Done():
		return ctx.Err()
	}
	const first = contract.ReconnectBaseMs * time.Millisecond
	var pr progress
	for wait := first; ; wait = min(wait*contract.ReconnectFactor, contract.ReconnectMaxMs*time.Millisecond) {
		start := p.o.Clock.Now()
		err := p.once(ctx, t, &pr)
		if err != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		if !isLost(err) || !pr.moved {
			return err
		}
		if p.o.Clock.Now().Sub(start) >= contract.ReconnectResetAfterMs*time.Millisecond {
			wait = first
		}
		again := p.o.Clock.NewTimer(wait)
		select {
		case <-again.C():
		case <-ctx.Done():
			again.Stop()
			return ctx.Err()
		}
	}
}

// once does as much of the transfer as one connection brings.
func (p *Pipe) once(ctx context.Context, t contract.DataTransfer, pr *progress) error {
	pr.moved = false
	c, err := p.open(ctx, t)
	if err != nil {
		return err
	}
	defer context.AfterFunc(ctx, func() { c.end(ctx.Err()) })()
	if err := c.transfer(ctx, t, p.o.Self, p.o.Store, pr); err != nil {
		return c.fail(err)
	}
	c.rest(true) // the connection stays for the next transfer, until one side closes it
	return nil
}

// open returns a connection on which both sides have proven themselves for t, within openMax: the one that is there when it
// still answers, else a new one.
func (p *Pipe) open(ctx context.Context, t contract.DataTransfer) (*conn, error) {
	until := p.o.Clock.Now().Add(openMax)
	if c := p.kept(); c != nil {
		if err := p.prove(ctx, c, t, openMax/3); !isLost(err) {
			return c, err
		}
	}
	if p.o.Host.Refused(p.o.Clock.Now()) {
		return nil, errRefused
	}
	name, args := "ssh", []string{"-F", filepath.Join(p.o.Host.Dir, configFile), "data"}
	if p.o.Background && runtime.GOOS == "darwin" && p.givesTurns(ctx) {
		// Only a socket that is opened in this state gives way to others (setpriority(2)), so ssh starts in it.
		name, args = taskpolicy, append([]string{"-b", name}, args...)
	}
	rwc, err := p.o.Start(name, args...)
	if err != nil {
		p.o.Logger.Warn("data pipe: ssh did not start", "err", err)
		return nil, contract.NewError(contract.CodeUnavailable, "data pipe: ssh did not start")
	}
	c := newConn(rwc, p.o.Clock)
	p.mu.Lock()
	p.conn = c
	p.mu.Unlock()
	go func() {
		<-c.gone
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.conn == c {
			p.conn = nil // with its buffers
		}
	}()
	err = p.prove(ctx, c, t, until.Sub(p.o.Clock.Now()))
	if ssh, ok := rwc.(*process); ok && isLost(err) {
		c.end(err)
		if <-ssh.over; ssh.said.refused.Load() {
			p.o.Host.refuse(p.o.Clock.Now())
			return nil, errRefused
		}
	}
	return c, err
}

const taskpolicy = "/usr/sbin/taskpolicy"

// givesTurns reports whether this Mac starts a program in the background state now. One with much to do leaves it waiting, for
// minutes at worst, and an ssh that starts too late brings nothing.
func (p *Pipe) givesTurns(ctx context.Context) bool {
	rwc, err := p.o.Start(taskpolicy, "-b", "/usr/bin/true")
	if err != nil {
		return true // ssh meets the same, and says so
	}
	ended := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, rwc)
		close(ended)
		rwc.Close()
	}()
	late := p.o.Clock.NewTimer(contract.DataBackgroundStartMs * time.Millisecond)
	defer late.Stop()
	select {
	case <-ended:
		return true
	case <-late.C():
		p.o.Logger.Debug("data pipe: too much to do for a program in the background, so ssh runs in front")
	case <-ctx.Done():
	}
	return false
}

// errRefused does not open a connection again, as one that is lost would.
var errRefused = contract.NewError(contract.CodeUnavailable, "data pipe: the server refuses the key")

// kept is the connection of the transfer before, if it is still open.
func (p *Pipe) kept() *conn {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.conn != nil {
		select {
		case <-p.conn.gone:
			return nil
		default:
		}
	}
	return p.conn
}

// prove opens t on c. The machine proves itself first, and until then it has read nothing but the transfer's id.
func (p *Pipe) prove(ctx context.Context, c *conn, t contract.DataTransfer, within time.Duration) error {
	defer context.AfterFunc(ctx, func() { c.end(ctx.Err()) })()
	c.rest(false)
	v, mine := int64(1), newChallenge()
	err := c.send(contract.DataPipeMessage{Type: contract.DataPipeHello, V: &v, TransferID: t.TransferID, Challenge: mine})
	if err != nil {
		return err
	}
	m, err := c.message(within)
	if err != nil {
		return c.end(err)
	}
	machine, err := contract.DataPipeMAC(t.Secret, contract.DeviceMachine, t.TransferID, mine, m.Challenge)
	if err == nil {
		err = checkProof(m, machine)
	}
	if err != nil {
		return c.end(err)
	}
	c.prove()
	laptop, err := contract.DataPipeMAC(t.Secret, contract.DeviceLaptop, t.TransferID, mine, m.Challenge)
	if err != nil {
		return c.end(err)
	}
	return c.send(contract.DataPipeMessage{Type: contract.DataPipeProof, Mac: laptop})
}

// Close ends the ssh that runs. A Run that is not done opens it again, so a laptop that wakes gets rid of a dead line with it
// at once.
func (p *Pipe) Close() error {
	if c := p.kept(); c != nil {
		c.end(cut("closed"))
	}
	return nil
}

// process is a program with its input and output as one stream.
type process struct {
	io.WriteCloser // its input
	io.Reader      // its output
	cmd            *exec.Cmd
	said           *said
	over           chan struct{} // closed after Close
}

// child starts programs that can ask nobody anything: each has a session of its own, so no terminal, and knows nothing of the
// owner's agent and password programs. What they say goes to the log at debug, since it names the host.
func child(log *slog.Logger) func(name string, args ...string) (io.ReadWriteCloser, error) {
	return func(name string, args ...string) (io.ReadWriteCloser, error) {
		cmd := exec.Command(name, args...)
		cmd.Dir = "/"
		apart(cmd)
		cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
			k, _, _ := strings.Cut(kv, "=")
			return strings.HasPrefix(k, "SSH_") || strings.HasSuffix(k, "DISPLAY")
		})
		words := &said{log: log}
		cmd.Stderr = words
		cmd.WaitDelay = time.Second
		in, err := cmd.StdinPipe()
		if err != nil {
			return nil, err
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			return nil, err
		}
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		return &process{in, out, cmd, words, make(chan struct{})}, nil
	}
}

// Close kills the program with everything it started, and waits for it.
func (p *process) Close() error {
	endAll(p.cmd)
	_ = p.cmd.Wait()
	close(p.over)
	return nil
}

// said logs what a program writes to its error output.
type said struct {
	log     *slog.Logger
	refused atomic.Bool // ssh said that the machine does not take the key
}

func (s *said) Write(p []byte) (int, error) {
	if strings.Contains(string(p), "Permission denied (") { // "user@host: Permission denied (publickey)."
		s.refused.Store(true)
	}
	s.log.Debug("data pipe: ssh", "said", strings.TrimSpace(string(p)))
	return len(p), nil
}
