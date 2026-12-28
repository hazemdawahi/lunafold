package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/handover"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/tools"
)

const (
	stopUsage  = "stop <server> [--now] [--yes]"
	startUsage = "start [name]"
	// exitInterrupted is what a shell expects after Ctrl-C (128 + SIGINT).
	exitInterrupted = 130
)

// powerMachine is a server of the owner's as `lunafold stop` and `lunafold start` see it.
type powerMachine struct {
	ID, Name string
	// Power is nil from an older router, and while the server has not said what it is: one with an older Lunafold.
	Power *contract.MachinePower
	// Away: the router has no connection to it now. New: it never had one, since the server is still being added.
	Away, New bool
	// NoRoom: the router has no room for the files that the server kept when it went off.
	NoRoom bool
	// GPU is how far the setup of its graphics card is; nil without one.
	GPU *contract.GPUReport
}

// powerHub is what the two commands need of the router and of this computer's daemon.
type powerHub interface {
	Machines(ctx context.Context) ([]powerMachine, error)
	// Stop and Start return a *contract.Error of the router as it is.
	Stop(ctx context.Context, id string, r contract.PowerStopRequest) error
	Start(ctx context.Context, id string) error
	// Ask returns the server as its provider names it when only the owner can say whether it is his (power.md §13); nil once
	// this computer has adopted it. A contract.PowerError says why neither can be known.
	Ask(ctx context.Context, id string) (*powerAt, error)
	// Confirm is the owner's yes to what Ask showed. It returns once the router knows that this computer has adopted the
	// server.
	Confirm(ctx context.Context, id string, saw powerAt) error
	// Running are the commands that run on the owner's machines, the newest first; none when nobody can say.
	Running(ctx context.Context) []contract.JobView
}

// powerAt is a server at its provider. Place, its id and region, tells it from another one of the same name.
type powerAt struct{ Name, Place string }

// powerIO is the terminal of the two commands.
type powerIO struct {
	Out, Err io.Writer
	// Live: Out is a terminal, where a line can be written again.
	Live bool
	// Ask puts a question; nil without a terminal: then nothing is answered for the owner.
	Ask func(question string) (string, error)
	// Every is the time between two looks at the router.
	Every time.Duration
}

// runStop is `lunafold stop <server> [--now] [--yes]` (power.md §11). It follows the stop until it ends. --now cuts the
// replies that run. --yes agrees to the end of programs and of what is on local disks; whose server it is, and files that
// could not be saved, it never answers.
func runStop(ctx context.Context, h powerHub, io powerIO, args []string) int {
	f, pos, err := flags(args)
	if err == nil {
		err = onlyFlags(f, "now", "yes")
	}
	if len(pos) > 1 { // a name with a blank in it, without quotes
		pos = []string{strings.Join(pos, " ")}
	}
	r, m, code := pickServer(ctx, h, io, contract.PowerStop, stopUsage, pos, err)
	if r == nil {
		return code
	}
	_, now := f["now"]
	_, yes := f["yes"]
	return r.stop(m, contract.PowerStopRequest{Now: now, EraseOK: yes, EndPrograms: yes})
}

// runStart is `lunafold start [name]` (power.md §12). It follows the start until the server is there.
func runStart(ctx context.Context, h powerHub, io powerIO, args []string) int {
	f, pos, err := flags(args)
	if err == nil {
		err = onlyFlags(f)
	}
	r, m, code := pickServer(ctx, h, io, contract.PowerStart, startUsage, pos, err)
	if r == nil {
		return code
	}
	return r.start(m)
}

// powerRun is one run of `lunafold stop` or `lunafold start`.
type powerRun struct {
	ctx  context.Context
	h    powerHub
	io   powerIO
	verb contract.PowerAction
	id   string
	// name is the server's, arg the same as an argument of a command.
	name, arg string
	// shown is the line that stands there now.
	shown string
	// sent: the router may have the stop or the start.
	sent bool
	// hinted: the owner knows how to cut the replies, or did it.
	hinted bool
	// noRoom is powerMachine.NoRoom of the last look.
	noRoom bool
}

