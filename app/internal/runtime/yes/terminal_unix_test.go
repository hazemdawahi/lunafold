//go:build !windows

package yes

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// person sits at a real terminal: what the program writes there, and what is typed.
type person struct {
	t      *testing.T
	master *os.File
	slave  *os.File
	mu     sync.Mutex
	seen   strings.Builder
	at     int
}

func sit(t *testing.T) *person {
	master, slave, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	p := &person{t: t, master: master, slave: slave}
	go func() {
		b := make([]byte, 4096)
		for {
			n, err := master.Read(b)
			p.mu.Lock()
			p.seen.Write(b[:n])
			p.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() { slave.Close(); master.Close() })
	return p
}

func (p *person) tty() (*Terminal, error) { return onTTY(p.slave), nil }

func (p *person) all() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.seen.String()
}

// waits for words after the last ones that it waited for, then types.
func (p *person) types(after, text string) {
	p.t.Helper()
	end := time.Now().Add(30 * time.Second)
	for {
		if i := strings.Index(p.all()[p.at:], after); i >= 0 {
			p.at += i + len(after)
			break
		}
		if time.Now().After(end) {
			p.t.Fatalf("no %q in:\n%s", after, p.all()[p.at:])
		}
		time.Sleep(5 * time.Millisecond)
	}
	if text != "" {
		if _, err := p.master.WriteString(text + "\n"); err != nil {
			p.t.Fatal(err)
		}
	}
}

func (p *person) echo() bool {
	s, err := unix.IoctlGetTermios(int(p.slave.Fd()), getTermios)
	if err != nil {
		p.t.Fatal(err)
	}
	return s.Lflag&unix.ECHO != 0
}

func terminalAsker(t *testing.T, p *person, dir string, b *book) *Asker {
	a := Open(Config{Dir: dir, Book: b, GOOS: "linux", Getenv: env("SSH_CONNECTION", "x"), TTY: p.tty,
		Browser: func(context.Context, string) (func(), error) { t.Error("a browser over SSH"); return func() {}, nil }})
	t.Cleanup(a.Close)
	return a
}

const passwordPrompt = "Password for your yes on this computer (not shown): "

func TestAYesInTheTerminal(t *testing.T) {
	dir, p := t.TempDir(), sit(t)
	key := password(t, dir)
	b := newBook(&key)
	a := terminalAsker(t, p, dir, b)
	text := b.next(t, withoutPC)

	c := asks(t, a, t.Context(), Question{Purpose: contract.PurposeList, Texts: []string{text}, Asked: "Claude\x1b[31m on this computer asked at 14:02."})
	p.types("Remove My PC?", "")
	p.types("Claude?[31m on this computer asked at 14:02.", "")
	p.types("Type a number: ", "yes") // no number
	p.types("Type a number: ", "7")
	p.types("Type a number: ", "1")
	p.types(passwordPrompt, "wrong password")
	p.types("This is not the password for your yes.", "")
	p.types(passwordPrompt, testPassword)
	g := answer1(t, c)
	if g.err != nil {
		t.Fatal(g.err)
	}
	goodYes(t, b, key, contract.PurposeList, text, g.s)
	if all := p.all(); strings.Contains(all, testPassword) || strings.Contains(all, "wrong password") || strings.Contains(all, "\x1b") {
		t.Fatalf("a password or a control sign was shown:\n%q", all)
	}
	if !p.echo() {
		t.Fatal("the terminal shows nothing any more")
	}

	// No, and an empty password, sign nothing. The second one is no No: with deletes that would bring the files back.
	c = asks(t, a, t.Context(), Question{Purpose: contract.PurposeList, Texts: []string{text}})
	p.types("Type a number: ", "2")
	if g := answer1(t, c); !errors.Is(g.err, ErrNo) || g.s.Sig != "" {
		t.Fatalf("%+v", g)
	}
	c = asks(t, a, t.Context(), Question{Purpose: contract.PurposeList, Texts: []string{text}})
	p.types("Type a number: ", "1")
	p.types(passwordPrompt, "")
	_, _ = p.master.WriteString("\n")
	if g := answer1(t, c); !errors.Is(g.err, ErrClosed) || g.s.Sig != "" {
		t.Fatalf("%+v", g)
	}
}

