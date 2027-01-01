// Package yes asks for the owner's yes on his own computer (trust.md §5 and §13). A click is never one: it counts what only
// the person has, a finger, a face or a password. Every program of the same user, an agent too, can start this and click;
// it gets no signature by that. The words of a question come from the very text that is signed.
package yes

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

var (
	// ErrNo: the person pressed No.
	ErrNo = errors.New("you said no. Nothing was changed")
	// ErrClosed: nobody answered. The question stays with whoever asked.
	ErrClosed = errors.New("nobody said yes. Nothing was changed")
	// ErrChanged: the list of machines moved on while the person looked. Make the text anew and ask again.
	ErrChanged = errors.New("the list of machines changed while you looked, so nothing was done. Do the same again")
	// ErrNoKey: this computer has no key for a yes, or its file is gone.
	ErrNoKey = errors.New("this computer has no key for your yes. Make one: lunafold yes --new-key")
	// ErrNoTerminal: nobody is there to ask. An agent's own shell is such a place. A command that knows that Lunafold's icon runs
	// here names it too.
	ErrNoTerminal = errors.New("this needs your person's yes: they can give it with lunafold yes in a terminal of their own")
)

// Book is what an Asker needs of the list of machines; signing.Disk has it.
type Book interface {
	Me() string
	Workspace() string
	List() contract.MachineList
	// StillListed are the machines that List leaves out: they were taken off here, and the newest list names them all the same.
	StillListed() []contract.Machine
	Bytes(purpose contract.SignedPurpose, text string) (contract.SignedHead, []byte, error)
	// Beside puts the day key's signature beside a passkey's yes, so one that travelled to another computer gives none there.
	Beside(purpose contract.SignedPurpose, s contract.Signed) (contract.Signed, error)
}

// Config is what an Asker needs to know.
type Config struct {
	Dir  string // the folder state/trust (signing.Dir)
	Book Book   // nil while this computer is on no list: then only Show, ShowCode, Code and MakeKey work
	// Fresh asks the hub for newer lists. It runs when a yes button is pressed, before anything is signed. nil: it is not asked.
	Fresh func(ctx context.Context) error
	// Clicked: a person clicked the line at the icon, so the page may open without a terminal.
	Clicked bool
	// Page: the page is used also where the key is a password and a terminal is there, as for a new key.
	Page bool

	Getenv func(string) string // nil: the process's own
	GOOS   string              // "": this system
	// Browser opens the page; gone takes away what it left on the disk for that. nil: the system's own.
	Browser func(ctx context.Context, address string) (gone func(), err error)
	// TTY opens the terminal of the person; nil: /dev/tty or CONIN$.
	TTY func() (*Terminal, error)
	// aaguids are the passkeys that count; nil: those of the systems. Only a browser test has another one.
	aaguids []string
}

// Asker asks the person at this computer. Several questions at once come one after the other. Close it at the end.
type Asker struct {
	cfg Config
	one sync.Mutex // the terminal has one question at a time; the page has its own queue
	tty *Terminal
	web *page
}

// Open makes an Asker. It shows nothing yet.
func Open(cfg Config) *Asker {
	if cfg.Getenv == nil {
		cfg.Getenv = os.Getenv
	}
	if cfg.GOOS == "" {
		cfg.GOOS = runtime.GOOS
	}
	if cfg.TTY == nil {
		cfg.TTY = openTTY
	}
	if cfg.aaguids == nil {
		cfg.aaguids = systemPasskeys
	}
	a := &Asker{cfg: cfg}
	// A program that hides that it is an agent gains a page to look at and no yes.
	if UnderAgent(cfg.Getenv) == "" {
		a.tty, _ = cfg.TTY()
	}
	if hasScreen(cfg.GOOS, cfg.Getenv) && (cfg.Clicked || a.tty != nil && (cfg.Page || !a.byPassword())) {
		if cfg.Browser == nil {
			cfg.Browser = openBrowser(cfg.GOOS)
		}
		a.web = &page{open: cfg.Browser, tty: a.tty}
	}
	return a
}

// Close ends the page and gives the terminal back.
func (a *Asker) Close() {
	if a.web != nil {
		a.web.close()
	}
	if a.tty != nil {
		a.tty.close()
	}
}

// HasScreen is hasScreen for this system.
func HasScreen(getenv func(string) string) bool { return hasScreen(runtime.GOOS, getenv) }

// hasScreen says whether a browser of this computer can be in front of the person.
func hasScreen(goos string, getenv func(string) string) bool {
	if getenv("SSH_CONNECTION") != "" || getenv("SSH_TTY") != "" {
		return false
	}
	return goos == "darwin" || goos == "windows" || getenv("DISPLAY") != "" || getenv("WAYLAND_DISPLAY") != ""
}

// known is the newest list and the public half of this computer's key for a yes; nil: it has none.
func (a *Asker) known() (contract.MachineList, *contract.MachineYes) {
	if a.cfg.Book == nil {
		return contract.MachineList{}, nil
	}
	l, me := a.cfg.Book.List(), a.cfg.Book.Me()
	if i := slices.IndexFunc(l.Machines, func(m contract.Machine) bool { return m.ID == me }); i >= 0 {
		return l, l.Machines[i].Yes
	}
	return l, nil
}

