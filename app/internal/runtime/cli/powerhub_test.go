package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/wakelan"
)

// whoseDaemon is a daemon that only knows whose a server is.
type whoseDaemon struct {
	control.Backend
	at        control.Whose
	err       error
	confirmed chan string
}

func (d whoseDaemon) Whose(context.Context, string) (control.Whose, error) { return d.at, d.err }

func (d whoseDaemon) SayMine(_ context.Context, id string, saw control.Whose) error {
	d.confirmed <- id + " " + saw.Name + " " + saw.Place
	return nil
}

// powerWorld is a hub with one server, gpu-box, that goes on by one state with each look, and this computer's daemon.
type powerWorld struct {
	*rig
	mu     sync.Mutex
	states []*contract.MachinePower
	asked  []string // method, path and body of each stop and start
	refuse *contract.Error
}

func newPowerWorld(t *testing.T, daemon *whoseDaemon, states ...*contract.MachinePower) *powerWorld {
	t.Helper()
	w := &powerWorld{rig: newRig(t, true), states: states}
	box := testDevice("dev_box", "gpu-box", contract.DeviceMachine, 1)
	w.router.Handle("GET /v1/status", func(rw http.ResponseWriter, _ *http.Request) {
		w.mu.Lock()
		defer w.mu.Unlock()
		st := contract.DeploymentStatus{Devices: []contract.Device{testDevice(testSelf, "MacBook Air", contract.DeviceLaptop, 5), box}}
		st.Machine.DeviceID, st.Machine.Power = &box.DeviceID, w.states[0]
		if len(w.states) > 1 {
			w.states = w.states[1:]
		}
		rw.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(rw).Encode(st)
	})
	take := func(rw http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.mu.Lock()
		defer w.mu.Unlock()
		w.asked = append(w.asked, r.Method+" "+r.URL.Path+" "+string(body))
		rw.Header().Set("Content-Type", "application/json")
		if w.refuse != nil {
			rw.WriteHeader(contract.ErrorCodes[w.refuse.Code].Status)
			_ = json.NewEncoder(rw).Encode(contract.ErrorResponse{Error: w.refuse.Body()})
			return
		}
		rw.WriteHeader(http.StatusAccepted)
		_, _ = rw.Write([]byte("{}"))
	}
	w.router.Handle("POST /v1/machines/{id}/stop", take)
	w.router.Handle("POST /v1/machines/{id}/start", take)
	if daemon != nil {
		ln, err := control.Listen(config.PathsIn(filepath.Join(w.home, ".lunafold")).Socket)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { _ = (&control.Server{Backend: daemon}).Serve(ctx, ln); close(done) }()
		t.Cleanup(func() { cancel(); <-done })
	}
	return w
}

func (w *powerWorld) command(answers string, args ...string) (code int, out, errs string) {
	e, o, er := w.env(answers, args...)
	e.Interactive = answers != ""
	code = Run(context.Background(), e)
	return code, o.String(), er.String()
}

// The two commands end to end: the hub's list, the daemon's word on whose server it is, the order, and its end.
func TestStopAndStartWithTheRealHub(t *testing.T) {
	d := &whoseDaemon{at: control.Whose{Name: "build box", Place: "i-1, eu-west-1"}, confirmed: make(chan string, 1)}
	w := newPowerWorld(t, d, serverPower(on), serverPower(stopping, step("going_off")), serverPower(off))
	code, out, errs := w.command("y\n", "stop", "gpu-box", "--now")
	if code != 0 || out != "Stopping gpu-box: going off\ngpu-box is off.\n"+awsBill ||
		errs != "At AWS this server is called build box (i-1, eu-west-1). Is that gpu-box? [y/N] " {
		t.Errorf("stop: %d %q %q", code, out, errs)
	}
	if got := <-d.confirmed; got != "dev_box build box i-1, eu-west-1" {
		t.Errorf("confirmed %q", got)
	}
	if want := `POST /v1/machines/dev_box/stop {"now":true}`; len(w.asked) != 1 || w.asked[0] != want {
		t.Errorf("asked %q, want %q", w.asked, want)
	}

	// Adopted by now: nothing is asked. A script gets no question either.
	w = newPowerWorld(t, &whoseDaemon{}, serverPower(off), serverPower(on))
	if code, out, errs := w.command("", "start"); code != 0 || out != "gpu-box is on.\n" || errs != "" {
		t.Errorf("start: %d %q %q", code, out, errs)
	}
	if want := `POST /v1/machines/dev_box/start {}`; len(w.asked) != 1 || w.asked[0] != want {
		t.Errorf("asked %q, want %q", w.asked, want)
	}
}

func TestStopAndStartThatCannot(t *testing.T) {
	noTool := contract.NewError(contract.CodeInvalidRequest, "refused").WithDetails(map[string]any{"class": "no_tool", "message": "aws"})
	for name, c := range map[string]struct {
		daemon *whoseDaemon
		refuse *contract.Error
		args   []string
		code   int
		errs   string
		asked  int
	}{
		"the tool is missing": {&whoseDaemon{err: noTool}, nil, []string{"start"}, 1, "This computer needs the aws tool. Install it, sign in, then try again.\n", 0},
		"no daemon":           {nil, nil, []string{"start"}, 1, "lunafold: the daemon is not running (start it with `lunafold daemon start`)\n", 0},
		"the hub refuses":     {&whoseDaemon{}, contract.NewError(contract.CodeMachineAlwaysOn, "no"), []string{"start"}, 1, "Lunafold cannot start gpu-box. Start it at AWS.\n", 1},
		"a wrong flag":        {nil, nil, []string{"start", "--now"}, 2, "lunafold: unknown flag --now\nusage: lunafold start [name]\n", 0},
	} {
		w := newPowerWorld(t, c.daemon, serverPower(off))
		w.refuse = c.refuse
		if code, _, errs := w.command("", c.args...); code != c.code || errs != c.errs || len(w.asked) != c.asked {
			t.Errorf("%s: %d %q, asked %q", name, code, errs, w.asked)
		}
	}
}

// `lunafold at-home` says one word, whatever it is, and needs no set-up of Lunafold.
func TestAtHome(t *testing.T) {
	defer func() { sameNetwork = wakelan.Same }()
	run := func(args ...string) (int, string, string) {
		var out, errs bytes.Buffer
		code := Run(context.Background(), Env{Args: append([]string{"at-home"}, args...), Stdout: &out, Stderr: &errs, Home: t.TempDir()})
		return code, out.String(), errs.String()
	}
	for _, where := range []wakelan.Where{wakelan.Yes, wakelan.Maybe, wakelan.No} {
		var asked contract.HostCard
		sameNetwork = func(c contract.HostCard) wakelan.Where { asked = c; return where }
		if code, out, errs := run("192.168.1.20/24", "02:00:00:00:00:01"); code != 0 || out != string(where)+"\n" || errs != "" {
			t.Errorf("%s: %d %q %q", where, code, out, errs)
		}
		if asked.IP != "192.168.1.20/24" || asked.GatewayMac != "02:00:00:00:00:01" {
			t.Errorf("asked about %+v", asked)
		}
	}
	for _, args := range [][]string{nil, {"192.168.1.20/24"}, {"192.168.1.20", "02:00:00:00:00:01"}, {"192.168.1.20/24", "gateway"}} {
		if code, out, errs := run(args...); code != 2 || out != "" || !strings.Contains(errs, "usage: lunafold at-home <ip/prefix> <gateway mac>") {
			t.Errorf("%q: %d %q %q", args, code, out, errs)
		}
	}
}
