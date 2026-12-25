package portproc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// frame is one line on a pipe between the two: a call, or the answer to one.
type frame struct {
	ID     int64               `json:"id,omitempty"`     // of a call and of its answer; none: nobody waits for an answer
	Method string              `json:"method,omitempty"` // none: an answer
	Value  json.RawMessage     `json:"value,omitempty"`
	Error  *contract.ErrorBody `json:"error,omitempty"`
}

// peer is one end. Both ends call each other.
type peer struct {
	in   *json.Decoder
	out  io.Writer
	do   func(ctx context.Context, method string, value json.RawMessage) (any, error) // what the other end calls
	gone chan struct{}                                                                // closed when the other end is gone

	mu    sync.Mutex
	last  int64
	calls map[int64]chan frame

	write sync.Mutex
}

func newPeer(in *json.Decoder, out io.Writer) *peer {
	return &peer{in: in, out: out, gone: make(chan struct{}), calls: map[int64]chan frame{}}
}

// run serves the other end until in ends. A call that wants no answer is served before the next one is read.
func (p *peer) run(ctx context.Context) error {
	defer close(p.gone)
	var tasks sync.WaitGroup
	defer tasks.Wait()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	for {
		var f frame
		if err := p.in.Decode(&f); err != nil {
			return err
		}
		switch {
		case f.Method == "":
			p.mu.Lock()
			answer := p.calls[f.ID]
			delete(p.calls, f.ID)
			p.mu.Unlock()
			if answer != nil {
				answer <- f
			}
		case f.ID == 0:
			_, _ = p.do(ctx, f.Method, f.Value)
		default:
			tasks.Go(func() {
				value, err := p.do(ctx, f.Method, f.Value)
				answer := frame{ID: f.ID}
				if err != nil {
					var e *contract.Error
					if !errors.As(err, &e) {
						e = contract.NewError(contract.CodeInternal, err.Error())
					}
					body := e.Body()
					answer.Error = &body
				}
				_ = p.send(answer, value)
			})
		}
	}
}

// send writes one line. An end that reads nothing for portProcessStopMs is stuck, and must not hold up this one.
func (p *peer) send(f frame, value any) (err error) {
	if f.Value, err = json.Marshal(value); err != nil {
		return err
	}
	line, err := json.Marshal(f)
	if err != nil {
		return err
	}
	p.write.Lock()
	defer p.write.Unlock()
	if d, ok := p.out.(interface{ SetWriteDeadline(time.Time) error }); ok {
		_ = d.SetWriteDeadline(time.Now().Add(contract.PortProcessStopMs * time.Millisecond))
	}
	_, err = p.out.Write(append(line, '\n'))
	return err
}

// call asks the other end and waits for its answer, which goes into result.
func (p *peer) call(ctx context.Context, method string, value, result any) error {
	answer := make(chan frame, 1)
	p.mu.Lock()
	p.last++
	id := p.last
	p.calls[id] = answer
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.calls, id)
		p.mu.Unlock()
	}()
	if err := p.send(frame{ID: id, Method: method}, value); err != nil {
		return err
	}
	select {
	case f := <-answer:
		if f.Error != nil {
			return contract.ErrorFromBody(*f.Error, 0)
		}
		if result == nil {
			return nil
		}
		return json.Unmarshal(f.Value, result)
	case <-p.gone:
		return errGone
	case <-ctx.Done():
		return ctx.Err()
	}
}

var errGone = contract.NewError(contract.CodeUnavailable, "the process that holds the ports ended")
