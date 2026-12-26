package daemon

import (
	"context"
	"log/slog"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/logsafe"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/values"
)

// makeValues makes this computer's side of environment values (values.md §4.5), which looks when a welcome came and when
// the router says that something changed. joinValues gives it the node that is built with it.
func (d *Daemon) makeValues(clock contract.Clock) {
	c := &values.Computer{Dir: d.opts.Paths.Root, DeploymentID: d.cfg.DeploymentID, DeviceID: d.cfg.DeviceID, Now: clock.Now}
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

// keepOut takes the values of the project at folder into the list that stays out of chats (contract.AgentDeps.KeepOut).
func (d *Daemon) keepOut(ctx context.Context, folder string) {
	for _, s := range d.spaces() {
		if _, rel, ok := agentstate.SpaceOf(map[string]string{s.SpaceID: s.Path}, folder); ok {
			if err := d.values.Computer.Learn(ctx, s, rel); err != nil && ctx.Err() == nil {
				d.log.Info("the environment files of a folder were not read", "err", logsafe.Err(err))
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
	d.values.Projects = api.Projects
	d.sealKey()
	c.Known(d.spaces())
}