// pickServer finds the server that the owner names, and for a start also the only one. Without one the run is nil, and the code
// says how it ends.
func pickServer(ctx context.Context, h powerHub, io powerIO, verb contract.PowerAction, usage string, pos []string, err error) (*powerRun, powerMachine, int) {
	none := func(code int, format string, a ...any) (*powerRun, powerMachine, int) {
		fmt.Fprintf(io.Err, format+"\n", a...)
		return nil, powerMachine{}, code
	}
	if err == nil && len(pos) > 1 {
		err = usageError{"expected one name; put a name with spaces in quotes"}
	}
	if err != nil {
		return none(exitUsage, "lunafold: %s\nusage: lunafold %s", err, usage)
	}
	list, err := h.Machines(ctx)
	if ctx.Err() != nil {
		return none(exitInterrupted, "Nothing changed.")
	}
	if err != nil {
		return none(exitError, "lunafold: %s", message(err))
	}
	// orCommand names the way to end a command, for who takes `lunafold stop` for that.
	orCommand := func() string {
		if verb != contract.PowerStop {
			return ""
		}
		run := h.Running(ctx)
		if len(pos) > 0 && !strings.HasPrefix(pos[0], contract.IDPrefixJob) {
			run = slices.DeleteFunc(run, func(j contract.JobView) bool { return !strings.Contains(j.Name, pos[0]) })
		}
		if len(run) == 0 {
			return ""
		}
		return "\nA command: lunafold jobs stop " + commandArg(run[0])
	}
	if len(list) == 0 {
		return none(exitError, "No server is connected yet. Connect one: %s%s", contract.SetupCommand("add user@server"), orCommand())
	}
	var names []string
	for _, m := range list {
		names = append(names, shownText(m.Name))
	}
	if verb == contract.PowerStop && len(pos) == 0 {
		yours := ""
		if len(names) > 1 {
			yours = "\nYours: " + strings.Join(names, ", ")
		}
		return none(exitUsage, "Which one? A server: lunafold stop %s%s%s", asArg(names[0]), yours, orCommand())
	}
	found := list
	if len(pos) == 1 {
		found = nil
		for _, same := range []func(m powerMachine) bool{
			func(m powerMachine) bool { return m.Name == pos[0] || m.ID == pos[0] },
			func(m powerMachine) bool { return strings.EqualFold(m.Name, pos[0]) },
		} {
			if len(found) == 0 {
				found = slices.DeleteFunc(slices.Clone(list), func(m powerMachine) bool { return !same(m) })
			}
		}
	}
	switch {
	case len(found) == 0:
		return none(exitError, "No server is called %s. Yours: %s%s", shownText(pos[0]), strings.Join(names, ", "), orCommand())
	case len(found) > 1 && len(pos) == 0:
		return none(exitUsage, "Which server? Say its name: lunafold %s %s\nYours: %s", verb, asArg(names[0]), strings.Join(names, ", "))
	case len(found) > 1:
		var ids []string
		for _, m := range found {
			ids = append(ids, m.ID)
		}
		return none(exitUsage, "More than one server is called %s. Use its id: %s", shownText(pos[0]), strings.Join(ids, ", "))
	}
	m := found[0]
	name := shownText(m.Name)
	if m.New {
		return none(exitError, "%s has not connected yet.", name)
	}
	if m.Power == nil {
		return none(exitError, "Your hub or the Lunafold on %s is older than this command, so it cannot %s it. Update them: %s", name, verb, contract.SetupCommand("init"))
	}
	return &powerRun{ctx: ctx, h: h, io: io, verb: verb, id: m.ID, name: name, arg: asArg(name), noRoom: m.NoRoom}, m, exitOK
}

