package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// `lunafold yes` asks for what waits for the owner on this computer (trust.md §12 and §13.4). Its other two forms make a new
// key for the yes and a new recovery code. What it says to the person goes to his terminal or the page, never to stdout.

const yesUsage = "yes [--waiting] | yes --new-key [--code] | yes --new-code [--code]"

// yesSources ask about what waits, one kind each; asked: something waited. A file that has such questions adds its own.
var yesSources []func(ctx context.Context, e *Env, d *signing.Disk, a *yes.Asker) (asked bool, err error)

// openYes opens this computer's list and an Asker over it. Every command that needs a yes uses it. page: also where the key is
// a password and a terminal is there.
func (e *Env) openYes(ctx context.Context, page bool) (*signing.Disk, *yes.Asker, error) {
	d := signing.Open(e.paths().StateDir)
	api, _, err := e.api(ctx)
	if err != nil {
		return nil, nil, err
	}
	d.Hub = api
	_ = d.Fresh(ctx) // without an answer it goes on with the list that is here
	if d.Me() == "" {
		if err := d.Problem(); err != nil && !errors.Is(err, signing.ErrNoList) {
			return nil, nil, err
		}
		return nil, nil, errors.New("this computer is on no list of machines yet: run " + contract.SetupCommand("init"))
	}
	return d, yes.Open(yes.Config{Dir: signing.Dir(e.paths().StateDir), Book: d, Fresh: d.Fresh, Page: page, Getenv: e.getenv}), nil
}

func runYes(ctx context.Context, e *Env, args []string) error {
	opts, pos, err := flags(args)
	if err != nil {
		return err
	}
	if err := onlyFlags(opts, "waiting", "new-key", "new-code", "code"); err != nil {
		return err
	}
	has := func(name string) bool { _, ok := opts[name]; return ok }
	newKey, newCode := has("new-key"), has("new-code")
	if len(pos) > 0 || newKey && newCode || has("code") && !newKey && !newCode || has("waiting") && (newKey || newCode) {
		return usageError{"expected one of these"}
	}
	d, a, err := e.openYes(ctx, newKey)
	if err != nil {
		return err
	}
	defer a.Close()
	switch {
	case newKey:
		err = newYesKey(ctx, d, a, has("code"))
	case newCode:
		err = newRecoveryCode(ctx, d, a, has("code"))
	default:
		any := a.TellNews()
		for _, source := range yesSources {
			asked, serr := source(ctx, e, d, a)
			any, err = any || asked, errors.Join(err, serr)
		}
		if !any && err == nil && !has("waiting") {
			e.printf("Nothing waits for your yes.\n")
		}
	}
	if errors.Is(err, yes.ErrNoTerminal) { // nobody is there: a wrong place to run this, as a wrong command line
		fmt.Fprintf(e.Stderr, "lunafold: %s\n", err)
		return exitStatus(exitUsage)
	}
	return err
}

// newYesKey makes a new key for the yes and the list that names it, signed with the old key or the recovery code (trust.md §13.5).
func newYesKey(ctx context.Context, d *signing.Disk, a *yes.Asker, byCode bool) error {
	if !a.CanSay() {
		byCode = true
	}
	if !byCode {
		i, err := a.Show(ctx, yes.Screen{Title: "Make a new key for your yes on this computer?",
			Lines:   []string{"Your old one has to say yes to it once more. Is it gone or forgotten? Your recovery code does it too."},
			Buttons: []string{"I have the old one", "Use my recovery code", "Stop"}})
		if err != nil || i == 2 {
			return errors.Join(err, stopped(i == 2))
		}
		byCode = i == 1
	}
	var code signing.RecoveryKey
	var err error
	if byCode {
		if code, err = askCode(ctx, d, a); err != nil {
			return err
		}
	}
	list, me := d.List(), d.Me()
	who := yes.Who{Workspace: d.Workspace(), ID: me}
	for _, m := range list.Machines {
		if m.ID == me {
			who.Name = m.Name
		}
	}
	made, err := a.MakeKey(ctx, who)
	if err != nil {
		return err
	}
	change := func(l *contract.MachineList) error {
		for i := range l.Machines {
			if l.Machines[i].ID == me {
				l.Machines[i].Yes = &made
				return nil
			}
		}
		return signing.ErrNoList
	}
	if byCode {
		err = signByCode(ctx, d, code, change, nil)
	} else {
		err = a.Change(ctx, d, yes.Question{}, change)
	}
	if err != nil {
		return err
	}
	a.Tell("This computer has a new key for your yes." + unsent(d))
	return nil
}

