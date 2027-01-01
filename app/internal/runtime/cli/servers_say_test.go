package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/tools"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/runner"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// yesHere is a person who answers a question about this computer.
type yesHere struct {
	texts []contract.HereText
	no    error
}

func (a *yesHere) Yes(_ context.Context, p contract.SignedPurpose, text string) (contract.Signed, error) {
	var t contract.HereText
	if err := json.Unmarshal([]byte(text), &t); err != nil || p != contract.PurposeHere {
		return contract.Signed{}, contract.NewError(contract.CodeBadRequest, text)
	}
	a.texts = append(a.texts, t)
	return contract.Signed{Text: text}, a.no
}

func answers(t *testing.T, who signing.Asker) {
	was := openAsker
	openAsker = func(context.Context, *Env) (signing.Asker, func(), error) { return who, func() {}, nil }
	t.Cleanup(func() { openAsker = was })
}

// oneJob is a hub that has one job.
type oneJob struct {
	tools.Hub
	view contract.JobView
}

func (h oneJob) Jobs(context.Context) ([]contract.JobView, error) {
	return []contract.JobView{h.view}, nil
}

// quietBackend is a daemon on which nothing waits.
type quietBackend struct{ deletesBackend }

func (*quietBackend) Status(context.Context) contract.DaemonStatus { return contract.DaemonStatus{} }