func (r *powerRun) stop(m powerMachine, req contract.PowerStopRequest) int {
	p := m.Power
	r.hinted = req.Now
	switch {
	case p.State == contract.MachinePowerOff:
		r.say("%s is already off.", r.name)
		r.after(p)
		return exitOK
	case p.NoPlan != "" && p.State != contract.MachinePowerStopping:
		return r.fail("%s", staysOn(p))
	case p.State == contract.MachinePowerOn && m.Away:
		return r.fail("%s", r.noConnection())
	}
	if code := r.adopt(p); code != exitOK {
		return code
	}
	if code := r.badKernel(m); code != exitOK {
		return code
	}
	for {
		if asks(p, req) != nil {
			if code := r.agree(p, &req); code != exitOK {
				return code
			}
		}
		r.sent = true
		err := r.h.Stop(r.ctx, r.id, req)
		if err != nil {
			// Something came up since the last look: the same question, with what the router knows now.
			if next := askedAgain(p, err); next != nil && asks(next, req) != nil {
				p = next
				continue
			}
			return r.refused(p, err)
		}
		end, code := r.follow()
		if end == nil {
			return code
		}
		switch p = end; p.State {
		case contract.MachinePowerOff:
			r.say("%s is off.", r.name)
			r.after(p)
			return exitOK
		case contract.MachinePowerNotStarted: // the start before this stop
			return r.notStarted(p)
		case contract.MachinePowerNotStopped:
			fmt.Fprintf(r.io.Err, "%s is still on. %s\n", r.name, r.why(p, p.Result))
			if asks(p, req) == nil {
				return exitError
			}
		default:
			return r.fail("%s is still on: the stop was taken back.", r.name)
		}
	}
}

func (r *powerRun) start(m powerMachine) int {
	p := m.Power
	on := p.State == contract.MachinePowerOn || p.State == contract.MachinePowerNotStopped
	switch {
	case on && !m.Away:
		r.say("%s is already on.", r.name)
		return exitOK
	case p.NoPlan != "" && p.State != contract.MachinePowerStarting && p.State != contract.MachinePowerStopping:
		return r.fail("Lunafold cannot start %s. Start it %s.", r.name, byHand(p.Provider))
	}
	if code := r.adopt(p); code != exitOK {
		return code
	}
	r.sent = true
	if err := r.h.Start(r.ctx, r.id); err != nil {
		return r.refused(p, err)
	}
	end, code := r.follow()
	if end == nil {
		return code
	}
	switch end.State {
	case contract.MachinePowerOff:
		return r.fail("%s is off again: somebody stopped it.", r.name)
	case contract.MachinePowerNotStarted:
		return r.notStarted(end)
	}
	r.say("%s is on.", r.name)
	return exitOK
}

// badKernel asks before the stop of a server whose next start boots a Linux that is not whole (power.md §12.3): it can stay
// away then, so --yes does not answer this.
func (r *powerRun) badKernel(m powerMachine) int {
	if m.GPU == nil || m.GPU.Reason != "next_kernel_incomplete" || m.Power.State == contract.MachinePowerStopping {
		return exitOK
	}
	fmt.Fprintln(r.io.Err, m.GPU.Line)
	if r.io.Ask == nil {
		return r.fail("Nothing was stopped. Run lunafold stop %s in a terminal to stop it all the same.", r.arg)
	}
	return r.yes(fmt.Sprintf("Stop %s all the same? [y/N] ", r.name))
}

const itMayRun = "It may be running."

// notStarted ends the command after a start that did not bring the server online. It can run all the same, and cost money.
func (r *powerRun) notStarted(p *contract.MachinePower) int {
	words := r.why(p, p.Result)
	if e := p.Result; p.MayRun && e != nil && e.Class != contract.PowerNoCapacity && e.Class != contract.PowerNotFound && !strings.HasSuffix(words, itMayRun) {
		words += " " + itMayRun
	}
	if p.Can.Stop {
		words += " To stop it: lunafold stop " + r.arg
	}
	return r.fail("%s did not come online. %s", r.name, words)
}

// adopt settles once whose server it is (power.md §13). Only the owner, in this terminal, can say it.
func (r *powerRun) adopt(p *contract.MachinePower) int {
	if p.NoPlan != "" { // a restart that goes on: there is nothing to adopt
		return exitOK
	}
	at, err := r.h.Ask(r.ctx, r.id)
	if err == nil && at != nil {
		called := fmt.Sprintf("At %s this server is called %s (%s).", placeOf(p.Provider), shownText(at.Name), shownText(at.Place))
		if r.io.Ask == nil {
			return r.fail("%s Run lunafold %s %s in a terminal to say that it is yours.", called, r.verb, r.arg)
		}
		if code := r.yes(fmt.Sprintf("%s Is that %s? [y/N] ", called, r.name)); code != exitOK {
			return code
		}
		err = r.h.Confirm(r.ctx, r.id, *at)
	}
	if err != nil {
		return r.refused(p, err)
	}
	return exitOK
}

