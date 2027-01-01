package runner

import (
	"context"
	"net/url"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/logsafe"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// makeTrust opens the list of machines (trust.md §3) that came to this server over its owner's SSH. Without one it signs
// nothing and believes nothing.
func (r *runner) makeTrust(api routerapi.Client) {
	api.Token = r.tok.get
	r.book.Hub = &api
	host := ""
	if u, err := url.Parse(r.env.RouterURL); err == nil {
		host = u.Host
	}
	r.trust = &signing.Keeper{Disk: r.book, Tokens: &api, Host: host, Save: r.tok.keep, Clock: r.clock, Log: r.log.With("component", "trust"),
		Changed: func(_, _ contract.MachineList) {
			r.values.Changed()
			if n := r.node(); n != nil { // the others see by the report that this server has the list (jobs.md §15.6)
				n.Engine.RefreshStatus()
				n.ListsChanged()
			}
		}}
	r.trust.Start()
	r.me = r.book.Me()
}

func (r *runner) askTrust() { r.trust.Ask(context.Background()) }

// trustLines is what `lunafold machines` and `lunafold status` say about the list here and about what was signed by none of its
// machines.
func (r *runner) trustLines() []string {
	lines := r.unsigned.Lines(r.clock.Now())
	if words := r.book.Words(); words != "" {
		lines = append(lines, words)
	}
	if words := r.values.Unused(); words != "" {
		lines = append(lines, words)
	}
	return lines
}

// refused is onUnauthorized on a server that has a list. Only a signed list without this server ends it here: then its
// values go out of the files first, and the token after them. Whatever else the hub says takes nothing away (trust.md §3.5).
func (r *runner) refused(ctx context.Context) bool {
	if r.trust.Unauthorized(ctx) {
		return r.me == "" || r.book.Me() == r.me // it was added as a new machine meanwhile: the program starts again as that one
	}
	if !r.book.Removed() {
		return false
	}
	if err := r.values.Removed(); err != nil {
		r.log.Error("this machine was removed, and its environment files still hold values", "error", logsafe.Err(err))
		return false
	}
	r.tok.end(ctx)
	return false
}

// keep is the token that the day key got.
func (t *tokens) keep(ctx context.Context, token string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.store.Set(ctx, contract.KeychainDeviceToken, token); err != nil {
		return err
	}
	t.cur = token
	return nil
}

// end forgets the token of a server that a signed list took off.
func (t *tokens) end(ctx context.Context) {
	t.mu.Lock()
	defer t.mu.Unlock()
	_ = t.store.Delete(ctx, contract.KeychainDeviceToken)
	t.cur, t.gone = "", true
	if err := SaveWho(t.store.Dir, WhoRefused, "", t.env.EnrollCode); err != nil {
		t.log.Warn("who not saved", "error", logsafe.Err(err))
	}
}
