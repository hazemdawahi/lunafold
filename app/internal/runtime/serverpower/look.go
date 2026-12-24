package serverpower

import (
	"context"
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/machinepower"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/wakelan"
)

// List is the last machine.plans; nil before the first one.
func (s *Service) List() []contract.PowerServer { return slices.Clone(s.list()) }

// Check says whether this computer could start and stop the server now, for `lunafold doctor`: nil, or a
// contract.PowerError. It only reads.
func (s *Service) Check(ctx context.Context, p contract.PowerServer) error {
	ctx, done := s.begin(ctx)
	defer done()
	if !s.knows(p.Plan) {
		if p.Plan.Provider != contract.HostHome {
			if _, _, err := s.runner.Find(ctx, p.Plan); err != nil {
				return err
			}
		} else if s.atHome(*p.Plan.Card) != wakelan.Yes {
			return contract.PowerError{Class: contract.PowerUnreachable}
		}
		return contract.PowerError{Class: contract.PowerNotAdopted}
	}
	release, err := s.hold(ctx, p.Plan.MachineID)
	if err != nil {
		return err
	}
	defer release()
	res := s.runner.Do(ctx, machinepower.Order{MachineID: p.Plan.MachineID, Action: contract.PowerRead, PlanHash: p.Plan.Hash()})
	switch {
	case res.Class != contract.PowerOK:
		return contract.PowerError{Class: res.Class, Message: res.Message}
	case res.State == contract.ServerGone:
		return contract.PowerError{Class: contract.PowerNotFound}
	}
	return nil
}