// powerAsk is one thing that a stop ends and that the owner agrees to.
type powerAsk struct {
	lines []string
	agree func(r *contract.PowerStopRequest)
	// lost: files that could not be saved, which --yes never covers.
	lost bool
}

// asks returns what the owner has not agreed to yet; nil for nothing.
func asks(p *contract.MachinePower, req contract.PowerStopRequest) []powerAsk {
	var out []powerAsk
	if len(p.Programs) > 0 && !req.EndPrograms {
		lines := []string{"These programs end:"}
		for _, x := range p.Programs {
			if line := "  " + shownText(x.Name); !slices.Contains(lines, line) {
				lines = append(lines, line)
			}
		}
		if len(lines) == 2 {
			lines[0] = "This program ends:"
		}
		out = append(out, powerAsk{lines: lines, agree: func(r *contract.PowerStopRequest) { r.EndPrograms = true }})
	}
	if p.Erases != "" && !req.EraseOK {
		text := contract.PowerTable.Erases.Yes
		if p.Erases != contract.LocalDisksYes {
			text = contract.PowerTable.Erases.Unknown
		}
		out = append(out, powerAsk{lines: []string{text, "Synced files are saved first. What does not sync is lost."},
			agree: func(r *contract.PowerStopRequest) { r.EraseOK = true }})
	}
	if left := lostFiles(p); left != nil && left.Digest != req.LoseLeft {
		lines := []string{countLeft(left) + " could not be saved and would be lost:"}
		for _, n := range left.Names {
			if isFolder(n) {
				n = "what is new in " + n
			}
			lines = append(lines, "  "+shownText(n))
		}
		if more := left.Files - int64(len(left.Names)); more > 0 {
			lines = append(lines, fmt.Sprintf("  and %d more", more))
		}
		out = append(out, powerAsk{lines: lines, lost: true, agree: func(r *contract.PowerStopRequest) { r.LoseLeft = left.Digest }})
	}
	return out
}

// lostFiles are the files that ended a stop because its disks are erased (power.md §11.3); nil for none.
func lostFiles(p *contract.MachinePower) *contract.PowerLeft {
	if p.State == contract.MachinePowerNotStopped && p.Result != nil && p.Result.Class == contract.PowerWouldErase && p.Left != nil && p.Left.Digest != "" {
		return p.Left
	}
	return nil
}

// agree asks one question for all that a stop ends.
func (r *powerRun) agree(p *contract.MachinePower, req *contract.PowerStopRequest) int {
	all := asks(p, *req)
	lost := false
	for _, a := range all {
		fmt.Fprintln(r.io.Err, strings.Join(a.lines, "\n"))
		lost = lost || a.lost
		if a.lost && r.noRoom {
			fmt.Fprintln(r.io.Err, "Your hub has no room for them.")
		}
	}
	switch {
	case r.io.Ask == nil && lost:
		return r.fail("Nothing was stopped. Run lunafold stop %s in a terminal to stop it without them.", r.arg)
	case r.io.Ask == nil:
		return r.fail("Nothing was stopped. To agree, run: lunafold stop %s --yes", r.arg)
	}
	how := ""
	if lost {
		how = " without them"
	}
	if code := r.yes(fmt.Sprintf("Stop %s%s? [y/N] ", r.name, how)); code != exitOK {
		return code
	}
	for _, a := range all {
		a.agree(req)
	}
	return exitOK
}

// yes puts a question. exitOK is a yes; everything else changed nothing.
func (r *powerRun) yes(question string) int {
	type answer struct {
		text string
		err  error
	}
	got := make(chan answer, 1)
	go func() { // a read of the terminal does not end with ctx
		text, err := r.io.Ask(question)
		got <- answer{text, err}
	}()
	select {
	case <-r.ctx.Done():
		fmt.Fprintln(r.io.Err, "\nNothing changed.")
		return exitInterrupted
	case a := <-got:
		if text := strings.ToLower(strings.TrimSpace(a.text)); a.err == nil && (text == "y" || text == "yes") {
			return exitOK
		}
		return r.fail("Nothing changed.")
	}
}

