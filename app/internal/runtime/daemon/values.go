package daemon

import (
	"log/slog"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/logsafe"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/values"
)

// makeValues makes this computer's side of environment values (values.md §4.5), which looks when a welcome came and when
// the router says that something changed. joinValues gives it the node that is built with it.
func (d *Daemon) makeValues(clock contract.Clock) {
	c := &values.Computer{Dir: d.opts.Paths.Root, DeploymentID: d.cfg.DeploymentID, DeviceID: d.cfg.DeviceID, Now: clock.Now}
	d.values = values.NewWatch(c, d.spaces, clock, slog.New(logsafe.Handler(d.log.Handler())).With("component", "values"))
}

// joinValues also takes the values that this computer knew at its last stop into the list that stays out of chats: the
// first conversation can go up before the router answered.
func (d *Daemon) joinValues() {
	c, api := d.values.Computer, d.Node.API
	c.API, c.Check = api, d.Node.CheckValuesYes
	c.Secrets = func(list []string) {
		if err := d.Node.Tokenizer.SetSecrets(list); err != nil {
			d.log.Error("the values of environment files are not kept out of chats", "err", logsafe.Err(err))
		}
	}
	d.values.Projects = api.Projects
	c.Known(d.spaces())
}
