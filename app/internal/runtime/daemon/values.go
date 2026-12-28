package daemon

import (
	"context"
	"errors"
	"log/slog"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/logsafe"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/values"
)

// makeValues makes this computer's side of environment values (values.md §4.5), which looks when a welcome came and when
// the router says that something changed. joinValues gives it the node that is built with it.
func (d *Daemon) makeValues(clock contract.Clock) {
	c := &values.Computer{Dir: d.opts.Paths.Root, DeploymentID: d.cfg.DeploymentID, DeviceID: d.cfg.DeviceID, Now: clock.Now,
		Typed: d.opts.BackgroundOnly}
	d.values = values.NewWatch(c, d.spaces, clock, slog.New(logsafe.Handler(d.log.Handler())).With("component", "values"))
	d.values.System, d.values.Reconnect = d.opts.Apart, func() { d.Node.WS.Reconnect() }
}

// sealKey is the public half of this computer's key for its hello (values.md §10.1), made at the first start without one.
func (d *Daemon) sealKey() string {
	key, err := d.values.Computer.PublicKey()
	if err != nil {
		d.log.Error("this computer has no key for environment values now", "err", logsafe.Err(err))
	}
	return key
}

// keepOut takes the values of the project at folder, or with "" of every one that was not read yet and the sign-in of Codex,
// into the list that stays out of chats (contract.AgentDeps.KeepOut).
func (d *Daemon) keepOut(ctx context.Context, folder string) {
	tell := func(err error) {
		read := d.opts.BackgroundOnly && errors.Is(err, envfile.ErrLeftOut) // LearnHere reads one that is left out
		if err != nil && ctx.Err() == nil && !read {
			d.log.Info("the environment files of a folder were not read", "err", logsafe.Err(err))
		}
	}
	if folder == "" {
		d.keepSignIn()
		tell(d.values.Computer.LearnAround(ctx, d.spaces()))
		return
	}
	for _, s := range d.spaces() {
		if _, rel, ok := agentstate.LinkedOf(map[string]string{s.SpaceID: s.Path}, folder); ok {
			tell(d.values.Computer.Learn(ctx, s, rel))
			if d.opts.BackgroundOnly {
				tell(d.values.Computer.LearnHere(ctx, s, rel))
			}
			return
		}
	}
}

// BringValues is POST /v1/values/bring.
func (b *backend) BringValues(ctx context.Context) (control.Brought, error) {
	came, err := b.d.values.Bring(ctx)
	return control.Brought{Files: values.Written(came)}, err
}

// keepSignIn takes the key and the tokens of Codex's sign-in into the list that stays out of chats (agents.md §8.8). Its file
// is read again only once Codex wrote it anew.
func (d *Daemon) keepSignIn() {
	if d.found != nil {
		d.values.Computer.Secrets(d.found.ad.OwnSecrets())
	}
}

// joinValues also takes the values that this computer knew at its last stop, and its private key, into the list that stays out
// of chats: the first conversation can go up before the router answered.
func (d *Daemon) joinValues() {
	c, api := d.values.Computer, d.Node.API
	c.API, c.Check, c.Signed = api, d.Node.CheckValuesYes, d.Node.CheckSigned
	c.Secrets = func(list []string) {
		if err := d.Node.Tokenizer.SetSecrets(list); err != nil {
			d.log.Error("the values of environment files are not kept out of chats", "err", logsafe.Err(err))
		}
	}
	d.values.Projects = d.Node.Keeps().Projects
	d.values.Welcomed = func() bool { _, ok := d.Node.WS.Welcome(); return ok }
	d.sealKey()
	c.Known(d.spaces())
}