// askedAgain is p with what a refused stop names (power.md §14); nil for another error.
func askedAgain(p *contract.MachinePower, err error) *contract.MachinePower {
	var ce *contract.Error
	if !errors.As(err, &ce) {
		return nil
	}
	next := *p
	switch raw, _ := json.Marshal(ce.Details); ce.Code {
	case contract.CodeMachineBusy:
		var d struct {
			Programs []contract.PowerProgram `json:"programs"`
		}
		if json.Unmarshal(raw, &d) != nil {
			return nil
		}
		next.Programs = d.Programs
	case contract.CodeWouldErase:
		var d struct {
			Erases contract.LocalDisks `json:"erases"`
		}
		if json.Unmarshal(raw, &d) != nil || d.Erases == "" {
			d.Erases = contract.LocalDisksUnknown
		}
		next.Erases = d.Erases
	default:
		return nil
	}
	return &next
}

// follow shows how far the server is until it neither stops nor starts any more. Without an end the power is nil, and the
// code says how the command ends; what goes on at the router goes on.
func (r *powerRun) follow() (*contract.MachinePower, int) {
	for {
		list, err := r.h.Machines(r.ctx)
		if r.ctx.Err() != nil {
			return nil, r.leave()
		}
		at := slices.IndexFunc(list, func(m powerMachine) bool { return m.ID == r.id })
		switch {
		case err != nil:
			r.show("No answer from your hub, trying again")
		case at < 0 || list[at].Power == nil:
			return nil, r.fail("%s is not in your list any more.", r.name)
		default:
			p := list[at].Power
			r.noRoom = list[at].NoRoom
			if p.State != contract.MachinePowerStopping && p.State != contract.MachinePowerStarting {
				return p, exitOK
			}
			if p.Step == "reply" && len(p.WaitsFor) > 0 && !r.hinted && r.verb == contract.PowerStop {
				r.hinted = true
				r.say("It finishes its replies first. To cut them: lunafold stop %s --now", r.arg)
			}
			r.show(r.progress(p))
		}
		select {
		case <-r.ctx.Done():
			return nil, r.leave()
		case <-time.After(r.io.Every):
		}
	}
}

// leave ends the command and nothing else.
func (r *powerRun) leave() int {
	doing := "stopping"
	if r.verb == contract.PowerStart {
		doing = "starting"
	}
	r.clear()
	fmt.Fprintf(r.io.Err, "%s goes on %s. To watch it again: lunafold %s %s\n", r.name, doing, r.verb, r.arg)
	return exitInterrupted
}

// progress is the one line while a server stops or starts: "Stopping build-box: 214 files left".
func (r *powerRun) progress(p *contract.MachinePower) string {
	doing, what := "Stopping", "saving everything"
	switch {
	case p.State == contract.MachinePowerStarting:
		doing, what = "Starting", "waiting until it is online"
		if p.Next == contract.PowerStop {
			what = "it goes off again after that"
		}
	case p.Step == "going_off":
		what = "going off"
		if p.Next == contract.PowerStart {
			what = "going off, then it starts again"
		}
	case p.Step == "reply":
		switch n := len(p.WaitsFor); n {
		case 0:
			what = "finishing"
		case 1:
			what = "waiting for 1 reply"
		default:
			what = fmt.Sprintf("waiting for %d replies", n)
		}
	case p.Left != nil && p.Left.Files > 0:
		what = countFiles(p.Left.Files) + " left"
	}
	if p.Restarting {
		doing = "Restarting"
	}
	return fmt.Sprintf("%s %s: %s", doing, r.name, what)
}

// show writes the line again; where that cannot be done, each new one once.
func (r *powerRun) show(line string) {
	if line == r.shown {
		return
	}
	before := len(r.shown)
	r.shown = line
	if r.io.Live {
		fmt.Fprint(r.io.Out, "\r"+line+strings.Repeat(" ", max(0, before-len(line))))
		return
	}
	fmt.Fprintln(r.io.Out, line)
}

// clear takes the line away, for what comes after it.
func (r *powerRun) clear() {
	if r.io.Live && r.shown != "" {
		fmt.Fprint(r.io.Out, "\r"+strings.Repeat(" ", len(r.shown))+"\r")
	}
	r.shown = ""
}

