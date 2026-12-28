package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const name32 = "build-box-in-the-cellar-number-2"

// fakePowerHub plays a list of states, one for each look; the last one stays.
type fakePowerHub struct {
	name   string
	gpu    *contract.GPUReport
	looks  []*contract.MachinePower
	others []powerMachine
	away   bool

	at       *powerAt // what Ask returns until it is confirmed
	askErr   error
	stopErrs []error // for the first stops
	startErr error
	listErrs map[int]error // by the number of the look
	onLook   func(n int)
	running  []contract.JobView

	seen      int
	stops     []contract.PowerStopRequest
	starts    int
	confirmed string
}

func (h *fakePowerHub) Machines(ctx context.Context) ([]powerMachine, error) {
	n := h.seen
	h.seen++
	if h.onLook != nil {
		h.onLook(n)
	}
	if err := h.listErrs[n]; err != nil {
		return nil, err
	}
	if len(h.looks) == 0 {
		return h.others, nil
	}
	return append([]powerMachine{{ID: "dev_1", Name: h.name, Power: h.looks[min(n, len(h.looks)-1)], Away: h.away, GPU: h.gpu}}, h.others...), nil
}

func (h *fakePowerHub) Stop(_ context.Context, id string, r contract.PowerStopRequest) error {
	h.stops = append(h.stops, r)
	if n := len(h.stops); n <= len(h.stopErrs) {
		return h.stopErrs[n-1]
	}
	return nil
}

func (h *fakePowerHub) Start(context.Context, string) error { h.starts++; return h.startErr }

func (h *fakePowerHub) Ask(context.Context, string) (*powerAt, error) { return h.at, h.askErr }

func (h *fakePowerHub) Confirm(_ context.Context, _ string, saw powerAt) error {
	h.confirmed = saw.Name
	return nil
}

func (h *fakePowerHub) Running(context.Context) []contract.JobView { return slices.Clone(h.running) }

type powerCase struct {
	hub     *fakePowerHub
	args    []string // without a word the server's name goes along
	bare    bool     // but not here
	answers []string // of a terminal; nil: there is none
	live    bool
}

// run runs one command and returns its exit code, what it printed, and the questions it put.
func (c powerCase) run(ctx context.Context, cmd func(context.Context, powerHub, powerIO, []string) int) (code int, out, errs string, questions []string) {
	var o, e bytes.Buffer
	if c.hub.name == "" {
		c.hub.name = "build-box"
	}
	tio := powerIO{Out: &o, Err: &e, Live: c.live, Every: time.Microsecond}
	if c.answers != nil {
		tio.Ask = func(q string) (string, error) {
			questions = append(questions, q)
			if len(questions) > len(c.answers) {
				return "", io.EOF
			}
			return c.answers[len(questions)-1], nil
		}
	}
	args := c.args
	if !c.bare && !slices.ContainsFunc(args, func(a string) bool { return !strings.HasPrefix(a, "--") }) {
		args = append([]string{c.hub.name}, args...)
	}
	code = cmd(ctx, c.hub, tio, args)
	return code, o.String(), e.String(), questions
}

func serverPower(state contract.MachinePowerState, change ...func(*contract.MachinePower)) *contract.MachinePower {
	p := &contract.MachinePower{State: state, By: []contract.PowerWay{}, Provider: contract.HostAWS, Key: contract.StartKeyNone}
	for _, f := range change {
		f(p)
	}
	return p
}

func at(h contract.HostProvider) func(*contract.MachinePower) {
	return func(p *contract.MachinePower) { p.Provider = h }
}
func step(s string, waits ...string) func(*contract.MachinePower) {
	return func(p *contract.MachinePower) { p.Step, p.WaitsFor = s, waits }
}
func left(l contract.PowerLeft) func(*contract.MachinePower) {
	return func(p *contract.MachinePower) { p.Left = &l }
}
func result(c contract.PowerClass, text string) func(*contract.MachinePower) {
	return func(p *contract.MachinePower) { p.Result = &contract.PowerError{Class: c, Message: text} }
}
func programs(names ...string) func(*contract.MachinePower) {
	return func(p *contract.MachinePower) {
		for _, n := range names {
			p.Programs = append(p.Programs, contract.PowerProgram{Name: n})
		}
	}
}
func erases(p *contract.MachinePower)     { p.Erases = contract.LocalDisksYes }
func restarting(p *contract.MachinePower) { p.Restarting = true }
func canStop(p *contract.MachinePower)    { p.Can.Stop = true }
func mayRun(p *contract.MachinePower)     { p.MayRun = true }
func next(a contract.PowerAction) func(*contract.MachinePower) {
	return func(p *contract.MachinePower) { p.Next = a }
}

const (
	on         = contract.MachinePowerOn
	stopping   = contract.MachinePowerStopping
	off        = contract.MachinePowerOff
	starting   = contract.MachinePowerStarting
	notStarted = contract.MachinePowerNotStarted
	notStopped = contract.MachinePowerNotStopped

	awsBill = "AWS bills no computing time while it is stopped, only its disks and any fixed address. What you reserved stays billed.\n"
)

