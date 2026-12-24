package serverpower

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// record is one order in power-orders.json: when it came and, once it has ended, its answer.
type record struct {
	At    int64                      `json:"at"`
	Power *contract.PowerOrderResult `json:"power,omitzero"`
	Key   *contract.KeyOrderResult   `json:"key,omitzero"`
}

// errTorn is the end of an order that this program had begun when it ended. Of a key the router knows itself whether it has it.
var errTorn = contract.PowerError{Class: contract.PowerTimeout, Message: "Lunafold ended on this computer meanwhile"}

// once runs an order in the background, one time for each id, and sends its answer. The id is on the disk before do runs,
// and the answer before it is sent. The same id again gets the same answer. do gets an error when it must not begin.
func (s *Service) once(id string, do func(context.Context, error) record) {
	ctx, done := s.begin(context.Background())
	go func() {
		defer done()
		before, runs, err := s.claim(id)
		if runs {
			return // its answer comes
		}
		if before == nil || before.Power == nil && before.Key == nil {
			if before != nil {
				err = errTorn
			}
			r := do(ctx, err)
			s.finish(id, r)
			before = &r
		}
		var answer any = before.Power
		if before.Power != nil {
			answer = *before.Power
		} else {
			answer = *before.Key
		}
		if err := s.o.Send(answer); err != nil {
			s.o.Log.Warn("the answer to an order was not sent", "orderId", id, "err", err)
		}
	}()
}

// claim takes an order id. before is what is known of it from an earlier time, and runs says that it runs right now.
func (s *Service) claim(id string) (before *record, runs bool, err error) {
	s.bookMu.Lock()
	defer s.bookMu.Unlock()
	if s.active[id] {
		return nil, true, nil
	}
	orders, err := s.orders()
	if err == nil {
		if r, ok := orders[id]; ok {
			before = &r
		} else {
			orders[id] = record{At: s.o.Now().UnixMilli()}
			err = s.write(orders)
		}
	}
	if err != nil {
		s.o.Log.Error("an order was not written down, so it does not run", "orderId", id, "err", err)
		return nil, false, contract.PowerError{Class: contract.PowerFailed, Message: "this computer could not write the order down"}
	}
	s.active[id] = true
	return before, false, nil
}

// finish keeps an order's answer. One that cannot be written is errTorn after the next start of this program.
func (s *Service) finish(id string, r record) {
	s.bookMu.Lock()
	defer s.bookMu.Unlock()
	delete(s.active, id)
	orders, err := s.orders()
	if err == nil {
		r.At = s.o.Now().UnixMilli()
		orders[id] = r
		err = s.write(orders)
	}
	if err != nil {
		s.o.Log.Error("the answer to an order was not written down", "orderId", id, "err", err)
	}
}

func (s *Service) orderFile() string { return filepath.Join(s.o.Dir, "power-orders.json") }

// orders reads the file, without what is too old. A broken one is as good as none: an order is good for a minute only.
func (s *Service) orders() (map[string]record, error) {
	orders := map[string]record{}
	raw, err := os.ReadFile(s.orderFile())
	if errors.Is(err, os.ErrNotExist) {
		return orders, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &orders); err != nil {
		s.o.Log.Warn("the file of orders is broken", "err", err)
		return map[string]record{}, nil
	}
	now := s.o.Now()
	maps.DeleteFunc(orders, func(_ string, r record) bool {
		return now.Sub(time.UnixMilli(r.At)).Abs() > contract.PowerOrderKeptMs*time.Millisecond
	})
	return orders, nil
}

func (s *Service) write(orders map[string]record) error {
	raw, err := json.Marshal(orders)
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(s.orderFile(), raw, 0o600)
}
