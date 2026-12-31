package daemon

import (
	"context"
	"net/http"
	"net/url"
	"runtime"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// makeTrust opens the list of machines (trust.md §3). Without one this computer signs nothing and believes nothing.
func (d *Daemon) makeTrust(client *http.Client, clock contract.Clock) {
	c := d.cfg
	api := &routerapi.Client{BaseURL: c.RouterURL, Token: d.currentToken, HTTP: client,
		UserAgent: contract.UserAgent(d.opts.Version, contract.HostOS(), contract.Arch(runtime.GOARCH), contract.DeviceLaptop)}
	d.book = signing.Open(d.opts.Paths.StateDir)
	d.book.Hub = api
	d.trust = &signing.Keeper{Disk: d.book, Tokens: api, Host: hostOf(c.RouterURL), Save: d.keepToken, Clock: clock, Log: d.log.With("component", "trust"),
		Changed: d.listChanged}
	d.trust.Start()
	d.makeJoins(api)
}

func (d *Daemon) askTrust() {
	d.trust.Ask(context.Background())
	d.askJoins()
}

func (d *Daemon) keepToken(ctx context.Context, token string) error {
	if err := d.opts.Secrets.Set(ctx, contract.KeychainDeviceToken, token); err != nil {
		return err
	}
	d.tmu.Lock()
	defer d.tmu.Unlock()
	d.token = token
	return nil
}

// listChanged keeps the words about a new list, for a person who looks later (trust.md §11.4).
func (d *Daemon) listChanged(before, after contract.MachineList) {
	d.values.Changed()
	if d.Node != nil { // the others see by the report that this computer has the list (jobs.md §15.6)
		d.Node.Engine.RefreshStatus()
		d.Node.ListsChanged()
	}
	newest, err := d.book.Newest()
	if err == nil {
		_, err = yes.KeepNews(signing.Dir(d.opts.Paths.StateDir), d.book.Me(), before, after, newest.By)
	}
	if err != nil {
		d.log.Warn("the news about your machines could not be kept", "error", err.Error())
	}
}

// trustLines is what `lunafold status` says about the list of machines and about what was signed by none of them.
func (d *Daemon) trustLines(now time.Time) []string {
	lines := d.unsigned.Lines(now)
	if words := listWords(d.book); words != "" {
		lines = append(lines, words)
	}
	return append(lines, d.values.Lines()...)
}

// listWords is what a person has to know about this computer's own place on the list; "": all is well.
func listWords(book *signing.Disk) string {
	words := book.Words()
	if words == "" && book.Me() == "" { // its list is gone, or its key; a list that was never made has no words of its own
		words = "This computer is on no list yet, so nothing syncs here. Your files stay here. Type: " + contract.SetupCommand("")
	}
	return words
}

// NoPlace is why this computer syncs nothing until the person does something, for `lunafold doctor`; "": it has its place. why is
// what ended the connection, nil while nothing did.
func NoPlace(book *signing.Disk, why *contract.ErrorBody) string {
	of := book.CopyOf()
	if why == nil && of.ID != "" {
		why = &contract.ErrorBody{Code: contract.ErrorCode(contract.WarnDuplicateInstance)}
	}
	if why != nil {
		return statustext.EndedBy(why, of.Name)
	}
	return listWords(book)
}

// hostOf is the host of the hub's address, with its port, as the hub knows itself.
func hostOf(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return u.Host
}
