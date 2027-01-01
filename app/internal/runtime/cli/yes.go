package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/values"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// `lunafold yes` asks for what waits for the owner on this computer (trust.md §12 and §13.4). Its other forms make a new
// key for the yes and a new recovery code, and open the .env values with the code. What it says to the person goes to his terminal or the page, never to stdout.

const yesUsage = "yes [--waiting | --new-key | --new-code | --code]"

// listed is an error when this computer is on no list that it can read.
func listed(d *signing.Disk) error {
	if d.Me() != "" {
		return nil
	}
	if err := d.Problem(); err != nil && !errors.Is(err, signing.ErrNoList) {
		return err
	}
	if words := d.Words(); words != "" { // it was on one
		return errors.New(words)
	}
	return errors.New("this computer is on no list of machines yet. To put it there: " + contract.SetupCommand(""))
}

// yesSources ask about what waits, one kind each; asked: something waited. A file that has such questions adds its own.
var yesSources = map[contract.WaitingKind]func(ctx context.Context, e *Env, d *signing.Disk, a *yes.Asker) (asked bool, err error){}

// openYes opens this computer's list and an Asker over it. Every command that needs a yes uses it, and Run closes it. page: also where
// the key is a password and a terminal is there.
func (e *Env) openYes(ctx context.Context, page bool) (*signing.Disk, *yes.Asker, error) {
	d, err := e.openList(ctx)
	if err != nil {
		return nil, nil, err
	}
	a := yes.Open(yes.Config{Dir: signing.Dir(e.paths().StateDir), Book: d, Fresh: d.Fresh, Page: page, Getenv: e.getenv})
	e.asksWith(a)
	return d, a, nil
}

// asksWith has a in this command: what the command prints from now on stands on its page too.
func (e *Env) asksWith(a *yes.Asker) { e.asker, e.Stdout = a, andPage{e.Stdout, a} }

// andPage is where a command prints while a page asks for it: the page keeps its last line.
type andPage struct {
	io.Writer
	a *yes.Asker
}

func (p andPage) Write(b []byte) (int, error) {
	p.a.End(strings.TrimSpace(string(b)))
	return p.Writer.Write(b)
}

// endYes ends the page of this command: with err when that is its last word, and else with what it printed.
func (e *Env) endYes(err error) {
	if e.asker == nil {
		return
	}
	if said := lastWord(err); said != "" {
		e.asker.End(said)
	}
	e.asker.Close()
}

// lastWord is an error as the page says it, "" for none and for one whose words were said already.
func lastWord(err error) string {
	var ended exitStatus
	if err == nil || errors.As(err, &ended) || errors.Is(err, errSilent) {
		return ""
	}
	said := message(err)
	return strings.ToUpper(said[:1]) + said[1:]
}

func (e *Env) openList(ctx context.Context) (*signing.Disk, error) {
	d := signing.Open(e.paths().StateDir)
	api, _, err := e.api(ctx)
	if err != nil {
		return nil, err
	}
	d.Hub = api
	_ = d.Fresh(ctx) // without an answer it goes on with the list that is here
	return d, listed(d)
}

// askAll asks about everything that waits here, the kind of the oldest first; asked: something waited.
func (e *Env) askAll(ctx context.Context, d *signing.Disk, a *yes.Asker) (asked bool, err error) {
	undone := d.Undone()
	went := yes.Undone(undone, d.List())
	if d.CodeUnsent() {
		went = append(went, yes.CodeUnsent)
	}
	if asked = a.TellNews(ctx, went...); asked || len(went) == 0 {
		d.SawUndone(undone)
	}
	var order []contract.WaitingKind
	if st, err := e.client().Status(ctx); err == nil { // without the daemon the order is that of the names
		for _, w := range st.Yes {
			order = append(order, w.Kind)
		}
	}
	order = append(order, slices.Sorted(maps.Keys(yesSources))...)
	done := map[contract.WaitingKind]bool{}
	for _, kind := range order {
		ask := yesSources[kind]
		if ask == nil || done[kind] {
			continue
		}
		done[kind] = true
		one, serr := ask(ctx, e, d, a)
		asked, err = asked || one, errors.Join(err, serr)
	}
	return asked, err
}

const nothingWaits = "Nothing waits for your yes."

// atTheEnd is the last word of `lunafold yes`; none: what was asked says all. What the background program keeps is not known without it.
func (e *Env) atTheEnd(ctx context.Context, asked bool) []string {
	if _, err := e.client().Status(ctx); errors.Is(err, control.ErrDaemonDown) {
		return []string{"Lunafold does not run on this computer, so more can wait than it knows. To start it: lunafold daemon start"}
	}
	if lines := e.serversHold(ctx); len(lines) > 0 || asked {
		return lines
	}
	return []string{nothingWaits}
}