func TestSeveralButtonsSignTheirOwnText(t *testing.T) {
	dir, p := t.TempDir(), sit(t)
	key := password(t, dir)
	b := newBook(&key)
	a := terminalAsker(t, p, dir, b)
	this := b.next(t, func(l *contract.MachineList) {
		l.Machines[2].Values.Only = append(l.Machines[2].Values.Only, contract.ValuesProject{SpaceID: testSpace, Root: "search-model"})
	})
	all := b.next(t, func(l *contract.MachineList) { l.Machines[2].Values = contract.ValuesScope{All: true} })
	c := asks(t, a, t.Context(), Question{Purpose: contract.PurposeList, Texts: []string{this, all}, Lines: []string{"6 values in 2 files."}, No: "Start without them"})
	p.types("Let gpu-box use the .env values of search-model?", "")
	p.types("6 values in 2 files.", "")
	p.types("1  Only search-model", "")
	p.types("2  All projects on gpu-box", "")
	p.types("3  Start without them", "")
	p.types("Type a number: ", "2")
	p.types(passwordPrompt, testPassword)
	g := answer1(t, c)
	if g.err != nil || g.which != 1 {
		t.Fatalf("%+v", g)
	}
	goodYes(t, b, key, contract.PurposeList, all, g.s)
}

func TestTwoQuestionsAtOnceInTheTerminal(t *testing.T) {
	dir, p := t.TempDir(), sit(t)
	key := password(t, dir)
	b := newBook(&key)
	a := terminalAsker(t, p, dir, b)
	text := b.next(t, withoutPC)
	deletes := `{"spaceId":"` + testSpace + `","count":300,"sha256":"` + strings.Repeat("ab", 32) + `"}`
	first := asks(t, a, t.Context(), Question{Purpose: contract.PurposeDeletes, Texts: []string{deletes}})
	p.types("Delete 300 files on all your machines?", "")
	second := asks(t, a, t.Context(), Question{Purpose: contract.PurposeList, Texts: []string{text}})
	p.types("Type a number: ", "1")
	p.types(passwordPrompt, testPassword)
	g := answer1(t, first)
	if g.err != nil {
		t.Fatal(g.err)
	}
	goodYes(t, b, key, contract.PurposeDeletes, deletes, g.s)
	p.types("Remove My PC?", "")
	b.moveOn() // another computer was quicker
	p.types("Type a number: ", "1")
	if g := answer1(t, second); !errors.Is(g.err, ErrChanged) || g.s.Sig != "" {
		t.Fatalf("%+v", g)
	}
}