// newRecoveryCode shows a new code and makes the list that names it (trust.md §16.3).
func newRecoveryCode(ctx context.Context, d *signing.Disk, a *yes.Asker, byCode bool) error {
	var old signing.RecoveryKey
	var err error
	if byCode || !a.CanSay() {
		if old, err = askCode(ctx, d, a); err != nil {
			return err
		}
		byCode = true
	}
	code := signing.NewCode()
	fresh, err := code.Keys(d.Workspace())
	if err != nil {
		return err
	}
	if err := a.ShowCode(ctx, code.Text()); err != nil {
		return err
	}
	change := func(l *contract.MachineList) error { l.Recovery = fresh.Public(); return nil }
	if byCode {
		err = signByCode(ctx, d, old, change, &fresh)
	} else {
		err = a.Change(ctx, d, yes.Question{Cosign: func(s contract.Signed) (contract.Signed, error) { return fresh.Cosign(d.Workspace(), s) }}, change)
	}
	if err != nil {
		if d.List().Recovery != fresh.Public() {
			a.Tell("The new code counts for nothing: throw it away. Your old one goes on.")
		}
		return err
	}
	said := "The new code counts. Your old code lets nobody in any more."
	computers := 0
	for _, m := range d.List().Machines {
		if m.Kind == contract.KindComputer {
			computers++
		}
	}
	if computers > 1 { // each computer seals its .env values for the new code itself, once it is on
		said += " Keep the old one until all your computers were on: it opens the .env values that only they have."
	} else {
		said += " Throw it away."
	}
	a.Tell(said + unsent(d))
	return nil
}

// askCode asks for the recovery code until it is the one of the newest list.
func askCode(ctx context.Context, d *signing.Disk, a *yes.Asker) (key signing.RecoveryKey, err error) {
	err = a.Code(ctx, "Your recovery code", []string{"It is the code that you saved when you set up Lunafold."}, func(typed string) error {
		code, err := signing.ParseCode(typed)
		if err != nil {
			return err
		}
		if key, err = code.Keys(d.Workspace()); err != nil {
			return err
		}
		if key.Public() != d.List().Recovery {
			return errors.New("This is not the recovery code that counts now.")
		}
		return nil
	})
	return key, err
}

// signByCode makes the next list with the recovery code in the place of a yes, and sends it. cosign: the new code, where the
// list brings one.
func signByCode(ctx context.Context, d *signing.Disk, code signing.RecoveryKey, change func(*contract.MachineList) error, cosign *signing.RecoveryKey) error {
	return d.Change(ctx, change, func(_ context.Context, text string) (s contract.Signed, err error) {
		var next contract.MachineList
		if err := json.Unmarshal([]byte(text), &next); err != nil {
			return s, err
		}
		last, err := d.Newest()
		if err != nil {
			return s, err
		}
		// The same change at the same time gives the same text, and Change takes no other one.
		if s, err = code.SignNext(d.Workspace(), last, next.At, func(l *contract.MachineList) { _ = change(l) }); err == nil && cosign != nil {
			s, err = cosign.Cosign(d.Workspace(), s)
		}
		return s, err
	})
}

func stopped(b bool) error {
	if b {
		return yes.ErrClosed
	}
	return nil
}

// unsent is what to add when the hub has not got the list yet.
func unsent(d *signing.Disk) string {
	if d.Unsent() {
		return " It counts on this computer. Your other machines hear of it when your cloud account answers."
	}
	return ""
}