// askClicked is `lunafold yes` for a click on Lunafold's icon: all of it on the page. The click is no yes (trust.md §5.3).
func (e *Env) askClicked(ctx context.Context) error {
	cfg, last := yes.Config{Dir: signing.Dir(e.paths().StateDir), Page: true, Clicked: true, Getenv: e.getenv}, []string{}
	d, err := e.openList(ctx)
	if err == nil {
		cfg.Book, cfg.Fresh = d, d.Fresh
	}
	a := yes.Open(cfg)
	defer a.Close()
	if err == nil {
		asked := false
		page := *e
		page.Stdout = tells{a} // the page is where the person looks
		if asked, err = page.askAll(ctx, d, a); err == nil {
			last = e.atTheEnd(ctx, asked)
		}
	}
	if said := lastWord(err); said != "" { // else the page says "One moment" for ever, or there is none and the click did nothing that he sees
		last = []string{said}
	}
	if len(last) > 0 {
		_, failed := a.Show(ctx, yes.Screen{Title: last[0], Lines: last[1:], Buttons: []string{"OK"}})
		err = errors.Join(err, failed)
	}
	return err
}

// clicks is what a click on the line at the icon does. The next click ends the page of the one before and opens a new one: the
// person may have closed it.
func (e *Env) clicks(ctx context.Context) func() {
	var mu sync.Mutex
	stop, ended := func() {}, make(chan struct{})
	close(ended)
	return func() {
		mu.Lock()
		defer mu.Unlock()
		stop()
		<-ended
		one, end := context.WithCancel(ctx)
		done := make(chan struct{})
		stop, ended = end, done
		go func() {
			defer close(done)
			defer end()
			if err := e.askClicked(one); err != nil && one.Err() == nil {
				fmt.Fprintf(e.Stderr, "lunafold: %s\n", message(err))
			}
		}()
	}
}

// tells says each line that a command prints on the page.
type tells struct{ a *yes.Asker }

func (t tells) Write(p []byte) (int, error) {
	t.a.Tell(strings.TrimSpace(string(p)))
	return len(p), nil
}

func init() {
	openAsker = func(ctx context.Context, e *Env) (signing.Asker, func(), error) {
		_, a, err := e.openYes(ctx, false)
		if err != nil {
			return nil, nil, err
		}
		return a, func() {}, nil
	}
	yesSources[contract.WaitsDeletes], yesSources[contract.WaitsValues] = askDeletes, askValues
}

// askDeletes asks about the many deletes that wait here, as `lunafold sync confirm` does.
func askDeletes(ctx context.Context, e *Env, _ *signing.Disk, a *yes.Asker) (bool, error) {
	held, err := e.client().HeldDeletes(ctx)
	if errors.Is(err, control.ErrDaemonDown) {
		return false, nil // nobody knows of any
	}
	if err != nil {
		return false, err
	}
	for _, h := range held {
		if err := confirmHeld(ctx, e, a, h); err != nil {
			return true, err
		}
	}
	return len(held) > 0, nil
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
	if len(pos) > 0 || newKey && newCode || has("waiting") && (newKey || newCode || has("code")) {
		return usageError{"expected one of these"}
	}
	d, a, err := e.openYes(ctx, newKey || newCode) // a code that stands in a terminal stays there for whoever reads it later
	if err != nil {
		return err
	}
	switch {
	case newKey:
		err = newYesKey(ctx, d, a, has("code"))
	case newCode:
		err = newRecoveryCode(ctx, d, a, has("code"))
	case has("code"):
		err = e.openValues(ctx, d, a)
	default:
		var asked bool
		asked, err = e.askAll(ctx, d, a)
		if last := e.atTheEnd(ctx, asked); len(last) > 0 && err == nil && !has("waiting") {
			e.printf("%s\n", strings.Join(last, "\n"))
		}
	}
	if errors.Is(err, yes.ErrNoTerminal) { // nobody is there: a wrong place to run this, as a wrong command line
		if newKey || newCode { // nothing waits for these: the command names itself
			fmt.Fprintf(e.Stderr, "lunafold: this needs your yes. Run it in a terminal of your own: lunafold yes %s\n", strings.Join(args, " "))
		} else {
			fmt.Fprintf(e.Stderr, "lunafold: this needs your person's yes: they can give it %s\n", e.howToSay())
		}
		e.agentsShell()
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
		if code, err = askCode(ctx, d, a, false); err != nil {
			return err
		}
	}
	list, me := d.List(), d.Me()
	who := yes.Who{Workspace: d.Workspace(), ID: me}
	if len(list.Spaces) > 0 {
		who.Space = list.Spaces[0].Name
	}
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
		if old, err = askCode(ctx, d, a, false); err != nil {
			return err
		}
		byCode = true
	}
	code := signing.NewCode()
	fresh, err := code.Keys(d.Workspace())
	if err != nil {
		return err
	}
	if err := a.ShowNewCode(ctx, code.Text()); err != nil {
		return err
	}
	change := func(l *contract.MachineList) error { l.Recovery = fresh.Public(); return nil }
	if byCode {
		err = signByCode(ctx, d, old, change, &fresh)
	} else {
		// A program that runs as him can come as far as this question, with a code that it saw.
		err = a.Change(ctx, d, yes.Question{Lines: []string{"Say yes only if you saved this code yourself just now."}, Cosign: func(s contract.Signed) (contract.Signed, error) { return fresh.Cosign(d.Workspace(), s) }}, change)
	}
	if err != nil {
		if d.List().Recovery != fresh.Public() {
			a.Tell("The new code counts for nothing: throw it away. Your old one goes on.")
		}
		return err
	}
	said, oldOne := "The new code counts. Your old code lets nobody in any more.", " Throw it away."
	if d.CodeUnsent() {
		said, oldOne = "Keep both codes until this is with your hub: lunafold status says when.", ""
	}
	computers := 0
	for _, m := range d.List().Machines {
		if m.Kind == contract.KindComputer {
			computers++
		}
	}
	if computers > 1 { // each computer seals its .env values for the new code itself, once it is on
		oldOne = " Keep the old one until all your computers were on: it opens the .env values that only they have."
	}
	a.Tell(said + oldOne)
	return nil
}

