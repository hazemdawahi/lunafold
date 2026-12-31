package cli

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
)

// powerCommand runs `lunafold stop` or `lunafold start` with the real hub and this computer's daemon.
func powerCommand(run func(context.Context, powerHub, powerIO, []string) int) func(context.Context, *Env, []string) error {
	return func(ctx context.Context, e *Env, args []string) error {
		api, _, err := e.api(ctx)
		if err != nil {
			return err
		}
		tio := powerIO{Out: e.Stdout, Err: e.Stderr, Live: e.Live, Every: contract.CliPollIntervalMs * time.Millisecond}
		if e.Interactive {
			tio.Ask = e.ask
		}
		if code := run(ctx, realPowerHub{api, e.client()}, tio, args); code != exitOK {
			return exitStatus(code)
		}
		return nil
	}
}

// realPowerHub asks the hub with this computer's token, and the daemon through its control socket.
type realPowerHub struct {
	api    *routerapi.Client
	daemon *control.Client
}

func (h realPowerHub) Machines(ctx context.Context) ([]powerMachine, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	status, err := h.api.Status(ctx)
	if err != nil {
		return nil, err
	}
	var out []powerMachine
	for _, d := range status.Devices {
		if m := status.Server(d.DeviceID); m != nil && d.RevokedAt == nil {
			out = append(out, powerMachine{ID: d.DeviceID, Name: d.Name, Power: m.Power, Away: d.Presence != contract.PresenceOnline, New: d.LastSeenAt == nil,
				NoRoom: noRoom(&status, m), GPU: contract.TakeGPU(d.GPU)})
		}
	}
	return out, nil
}

func (h realPowerHub) Running(ctx context.Context) []contract.JobView {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	jobs, _ := h.api.Jobs(ctx)
	list := slices.DeleteFunc(jobs.Jobs, func(j contract.JobView) bool { return j.EndedAt != nil || !contract.IsJobID(j.JobID) })
	slices.SortFunc(list, func(a, b contract.JobView) int { return cmp.Compare(b.StartedAt, a.StartedAt) })
	return list
}

// noRoom reports whether the router has no room now for what the server m kept when it went off (files-api.md §3.3).
func noRoom(s *contract.DeploymentStatus, m *contract.MachineStatus) bool {
	if m.Power == nil || m.Power.Left == nil || s.Storage == nil {
		return false
	}
	free := s.Settings.StorageBudgetBytes - s.Storage.UsedBytes
	if s.Storage.Kind == contract.StorageOwn {
		free = min(s.Settings.StorageBudgetBytes, contract.DoRoomBytes) - contract.DoRoomReserveBytes - s.Storage.UsedBytes
	}
	left := m.Power.Left
	return s.Storage.Full || left.Bytes+left.Files*contract.BlobOverheadBytes > free
}

func (h realPowerHub) Stop(ctx context.Context, id string, r contract.PowerStopRequest) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	return h.api.StopServer(ctx, id, r)
}

func (h realPowerHub) Start(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	return h.api.StartServer(ctx, id)
}

// The provider's tool can take its time to find a server and to tag it.
const askTimeout = contract.PowerCommandTimeoutMs * time.Millisecond

func (h realPowerHub) Ask(ctx context.Context, id string) (*powerAt, error) {
	ctx, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()
	at, err := h.daemon.Whose(ctx, id)
	if err != nil || at == (control.Whose{}) {
		return nil, asPowerError(err)
	}
	return new(powerAt(at)), nil
}

func (h realPowerHub) Confirm(ctx context.Context, id string, saw powerAt) error {
	ctx, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()
	return asPowerError(h.daemon.SayMine(ctx, id, control.Whose(saw)))
}

// asPowerError gives back the contract.PowerError that the daemon sent as `invalid_request` (config.md §3).
func asPowerError(err error) error {
	refused, ok := errors.AsType[*contract.Error](err)
	if !ok || refused.Code != contract.CodeInvalidRequest {
		return err
	}
	class, _ := refused.Details["class"].(string)
	message, _ := refused.Details["message"].(string)
	if class == "" {
		return err
	}
	return contract.PowerError{Class: contract.PowerClass(class), Message: message}
}