// What a server has to say reaches the person: under the machines, at the icon and at the end of a command there. Only a server of the signed list
// says something, by its name there, and no text of the hub is shown.
func TestServersSay(t *testing.T) {
	r, w := valuesRig(t, contract.KindComputer, contract.KindServer, contract.KindComputer)
	w.Change(0, func(l *contract.MachineList) { l.Machines[1].Name, l.Machines[2].Name = "gpu-box", "Desk" })
	sixty, id := int64(60), contract.NewID(contract.IDPrefixConfirmation, time.Now())
	box, desk := testDevice(w.M[1].ID, "a name of the hub", contract.DeviceMachine, 2), testDevice(w.M[2].ID, "Desk", contract.DeviceLaptop, 3)
	old := "0.1.2"
	box.AppVersion, desk.AppVersion = &old, &old
	stranger := "dev_stranger"
	warn := func(of string) contract.Warning {
		return contract.Warning{Code: contract.WarnChangeNotUsed, Message: "EVIL", Details: map[string]any{"reason": "deletes", "count": 51, "place": "EVIL"}, DeviceID: &of}
	}
	status := contract.DeploymentStatus{Devices: []contract.Device{testDevice(w.M[0].ID, "Mac", contract.DeviceLaptop, 1), box, desk, testDevice(stranger, "EVIL", contract.DeviceMachine, 4)},
		Warnings: []contract.Warning{warn(w.M[1].ID), warn(w.M[2].ID), warn(stranger)},
		Guards: []contract.GuardConfirmation{{ConfirmationID: id, Namespace: "spc_1", State: contract.GuardPending, Reason: contract.GuardMassChange, ChangeCount: &sixty,
			Principal: contract.Principal{Kind: contract.PrincipalDevice, ID: w.M[1].ID, Name: "EVIL"}}}}
	r.router.Handle("GET /v1/status", func(rw http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(rw).Encode(status) })
	changed := `gpu-box changed 60 files at once. Your hub holds that until your yes: "lunafold sync confirm ` + id + `". Keep the older text: "lunafold sync reject ` + id + `"`
	const deleted = "A big delete waits on gpu-box: it deleted 51 files. Your other machines still have them. To delete them there too, delete them on a computer. To bring them back, type in a project: " +
		"lunafold run --older-files gpu-box -- lunafold sync reject"
	e, _, _ := r.env("")
	named := func(want string) func(machineRow) bool { return func(r machineRow) bool { return r.Name == want } }
	if got := e.serversSay(t.Context(), nil); !slices.Equal(got.lines, []string{changed, deleted}) || !got.holds["spc_1"] {
		t.Errorf("the status: %q", got.lines)
	}
	if got := e.serversSay(t.Context(), named("gpu-box")); !slices.Equal(got.lines, []string{changed}) {
		t.Errorf("the end of a command there: %q", got.lines)
	}
	if got := e.serversSay(t.Context(), named("Desk")); got.lines != nil {
		t.Errorf("the end of a command on a computer: %q", got.lines)
	}
	if got := e.iconSays(t.Context()); len(got) < 2 || !slices.Equal(got[:2], []string{changed, deleted}) {
		t.Errorf("the icon: %q", got)
	}
	// No deletes and no question wait here, and the person hears of what the hub holds all the same.
	l, err := control.Listen(config.PathsIn(filepath.Join(r.home, ".lunafold")).Socket)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = (&control.Server{Backend: &quietBackend{}}).Serve(t.Context(), l) }()
	for _, does := range []string{"confirm", "reject"} {
		if code, out, errOut := r.run(t, "", "sync", does); code != exitOK || out != changed+"\n" {
			t.Errorf("sync %s: %d %q %q", does, code, out, errOut)
		}
	}
	for _, asked := range []bool{false, true} {
		if got := e.atTheEnd(t.Context(), asked); !slices.Equal(got, []string{changed}) {
			t.Errorf("lunafold yes ends with %q", got)
		}
	}
	job := contract.NewID(contract.IDPrefixJob, time.Now())
	ended := time.Now().UnixMilli()
	list := contract.JobView{DeviceID: w.M[1].ID}
	list.JobID, list.EndedAt = job, &ended
	there := &tools.There{}
	there.Hub = oneJob{view: list}
	if got := e.readSays(t.Context(), there, job); !slices.Equal(got, []string{changed}) {
		t.Errorf("lunafold jobs read of a job that ended there: %q", got)
	}
	r.router.Handle("GET /v1/sessions", func(rw http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(rw).Encode(contract.SessionsPage{}) })
	m, out, _ := r.env("", "machines")
	m.Version = "0.1.3"
	if err := runMachines(t.Context(), &m, nil); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{changed, deleted, "gpu-box has Lunafold 0.1.2, and this computer has 0.1.3. To update it, type here, with its address: npx lunafold add user@server",
		"Desk has Lunafold 0.1.2, and this computer has 0.1.3. To update it, type there: npx lunafold"} {
		if strings.Count(out.String(), want+"\n") != 1 {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if strings.Contains(out.String(), "EVIL") || strings.Contains(out.String(), "a name of the hub") {
		t.Errorf("a text of the hub:\n%s", out)
	}
}

func TestOlderVersions(t *testing.T) {
	of := func(v string) []machineRow {
		return []machineRow{{Name: "a", version: v}, {Name: "me", version: "0.0.9", ThisComputer: true}}
	}
	for v, want := range map[string]int{"0.1.2": 1, "0.1.3": 0, "0.1.10": 0, "": 0, devVersion: 0, "1; rm -rf ~": 0} {
		if got := olderVersions(of(v), "0.1.3"); len(got) != want {
			t.Errorf("%q: %q", v, got)
		}
	}
	if got := olderVersions(of("0.1.2"), devVersion); got != nil {
		t.Errorf("a program of no release: %q", got)
	}
}

// state.md §9: the person says yes to many changes of a server, says not now, or drops them.
func TestAnswerToManyChangesOfAServer(t *testing.T) {
	r, w := valuesRig(t, contract.KindComputer, contract.KindServer)
	w.Change(0, func(l *contract.MachineList) { l.Machines[1].Name = "gpu-box" })
	sixty, sent := int64(60), []string{}
	held := contract.GuardConfirmation{ConfirmationID: "cnf_1", Namespace: r.spaceID, State: contract.GuardPending, Reason: contract.GuardMassChange, ChangeCount: &sixty,
		Principal: contract.Principal{Kind: contract.PrincipalDevice, ID: w.M[1].ID}}
	gone, stranger := held, held
	gone.ConfirmationID, gone.Reason, gone.DeleteCount, gone.ChangeCount = "cnf_2", contract.GuardServerThreshold, 70, nil
	stranger.ConfirmationID, stranger.Principal.ID = "cnf_3", "dev_stranger"
	all := map[string]contract.GuardConfirmation{"cnf_1": held, "cnf_2": gone, "cnf_3": stranger}
	r.router.Handle("GET /v1/guards", func(rw http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(rw).Encode(contract.GuardsResponse{Guards: []contract.GuardConfirmation{held, gone, stranger}})
	})
	r.router.Handle("POST /v1/guards/{id}/confirm", func(rw http.ResponseWriter, req *http.Request) {
		sent = append(sent, req.PathValue("id"))
		_ = json.NewEncoder(rw).Encode(contract.GuardConfirmResponse{Guard: all[req.PathValue("id")], Result: contract.CommitResult{Seq: 43}})
	})
	person := &yesHere{}
	answers(t, person)
	run := func(id string, code int, want string) {
		t.Helper()
		if got, out, errOut := r.run(t, "", "sync", "confirm", id); got != code || !strings.Contains(out+errOut, want) {
			t.Errorf("%s: %d %q %q, want %q", id, got, out, errOut, want)
		}
	}
	person.no = yes.ErrNo
	run("cnf_1", exitOK, "They wait on. To drop them: lunafold sync reject cnf_1\n")
	person.no = yes.ErrNoTerminal
	run("cnf_1", exitUsage, "this needs your yes. Run it in a terminal of your own: lunafold sync confirm cnf_1")
	if len(sent) != 0 {
		t.Fatalf("sent without a yes: %q", sent)
	}
	person.no = nil
	run("cnf_1", exitOK, "The changes of 60 files go to all your machines. The older text stays as a version for 30 days.\n")
	run("cnf_2", exitOK, "70 files will be deleted on all your machines. Older versions stay for 30 days.\n")
	run("cnf_3", exitError, "is not on your list")
	run("cnf_9.", exitError, "no held changes with id cnf_9 ") // copied with the full stop of its sentence
	if !slices.Equal(sent, []string{"cnf_1", "cnf_2"}) || len(person.texts) != 4 || person.texts[0].Kind != contract.HereChanges || person.texts[0].From != w.M[1].ID ||
		person.texts[0].Count != 60 || person.texts[0].Gone || person.texts[3].Count != 70 || !person.texts[3].Gone {
		t.Errorf("sent %q, asked %+v", sent, person.texts)
	}
}

// machine.md §1.8: a command on the server says which files do not sync there.
func TestStatusOnAServer(t *testing.T) {
	r := newRig(t, false)
	data := filepath.Join(r.home, "data")
	if err := os.MkdirAll(filepath.Join(data, "state"), 0o700); err != nil {
		t.Fatal(err)
	}
	status := func() (int, string) {
		e, out, errOut := r.env("", "status")
		e.Environ = append(e.Environ, "LUNAFOLD_DATA="+data)
		code := Run(context.Background(), e)
		return code, out.String() + errOut.String()
	}
	if code, out := status(); code != exitError || out != "Lunafold on this server says nothing of its files yet. Try again in a minute.\n" {
		t.Errorf("before it runs: %d %q", code, out)
	}
	raw, err := json.Marshal(runner.Health{TS: time.Now().UnixMilli(), RouterConnected: true, AgentHome: "/Users/sam", Sync: &contract.RunnerSync{
		Spaces:   []contract.DaemonSpaceStatus{{SpaceID: "spc_1", Path: "/Users/sam/dev", State: contract.SyncIdle}},
		Warnings: []contract.Warning{{Code: contract.WarnInvalidName, Details: map[string]any{"spaceId": "spc_1", "path": "shop/set.bin", "rule": "maxFileBytes", "bytes": 6e9}}}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(runner.StatusFile(data), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out := status(); code != exitOK || out != "Everything else in ~/dev is in sync.\nshop/set.bin is only here: too big to sync (6.0 GB).\n" {
		t.Errorf("%d %q", code, out)
	}
}
