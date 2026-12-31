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
	"time"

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
	// storage and budget are what the hub holds and may hold; an older hub says nothing of its storage.
	storage *contract.StorageStatus
	budget  int64
	// more are the servers beside gpu-box, with their names.
	more  []contract.MachineStatus
	names []string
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
		st.Storage, st.Settings.StorageBudgetBytes = w.storage, w.budget
		for i, m := range w.more {
			d := testDevice(*m.DeviceID, w.names[i], contract.DeviceMachine, int64(i+2))
			if m.Power == nil { // it is still being added
				d.LastSeenAt = nil
			}
			st.Devices = append(st.Devices, d)
			st.Machines = append(st.Machines, m)
		}
		if len(w.more) > 0 {
			st.Machines = append(st.Machines, st.Machine)
		}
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

// With several servers a stop asks which one is meant, and each has its own power and its own files that wait.
func TestStopAmongSeveralServers(t *testing.T) {
	kept := func(bytes int64) *contract.MachinePower {
		return serverPower(off, at(contract.HostHome), left(contract.PowerLeft{Files: 3, Bytes: bytes}))
	}
	world := func() *powerWorld {
		w := newPowerWorld(t, &whoseDaemon{}, serverPower(on), serverPower(off, at(contract.HostHome)))
		w.storage, w.budget = &contract.StorageStatus{Kind: contract.StorageR2, UsedBytes: 8e9}, 9e9
		w.more = []contract.MachineStatus{{DeviceID: new("dev_big"), Power: kept(2e9)}, {DeviceID: new("dev_small"), Power: kept(5)}, {DeviceID: new("dev_new")}}
		w.names = []string{"build-box", "web\x1b[2J", "new-box"}
		return w
	}
	w := world()
	code, out, errs := w.command("", "stop")
	if code != 2 || out != "" || errs != "Which one? A server: lunafold stop gpu-box\nYours: gpu-box, build-box, web, new-box\n" || len(w.asked) != 0 {
		t.Errorf("no name: %d %q %q, asked %q", code, out, errs, w.asked)
	}
	for name, want := range map[string]string{"build-box": "build-box is already off.\n3 files stay on it until your hub has room.\n", "dev_small": "web is already off.\n3 files wait on it for its next start.\n"} {
		w := world()
		if code, out, errs := w.command("", "stop", name); code != 0 || out != want || errs != "" || len(w.asked) != 0 {
			t.Errorf("%s: %d %q %q, asked %q", name, code, out, errs, w.asked)
		}
	}
	w = world()
	if code, out, errs := w.command("", "stop", "new-box"); code != 1 || out != "" || errs != "new-box has not connected yet.\n" || len(w.asked) != 0 {
		t.Errorf("one that is still being added: %d %q %q, asked %q", code, out, errs, w.asked)
	}
	w = world()
	if code, out, errs := w.command("", "stop", "GPU-box"); code != 0 || out != "gpu-box is off.\n" || errs != "" || len(w.asked) != 1 || w.asked[0] != "POST /v1/machines/dev_box/stop {}" {
		t.Errorf("by its name: %d %q %q, asked %q", code, out, errs, w.asked)
	}
}

// What a server kept goes up after its next start only while the hub has room for it.
func TestStopSaysWhatTheFilesWaitFor(t *testing.T) {
	const gb = 1_000_000_000
	for name, c := range map[string]struct {
		storage *contract.StorageStatus
		files   int64
		want    string
	}{
		"an older hub":                      {nil, 3, "3 files wait on it for its next start.\n"},
		"room in a bucket":                  {&contract.StorageStatus{Kind: contract.StorageR2, UsedBytes: 5 * gb}, 3, "3 files wait on it for its next start.\n"},
		"no room for them in a bucket":      {&contract.StorageStatus{Kind: contract.StorageR2, UsedBytes: 8 * gb}, 3, "3 files stay on it until your hub has room.\n"},
		"no room in the hub's own storage":  {&contract.StorageStatus{Kind: contract.StorageOwn, UsedBytes: gb}, 3, "3 files stay on it until your hub has room.\n"},
		"a hub that takes nothing any more": {&contract.StorageStatus{Kind: contract.StorageR2, UsedBytes: 5 * gb, Full: true}, 1, "1 file stays on it until your hub has room.\n"},
	} {
		w := newPowerWorld(t, &whoseDaemon{}, serverPower(on), serverPower(off, at(contract.HostHome), left(contract.PowerLeft{Files: c.files, Bytes: 2 * gb})))
		w.storage, w.budget = c.storage, 9*gb
		if code, out, errs := w.command("", "stop", "gpu-box"); code != 0 || out != "gpu-box is off.\n"+c.want || errs != "" {
			t.Errorf("%s: %d %q %q", name, code, out, errs)
		}
	}
}

// The files that a stop would erase are not saved since the hub has no room for them: then more room is the way.
func TestStopSaysThatTheHubHasNoRoom(t *testing.T) {
	for used, want := range map[int64]string{1: "  and 3 more\nNothing was stopped.", 9: "  and 3 more\nYour hub has no room for them.\nNothing was stopped."} {
		w := newPowerWorld(t, &whoseDaemon{}, serverPower(notStopped, result(contract.PowerWouldErase, ""), left(contract.PowerLeft{Files: 3, Bytes: 5, Digest: "d1"})))
		w.storage, w.budget = &contract.StorageStatus{Kind: contract.StorageR2, UsedBytes: used * 1e9}, 9e9
		if code, _, errs := w.command("", "stop", "gpu-box", "--yes"); code == 0 || !strings.Contains(errs, want) {
			t.Errorf("with %d of 9 GB used: %d %q, want %q", used, code, errs, want)
		}
	}
}

// Without a server's name nothing is stopped, and the way to end a command that runs is named with the hub's own list.
func TestStopWithoutAServerStopsNothing(t *testing.T) {
	id := contract.NewID(contract.IDPrefixJob, time.Now())
	for name, c := range map[string]struct {
		args []string
		code int
		want string
	}{
		"no word":               {[]string{"stop"}, exitUsage, "Which one? A server: lunafold stop gpu-box\nA command: lunafold jobs stop \"python train.py\"\n"},
		"the name of a command": {[]string{"stop", "python", "train.py"}, exitError, "No server is called python train.py. Yours: gpu-box\nA command: lunafold jobs stop \"python train.py\"\n"},
	} {
		w := newPowerWorld(t, nil, serverPower(on))
		w.router.Handle("GET /v1/jobs", func(rw http.ResponseWriter, _ *http.Request) {
			view := contract.JobView{DeviceID: "dev_box", AsOf: 1, JobRef: contract.JobRef{JobID: id, SpaceID: w.spaceID, Cwd: "model", Name: "python train.py", StartedAt: 5}}
			ended := view
			ended.Name, ended.StartedAt, ended.EndedAt = "npm test", 9, new(int64(10))
			rw.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(rw).Encode(contract.JobsResponse{Jobs: []contract.JobView{ended, view}})
		})
		if code, out, errs := w.command("", c.args...); code != c.code || out != "" || errs != c.want || len(w.asked) != 0 {
			t.Errorf("%s: %d %q %q, asked %q", name, code, out, errs, w.asked)
		}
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
		code := Run(context.Background(), Env{Args: append([]string{"at-home"}, args...), Stdout: &out, Stderr: &errs, Home: t.TempDir(),
			Environ: []string{"LUNAFOLD_TEST_HOOKS=1", contract.EnvAwake + "=all"}})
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