func (r *powerRun) say(format string, a ...any) {
	r.clear()
	fmt.Fprintf(r.io.Out, format+"\n", a...)
}

func (r *powerRun) fail(format string, a ...any) int {
	r.clear()
	fmt.Fprintf(r.io.Err, format+"\n", a...)
	return exitError
}

// after says what a server that is off keeps, and what it costs: the provider's sentence, or nothing at home.
func (r *powerRun) after(p *contract.MachinePower) {
	if p.Left != nil && p.Left.Files > 0 {
		wait, until := "wait", "for its next start"
		if r.noRoom {
			wait, until = "stay", "until your hub has room"
		}
		some := countLeft(p.Left)
		if some == "1 file" {
			wait += "s"
			if len(p.Left.Names) == 1 {
				some = shownText(p.Left.Names[0])
			}
		}
		r.say("%s %s on it %s.", some, wait, until)
	}
	if row, ok := contract.PowerProviderOf(p.Provider); ok && row.Stopped != "" {
		r.say("%s", row.Stopped)
	}
}

// refused is an error of the router, or of this computer's own look at the server.
func (r *powerRun) refused(p *contract.MachinePower, err error) int {
	var pe contract.PowerError
	var ce *contract.Error
	switch {
	case r.ctx.Err() != nil && r.sent:
		return r.leave()
	case r.ctx.Err() != nil:
		r.fail("Nothing changed.")
		return exitInterrupted
	case errors.As(err, &pe):
		return r.fail("%s", r.why(p, &pe))
	case !errors.As(err, &ce):
		return r.fail("lunafold: %s", message(err))
	}
	switch {
	case ce.Code == contract.CodeMachineAlwaysOn && r.verb == contract.PowerStop:
		return r.fail("%s", staysOn(p))
	case ce.Code == contract.CodeMachineAlwaysOn:
		return r.fail("Lunafold cannot start %s. Start it %s.", r.name, byHand(p.Provider))
	case ce.Code == contract.CodeInvalidState && r.verb == contract.PowerStop && ce.Details["state"] != "no_way":
		return r.fail("%s", r.noConnection())
	case ce.Code == contract.CodeInvalidState:
		return r.fail("This computer cannot %s %s right now. Try again in a minute, or use the app.", r.verb, r.name)
	}
	return r.fail("lunafold: %s", message(err))
}

func (r *powerRun) noConnection() string {
	return fmt.Sprintf("There is no connection to %s, so nothing on it can be saved. It was not stopped.", r.name)
}

// why says for each class of a result in one sentence what happened, and the one way on.
func (r *powerRun) why(p *contract.MachinePower, e *contract.PowerError) string {
	at := placeOf(p.Provider)
	row, _ := contract.PowerProviderOf(p.Provider)
	if e == nil {
		return "Something went wrong. Try again."
	}
	look := e != p.Result // this computer's own, before anything was sent
	notStarted := !look && p.State == contract.MachinePowerNotStarted
	again := "Try again."
	if p.MayRun {
		again = itMayRun
	}
	switch e.Class {
	case contract.PowerBusy:
		if len(p.Programs) > 0 && p.State == contract.MachinePowerNotStopped {
			return "Programs still run on it."
		}
		return "Something is still busy with it. Try again in a minute."
	case contract.PowerNotSignedIn:
		return fmt.Sprintf("This computer is not signed in to %s. Sign in there, then try again.", at)
	case contract.PowerNotAllowed:
		return fmt.Sprintf("Your sign-in at %s may not do this. Use one that may, then try again.", at)
	case contract.PowerNotFound:
		return fmt.Sprintf("There is no such server at %s any more. Remove it in the app.", at)
	case contract.PowerNotTagged:
		return "Its tag is gone. Remove this server in the app, then connect it again: " + contract.SetupCommand("add user@server")
	case contract.PowerNoCapacity:
		return fmt.Sprintf("There is no room for it at %s now. Try again later.", at)
	case contract.PowerProtected:
		return fmt.Sprintf("It is protected at %s. Take that off there, then try again.", at)
	case contract.PowerWouldErase:
		if lostFiles(p) != nil {
			return "A stop erases its disks, and some files are not saved."
		}
		return fmt.Sprintf("A stop erases its local disks. To agree, run: lunafold stop %s", r.arg)
	case contract.PowerTooManyRights:
		return "Its start key could do too much. Allow a new one in the app."
	case contract.PowerNotAdopted:
		return fmt.Sprintf("This computer does not know it yet. Run lunafold %s %s in a terminal.", r.verb, r.arg)
	case contract.PowerNoTool:
		if row.Tool == "" {
			return "This computer has no tool for it. Try another computer."
		}
		return fmt.Sprintf("This computer needs the %s tool. Install it, sign in, then try again.", row.Tool)
	case contract.PowerNoWay:
		return fmt.Sprintf("Lunafold cannot do this with this server. Do it %s.", byHand(p.Provider))
	case contract.PowerUnreachable:
		switch {
		case p.Provider == contract.HostHome && (notStarted || look):
			return "Connect this computer to the server's own network, then try again."
		case notStarted:
			return "There was no answer. " + again
		}
		return "There was no answer. Check the connection, then try again."
	case contract.PowerOK, contract.PowerAlready, contract.PowerTimeout:
		switch {
		case look:
			return "That took too long. Try again."
		case notStarted:
			return again
		}
		return "It did not go off in time. Try again."
	}
	if text := shownText(e.Message); text != "" {
		return "The answer was: " + text
	}
	return "Something went wrong. Try again."
}

