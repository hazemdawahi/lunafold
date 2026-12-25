package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/profiles"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/kept"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/restore"
)

const (
	backUsage = "back [--watch | --json | --undo]"
	// backEvery is how often the screen asks the daemon, backStarts how long it waits for one that was just started (the
	// end of a join), and backLost for one that is gone.
	backEvery   = contract.RestoreScreenMs * time.Millisecond
	backStarts  = contract.DaemonStartingMs * time.Millisecond
	backLost    = contract.DaemonGoneMs * time.Millisecond
	nothingBack = "There is nothing to bring back."
)

// runBack is `lunafold back`: what is back on a computer that joined, once, or with --watch until the owner's work is here
// and Enter goes on with his last session (state.md §13.8).
func runBack(ctx context.Context, e *Env, args []string) error {
	f, pos, err := flags(args)
	if err != nil {
		return err
	}
	if err := onlyFlags(f, "watch", "json", "undo"); err != nil {
		return err
	}
	if len(pos) != 0 || len(f) > 1 {
		return usageError{"one of --watch, --json and --undo, or none"}
	}
	if _, ok := f["undo"]; ok {
		return undoBack(e)
	}
	if _, ok := f["watch"]; ok {
		return watchBack(ctx, e)
	}
	b, err := e.askBack(ctx)
	if err != nil {
		return err
	}
	if _, ok := f["json"]; ok {
		return e.printJSON(struct {
			Restore *contract.RestoreReport `json:"restore"`
		}{b.Restore})
	}
	if b.Facts == nil {
		e.printf("%s\n", nothingBack)
		return nil
	}
	e.printBack(*b.Facts)
	return nil
}

func (e *Env) askBack(ctx context.Context) (control.Back, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	return e.client().Back(ctx)
}

// printBack prints the view once, for a command that ends after it.
func (e *Env) printBack(f restore.Facts) {
	v := restore.Look(f, restore.View{})
	v.Still = true
	for _, l := range v.Lines(e.width(), e.color()) {
		e.printf("%s\n", l)
	}
}

// width is how wide the terminal is; 0 for none.
func (e *Env) width() int {
	if e.columns != nil {
		return e.columns()
	}
	return terminalColumns(e.Stdout)
}

func (e *Env) color() bool { return e.Live && e.getenv("NO_COLOR") == "" && e.getenv("TERM") != "dumb" }

// screen is the part of a terminal that is written again and again.
type screen struct {
	e     *Env
	still bool     // no line can be written again
	shown []string // without colour
	extra int      // lines that the owner's Enter added
}

func (s *screen) show(plain, colored []string) {
	if slices.Equal(plain, s.shown) && s.extra == 0 {
		return
	}
	if rows := s.rows(); rows > 0 && !s.still {
		s.e.printf("\r\x1b[%dA\x1b[J", rows)
	}
	s.e.printf("%s\n", strings.Join(colored, "\n"))
	s.shown, s.extra = plain, 0
}

// rows is how many rows the last lines take now: a terminal that got narrower breaks them.
func (s *screen) rows() int {
	rows, width := s.extra, max(s.e.width(), 1)
	for _, l := range s.shown {
		rows += max(1, (textWidth(l)+width-1)/width)
	}
	return rows
}