// Key is the public half of this computer's key for a yes, as the newest list has it; nil: it has none.
func (a *Asker) Key() *contract.MachineYes {
	_, key := a.known()
	return key
}

// CanSay says whether a yes can be given right here: this computer has a key for it, and a passkey has its screen.
func (a *Asker) CanSay() bool {
	key := a.Key()
	return key != nil && (key.Kind == contract.YesPassword || a.web != nil)
}

func (a *Asker) byPassword() bool {
	_, key := a.known()
	return key != nil && key.Kind == contract.YesPassword
}

func (a *Asker) ask(ctx context.Context, s *screen) (reply, error) {
	s.clean()
	if a.web != nil {
		return a.web.ask(ctx, s)
	}
	if a.tty == nil {
		return reply{}, ErrNoTerminal
	}
	a.one.Lock()
	defer a.one.Unlock()
	return a.tty.ask(ctx, s)
}

// Tell says in one sentence what is done now, with more under it. It asks nothing. The page shows only the newest one, so what belongs
// together goes into one call.
func (a *Asker) Tell(text string, more ...string) {
	text, under := clean(text), []string{}
	for _, line := range more {
		under = append(under, clean(line))
	}
	if a.web != nil {
		a.web.tell(text, under...)
	}
	if a.tty != nil {
		a.one.Lock()
		defer a.one.Unlock()
		for _, line := range append([]string{text}, under...) {
			a.tty.say(line)
		}
	}
}

// End is the last sentence on the page. Without it "One moment", or the step before, stands there for good. A terminal hears the end from
// the command itself.
func (a *Asker) End(text string) {
	if a.web != nil {
		a.web.tell(clean(text))
	}
}

// Question is one thing that needs the yes. Each text of Texts has a button of its own.
type Question struct {
	Purpose contract.SignedPurpose // list, deletes or here
	Texts   []string
	Lines   []string // more to know, under what the texts themselves say
	Asked   string   // who asked, and when
	Where   string   // of many deletes, the folder as the person knows it; "": the name of the space
	No      string   // the button that is no yes; "": "No", or the one that belongs to the question
	// Cosign adds a second signature to the list that Change makes: that of a new recovery code. nil: none.
	Cosign func(contract.Signed) (contract.Signed, error)
}

// Yes asks one question and signs its text when the person says yes. It is the Asker of trust.md §9.
func (a *Asker) Yes(ctx context.Context, purpose contract.SignedPurpose, text string) (contract.Signed, error) {
	_, s, err := a.Ask(ctx, Question{Purpose: purpose, Texts: []string{text}})
	return s, err
}

// Ask asks and signs the text of the button that the person pressed; which is its place in Texts.
func (a *Asker) Ask(ctx context.Context, q Question) (which int, s contract.Signed, err error) {
	list, key := a.known()
	if key == nil || len(q.Texts) == 0 {
		return 0, s, ErrNoKey
	}
	me, need := a.cfg.Book.Me(), needPassword
	if key.Kind == contract.YesPasskey {
		if need = needPasskey; a.web == nil {
			if a.tty == nil {
				return 0, s, ErrNoTerminal
			}
			return 0, s, errors.New(needsScreen(list, me))
		}
	}
	// The next list never names them again, so the question has to say that too.
	was := list
	was.Machines = slices.Concat(list.Machines, a.cfg.Book.StillListed())
	sc := &screen{Screen: Screen{Asked: q.Asked}}
	raws, heads := make([][]byte, len(q.Texts)), make([]contract.SignedHead, len(q.Texts))
	no := q.No
	for i, text := range q.Texts {
		w, err := words(was, me, q.Purpose, text)
		if err != nil {
			return 0, s, err
		}
		if q.Purpose == contract.PurposeDeletes && q.Where != "" {
			w.lines = []string{theyAreIn(q.Where)}
		}
		if heads[i], raws[i], err = a.cfg.Book.Bytes(q.Purpose, text); err != nil {
			return 0, s, err
		}
		if i == 0 {
			sc.Title, sc.Lines = w.title, append(w.lines, q.Lines...)
			if no == "" {
				no = w.no
			}
		}
		button := w.yes
		if len(q.Texts) > 1 && w.short != "" {
			button = w.short
		}
		sc.buttons = append(sc.buttons, newButton(button, need))
	}
	sc.buttons = append(sc.buttons, newButton(no, needClick))

	same := func() error {
		if a.cfg.Fresh != nil {
			_ = a.cfg.Fresh(ctx) // without an answer it goes on with the list that is here
		}
		if a.cfg.Book.List().N != list.N {
			return ErrChanged
		}
		return nil
	}
	sc.press = func(i int) (any, error) {
		if err := same(); err != nil {
			return nil, err
		}
		if need != needPasskey {
			return nil, nil
		}
		sum := sha256.Sum256(raws[i])
		return getOptions(key.ID, b64.EncodeToString(sum[:])), nil
	}
	sc.check = func(r reply) error {
		if err := same(); err != nil {
			return err
		}
		s = contract.Signed{SignedHead: heads[r.button], With: contract.WithYes, Text: q.Texts[r.button]}
		if need == needPasskey {
			if r.passkey == nil || originHere(r.passkey.ClientDataJSON, a.web.port()) != nil ||
				signing.VerifyPasskey(key.Key, raws[r.button], *r.passkey) != nil {
				return again("That did not work. Nothing was changed.")
			}
			s.Yes = r.passkey
			var err error
			s, err = a.cfg.Book.Beside(q.Purpose, s)
			return err
		}
		sig, err := sign(a.cfg.Dir, a.cfg.Book.Workspace(), key.Key, r.secret, raws[r.button])
		if errors.Is(err, errPassword) {
			return again("This is not the password for your yes. Try again. Forgot it? lunafold yes --new-key")
		}
		s.Sig = sig
		return err
	}
	r, err := a.ask(ctx, sc)
	switch {
	case err != nil:
		return 0, contract.Signed{}, err
	case r.button == len(q.Texts):
		return 0, contract.Signed{}, ErrNo
	}
	return r.button, s, nil
}