func TestStopFollowsUntilItIsOff(t *testing.T) {
	looks := func(p contract.HostProvider) []*contract.MachinePower {
		return []*contract.MachinePower{
			serverPower(on, at(p)), serverPower(stopping, at(p), step("reply", "s1", "s2")), serverPower(stopping, at(p), step("reply", "s1")),
			serverPower(stopping, at(p), step("saving")), serverPower(stopping, at(p), step("saving"), left(contract.PowerLeft{Files: 214})),
			serverPower(stopping, at(p), step("saving"), left(contract.PowerLeft{Files: 214})), serverPower(stopping, at(p), step("saving"), left(contract.PowerLeft{Files: 1})),
			serverPower(stopping, at(p), step("going_off")), serverPower(off, at(p)),
		}
	}
	const lines = "It finishes its replies first. To cut them: lunafold stop build-box --now\n" +
		"Stopping build-box: waiting for 2 replies\nStopping build-box: waiting for 1 reply\nStopping build-box: saving everything\n" +
		"Stopping build-box: 214 files left\nStopping build-box: 1 file left\nStopping build-box: going off\nbuild-box is off.\n"
	for p, bill := range map[contract.HostProvider]string{
		contract.HostAWS:          awsBill,
		contract.HostGCP:          strings.Replace(awsBill, "AWS", "Google Cloud", 1),
		contract.HostAzure:        strings.Replace(awsBill, "AWS", "Azure", 1),
		contract.HostHetzner:      "Hetzner bills this server until you delete it, on or off.\n",
		contract.HostDigitalOcean: "DigitalOcean bills this server until you delete it, on or off.\n",
		contract.HostHome:         "",
	} {
		h := &fakePowerHub{looks: looks(p)}
		code, out, errs, _ := powerCase{hub: h}.run(t.Context(), runStop)
		if code != exitOK || out != lines+bill || errs != "" {
			t.Errorf("%s: exit %d\n%s%s", p, code, out, errs)
		}
		if want := []contract.PowerStopRequest{{}}; !reflect.DeepEqual(h.stops, want) {
			t.Errorf("%s: stops %+v", p, h.stops)
		}
	}
}

func TestStopWritesItsLineAgainInATerminal(t *testing.T) {
	h := &fakePowerHub{name: name32, looks: []*contract.MachinePower{
		serverPower(on, at(contract.HostHome)), serverPower(stopping, at(contract.HostHome), step("saving"), left(contract.PowerLeft{Files: 214})),
		serverPower(stopping, at(contract.HostHome), step("going_off")), serverPower(off, at(contract.HostHome)),
	}}
	code, out, errs, _ := powerCase{hub: h, args: []string{name32}, live: true}.run(t.Context(), runStop)
	first, second := "Stopping "+name32+": 214 files left", "Stopping "+name32+": going off"
	want := "\r" + first + "\r" + second + strings.Repeat(" ", len(first)-len(second)) + "\r" + strings.Repeat(" ", len(second)) + "\r" + name32 + " is off.\n"
	if code != exitOK || out != want || errs != "" {
		t.Errorf("exit %d\n%q\nwant\n%q\n%s", code, out, want, errs)
	}
	if len(first) > 80 {
		t.Errorf("%q does not fit a terminal", first)
	}
}

func TestStopNowCutsTheReplies(t *testing.T) {
	h := &fakePowerHub{looks: []*contract.MachinePower{serverPower(stopping, step("reply", "s1")), serverPower(stopping, step("reply", "s1")), serverPower(off, at(contract.HostHome))}}
	code, out, _, _ := powerCase{hub: h, args: []string{"--now", "BUILD-box"}}.run(t.Context(), runStop)
	if code != exitOK || out != "Stopping build-box: waiting for 1 reply\nbuild-box is off.\n" || !reflect.DeepEqual(h.stops, []contract.PowerStopRequest{{Now: true}}) {
		t.Errorf("exit %d, stops %+v\n%s", code, h.stops, out)
	}
}

