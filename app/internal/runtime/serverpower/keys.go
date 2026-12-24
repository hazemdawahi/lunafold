package serverpower

import (
	"context"
	"errors"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/machinepower"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/startkey"
)

// Key makes a server's start key and hands it to the router, or deletes it at the provider (machine.key), and answers with
// Send. The secret is in no answer, no error and no log.
func (s *Service) Key(o contract.KeyOrder) {
	s.once(o.OrderID, func(ctx context.Context, err error) record {
		if err == nil {
			_, err = s.mayBegin(ctx, o.NotAfter)
		}
		if err == nil {
			err = s.key(ctx, o)
		}
		e := powerError(err)
		s.o.Log.Info("the start key of a server", "machineId", o.MachineID, "action", o.Action, "class", e.Class)
		return record{Key: &contract.KeyOrderResult{
			OrderID: o.OrderID, MachineID: o.MachineID, Action: o.Action, Class: e.Class, Message: e.Message,
		}}
	})
}

func (s *Service) key(ctx context.Context, o contract.KeyOrder) error {
	release, err := s.hold(ctx, "key of "+o.MachineID) // two runs at a time would take each other's keys for old ones
	if err != nil {
		return err
	}
	defer release()
	kept, ok := s.plans()[o.MachineID]
	if !ok || kept.Plan.Hash() != o.PlanHash {
		return contract.PowerError{Class: contract.PowerNotAdopted}
	}
	if row, _ := contract.PowerProviderOf(kept.Plan.Provider); !row.StartKey || o.Action != contract.KeyMake && o.Action != contract.KeyRemove {
		return contract.PowerError{Class: contract.PowerNoWay}
	}
	// A read finds the sign-in anew when the owner switched it, and says whether the server is still this machine's.
	free, err := s.hold(ctx, o.MachineID)
	if err != nil {
		return err
	}
	read := s.runner.Do(ctx, machinepower.Order{MachineID: o.MachineID, Action: contract.PowerRead, PlanHash: o.PlanHash})
	free()
	if again, ok := s.plans()[o.MachineID]; ok && again.Plan.Hash() == o.PlanHash {
		kept = again
	}
	lost := false
	run := s.runner.Tool(kept.Plan, kept.SignIn)
	tool := func(ctx context.Context, args ...string) ([]byte, error) {
		if lost {
			return nil, contract.PowerError{Class: contract.PowerTimeout}
		}
		free, err := s.hold(ctx, o.MachineID)
		if err != nil {
			return nil, err
		}
		defer free()
		return run(ctx, args...)
	}
	if o.Action == contract.KeyRemove { // also of a server that is gone
		return startkey.Remove(ctx, tool, kept.Plan)
	}
	switch {
	case read.Class != contract.PowerOK:
		return contract.PowerError{Class: read.Class, Message: read.Message}
	case read.State == contract.ServerGone:
		return contract.PowerError{Class: contract.PowerNotFound}
	}
	return startkey.Make(ctx, tool, kept.Plan, s.o.Now, func(ctx context.Context, key contract.StartKeyRequest) (err error) {
		key.OrderID = o.OrderID
		lost, err = s.give(ctx, o, key)
		return err
	})
}

// give puts a new key into the router. Without an answer it asks what the router has, for as long as the router can still
// be at work on it, and only then says that the router has not got it. lost means that nobody knows. Then the new key and
// the old one both stay at the provider: the router has one of them, nobody has the other, and the next run deletes it.
func (s *Service) give(ctx context.Context, o contract.KeyOrder, key contract.StartKeyRequest) (lost bool, err error) {
	if err = s.o.PutKey(ctx, o.MachineID, key); err == nil {
		return false, nil
	}
	refused, no := errors.AsType[*contract.Error](err)
	no = no && refused.Status >= 400 && refused.Status < 500
	for began := time.Now(); ; {
		status, err := s.o.KeyState(ctx, o.MachineID)
		over := time.Since(began) >= s.askFor
		switch {
		case err == nil && status.OrderID == o.OrderID:
			return false, nil
		case no:
			return false, s.refusal(refused)
		case ctx.Err() != nil, err != nil && over:
			return true, contract.PowerError{Class: contract.PowerTimeout, Message: "the hub did not say whether it has the key"}
		case over:
			return false, contract.PowerError{Class: contract.PowerUnreachable, Message: "the key did not reach the hub"}
		}
		select {
		case <-ctx.Done():
		case <-time.After(s.askEvery):
		}
	}
}

// refusal is the router's no to a key: the provider's class and words when it has some, else the router's code.
func (s *Service) refusal(e *contract.Error) error {
	class, _ := e.Details["class"].(string)
	message, _ := e.Details["message"].(string)
	if e.Code != contract.CodeStartKeyRefused || class == "" {
		return contract.PowerError{Class: contract.PowerFailed, Message: string(e.Code)}
	}
	words := []rune(s.o.Redact(message))
	return contract.PowerError{
		Class: contract.PowerClass(class), Message: string(words[:min(len(words), contract.PowerMessageMaxChars)]),
	}
}