// Change makes the next list with one change that needs the yes, and sends it. When another computer was quicker it says so and
// asks again. q has more for the question; its texts come from here.
func (a *Asker) Change(ctx context.Context, d *signing.Disk, q Question, change func(*contract.MachineList) error) error {
	q.Purpose = contract.PurposeList
	for range contract.TrustRetriesMax {
		err := d.Change(ctx, change, func(ctx context.Context, text string) (contract.Signed, error) {
			q.Texts = []string{text}
			_, s, err := a.Ask(ctx, q)
			if err == nil && q.Cosign != nil {
				s, err = q.Cosign(s)
			}
			return s, err
		})
		if !errors.Is(err, ErrChanged) {
			return err
		}
		a.Tell("Another computer changed something a moment ago. Look again.")
	}
	return signing.ErrMoved
}

// needsScreen says where else a yes can be given, for a computer whose key is a passkey, over SSH.
func needsScreen(l contract.MachineList, me string) string {
	var others []string
	for _, m := range l.Machines {
		if m.ID != me && m.Yes != nil {
			others = append(others, name(m.Name))
		}
	}
	where := "Say it there"
	if len(others) > 0 {
		where += ", or on " + strings.Join(others, " or ")
	}
	return "this computer's yes needs its screen. " + where + ". Or make a password for it here: lunafold yes --new-key"
}

// Show shows something with buttons that sign nothing, such as the number of a join, and says which one was pressed. With ctx
// cancelled the question goes away.
func (a *Asker) Show(ctx context.Context, s Screen) (button int, err error) {
	sc := &screen{Screen: s}
	for _, b := range s.Buttons {
		sc.buttons = append(sc.buttons, newButton(b, needClick))
	}
	r, err := a.ask(ctx, sc)
	return r.button, err
}

// codeWarning stands beside the code and in the file with it (page.html).
const codeWarning = "Only the window that Lunafold opens here asks for this code. Its address begins with localhost."

// ShowCode shows the recovery code. It returns nil once the person says that he saved it. A run that was cut before it had its key
// showed another one, and nobody knows whether he saved that.
func (a *Asker) ShowCode(ctx context.Context, code string) error {
	return a.showCode(ctx, code, "Only this code counts from now on. If you saved one before, throw it away.")
}

// ShowNewCode is ShowCode for a code that takes the place of another one, which counts until the yes.
func (a *Asker) ShowNewCode(ctx context.Context, code string) error {
	return a.showCode(ctx, code, "It counts after your yes. Keep the one from before until then.")
}

func (a *Asker) showCode(ctx context.Context, code, counts string) error {
	_, err := a.ask(ctx, &screen{Screen: Screen{Title: "This is your recovery code", Lines: []string{
		"It opens your .env values and lets a new computer in when all others are off.",
		"Keep it where you keep your passwords. Lunafold cannot show it again.",
		counts,
		codeWarning,
	}}, code: code, buttons: []button{newButton("I saved it", needClick)}})
	return err
}

// Code asks for the recovery code until check takes it. The words of check's error are shown. The code goes nowhere else.
func (a *Asker) Code(ctx context.Context, title string, lines []string, check func(code string) error) error {
	sc := &screen{Screen: Screen{Title: title, Lines: lines}, field: "Your recovery code", stop: true,
		buttons: []button{newButton("Use this code", needPassword), newButton("Stop", needClick)},
		check: func(r reply) error {
			if err := check(r.secret); err != nil {
				return again(err.Error())
			}
			return nil
		}}
	r, err := a.ask(ctx, sc)
	if err == nil && r.button == 1 {
		err = ErrClosed
	}
	return err
}

var b64 = base64.RawURLEncoding.Strict()

func number(n int64) string {
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}