// Every state has its words, in both commands.
func TestPowerStates(t *testing.T) {
	r := &powerRun{name: "build-box"}
	for _, c := range []struct {
		p    *contract.MachinePower
		want string
	}{
		{serverPower(stopping, step("reply")), "Stopping build-box: finishing"},
		{serverPower(stopping, step("reply", "s1")), "Stopping build-box: waiting for 1 reply"},
		{serverPower(stopping, step("saving"), restarting), "Restarting build-box: saving everything"},
		{serverPower(stopping, step("going_off"), next(contract.PowerStart)), "Stopping build-box: going off, then it starts again"},
		{serverPower(starting), "Starting build-box: waiting until it is online"},
		{serverPower(starting, next(contract.PowerStop)), "Starting build-box: it goes off again after that"},
		{serverPower(starting, restarting), "Restarting build-box: waiting until it is online"},
	} {
		if got := r.progress(c.p); got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
	for _, c := range []struct {
		name   string
		cmd    func(context.Context, powerHub, powerIO, []string) int
		looks  []*contract.MachinePower
		away   bool
		code   int
		out    string
		errs   string
		orders int
	}{
		{"stop, off already", runStop, []*contract.MachinePower{serverPower(off)}, true, 0, "build-box is already off.\n" + awsBill, "", 0},
		{"stop, no connection", runStop, []*contract.MachinePower{serverPower(on)}, true, 1, "", "There is no connection to build-box, so nothing on it can be saved. It was not stopped.\n", 0},
		{"stop, after a start that reached nothing", runStop, []*contract.MachinePower{serverPower(notStarted), serverPower(off)}, true, 0, "build-box is off.\n" + awsBill, "", 1},
		{"stop, after a start that it did not answer", runStop, []*contract.MachinePower{serverPower(notStarted, canStop), serverPower(stopping, step("going_off")), serverPower(off, at(contract.HostHome))}, true, 0,
			"Stopping build-box: going off\nbuild-box is off.\n", "", 1},
		{"stop, during a start that brings nothing", runStop, []*contract.MachinePower{serverPower(starting), serverPower(starting, next(contract.PowerStop)), serverPower(notStarted, canStop, mayRun, result(contract.PowerTimeout, ""))}, true, 1,
			"Starting build-box: it goes off again after that\n", "build-box did not come online. It may be running. To stop it: lunafold stop build-box\n", 1},
		{"stop, taken back", runStop, []*contract.MachinePower{serverPower(on), serverPower(on)}, false, 1, "", "build-box is still on: the stop was taken back.\n", 1},
		{"stop, off with files", runStop, []*contract.MachinePower{serverPower(on), serverPower(off, at(contract.HostHome), left(contract.PowerLeft{Files: 3}))}, false, 0,
			"build-box is off.\n3 files wait on it for its next start.\n", "", 1},
		{"stop, off with a file", runStop, []*contract.MachinePower{serverPower(on), serverPower(off, at(contract.HostHome), left(contract.PowerLeft{Files: 1, Names: []string{"demo/a"}}))}, false, 0,
			"build-box is off.\ndemo/a waits on it for its next start.\n", "", 1},
		{"stop, off with a folder", runStop, []*contract.MachinePower{serverPower(on), serverPower(off, at(contract.HostHome), left(contract.PowerLeft{Files: 1, Names: []string{"demo/"}}))}, false, 0,
			"build-box is off.\nSome files wait on it for its next start.\n", "", 1},
		{"start", runStart, []*contract.MachinePower{serverPower(off), serverPower(starting), serverPower(on)}, true, 0, "Starting build-box: waiting until it is online\nbuild-box is on.\n", "", 1},
		{"start, on already", runStart, []*contract.MachinePower{serverPower(on)}, false, 0, "build-box is already on.\n", "", 0},
		{"start, not stopped", runStart, []*contract.MachinePower{serverPower(notStopped)}, false, 0, "build-box is already on.\n", "", 0},
		{"start, on but away", runStart, []*contract.MachinePower{serverPower(on), serverPower(starting), serverPower(on)}, true, 0, "Starting build-box: waiting until it is online\nbuild-box is on.\n", "", 1},
		{"start takes a stop back", runStart, []*contract.MachinePower{serverPower(stopping, step("saving")), serverPower(on)}, false, 0, "build-box is on.\n", "", 1},
		{"start after a stop", runStart, []*contract.MachinePower{serverPower(stopping, step("going_off")), serverPower(stopping, step("going_off"), next(contract.PowerStart)), serverPower(starting), serverPower(on)}, false, 0,
			"Stopping build-box: going off, then it starts again\nStarting build-box: waiting until it is online\nbuild-box is on.\n", "", 1},
		{"start, stopped again", runStart, []*contract.MachinePower{serverPower(off), serverPower(starting), serverPower(off)}, true, 1, "Starting build-box: waiting until it is online\n", "build-box is off again: somebody stopped it.\n", 1},
		{"start, not started", runStart, []*contract.MachinePower{serverPower(off), serverPower(notStarted, result(contract.PowerNoCapacity, "Insufficient"))}, true, 1, "",
			"build-box did not come online. There is no room for it at AWS now. Try again later.\n", 1},
		{"start, not started, and it may run", runStart, []*contract.MachinePower{serverPower(off), serverPower(notStarted, canStop, mayRun, result(contract.PowerNotSignedIn, ""))}, true, 1, "",
			"build-box did not come online. This computer is not signed in to AWS. Sign in there, then try again. It may be running. To stop it: lunafold stop build-box\n", 1},
		{"start, not started, and it cannot run", runStart, []*contract.MachinePower{serverPower(off), serverPower(notStarted, mayRun, result(contract.PowerNotFound, ""))}, true, 1, "",
			"build-box did not come online. There is no such server at AWS any more. Remove it in the app.\n", 1},
		{"start, no plan", runStart, []*contract.MachinePower{serverPower(off, func(p *contract.MachinePower) { p.NoPlan = contract.NoPlanIDs })}, true, 1, "", "Lunafold cannot start build-box. Start it at AWS.\n", 0},
		{"start, no plan at home", runStart, []*contract.MachinePower{serverPower(off, at(contract.HostHome), func(p *contract.MachinePower) { p.NoPlan = contract.NoPlanWiFi })}, true, 1, "", "Lunafold cannot start build-box. Start it by hand.\n", 0},
	} {
		h := &fakePowerHub{looks: c.looks, away: c.away}
		code, out, errs, _ := powerCase{hub: h}.run(t.Context(), c.cmd)
		if code != c.code || out != c.out || errs != c.errs || len(h.stops)+h.starts != c.orders {
			t.Errorf("%s: exit %d, %d sent\n%s%s", c.name, code, len(h.stops)+h.starts, out, errs)
		}
	}
}

func TestPowerClasses(t *testing.T) {
	same := func(text string) [3]string { return [3]string{text, text, text} }
	late := [3]string{"It did not go off in time. Try again.", "Try again.", "That took too long. Try again."}
	want := map[contract.PowerClass][3]string{ // how a stop and a start ended, and this computer's own look at the server
		contract.PowerOK:            late,
		contract.PowerAlready:       late,
		contract.PowerTimeout:       late,
		contract.PowerBusy:          same("Something is still busy with it. Try again in a minute."),
		contract.PowerNotSignedIn:   same("This computer is not signed in to AWS. Sign in there, then try again."),
		contract.PowerNotAllowed:    same("Your sign-in at AWS may not do this. Use one that may, then try again."),
		contract.PowerNotFound:      same("There is no such server at AWS any more. Remove it in the app."),
		contract.PowerNotTagged:     same("Its tag is gone. Remove this server in the app, then connect it again: " + contract.SetupCommand("add user@server")),
		contract.PowerNoCapacity:    same("There is no room for it at AWS now. Try again later."),
		contract.PowerProtected:     same("It is protected at AWS. Take that off there, then try again."),
		contract.PowerWouldErase:    same("A stop erases its local disks. To agree, run: lunafold stop build-box"),
		contract.PowerTooManyRights: same("Its start key could do too much. Allow a new one in the app."),
		contract.PowerNotAdopted:    same("This computer does not know it yet. Run lunafold VERB build-box in a terminal."),
		contract.PowerNoTool:        same("This computer needs the aws tool. Install it, sign in, then try again."),
		contract.PowerNoWay:         same("Lunafold cannot do this with this server. Do it at AWS."),
		contract.PowerUnreachable: {"There was no answer. Check the connection, then try again.", "There was no answer. Try again.",
			"There was no answer. Check the connection, then try again."},
		contract.PowerFailed: same("The answer was: Quota X is used up."),
		"from_later":         same("The answer was: Quota X is used up."),
	}
	if len(want) != len(contract.PowerClasses)+1 {
		t.Errorf("%d classes have words, the contract has %d", len(want)-1, len(contract.PowerClasses))
	}
	for class, texts := range want {
		for i, cmd := range []func(context.Context, powerHub, powerIO, []string) int{runStop, runStart} {
			first, last, lead, verb := serverPower(on), serverPower(notStopped, result(class, "Quota X\n is used up.")), "build-box is still on. ", "stop"
			if i == 1 {
				first, last, lead, verb = serverPower(off), serverPower(notStarted, result(class, "Quota X\n is used up.")), "build-box did not come online. ", "start"
			}
			text := func(i int) string { return strings.Replace(texts[i], "VERB", verb, 1) }
			code, _, errs, _ := powerCase{hub: &fakePowerHub{looks: []*contract.MachinePower{first, last}}}.run(t.Context(), cmd)
			if code != exitError || errs != lead+text(i)+"\n" {
				t.Errorf("%s: exit %d, %q", class, code, errs)
			}
			h := &fakePowerHub{looks: []*contract.MachinePower{first}, askErr: contract.PowerError{Class: class, Message: "Quota X is used up."}}
			code, _, errs, _ = powerCase{hub: h}.run(t.Context(), cmd)
			if code != exitError || errs != text(2)+"\n" || len(h.stops)+h.starts != 0 {
				t.Errorf("%s from this computer: exit %d, %q", class, code, errs)
			}
		}
	}
	r := &powerRun{verb: contract.PowerStart}
	for class, want := range map[contract.PowerClass]string{contract.PowerTimeout: "It may be running.", contract.PowerUnreachable: "There was no answer. It may be running."} {
		p := serverPower(notStarted, mayRun, result(class, ""))
		if got := r.why(p, p.Result); got != want {
			t.Errorf("%s, and it may run: %q", class, got)
		}
	}
	home := serverPower(notStarted, at(contract.HostHome), result(contract.PowerUnreachable, ""))
	for _, e := range []*contract.PowerError{home.Result, {Class: contract.PowerUnreachable}} {
		if got := r.why(home, e); got != "Connect this computer to the server's own network, then try again." {
			t.Error(got)
		}
	}
	if got := r.why(home, nil); got != "Something went wrong. Try again." {
		t.Error(got)
	}
}

func TestPowerStaysOn(t *testing.T) {
	for reason, want := range map[contract.NoPlan]string{
		contract.NoPlanProvider:   "Lunafold cannot start this server again, so it stays on.",
		contract.NoPlanGrouped:    "Its group at AWS would replace it, so it stays on.",
		contract.NoPlanSystemDisk: "Stopping it would erase its whole system, so it stays on.",
		contract.NoPlanNoReturn:   "Lunafold would not come back after a stop, so it stays on.",
		contract.NoPlanIDs:        "Lunafold could not read which server it is at AWS, so it stays on.",
		contract.NoPlanWiFi:       "Nothing wakes it over Wi-Fi, so it stays on. Connect it with a cable.",
		contract.NoPlanWake:       "Its network card cannot wake it, so it stays on.",
		contract.NoPlanNotSeen:    "No computer in its own network has connected it, so it stays on. Connect it again from there: npx lunafold add user@server",
	} {
		h := &fakePowerHub{looks: []*contract.MachinePower{serverPower(on, func(p *contract.MachinePower) { p.NoPlan = reason })}}
		code, _, errs, _ := powerCase{hub: h}.run(t.Context(), runStop)
		if code != exitError || errs != want+"\n" || len(h.stops) != 0 {
			t.Errorf("%s: exit %d, %q", reason, code, errs)
		}
	}
}

func TestStopAsksOnceForWhatEnds(t *testing.T) {
	first := serverPower(on, programs("train.py", "tensorboard", "train.py"), erases)
	const lines = "These programs end:\n  train.py\n  tensorboard\nStopping it erases its local disks.\nSynced files are saved first. What does not sync is lost.\n"
	all := contract.PowerStopRequest{EraseOK: true, EndPrograms: true}
	for _, c := range []struct {
		name    string
		args    []string
		answers []string
		code    int
		errs    string
		asked   int
		stops   []contract.PowerStopRequest
	}{
		{"yes", nil, []string{"y"}, 0, lines, 1, []contract.PowerStopRequest{all}},
		{"no", nil, []string{""}, 1, lines + "Nothing changed.\n", 1, nil},
		{"the terminal is gone", nil, []string{}, 1, lines + "Nothing changed.\n", 1, nil},
		{"--yes", []string{"--yes"}, nil, 0, "", 0, []contract.PowerStopRequest{all}},
		{"no terminal", nil, nil, 1, lines + "Nothing was stopped. To agree, run: lunafold stop build-box --yes\n", 0, nil},
	} {
		h := &fakePowerHub{looks: []*contract.MachinePower{first, serverPower(off)}}
		code, _, errs, asked := powerCase{hub: h, args: c.args, answers: c.answers}.run(t.Context(), runStop)
		if code != c.code || errs != c.errs || len(asked) != c.asked || !reflect.DeepEqual(h.stops, c.stops) {
			t.Errorf("%s: exit %d, asked %q, stops %+v\n%s", c.name, code, asked, h.stops, errs)
		}
		if len(asked) == 1 && asked[0] != "Stop build-box? [y/N] " {
			t.Errorf("%s: asked %q", c.name, asked)
		}
	}
}

// What the router names in a refusal is asked too, and a refusal that names nothing new ends the command.
func TestStopAsksForWhatCameUpSince(t *testing.T) {
	busy := contract.NewError(contract.CodeMachineBusy, "")
	busy.Details = map[string]any{"programs": []any{map[string]any{"name": "train.py", "since": float64(1)}}}
	erase := contract.NewError(contract.CodeWouldErase, "")
	erase.Details = map[string]any{"erases": "unknown"}
	h := &fakePowerHub{looks: []*contract.MachinePower{serverPower(on), serverPower(off)}, stopErrs: []error{busy, erase}}
	code, _, errs, asked := powerCase{hub: h, answers: []string{"yes", "Y"}}.run(t.Context(), runStop)
	want := []contract.PowerStopRequest{{}, {EndPrograms: true}, {EndPrograms: true, EraseOK: true}}
	if code != exitOK || len(asked) != 2 || !reflect.DeepEqual(h.stops, want) ||
		errs != "This program ends:\n  train.py\nStopping it erases its local disks, if it has any.\nSynced files are saved first. What does not sync is lost.\n" {
		t.Errorf("exit %d, asked %q, stops %+v\n%s", code, asked, h.stops, errs)
	}

	again := &fakePowerHub{looks: []*contract.MachinePower{serverPower(on)}, stopErrs: []error{busy, busy, busy}}
	if code, _, _, _ := (powerCase{hub: again, args: []string{"--yes"}, answers: []string{"y", "y"}}).run(t.Context(), runStop); code != exitError || len(again.stops) != 1 {
		t.Errorf("exit %d after %d stops", code, len(again.stops))
	}
}

func TestStopNamesTheFilesThatWouldBeLost(t *testing.T) {
	stalled := serverPower(notStopped, erases, result(contract.PowerWouldErase, ""), left(contract.PowerLeft{Files: 3, Names: []string{"demo/big.bin", "demo/a\x1b[2J\nb"}, Digest: "d1"}))
	const lines = "build-box is still on. A stop erases its disks, and some files are not saved.\n" +
		"3 files could not be saved and would be lost:\n  demo/big.bin\n  demo/a b\n  and 1 more\n"
	h := &fakePowerHub{looks: []*contract.MachinePower{serverPower(on, erases), stalled, serverPower(off)}}
	code, _, errs, asked := powerCase{hub: h, args: []string{"--yes"}, answers: []string{"y"}}.run(t.Context(), runStop)
	want := []contract.PowerStopRequest{{EraseOK: true, EndPrograms: true}, {EraseOK: true, EndPrograms: true, LoseLeft: "d1"}}
	if code != exitOK || errs != lines || !reflect.DeepEqual(asked, []string{"Stop build-box without them? [y/N] "}) || !reflect.DeepEqual(h.stops, want) {
		t.Errorf("exit %d, asked %q, stops %+v\n%s", code, asked, h.stops, errs)
	}

	// A folder that nobody could look through counts as one.
	stalled.Left = &contract.PowerLeft{Files: 2, Names: []string{"demo/", "a.txt"}, Digest: "d1"}
	h = &fakePowerHub{looks: []*contract.MachinePower{serverPower(on, erases), stalled}}
	if _, _, errs, _ = (powerCase{hub: h, args: []string{"--yes"}, answers: []string{"n"}}).run(t.Context(), runStop); !strings.Contains(errs, "\nSome files could not be saved and would be lost:\n  what is new in demo/\n  a.txt\n") {
		t.Errorf("a folder: %s", errs)
	}

	stalled.Left = &contract.PowerLeft{Files: 3, Names: []string{"demo/big.bin", "demo/a b"}, Digest: "d1"}
	h = &fakePowerHub{looks: []*contract.MachinePower{serverPower(on, erases), stalled}}
	code, _, errs, _ = powerCase{hub: h, args: []string{"--yes"}}.run(t.Context(), runStop)
	if code != exitError || len(h.stops) != 1 || errs != lines+"Nothing was stopped. Run lunafold stop build-box in a terminal to stop it without them.\n" {
		t.Errorf("without a terminal: exit %d, stops %+v\n%s", code, h.stops, errs)
	}
}

func TestPowerAsksWhoseServerItIs(t *testing.T) {
	for _, c := range []struct {
		name      string
		cmd       func(context.Context, powerHub, powerIO, []string) int
		args      []string
		answers   []string
		code      int
		errs      string
		confirmed string
		orders    int
	}{
		{"yes", runStart, nil, []string{"y"}, 0, "", "web-1\x07", 1},
		{"no", runStart, nil, []string{"n"}, 1, "Nothing changed.\n", "", 0},
		{"no terminal", runStart, nil, nil, 1, "At AWS this server is called web-1 (i-0abc, us-east-1). Run lunafold start build-box in a terminal to say that it is yours.\n", "", 0},
		{"--yes does not answer it", runStop, []string{"--yes"}, nil, 1, "At AWS this server is called web-1 (i-0abc, us-east-1). Run lunafold stop build-box in a terminal to say that it is yours.\n", "", 0},
		{"--yes in a terminal", runStop, []string{"--yes"}, []string{"y"}, 0, "", "web-1\x07", 1},
	} {
		looks := []*contract.MachinePower{serverPower(off), serverPower(on)}
		if len(c.args) > 0 {
			looks = []*contract.MachinePower{serverPower(on), serverPower(off)}
		}
		h := &fakePowerHub{looks: looks, at: &powerAt{"web-1\x07", "i-0abc, us-east-1"}}
		code, _, errs, asked := powerCase{hub: h, args: c.args, answers: c.answers}.run(t.Context(), c.cmd)
		if code != c.code || errs != c.errs || h.confirmed != c.confirmed || len(h.stops)+h.starts != c.orders {
			t.Errorf("%s: exit %d, confirmed %q, sent %d\n%s", c.name, code, h.confirmed, len(h.stops)+h.starts, errs)
		}
		if c.answers != nil && !reflect.DeepEqual(asked, []string{"At AWS this server is called web-1 (i-0abc, us-east-1). Is that build-box? [y/N] "}) {
			t.Errorf("%s: asked %q", c.name, asked)
		}
	}
}

func TestPowerFindsTheServer(t *testing.T) {
	two := []powerMachine{{ID: "dev_2", Name: "gpu box", Power: serverPower(off, at(contract.HostHome))}}
	twins := []powerMachine{{ID: "dev_2", Name: "build-box", Power: serverPower(off, at(contract.HostHome))}}
	job := func(id, name string) contract.JobView {
		return contract.JobView{JobRef: contract.JobRef{JobID: id, Name: name}}
	}
	train, odd := job("job_1", "python train.py"), job("job_2", "python a.py && rm b")
	one := func(running ...contract.JobView) *fakePowerHub {
		return &fakePowerHub{looks: []*contract.MachinePower{serverPower(on)}, running: running}
	}
	for _, c := range []struct {
		name   string
		hub    *fakePowerHub
		args   []string
		code   int
		out    string
		errs   string
		isStop bool
	}{
		{"none", &fakePowerHub{}, nil, 1, "", "No server is connected yet. Connect one: " + contract.SetupCommand("add user@server") + "\n", true},
		{"none, and a command runs", &fakePowerHub{running: []contract.JobView{train}}, nil, 1, "", "No server is connected yet. Connect one: " + contract.SetupCommand("add user@server") + "\nA command: lunafold jobs stop \"python train.py\"\n", true},
		{"a start of the only one, no name", one(), nil, 0, "build-box is already on.\n", "", false},
		{"a start of several, no name", &fakePowerHub{looks: []*contract.MachinePower{serverPower(on)}, others: two}, nil, 2, "", "Which server? Say its name: lunafold start build-box\nYours: build-box, gpu box\n", false},
		// Whoever wants to end a command would turn the only server off.
		{"the only one, no name", one(), nil, 2, "", "Which one? A server: lunafold stop build-box\n", true},
		{"only a flag, and a command runs", one(train, odd), []string{"--yes"}, 2, "", "Which one? A server: lunafold stop build-box\nA command: lunafold jobs stop \"python train.py\"\n", true},
		{"several, no name", &fakePowerHub{looks: []*contract.MachinePower{serverPower(on)}, others: two}, nil, 2, "", "Which one? A server: lunafold stop build-box\nYours: build-box, gpu box\n", true},
		{"a file of a command", one(odd, train), []string{"train.py"}, 1, "", "No server is called train.py. Yours: build-box\nA command: lunafold jobs stop \"python train.py\"\n", true},
		{"a command in two words", one(odd, train), []string{"python", "train.py"}, 1, "", "No server is called python train.py. Yours: build-box\nA command: lunafold jobs stop \"python train.py\"\n", true},
		{"a command that a shell takes apart", one(odd, train), []string{"a.py"}, 1, "", "No server is called a.py. Yours: build-box\nA command: lunafold jobs stop job_2\n", true},
		{"half an id", one(train), []string{"job_01kd3v"}, 1, "", "No server is called job_01kd3v. Yours: build-box\nA command: lunafold jobs stop \"python train.py\"\n", true},
		{"a server's name with a fault, and a command runs", one(train), []string{"build-bx"}, 1, "", "No server is called build-bx. Yours: build-box\n", true},
		{"by name", &fakePowerHub{looks: []*contract.MachinePower{serverPower(on)}, others: two}, []string{"gpu box"}, 0, "gpu box is already off.\n", "", true},
		{"by id", &fakePowerHub{looks: []*contract.MachinePower{serverPower(on)}, others: two}, []string{"dev_2"}, 0, "gpu box is already off.\n", "", true},
		{"no such name", &fakePowerHub{looks: []*contract.MachinePower{serverPower(on)}, others: two}, []string{"web"}, 1, "", "No server is called web. Yours: build-box, gpu box\n", true},
		{"two of one name", &fakePowerHub{looks: []*contract.MachinePower{serverPower(on)}, others: twins}, []string{"build-box"}, 2, "", "More than one server is called build-box. Use its id: dev_1, dev_2\n", true},
		{"by name, without quotes", &fakePowerHub{looks: []*contract.MachinePower{serverPower(on)}, others: two}, []string{"gpu", "box"}, 0, "gpu box is already off.\n", "", true},
		{"two names", &fakePowerHub{}, []string{"gpu", "box"}, 2, "", "lunafold: expected one name; put a name with spaces in quotes\nusage: lunafold start [name]\n", false},
		{"a flag that a stop does not have", &fakePowerHub{}, []string{"--force"}, 2, "", "lunafold: unknown flag --force\nusage: lunafold stop <server> [--now] [--yes]\n", true},
		{"a flag it does not have", &fakePowerHub{}, []string{"--yes"}, 2, "", "lunafold: unknown flag --yes\nusage: lunafold start [name]\n", false},
		{"an older hub", &fakePowerHub{looks: []*contract.MachinePower{nil}}, []string{"build-box"}, 1, "", "Your hub or the Lunafold on build-box is older than this command, so it cannot stop it. Update them: " + contract.SetupCommand("init") + "\n", true},
		{"no answer", &fakePowerHub{listErrs: map[int]error{0: errors.New("no route")}}, nil, 1, "", "lunafold: no route\n", true},
	} {
		cmd := runStart
		if c.isStop {
			cmd = runStop
		}
		code, out, errs, _ := powerCase{hub: c.hub, args: c.args, bare: true}.run(t.Context(), cmd)
		if code != c.code || out != c.out || errs != c.errs || len(c.hub.stops)+c.hub.starts != 0 {
			t.Errorf("%s: exit %d\n%s%s", c.name, code, out, errs)
		}
	}
}

func TestPowerRefusals(t *testing.T) {
	refuse := func(code contract.ErrorCode) error { return contract.NewError(code, "words of the hub") }
	for _, c := range []struct {
		code        contract.ErrorCode
		stop, start string
	}{
		{contract.CodeMachineAlwaysOn, "Lunafold cannot start this server again, so it stays on.", "Lunafold cannot start build-box. Start it at AWS."},
		{contract.CodeInvalidState, "There is no connection to build-box, so nothing on it can be saved. It was not stopped.",
			"This computer cannot start build-box right now. Try again in a minute, or use the app."},
		{contract.CodeForbidden, "lunafold: words of the hub (forbidden)", "lunafold: words of the hub (forbidden)"},
	} {
		if _, _, errs, _ := (powerCase{hub: &fakePowerHub{looks: []*contract.MachinePower{serverPower(on)}, stopErrs: []error{refuse(c.code)}}}).run(t.Context(), runStop); errs != c.stop+"\n" {
			t.Errorf("stop, %s: %q", c.code, errs)
		}
		if _, _, errs, _ := (powerCase{hub: &fakePowerHub{looks: []*contract.MachinePower{serverPower(off)}, startErr: refuse(c.code)}}).run(t.Context(), runStart); errs != c.start+"\n" {
			t.Errorf("start, %s: %q", c.code, errs)
		}
	}
}

func TestStopWithoutAWayFromHere(t *testing.T) {
	err := contract.NewError(contract.CodeInvalidState, "")
	err.Details = map[string]any{"state": "no_way"}
	h := &fakePowerHub{looks: []*contract.MachinePower{serverPower(on)}, stopErrs: []error{err}}
	if _, _, errs, _ := (powerCase{hub: h}).run(t.Context(), runStop); errs != "This computer cannot stop build-box right now. Try again in a minute, or use the app.\n" {
		t.Errorf("%q", errs)
	}
}

func TestStopGoesOnWithoutAnAnswer(t *testing.T) {
	h := &fakePowerHub{looks: []*contract.MachinePower{serverPower(on), serverPower(stopping, step("saving")), serverPower(stopping, step("saving")), serverPower(off, at(contract.HostHome))},
		listErrs: map[int]error{2: errors.New("no route")}}
	code, out, _, _ := powerCase{hub: h}.run(t.Context(), runStop)
	if code != exitOK || out != "Stopping build-box: saving everything\nNo answer from your hub, trying again\nbuild-box is off.\n" {
		t.Errorf("exit %d\n%s", code, out)
	}
	gone := &fakePowerHub{looks: []*contract.MachinePower{serverPower(on), nil}}
	if code, _, errs, _ := (powerCase{hub: gone}).run(t.Context(), runStop); code != exitError || errs != "build-box is not in your list any more.\n" {
		t.Errorf("exit %d, %q", code, errs)
	}
}

func TestPowerCtrlCLeavesItRunning(t *testing.T) {
	for _, c := range []struct {
		cmd   func(context.Context, powerHub, powerIO, []string) int
		looks []*contract.MachinePower
		want  string
	}{
		{runStop, []*contract.MachinePower{serverPower(on), serverPower(stopping, step("saving"))}, "build-box goes on stopping. To watch it again: lunafold stop build-box\n"},
		{runStart, []*contract.MachinePower{serverPower(off), serverPower(starting)}, "build-box goes on starting. To watch it again: lunafold start build-box\n"},
	} {
		ctx, cancel := context.WithCancel(t.Context())
		h := &fakePowerHub{looks: c.looks, onLook: func(n int) {
			if n == 3 {
				cancel()
			}
		}}
		code, _, errs, _ := powerCase{hub: h}.run(ctx, c.cmd)
		if code != exitInterrupted || errs != c.want || len(h.stops)+h.starts != 1 {
			t.Errorf("exit %d, sent %d, %q", code, len(h.stops)+h.starts, errs)
		}
	}

	// At a question nothing was sent yet, and the read of the terminal does not hold the command.
	ctx, cancel := context.WithCancel(t.Context())
	h := &fakePowerHub{name: "build-box", looks: []*contract.MachinePower{serverPower(on, erases)}}
	var out, errs bytes.Buffer
	never := make(chan struct{})
	defer close(never)
	code := runStop(ctx, h, powerIO{Out: &out, Err: &errs, Every: time.Microsecond, Ask: func(string) (string, error) { cancel(); <-never; return "y", nil }}, []string{"build-box"})
	if code != exitInterrupted || len(h.stops) != 0 || !strings.HasSuffix(errs.String(), "\nNothing changed.\n") {
		t.Errorf("exit %d, %d stops, %q", code, len(h.stops), errs.String())
	}
}

// No text speaks of the bill but with the provider's own sentence, and none has a word of the code.
func TestPowerWordsArePlain(t *testing.T) {
	bill := regexp.MustCompile(`(?i)\b(bill|bills|billed|cost|costs|free|pay|money|charge)`)
	code := regexp.MustCompile(`(?i)\b(plan|helper|order|router|lease)\b|\x{2014}|%!`)
	for _, row := range contract.PowerTable.Providers {
		for _, class := range contract.PowerClasses {
			for _, verb := range []contract.PowerAction{contract.PowerStop, contract.PowerStart} {
				for _, state := range []contract.MachinePowerState{off, notStarted, notStopped} {
					looks := []*contract.MachinePower{serverPower(on, at(row.Provider)), serverPower(state, at(row.Provider), erases, programs("train.py"), result(class, ""), left(contract.PowerLeft{Files: 2, Digest: "d"}))}
					cmd := runStop
					if verb == contract.PowerStart {
						looks[0], cmd = serverPower(off, at(row.Provider)), runStart
					}
					_, out, errs, asked := powerCase{hub: &fakePowerHub{name: name32, looks: looks}, answers: []string{"n"}}.run(t.Context(), cmd)
					for line := range strings.Lines(out + errs + strings.Join(asked, "\n")) {
						line = strings.TrimSpace(line)
						if bill.MatchString(line) && line != row.Stopped {
							t.Errorf("%s: %q", row.Provider, line)
						}
						if code.MatchString(line) {
							t.Errorf("%s, %s: %q", row.Provider, class, line)
						}
					}
				}
			}
		}
	}
	for _, p := range []contract.HostProvider{contract.HostHetzner, contract.HostDigitalOcean} {
		_, out, _, _ := powerCase{hub: &fakePowerHub{looks: []*contract.MachinePower{serverPower(on, at(p)), serverPower(off, at(p))}}}.run(t.Context(), runStop)
		if !strings.HasSuffix(out, fmt.Sprintf("%s bills this server until you delete it, on or off.\n", placeOf(p))) {
			t.Errorf("%s: %q", p, out)
		}
	}
}

// A server whose next start boots a Linux that is not whole: the line of the card comes before every other question, and
// --yes does not answer it.
func TestStopAsksBeforeAStartWouldFail(t *testing.T) {
	const line = "Do not restart build-box yet: Linux 6.17.0-9, which starts next, lacks its modules. Until that is repaired, the GPU waits."
	broken := &contract.GPUReport{State: contract.GPUUnavailable, Reason: "next_kernel_incomplete", Maker: "nvidia", Card: "NVIDIA L4", Count: 1, Line: line, At: 1}
	const question = "Stop build-box all the same? [y/N] "
	h := &fakePowerHub{gpu: broken, looks: []*contract.MachinePower{serverPower(on), serverPower(off)}}
	code, _, errs, asked := powerCase{hub: h, args: []string{"--yes"}, answers: []string{"y"}}.run(t.Context(), runStop)
	if code != exitOK || len(h.stops) != 1 || errs != line+"\n" || !reflect.DeepEqual(asked, []string{question}) {
		t.Errorf("a yes: exit %d, stops %+v, asked %q\n%s", code, h.stops, asked, errs)
	}
	h = &fakePowerHub{gpu: broken, looks: []*contract.MachinePower{serverPower(on, programs("train.py"))}}
	if code, _, _, asked = (powerCase{hub: h, answers: []string{"n", "y"}}).run(t.Context(), runStop); code != exitError || len(h.stops) != 0 || !reflect.DeepEqual(asked, []string{question}) {
		t.Errorf("a no: exit %d, stops %+v, asked %q", code, h.stops, asked)
	}
	h = &fakePowerHub{gpu: broken, looks: []*contract.MachinePower{serverPower(on)}}
	if code, _, errs, _ = (powerCase{hub: h, args: []string{"--yes"}}).run(t.Context(), runStop); code != exitError || len(h.stops) != 0 || errs != line+"\nNothing was stopped. Run lunafold stop build-box in a terminal to stop it all the same.\n" {
		t.Errorf("without a terminal: exit %d, stops %+v\n%s", code, h.stops, errs)
	}
	for name, h := range map[string]*fakePowerHub{
		"another trouble with the card": {gpu: &contract.GPUReport{State: contract.GPUUnavailable, Reason: "driver_broken", Line: "x"}, looks: []*contract.MachinePower{serverPower(on), serverPower(off)}},
		"a stop that goes on already":   {gpu: broken, looks: []*contract.MachinePower{serverPower(stopping), serverPower(off)}},
	} {
		if code, _, _, asked := (powerCase{hub: h, answers: []string{}}).run(t.Context(), runStop); code != exitOK || len(asked) != 0 {
			t.Errorf("%s: exit %d, asked %q", name, code, asked)
		}
	}
}
