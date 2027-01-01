package cli

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
)

// `lunafold open` and "Open Lunafold" at the icon open the page of the hub in this computer's browser (auth.md §13.1).

const openUsage = "open [--new]"

// hubPage is the page of this computer's hub. Its address comes from config.json alone: one that the hub names in an answer is
// neither opened nor shown, since a hub in the wrong hands could name any.
type hubPage struct {
	api     *routerapi.Client
	address string // with a slash at its end
	browse  func(ctx context.Context, address string, secret bool) (gone func(), err error)
	newest  *contract.PasskeyNote // the newest passkey for the page, as look found it; nil: nobody has one
}

func (e *Env) hubPage(ctx context.Context) (*hubPage, error) {
	api, cfg, err := e.api(ctx)
	if err != nil {
		return nil, err
	}
	p := &hubPage{api: api, address: strings.TrimRight(cfg.RouterURL, "/") + "/", browse: e.browse}
	if p.browse == nil {
		p.browse = yes.Browse
	}
	return p, nil
}

func (p *hubPage) look(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	st, err := p.api.Status(ctx)
	if err != nil {
		return hubSaid(err)
	}
	p.newest = nil
	if st.Passkeys != nil {
		p.newest = st.Passkeys.Newest
	}
	return nil
}

// open opens the page. withCode: with a code of the hub, so that a browser without a passkey can make one. The code opens the hub
// for whoever has it, so it goes to the browser and nowhere else. gone is that of yes.Browse.
func (p *hubPage) open(ctx context.Context, withCode bool) (gone func(), err error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	address := p.address
	if withCode {
		code, err := p.api.SetupCode(ctx)
		if err != nil {
			return nil, hubSaid(err)
		}
		address += "setup#code=" + code
		if p.newest != nil {
			address += "&has=passkey" // the page offers the sign-in first
		}
	}
	if gone, err = p.browse(ctx, address, withCode); err != nil {
		return nil, fmt.Errorf("no browser opened. Open the page yourself: %s", p.address)
	}
	return gone, nil
}

// hubSaid is a no of the hub in words of our own, since its words could name another address, and one sentence for everything that is
// no answer of a hub.
func hubSaid(err error) error {
	var said *contract.Error
	switch {
	case errors.Is(err, context.Canceled):
		return err
	case errors.As(err, &said):
		body := said.Body()
		if (statustext.Words{Now: time.Now()}).RestsLine(&body) != "" {
			return err // message has the words for it
		}
		return fmt.Errorf("%s (%s)", statustext.Reason(said.Code), statustext.Safe(string(said.Code)))
	}
	return errors.New("your hub did not answer. Check this computer's connection and try again")
}

func runOpen(ctx context.Context, e *Env, args []string) error {
	opts, pos, err := flags(args)
	if err == nil {
		err = onlyFlags(opts, "new")
	}
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return usageError{"expected nothing or --new"}
	}
	p, err := e.hubPage(ctx)
	if err != nil {
		return err
	}
	if !yes.HasScreen(e.getenv) {
		e.printf("Your page: %s\nOpen it on a computer with a browser, where Lunafold runs.\n", p.address)
		return nil
	}
	if err := p.look(ctx); err != nil {
		return err
	}
	if _, fresh := opts["new"]; !fresh && p.newest != nil {
		if _, err := p.open(ctx, false); err != nil {
			return err
		}
		e.printf("Your page opens in your browser: %s\n%s\nDoes this browser have no passkey yet? lunafold open --new\n", p.address, p.newestLine(e.words()))
		return nil
	}
	_, a, err := e.openYes(ctx, false)
	if err != nil {
		return err
	}
	if err := askHere(ctx, a, contract.HereOpenPage); errors.Is(err, yes.ErrNoTerminal) { // an agent's shell can type this command too, with a browser of its own
		where := "Run it in a terminal of your own: lunafold " + strings.Join(append([]string{"open"}, args...), " ")
		if p.newest == nil && e.hasIcon() { // with a passkey at the hub the icon opens the plain page
			where = "Click Open Lunafold at Lunafold's icon, or run it in a terminal of your own: lunafold open"
		}
		fmt.Fprintf(e.Stderr, "lunafold: this needs your yes. %s\n", where)
		return exitStatus(exitUsage)
	} else if err != nil {
		return err
	}
	var under []string
	if p.newest != nil {
		under = []string{p.newestLine(e.words())}
	}
	return p.openNew(ctx, func(text string) { a.Tell(text, under...) }, contract.CliPollIntervalMs*time.Millisecond)
}

// newestLine names the newest passkey for the page: a person who did not make it learns of it here, and not only on the page.
func (p *hubPage) newestLine(w statustext.Words) string {
	return fmt.Sprintf("Newest passkey: %s, made %s. Not yours? Delete it on the page: Settings, Passkeys.", statustext.Safe(p.newest.Name), w.At(p.newest.CreatedAt))
}

// askHere asks for a yes that nothing but this command reads: the text stays here.
func askHere(ctx context.Context, a *yes.Asker, kind contract.HereKind) error {
	random := make([]byte, 16)
	_, _ = rand.Read(random)
	text, err := contract.Marshal(contract.HereText{HereAsk: contract.HereAsk{Kind: kind}, Nonce: base64.RawURLEncoding.EncodeToString(random)})
	if err != nil {
		return err
	}
	_, err = a.Yes(ctx, contract.PurposeHere, string(text))
	return err
}

// openNew opens the page with a code. Where the browser reads a file for that, the file goes with this command: so it waits until
// the hub has a new passkey, yes.OpenFileFor at most, looking every poll.
func (p *hubPage) openNew(ctx context.Context, tell func(string), poll time.Duration) error {
	gone, err := p.open(ctx, true)
	if err != nil {
		return err
	}
	next := "Make your passkey there."
	if p.newest != nil {
		next = "Sign in there, or make a passkey for this browser."
	}
	if gone == nil {
		tell("Your page opens in your browser. " + next)
		return nil
	}
	defer gone()
	tell("Your page opens in your browser. " + next + " This window waits a minute for it.")
	ctx, cancel := context.WithTimeout(ctx, yes.OpenFileFor)
	defer cancel()
	for was := p.newest; ; {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(poll):
		}
		if p.look(ctx) == nil && p.newest != nil && (was == nil || *p.newest != *was) {
			return nil
		}
	}
}

// openAtIcon is a click on "Open Lunafold". It needs no yes: the click is the person's, the browser asks for the finger when it makes
// a passkey, and the icon runs in the environment that the daemon gives it. Only the first passkey needs a code: a browser keeps the
// address in its history, so a click for a page that has one opens the plain address. So it does when the hub gives no code or does
// not answer: a click always shows something, and whoever has a passkey gets in.
func (e *Env) openAtIcon(ctx context.Context) error {
	p, err := e.hubPage(ctx)
	if err == nil {
		if err = p.look(ctx); err == nil {
			_, err = p.open(ctx, p.newest == nil)
		}
		if err != nil {
			_, err = p.open(ctx, false)
		}
	}
	if err != nil {
		return errors.New(message(err))
	}
	return nil
}
