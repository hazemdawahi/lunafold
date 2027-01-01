package runner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/logsafe"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/secrets"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/values"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// WhoWaits: this server follows no list of machines yet (trust.md §17).
const WhoWaits = "waits"

// waitsForList says whether nothing but a list over the owner's own SSH lets this server in: it has none, or a signed one
// took it off, and there is no credential of another way in. One that was told that it is a copy waits too, also when the first one is off:
// else it had that one's place as soon as that one starts again (trust.md §17).
func (r *runner) waitsForList(ctx context.Context, t *tokens) bool {
	if r.book.CopyOf().ID != "" {
		return true
	}
	if r.book.Me() != "" {
		return false
	}
	if r.book.Removed() {
		return true
	}
	_, err := t.store.Get(ctx, contract.KeychainDeviceToken)
	return err != nil && !r.book.Begun() && r.env.MachineToken == "" && r.env.EnrollCode == ""
}

// AskedKeys are the keys that `lunafold runner keys` says to the owner: those of its list, or new ones when it was removed. again is
// `runner keys --new`. A server on a copy of another one's disk makes its own now, and not on the hub's word alone. What only the first one
// may use goes before that, so no cut leaves a way in under its name.
func AskedKeys(ctx context.Context, stateDir string, again bool) (*signing.Keys, error) {
	if again {
		return signing.RenewKeys(stateDir)
	}
	if signing.Open(stateDir).CopyOf().ID != "" {
		store := secrets.FileStore{Dir: stateDir}
		if err := store.Delete(ctx, contract.KeychainDeviceToken); err != nil && !errors.Is(err, contract.ErrSecretNotFound) {
			return nil, err
		}
		if err := dropFiles(stateDir, "leases.json", "claim"); err != nil {
			return nil, err
		}
	}
	return signing.ServerKeys(stateDir)
}

// dropFiles deletes files of the state directory that are another server's.
func dropFiles(dir string, names ...string) error {
	for _, name := range names {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// waitForList makes this server's keys and waits until `lunafold runner trust` wrote the list that names them. Until then it
// takes nothing, sends nothing and asks the hub nothing. Docker sees a program that is well.
func (r *runner) waitForList(ctx context.Context, t *tokens) error {
	empty := r.emptyFiles(ctx, t)
	if of := r.book.CopyOf(); of.ID != "" {
		r.log.Warn("this server runs on a copy of another one; it keeps its files and waits until it is added as a server of its own", "copyOf", of.Name)
	} else if _, err := signing.ServerKeys(r.stateDir()); err != nil {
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
	for i := 1; r.book.Me() == "" || r.book.CopyOf().ID != ""; i++ {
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