func TestAQuestionThatIsTakenBackGivesTheTerminalBack(t *testing.T) {
	dir, p := t.TempDir(), sit(t)
	key := password(t, dir)
	b := newBook(&key)
	a := terminalAsker(t, p, dir, b)
	ctx, cancel := context.WithCancel(t.Context())
	c := asks(t, a, ctx, Question{Purpose: contract.PurposeList, Texts: []string{b.next(t, withoutPC)}})
	p.types("Type a number: ", "1")
	p.types(passwordPrompt, "")
	if p.echo() {
		t.Fatal("the password would be shown")
	}
	cancel()
	if g := answer1(t, c); !errors.Is(g.err, context.Canceled) {
		t.Fatalf("%+v", g)
	}
	if !p.echo() {
		t.Fatal("the terminal shows nothing any more")
	}
	// The next question gets the line that the one before waited for.
	done := make(chan int, 1)
	go func() {
		i, _ := a.Show(t.Context(), Screen{Title: "Does My-PC show 739 815 too?", Buttons: []string{"The same", "Not the same"}})
		done <- i
	}()
	p.types("739 815", "")
	p.types("Type a number: ", "2")
	select {
	case i := <-done:
		if i != 1 {
			t.Fatal(i)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("no answer")
	}
}

// He is in the middle of his password while another computer answers. The rest of it is not shown, and no question and no shell gets it.
func TestAPasswordThatIsHalfTypedGoesNowhere(t *testing.T) {
	dir, p := t.TempDir(), sit(t)
	key := password(t, dir)
	b := newBook(&key)
	a := terminalAsker(t, p, dir, b)
	ctx, over := Until(t.Context())
	c := asks(t, a, ctx, Question{Purpose: contract.PurposeList, Texts: []string{b.next(t, withoutPC)}})
	p.types("Type a number: ", "1")
	p.types(passwordPrompt, "")
	_, _ = p.master.WriteString(testPassword[:5])
	over()
	p.types("This question is over. Press Enter.", "")
	if p.echo() {
		t.Error("the rest of the password is shown")
	}
	select {
	case g := <-c:
		t.Fatalf("it went on before the line ended: %+v", g)
	case <-time.After(200 * time.Millisecond):
	}
	_, _ = p.master.WriteString(testPassword[5:] + "\n")
	if g := answer1(t, c); !errors.Is(g.err, context.Canceled) || g.s.Sig != "" {
		t.Fatalf("%+v", g)
	}
	if !p.echo() {
		t.Error("the terminal shows nothing any more")
	}
	done := make(chan int, 1)
	go func() {
		i, _ := a.Show(t.Context(), Screen{Title: "Does My-PC show 739 815 too?", Buttons: []string{"The same", "Not the same"}})
		done <- i
	}()
	p.types("739 815", "")
	p.types("Type a number: ", "2")
	select {
	case i := <-done:
		if i != 1 {
			t.Fatal(i)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("no answer")
	}
	if strings.Contains(p.all(), testPassword[5:]) {
		t.Fatalf("a part of the password was shown:\n%s", p.all())
	}
}

// Ctrl+C ends the whole command: then nobody waits for the end of the line, and the terminal is as before.
func TestCtrlCAfterAQuestionIsOver(t *testing.T) {
	dir, p := t.TempDir(), sit(t)
	key := password(t, dir)
	b := newBook(&key)
	a := terminalAsker(t, p, dir, b)
	all, stop := context.WithCancel(t.Context())
	ctx, over := Until(all)
	c := asks(t, a, ctx, Question{Purpose: contract.PurposeList, Texts: []string{b.next(t, withoutPC)}})
	p.types("Type a number: ", "1")
	p.types(passwordPrompt, "")
	over()
	p.types("This question is over. Press Enter.", "")
	stop()
	if g := answer1(t, c); !errors.Is(g.err, context.Canceled) || !p.echo() {
		t.Fatalf("%+v, shown %v", g, p.echo())
	}
}

// The way of a forgotten password: the code opens nothing here by itself, it lets a new key be made.
func TestANewPasswordAndTheCode(t *testing.T) {
	dir, p := t.TempDir(), sit(t)
	old := password(t, dir)
	b := newBook(&old)
	a := terminalAsker(t, p, dir, b)

	done := make(chan error, 1)
	go func() {
		done <- a.Code(t.Context(), "Your recovery code", nil, func(code string) error {
			if code != "GOOD-CODE" {
				return errors.New("This is not the code of this workspace.")
			}
			return nil
		})
	}()
	p.types("Your recovery code (not shown): ", "BAD-CODE")
	p.types("This is not the code of this workspace.", "")
	p.types("Your recovery code (not shown): ", "GOOD-CODE")
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	var made contract.MachineYes
	go func() {
		var err error
		made, err = a.MakeKey(t.Context(), Who{testWorkspace, testMe, "MacBook Air", ""})
		done <- err
	}()
	p.types("Choose a password for your yes on this computer", "")
	const ask = "A new password for your yes (not shown): "
	p.types(ask, "MacBook Air")
	p.types("The same once more (not shown): ", "MacBook Air")
	p.types("is no password", "")
	p.types(ask, "my new password")
	p.types("The same once more (not shown): ", "my new passwort")
	p.types("The two are not the same", "")
	p.types(ask, "my new password")
	p.types("The same once more (not shown): ", "my new password")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if all := p.all(); strings.Contains(all, "CODE") || strings.Contains(all, "my new") {
		t.Fatalf("a secret was shown:\n%s", all)
	}
	// It counts with the list that names it.
	b.list.Machines[0].Yes = &made
	c := asks(t, a, t.Context(), Question{Purpose: contract.PurposeList, Texts: []string{b.next(t, withoutPC)}})
	p.types("Type a number: ", "1")
	p.types(passwordPrompt, testPassword)
	p.types("This is not the password", "")
	p.types(passwordPrompt, "my new password")
	if g := answer1(t, c); g.err != nil {
		t.Fatal(g.err)
	}
}

func TestAPasskeyOverSSHSaysWhereElse(t *testing.T) {
	p := sit(t)
	b := newBook(&contract.MachineYes{Kind: contract.YesPasskey, ID: "id", Key: "key"})
	a := terminalAsker(t, p, t.TempDir(), b)
	_, err := a.Yes(t.Context(), contract.PurposeList, b.next(t, withoutPC))
	if a.CanSay() || err == nil || !strings.Contains(err.Error(), "needs its screen. Say it there, or on My PC.") {
		t.Fatal(err)
	}
}
