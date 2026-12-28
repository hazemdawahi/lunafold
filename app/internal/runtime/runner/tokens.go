package runner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/logsafe"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/secrets"
)

// tokens resolves the machine's device token (machine.md §1.4–§1.5, D-81): the token kept in
// /data/state/device-token (enrolled or rotated) first, then LUNAFOLD_MACHINE_TOKEN, else the
// enrollment code is exchanged once and the token kept in /data/state/device-token (0600).
type tokens struct {
	store  secrets.FileStore
	env    Env
	enroll func(ctx context.Context, code string) (string, error)
	log    *slog.Logger

	mu       sync.Mutex
	cur      string
	rejected map[string]bool
	enrolled bool
	rotated  bool
	gone     bool // the router refused this server for good: no token is left, and no code (ErrGone)
}

func newTokens(store secrets.FileStore, env Env, enroll func(context.Context, string) (string, error), log *slog.Logger) *tokens {
	return &tokens{store: store, env: env, enroll: enroll, log: log, rejected: map[string]bool{}}
}

// resolve picks the first available token, enrolling when only a code is set.
func (t *tokens) resolve(ctx context.Context) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	v, err := t.store.Get(ctx, contract.KeychainDeviceToken)
	switch {
	case err == nil:
		t.cur = v
		return nil
	case !errors.Is(err, contract.ErrSecretNotFound):
		return fmt.Errorf("runner: reading the device token: %w", err)
	}
	if t.env.MachineToken != "" {
		t.cur = t.env.MachineToken
		return nil
	}
	if t.env.EnrollCode != "" {
		return t.enrollLocked(ctx, t.env.EnrollCode)
	}
	return fmt.Errorf("runner: no device token: set %s or %s", EnvMachineToken, EnvEnrollCode)
}

// enrollAs exchanges the code of device.copied for the token of a new device, which replaces the kept one,
// another server's (D-403).
func (t *tokens) enrollAs(ctx context.Context, code string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.enrollLocked(ctx, code)
}

// enrollLocked is called with mu held and returns with it held.
func (t *tokens) enrollLocked(ctx context.Context, code string) error {
	t.enrolled = true
	t.mu.Unlock() // it can wait an hour for the owner's yes, and get must not wait with it
	tok, err := t.enroll(ctx, code)
	t.mu.Lock()
	if err != nil {
		return fmt.Errorf("runner: enrollment failed: %w", err)
	}
	if err := t.store.Set(ctx, contract.KeychainDeviceToken, tok); err != nil {
		return fmt.Errorf("runner: keeping the device token: %w", err)
	}
	t.cur = tok
	t.log.Info("enrolled; device token kept in the state directory")
	return nil
}

func (t *tokens) get(context.Context) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cur == "" {
		return "", contract.NewError(contract.CodeUnauthorized, "no device token")
	}
	return t.cur, nil
}

func (t *tokens) isGone() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.gone
}

// onUnauthorized moves to the next token source after the router's 401 or close 4401; true retries now.
func (t *tokens) onUnauthorized(ctx context.Context) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.rejected[t.cur] = true
	if file, err := t.store.Get(ctx, contract.KeychainDeviceToken); err == nil && file == t.cur {
		// A revoked token on the volume would be tried first at every start.
		_ = t.store.Delete(ctx, contract.KeychainDeviceToken)
	}
	if v := t.env.MachineToken; v != "" && !t.rejected[v] {
		t.log.Warn("device token rejected; trying the machine token from the environment")
		t.cur = v
		return true
	}
	if t.env.EnrollCode != "" && !t.enrolled {
		t.log.Warn("device token rejected; trying the enrollment code")
		err := t.enrollLocked(ctx, t.env.EnrollCode)
		t.gone = errors.Is(err, ErrRefused) || errors.Is(err, ErrExpired)
		return err == nil
	}
	t.gone = true
	if err := SaveWho(t.store.Dir, WhoRefused, "", t.env.EnrollCode); err != nil {
		t.log.Warn("who not saved", "error", logsafe.Err(err))
	}
	return false
}

// rotateOnce replaces a token that came from the environment or an enrollment with a rotated one
// kept only in /data/state (auth.md §11, SEC-8). The old token stays valid until the new one is
// first used, so the caller reconnects right after. rotate runs unlocked: its request asks get for
// the current token.
func (t *tokens) rotateOnce(ctx context.Context, deviceID string, rotate func(ctx context.Context, deviceID string) (string, error)) (bool, error) {
	t.mu.Lock()
	skip := t.rotated || deviceID == ""
	if !skip {
		t.rotated = true
		if file, err := t.store.Get(ctx, contract.KeychainDeviceToken); err == nil && file == t.cur && !t.enrolled {
			skip = true // already a token of our own from an earlier start
		}
	}
	t.mu.Unlock()
	if skip {
		return false, nil
	}
	next, err := rotate(ctx, deviceID)
	if err != nil {
		return false, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.store.Set(ctx, contract.KeychainDeviceToken, next); err != nil {
		return false, err
	}
	t.cur = next
	t.log.Info("device token rotated; the new token is kept only in the state directory")
	return true, nil
}
