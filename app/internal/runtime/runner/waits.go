package runner

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/logsafe"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/values"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// WhoWaits: this server follows no list of machines yet (trust.md §17).
const WhoWaits = "waits"

// waitsForList says whether nothing but a list over the owner's own SSH lets this server in: it has none, or a signed one
// took it off, and there is no credential of another way in.
func (r *runner) waitsForList(ctx context.Context, t *tokens) bool {
	if r.book.Me() != "" {
		return false
	}
	if r.book.Removed() {
		return true
	}
	_, err := t.store.Get(ctx, contract.KeychainDeviceToken)
	return err != nil && !r.book.Begun() && r.env.MachineToken == "" && r.env.EnrollCode == ""
}

// waitForList makes this server's keys and waits until `lunafold runner trust` wrote the list that names them. Until then it
// takes nothing, sends nothing and asks the hub nothing. Docker sees a program that is well.
func (r *runner) waitForList(ctx context.Context, t *tokens) error {
	empty := r.emptyFiles(ctx, t)
	if _, err := signing.ServerKeys(r.stateDir()); err != nil {
		return err
	}
	writeStarting(r.healthPath(), r.o.Version, r.clock.Now(), true)
	if err := SaveWho(r.stateDir(), WhoWaits, "", ""); err != nil {
		return err
	}
	r.log.Info("this server waits for its owner: add it on a computer with " + contract.SetupCommand("add"))
	const look = contract.RunnerToldMs * time.Millisecond
	tick := r.clock.NewTicker(look)
	defer tick.Stop()
	for i := 1; r.book.Me() == ""; i++ {
		if i%int(HealthInterval/look) == 0 {
			writeStarting(r.healthPath(), r.o.Version, r.clock.Now(), true)
			empty = empty || r.emptyFiles(ctx, t)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C():
		}
	}
	return SaveWho(r.stateDir(), WhoConnecting, r.book.Me(), "")
}

// emptyFiles takes out of the files what a run before this one could not, after a signed list took this server off: it was cut, or
// a file could not be written. Then the token of that time goes too. false: something is left, and it is tried again.
func (r *runner) emptyFiles(ctx context.Context, t *tokens) bool {
	if !r.book.Removed() {
		return true
	}
	m := values.NewMachine(values.MachineDeps{Dir: filepath.Join(r.stateDir(), "values"), Book: r.book, Owner: r.fileOwner(), Clock: r.clock,
		Spaces: func() []contract.LocalSpace { return nil }, Logger: slog.New(logsafe.Handler(r.log.Handler())).With("component", "values")})
	if err := m.Empty(); err != nil {
		r.log.Error("this machine was removed, and its environment files still hold values", "error", logsafe.Err(err))
		return false
	}
	_ = t.store.Delete(ctx, contract.KeychainDeviceToken)
	return true
}

// removedHere is the end of a run after a signed list took this server off: the program starts again and waits for its owner.
// The commands that run go on.
func removedHere(err error) error {
	return fmt.Errorf("%w: a computer of yours took this server off its list: %v", ErrStopped, err)
}