// openValues brings back what only the recovery code opens, also after a join that was cut there (values.md §12.3). It signs nothing,
// so an older code is good too: a file may have no copy for the new one yet (trust.md §16.3).
func (e *Env) openValues(ctx context.Context, d *signing.Disk, a *yes.Asker) error {
	api, _, err := e.api(ctx)
	if err != nil {
		return err
	}
	code, err := askCode(ctx, d, a, true)
	if err != nil {
		return err
	}
	private, err := code.SealPrivate()
	if err != nil {
		return err
	}
	c := e.valuesOf(api, d)
	came, err := c.Recover(ctx, private)
	var more []string
	if cfg, bad := e.loadConfig(); bad == nil && came.Files > 0 && (c.Wanted() || e.apart()(ctx) == "") {
		files, _ := e.takeValues(ctx, c, api, cfg.Spaces) // what does not go now goes with the next look of the daemon
		for _, f := range files {
			if of, ok := values.Beside(f.Name); ok {
				more = append(more, valuesPlace(cfg.Spaces, f)+" has values that "+path.Base(of)+" beside it does not have. Take over what you need, then delete it.")
			}
		}
		more = append(more, keptLines(c, cfg.Spaces)...)
	}
	lines := append(recoveredLines(came, e.waiting(ctx, c), d.Since(0, ""), e.Now()), more...)
	if err == nil && len(lines) == 0 {
		lines = []string{"Your cloud account has no .env values for this code."}
	}
	for _, line := range lines {
		a.Tell(line)
	}
	return err
}

// askCode asks for the recovery code until it is the one of the newest list. older: one of an older list is good as well.
func askCode(ctx context.Context, d *signing.Disk, a *yes.Asker, older bool) (key signing.RecoveryKey, err error) {
	err = a.Code(ctx, "Your recovery code", []string{"It is the code that you saved when you set up Lunafold."}, func(typed string) error {
		code, err := signing.ParseCode(typed)
		if err != nil {
			return err
		}
		if key, err = code.Keys(d.Workspace()); err != nil {
			return err
		}
		public := key.Public()
		if public != d.List().Recovery && !(older && slices.ContainsFunc(d.Since(0, ""), func(l contract.TakenList) bool { return l.Recovery == public })) {
			return errors.New("This is not the recovery code that counts now. A letter may be wrong, or a newer code was made." + withoutCode(d))
		}
		return nil
	})
	return key, err
}

// withoutCode is the way on for somebody who has no code either: another computer takes this one off, and it joins once more.
func withoutCode(d *signing.Disk) string {
	list, me := d.List(), d.Me()
	i := slices.IndexFunc(list.Machines, func(m contract.Machine) bool { return m.ID == me })
	if i < 0 || !slices.ContainsFunc(list.Machines, func(m contract.Machine) bool { return m.ID != me && m.Yes != nil }) {
		return ""
	}
	return " Is it gone? On another computer of yours, type: lunafold remove " + shellWord(list.Machines[i].Name) + ". Then here: " + contract.SetupCommand("")
}

// signByCode makes the next list with the recovery code in the place of a yes, and sends it. cosign: the new code, where the
// list brings one.
func signByCode(ctx context.Context, d *signing.Disk, code signing.RecoveryKey, change func(*contract.MachineList) error, cosign *signing.RecoveryKey) error {
	return d.Change(ctx, change, func(_ context.Context, text string) (contract.Signed, error) {
		s, err := code.SignList(d.Workspace(), text)
		if err == nil && cosign != nil {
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