// watchBack shows the view until the owner's work is here, and goes on with his last session at Enter. Ctrl+C ends the
// screen alone: the daemon does the work. Without a terminal it writes a line for each news.
func watchBack(ctx context.Context, e *Env) error {
	keys := e.Live && e.Interactive
	scr := &screen{e: e, still: runtime.GOOS == "windows" || e.getenv("TERM") == "dumb"}
	var entered, more chan struct{}
	if keys {
		entered, more = make(chan struct{}), make(chan struct{})
		done := make(chan struct{})
		defer close(done)
		go readEnters(e.Stdin, entered, more, done)
	}
	var v restore.View
	var note string
	draw := func() {
		if !keys {
			return
		}
		plain, colored := v.Lines(e.width(), false), v.Lines(e.width(), e.color())
		if note != "" {
			plain, colored = append(plain, note), append(colored, note)
		}
		scr.show(plain, colored)
	}
	tick := time.NewTicker(backEvery)
	defer tick.Stop()
	var heard time.Time
	began := e.Now()
	for {
		b, err := e.askBack(ctx)
		switch {
		case ctx.Err() != nil:
			return e.leaveBack(keys)
		case err != nil && (heard.IsZero() && e.Now().Sub(began) >= backStarts || !heard.IsZero() && e.Now().Sub(heard) > backLost):
			return err // a daemon that starts again, as after an update, is waited for
		case err != nil:
		case b.Facts == nil && heard.IsZero():
			e.printf("%s\n", nothingBack)
			return nil
		default:
			heard = e.Now()
			if b.Facts == nil { // everything was back, and the daemon started again since
				return nil
			}
			next := restore.Look(*b.Facts, v)
			if line := next.Change(v); !keys && line != "" {
				e.printf("%s\n", line)
			}
			v = next
			draw()
			if v.State >= restore.WorkHere && !(keys && opens(v)) {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return e.leaveBack(keys)
		case <-tick.C:
		case <-entered:
			scr.extra++
			if opens(v) {
				argv, why := e.agentFor(ctx, *v.Facts.Session)
				if why == "" {
					return e.goOn(ctx, *v.Facts.Session, argv)
				}
				note = why
			}
			draw()
			more <- struct{}{}
		}
	}
}

func opens(v restore.View) bool {
	return v.State >= restore.GoOn && v.Facts.Session != nil && v.Facts.Session.Here
}

func (e *Env) leaveBack(keys bool) error {
	if keys {
		e.printf("\nIt goes on by itself. See it again: lunafold back --watch\n")
	}
	return nil
}

// readEnters tells of each line that the owner enters. It reads no byte more, and nothing before the last one was
// answered: what comes after it is for the session.
func readEnters(in io.Reader, entered chan<- struct{}, more, done <-chan struct{}) {
	one := make([]byte, 1)
	for {
		n, err := in.Read(one)
		if n == 1 && one[0] == '\n' {
			select {
			case entered <- struct{}{}:
			case <-done:
				return
			}
			select {
			case <-more:
			case <-done:
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// inTerminal is how an agent goes on with a session in a terminal: the file with its kind in the name puts it into terminals.
type inTerminal struct {
	// program is the one that config.json names; "" for none.
	program func(contract.LaptopConfig) string
	// goOn runs in the session's folder.
	goOn func(ctx context.Context, e *Env, program, session string) error
}

// terminals are the agents that go on in a terminal, by their kinds. The app alone opens the sessions of the others.
var terminals = map[string]inTerminal{}

// agentFor finds the program that goes on with s here. why is one line for the owner when nothing can start now.
func (e *Env) agentFor(ctx context.Context, s restore.Session) (argv []string, why string) {
	if st, err := os.Stat(s.Folder); err != nil || !st.IsDir() {
		return nil, "Its folder is not here: " + restore.Clean(s.Folder)
	}
	i := slices.IndexFunc(contract.AgentProfiles(), func(p contract.AgentProfile) bool { return p.Kind == s.Agent })
	own, ok := terminals[s.Agent]
	if i < 0 || !ok {
		return nil, "This session opens on your phone and in the browser."
	}
	p := contract.AgentProfiles()[i]
	cfg, err := e.loadConfig()
	if err != nil {
		return nil, err.Error()
	}
	if own.program != nil && own.program(cfg) != "" {
		argv = []string{own.program(cfg)}
	} else {
		spaces := func() (out []string) {
			for _, sp := range cfg.Spaces {
				out = append(out, sp.Path)
			}
			return out
		}
		found := profiles.NewScanner(e.getenv("PATH"), spaces, contract.SystemClock).Scan(ctx, []contract.AgentProfile{p})
		if len(found) == 0 {
			install := p.Install.Laptop.Unix
			if w := p.Install.Laptop.Windows; runtime.GOOS == "windows" && w != nil {
				install = *w
			}
			return nil, p.Name + " is not on this computer. Install it, then press Enter: " + install
		}
		argv = []string{found[0].Path}
	}
	limited, cancel := context.WithTimeout(ctx, contract.AgentAuthCheckTimeoutMs*time.Millisecond)
	defer cancel()
	// One that gives no answer starts, and says itself what it needs.
	if st, err := profiles.SignedIn(limited, p, argv, e.Environ); err == nil && !st.OK {
		for _, w := range p.SignIn.Ways {
			if w.Way == "own_login" && slices.Contains(w.On, contract.DeviceLaptop) {
				return nil, p.Name + " is not signed in here. Sign in, then press Enter: " + strings.Join(append([]string{p.Find.Commands[0]}, w.Args...), " ")
			}
		}
	}
	return argv, ""
}

// goOn opens s in its folder.
func (e *Env) goOn(ctx context.Context, s restore.Session, argv []string) error {
	if err := os.Chdir(s.Folder); err != nil {
		return err
	}
	return terminals[s.Agent].goOn(ctx, e, argv[0], s.ID)
}

// runMakers runs a maker's own program in the terminal, and ends as it does. Without a context: Ctrl+C is for the agent.
func (e *Env) runMakers(program string, args ...string) error {
	cmd := exec.Command(program, args...)
	cmd.Env, cmd.Stdin, cmd.Stdout, cmd.Stderr = e.Environ, e.Stdin, e.Stdout, e.Stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exitStatus(max(exit.ExitCode(), 1))
	}
	return err
}

// undoBack puts back what the last change from another computer replaced in an agent's setup here (state.md §13.7).
func undoBack(e *Env) error {
	store := kept.New(filepath.Join(e.paths().Root, "kept"), contract.SystemClock)
	sets, err := store.List()
	if err != nil {
		return err
	}
	if len(sets) == 0 {
		e.printf("Nothing was replaced here.\n")
		return nil
	}
	set := sets[0]
	if err := store.Undo(set); err != nil {
		return err
	}
	files := fmt.Sprintf("%d files are", len(set.Items))
	if len(set.Items) == 1 {
		files = "1 file is"
	}
	e.printf("%s back as before the change from %s on %s:\n", files, restore.Clean(set.From), set.At.Local().Format("January 2 at 15:04"))
	for _, it := range set.Items {
		e.printf("  %s\n", restore.Clean(it.DevicePath))
	}
	return nil
}