// staysOn says why a server has no stop (power.md §4).
func staysOn(p *contract.MachinePower) string {
	at := placeOf(p.Provider)
	switch p.NoPlan {
	case contract.NoPlanGrouped:
		return fmt.Sprintf("Its group at %s would replace it, so it stays on.", at)
	case contract.NoPlanSystemDisk:
		return "Stopping it would erase its whole system, so it stays on."
	case contract.NoPlanNoReturn:
		return "Lunafold would not come back after a stop, so it stays on."
	case contract.NoPlanIDs:
		return fmt.Sprintf("Lunafold could not read which server it is at %s, so it stays on.", at)
	case contract.NoPlanWiFi:
		return "Nothing wakes it over Wi-Fi, so it stays on. Connect it with a cable."
	case contract.NoPlanWake:
		return "Its network card cannot wake it, so it stays on."
	case contract.NoPlanNotSeen:
		return "No computer in its own network has connected it, so it stays on. Connect it again from there: npx lunafold add user@server"
	}
	return "Lunafold cannot start this server again, so it stays on."
}

// placeOf names the provider in a sentence: "AWS", "home", or "your provider" where Lunafold does not know it.
func placeOf(p contract.HostProvider) string {
	switch row, ok := contract.PowerProviderOf(p); {
	case !ok:
		return "your provider"
	case p == contract.HostHome:
		return "home"
	default:
		return row.Name
	}
}

// byHand says where the owner does it himself.
func byHand(p contract.HostProvider) string {
	if _, ok := contract.PowerProviderOf(p); !ok || p == contract.HostHome {
		return "by hand"
	}
	return "at " + placeOf(p)
}

func countFiles(n int64) string {
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", n)
}

// isFolder: the name stands for a folder of which nobody knows which files are not saved (power.md §11.3).
func isFolder(name string) bool { return strings.HasSuffix(name, "/") }

func countLeft(l *contract.PowerLeft) string {
	if slices.ContainsFunc(l.Names, isFolder) {
		return "Some files"
	}
	return countFiles(l.Files)
}

// shownText is a name or a message from elsewhere as one line that cannot steer the terminal.
func shownText(s string) string { return strings.Join(strings.Fields(handover.Clean(s)), " ") }

// commandArg is a job as an argument of a command: its name, or its id when a shell would take the name for something else.
func commandArg(j contract.JobView) string {
	name := shownText(j.Name)
	if words := strings.Fields(name); len(words) == 0 || slices.ContainsFunc(words, func(w string) bool { return !tools.IsPlainWord(w) }) {
		return j.JobID
	}
	return asArg(name)
}

// asArg is a server's name as an argument of a command.
func asArg(name string) string {
	if strings.Contains(name, " ") {
		return `"` + name + `"`
	}
	return name
}
