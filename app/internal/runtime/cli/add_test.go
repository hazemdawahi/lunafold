package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// addStatus runs `lunafold add` and gives the exit status that Run makes of it.
func addStatus(t *testing.T, e Env, args ...string) int {
	t.Helper()
	err := runAdd(context.Background(), &e, args)
	var es exitStatus
	switch {
	case err == nil:
		return exitOK
	case errors.As(err, &es):
		return int(es)
	case errors.Is(err, errSilent):
		return exitError
	}
	t.Fatalf("add %q: %v", args, err)
	return -1
}

// addExample reads an example of the contract.
func addExample(t *testing.T, name string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "contracts", "examples", "files-api", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return addObject(t, string(raw))
}

// addObject is the one JSON object that text is.
func addObject(t *testing.T, text string) (v map[string]any) {
	t.Helper()
	if err := json.Unmarshal([]byte(text), &v); err != nil {
		t.Fatalf("%q is not one JSON object: %v", text, err)
	}
	return v
}

// addAnswer is a hub's JSON answer.
func addAnswer(status int, v any) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
}

var addCodeArgs = []string{"--code", "--name", "build-box", "--address", "root@build-box.example.com", "--agreed"}

// `lunafold add <address>` runs this version's `add` with the terminal and passes its exit code on; a development build runs
// nothing.
func TestAddRunsThePackageOfThisVersion(t *testing.T) {
	r := newRig(t, false)
	var argv []string
	ends := error(exitCoder(3))
	r.runInput = func(_ context.Context, _ io.Reader, _, _ io.Writer, name string, args ...string) error {
		argv = append([]string{name}, args...)
		return ends
	}
	e, _, _ := r.env("")
	e.Version = "1.2.3"
	if code := addStatus(t, e, "root@build-box", "--name", "lab", "--yes"); code != 3 ||
		!slices.Equal(argv, []string{"npx", "--yes", "lunafold@1.2.3", "add", "root@build-box", "--name", "lab", "--yes"}) {
		t.Fatalf("exit %d, %q", code, argv)
	}
	ends = nil
	if code := addStatus(t, e); code != 0 || !slices.Equal(argv, []string{"npx", "--yes", "lunafold@1.2.3", "add"}) {
		t.Fatalf("without an address: exit %d, %q", code, argv)
	}
	ends = exec.ErrNotFound
	if err := runAdd(context.Background(), &e, []string{"root@build-box"}); !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("no npx: %v", err)
	}
	argv = nil
	e, _, errOut := r.env("")
	e.Version = devVersion
	if code := addStatus(t, e, "root@build-box"); code != 2 || argv != nil ||
		errOut.String() != "lunafold add: development build; run add from the repository (setup/)\n" {
		t.Fatalf("dev build: %d %q %q", code, argv, errOut)
	}
}

// addLimit fails the test for a request that could wait for ever.
type addLimit struct{ t *testing.T }

func (l addLimit) RoundTrip(req *http.Request) (*http.Response, error) {
	end, ok := req.Context().Deadline()
	if left := time.Until(end); !ok || left > contract.SetupHttpTimeoutMs*time.Millisecond {
		l.t.Errorf("%s has %v, %v", req.URL.Path, left, ok)
	}
	return http.DefaultTransport.RoundTrip(req)
}

// The two answers are the contract's, also from a development build, and nothing else is said.
func TestAddAnswersWhatTheHubHas(t *testing.T) {
	r := newRig(t, true)
	status := addExample(t, "DeploymentStatus.adds")
	r.router.Handle("GET /v1/status", func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "Bearer "+cliToken {
			t.Errorf("token %q", req.Header.Get("Authorization"))
		}
		addAnswer(200, status)(w, req)
	})
	hub := func(example string) {
		t.Helper()
		want := addExample(t, example)
		want["hub"] = r.router.URL
		e, out, errOut := r.env("")
		e.Version, e.HTTPClient = devVersion, &http.Client{Transport: addLimit{t}}
		if code := addStatus(t, e, "--hub"); code != 0 || errOut.Len() != 0 || !reflect.DeepEqual(addObject(t, out.String()), want) {
			t.Fatalf("%s: exit %d, %s%s", example, code, out, errOut)
		}
	}
	hub("AddHubAnswer")
	server := addExample(t, "AddHubAnswer.server")["server"].(map[string]any)
	status["connects"] = []string{}
	agents := []contract.AgentAuthStatus{{Agent: "claude", OK: true}, {Agent: "codex"}}
	status["devices"] = []contract.Device{{DeviceID: server["deviceId"].(string), Name: "build-box", Agents: agents}, {DeviceID: "dev_01m2h6rpe8nq3q1hhw4qwhkr9d", Name: "Mac"}}
	machine := contract.MachineStatus{State: contract.MachineOffline, DeviceID: ptr(server["deviceId"].(string))}
	status["machine"] = machine
	hub("AddHubAnswer.server")
	machine.State, machine.Power = contract.MachineReady, &contract.MachinePower{State: contract.MachinePowerOn, Provider: contract.HostHome, NoPlan: contract.NoPlanNotSeen}
	status["machine"] = machine
	hub("AddHubAnswer.not-seen")

	// The card of the server, as far as the hub's word for it is right.
	card := addExample(t, "AddHubAnswer.gpu")["server"].(map[string]any)["gpu"]
	devices := status["devices"].([]contract.Device)
	raw, _ := json.Marshal(card)
	if err := json.Unmarshal(raw, &devices[0].GPU); err != nil {
		t.Fatal(err)
	}
	status["machine"] = contract.MachineStatus{State: contract.MachineOffline, DeviceID: ptr(server["deviceId"].(string))}
	hub("AddHubAnswer.gpu")
	devices[0].GPU.Line = "\x1b[2Jready"
	hub("AddHubAnswer.server")

	// Two servers, each with its own state, power and sign-ins. A device that was removed since is none of them.
	servers := addExample(t, "AddHubAnswer.servers")["servers"].([]any)
	status["connects"] = []string{"computer", "server", "line"}
	second := servers[1].(map[string]any)["deviceId"].(string)
	status["devices"] = []contract.Device{{DeviceID: second, Name: "gpu-box", WaitsForYes: &contract.WaitsForYes{Address: "sam@gpu-box"}, Agents: []contract.AgentAuthStatus{{Agent: "codex", OK: true}}}, {DeviceID: server["deviceId"].(string), Name: "build-box"}}
	first := contract.MachineStatus{Provider: "own", State: contract.MachineStopped, DeviceID: ptr(server["deviceId"].(string))}
	status["machine"] = first
	status["machines"] = []contract.MachineStatus{first,
		{Provider: "own", State: contract.MachineReady, DeviceID: &second, Power: &contract.MachinePower{State: contract.MachinePowerOn, Provider: contract.HostHome, NoPlan: contract.NoPlanNotSeen}},
		{Provider: "own", State: contract.MachineOffline, DeviceID: ptr("dev_gone")}}
	hub("AddHubAnswer.servers")
}

// The computer that adds a server tells the hub that its command ended.
func TestAddTellsThatItStopped(t *testing.T) {
	r := newRig(t, true)
	id := addExample(t, "EnrollmentCodeResponse.new-ssh")["addId"].(string)
	var asked atomic.Int32
	r.router.Handle("POST /v1/adds/{id}/stopped", func(w http.ResponseWriter, req *http.Request) {
		if asked.Add(1); req.Header.Get("Authorization") != "Bearer "+cliToken || req.PathValue("id") != id {
			addAnswer(404, contract.ErrorResponse{Error: contract.NewError(contract.CodeNotFound, "no such add").Body()})(w, req)
			return
		}
		w.WriteHeader(204)
	})
	for given, want := range map[string]struct {
		status int
		out    string
	}{id: {0, "{}\n"}, "add_" + strings.Repeat("0", 26): {1, `"not_found"`}} {
		e, out, errOut := r.env("")
		e.HTTPClient = &http.Client{Transport: addLimit{t}}
		if status := addStatus(t, e, "--stopped", given); status != want.status || !strings.Contains(out.String(), want.out) || errOut.Len() != 0 {
			t.Fatalf("%s: exit %d, %q %q", given, status, out, errOut)
		}
	}
	if asked.Load() != 2 {
		t.Fatalf("asked %d times", asked.Load())
	}
}

// The owner's yes to the whole folder reaches the hub for the one server that he was asked about.
func TestAddTellsTheYes(t *testing.T) {
	r := newRig(t, true)
	id := "dev_01m2h6rpe8nq3q1hhw4qwhkr9d"
	r.router.Handle("POST /v1/devices/{id}/whole-folder", func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "Bearer "+cliToken || req.PathValue("id") != id {
			addAnswer(404, contract.ErrorResponse{Error: contract.NewError(contract.CodeNotFound, "no such server").Body()})(w, req)
			return
		}
		w.WriteHeader(204)
	})
	for given, want := range map[string]struct {
		status int
		out    string
	}{id: {0, "{}\n"}, "dev_" + strings.Repeat("0", 26): {1, `"not_found"`}} {
		e, out, errOut := r.env("")
		if status := addStatus(t, e, "--whole-folder", given); status != want.status || !strings.Contains(out.String(), want.out) || errOut.Len() != 0 {
			t.Fatalf("%s: exit %d, %q %q", given, status, out, errOut)
		}
	}
}

// The code is in the one JSON object, and nowhere else.
func TestAddGivesACodeToAProgramOnly(t *testing.T) {
	r := newRig(t, true)
	answer := addExample(t, "EnrollmentCodeResponse.new-ssh")
	code := answer["code"].(string)
	request := addExample(t, "CreateEnrollmentCodeRequest.new-ssh")
	r.router.Handle("POST /v1/enrollment-codes", func(w http.ResponseWriter, req *http.Request) {
		raw, _ := io.ReadAll(req.Body)
		if req.Header.Get("Authorization") != "Bearer "+cliToken || !reflect.DeepEqual(addObject(t, string(raw)), request) {
			t.Errorf("asked with %q: %s", req.Header.Get("Authorization"), raw)
		}
		addAnswer(201, answer)(w, req)
	})
	e, out, errOut := r.env("")
	if status := addStatus(t, e, addCodeArgs...); status != 0 || errOut.Len() != 0 || !reflect.DeepEqual(addObject(t, out.String()), answer) ||
		strings.Count(out.String(), code) != 1 {
		t.Fatalf("exit %d, %s%s", status, out, errOut)
	}
	_ = filepath.WalkDir(r.home, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if raw, err := os.ReadFile(path); err != nil || bytes.Contains(raw, []byte(code)) {
			t.Errorf("%s has the code (%v)", path, err)
		}
		return nil
	})

	// A pipe is a file too, and no terminal.
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	e.Stdout = pw
	status := addStatus(t, e, addCodeArgs...)
	pw.Close()
	if raw, _ := io.ReadAll(pr); status != 0 || !reflect.DeepEqual(addObject(t, string(raw)), answer) {
		t.Fatalf("a pipe: exit %d, %s", status, raw)
	}

	// Without the owner's yes to the whole folder the hub hears of none (whole-folder.md §1).
	delete(request, "wholeFolder")
	e, _, _ = r.env("")
	if status := addStatus(t, e, addCodeArgs[:len(addCodeArgs)-1]...); status != 0 {
		t.Fatalf("without the yes: exit %d", status)
	}

	// The answer that breaks off after the code says nothing of it.
	r = newRig(t, true)
	r.router.Handle("POST /v1/enrollment-codes", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":"` + code + `","expiresAt":`))
	})
	e, out, errOut = r.env("")
	if status := addStatus(t, e, addCodeArgs...); status != 1 || errOut.Len() != 0 || strings.Contains(out.String(), code) ||
		addObject(t, out.String())["error"].(map[string]any)["code"] != contract.AddErrNoHub {
		t.Fatalf("half an answer: exit %d, %s%s", status, out, errOut)
	}
}

func TestAddSaysWhyThereIsNoAnswer(t *testing.T) {
	refusal := func(e *contract.Error) http.HandlerFunc {
		return addAnswer(e.Status, contract.ErrorResponse{Error: e.Body()})
	}
	page := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(403)
		_, _ = w.Write([]byte("error 1010"))
	}
	older := addExample(t, "DeploymentStatus.adds")
	delete(older, "connects")
	joinsOnly := addExample(t, "DeploymentStatus.adds")
	joinsOnly["connects"] = []string{"computer"}
	noon := time.Date(2026, 12, 26, 12, 0, 0, 0, time.FixedZone("here", -8*3600))
	quota := contract.NewError(contract.CodePlatformQuotaExceeded, "the Free plan's daily quota is used up").
		WithDetails(map[string]any{"quota": "doRowsWrittenPerDay", "resetAt": time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC).UnixMilli()})
	quota.RetryAfterMs = (4 * time.Hour).Milliseconds()
	capped := contract.NewError(contract.CodePlatformQuotaExceeded, "the Cloudflare account reached the spending limit that its owner set").
		WithDetails(map[string]any{"quota": "spendingCap"})
	capped.RetryAfterMs = contract.UploadHoldRetryMs
	ended := contract.NewError(contract.CodePlatformQuotaExceeded, "the Free plan's daily quota is used up").
		WithDetails(map[string]any{"quota": "doRowsWrittenPerDay", "resetAt": noon.Add(-10 * time.Minute).UnixMilli()})
	ended.RetryAfterMs = time.Minute.Milliseconds()
	// Not a hub that closed: another test may have its port by now.
	noWay := &http.Client{Transport: &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return nil, syscall.ENETUNREACH
	}}}
	hub, code := []string{"--hub"}, addCodeArgs
	for name, tc := range map[string]struct {
		args  []string
		rig   func(*rig)
		net   *http.Client
		hub   http.HandlerFunc // nil: nothing reaches it
		asked int32
		want  string // the code of the failure, or its whole example
		says  string // its message, where that counts
	}{
		"no hub in this computer":             {args: hub, rig: func(r *rig) { _ = os.RemoveAll(filepath.Join(r.home, ".lunafold")) }, want: "not_set_up"},
		"no token in this computer":           {args: code, rig: func(r *rig) { _ = r.secrets.Delete(context.Background(), contract.KeychainDeviceToken) }, want: "not_set_up"},
		"the hub knows this computer no more": {args: hub, hub: refusal(contract.NewError(contract.CodeUnauthorized, "this device was removed")), asked: 1, want: "not_set_up"},
		"the status of an older hub":          {args: hub, hub: addAnswer(200, older), asked: 1, want: "hub_too_old"},
		"a hub that takes only computers":     {args: hub, hub: addAnswer(200, joinsOnly), asked: 1, want: "hub_too_old"},
		"an older hub gives no code":          {args: code, hub: refusal(contract.NewError(contract.CodeForbidden, "admin only")), asked: 1, want: "hub_too_old"},
		"a hub without room": {args: code, asked: 1, want: "AddFailure.too-many",
			hub: refusal(contract.NewError(contract.CodeInvalidState, "it has 16 servers. Remove one first").WithDetails(map[string]any{"state": "too_many", "limit": contract.MachinesMax}))},
		"the hub's own code":       {args: code, hub: refusal(quota), asked: 1, want: "AddFailure.hub-code"},
		"a spending limit":         {args: code, hub: refusal(capped), asked: 1, want: "platform_quota_exceeded", says: "the spending limit that you set at Cloudflare is reached."},
		"by a clock that is ahead": {args: code, hub: refusal(ended), asked: 1, want: "platform_quota_exceeded", says: "Cloudflare's limit for today is reached."},
		"the hub's own words":      {args: code, hub: refusal(contract.NewError(contract.CodeInvalidRequest, "a name has 64 letters at most")), asked: 1, want: "invalid_request", says: "a name has 64 letters at most"},
		"a page of somebody":       {args: code, hub: page, asked: 3, want: "no_hub"},
		"a lost answer":            {args: hub, hub: func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, asked: 3, want: "no_hub"},
		"no way to the hub":        {args: code, net: noWay, want: "no_hub"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t, true)
			var asked atomic.Int32
			answer := func(w http.ResponseWriter, req *http.Request) {
				if asked.Add(1); tc.hub != nil {
					tc.hub(w, req)
				}
			}
			r.router.Handle("GET /v1/status", answer)
			r.router.Handle("POST /v1/enrollment-codes", answer)
			if tc.rig != nil {
				tc.rig(r)
			}
			e, out, errOut := r.env("")
			e.HTTPClient, e.Now = tc.net, func() time.Time { return noon }
			if status := addStatus(t, e, tc.args...); status != 1 || errOut.Len() != 0 || asked.Load() != tc.asked {
				t.Fatalf("exit %d after %d requests, %s%s", status, asked.Load(), out, errOut)
			}
			got := addObject(t, out.String())
			if strings.HasPrefix(tc.want, "AddFailure") {
				if !reflect.DeepEqual(got, addExample(t, tc.want)) {
					t.Fatalf("%s", out)
				}
				return
			}
			if why := got["error"].(map[string]any); why["code"] != tc.want || why["message"] == "" || tc.says != "" && why["message"] != tc.says || strings.Contains(out.String(), cliToken) {
				t.Fatalf("%s, want %s", out, tc.want)
			}
		})
	}
}

// Wrong arguments and a terminal get one line on stderr, and the hub hears nothing.
func TestAddAnswersNoPersonAndNoOtherArguments(t *testing.T) {
	r := newRig(t, true)
	for _, route := range []string{"GET /v1/status", "POST /v1/enrollment-codes"} {
		r.router.Handle(route, func(http.ResponseWriter, *http.Request) { t.Errorf("asked the hub: %s", route) })
	}
	refused := func(e Env, errOut *bytes.Buffer, args ...string) {
		t.Helper()
		if status := addStatus(t, e, args...); status != 2 || strings.Count(errOut.String(), "\n") != 1 || !strings.HasSuffix(errOut.String(), "\n") {
			t.Fatalf("%q: exit %d, %q", args, status, errOut)
		}
	}
	for _, args := range [][]string{
		{"--hub", "build-box"}, {"--hub", "--json"}, {"--hub", "--name", "build-box"}, {"--hub", "--code"}, {"--code", "--hub"}, {"--code"},
		{"--code", "--name", "build-box"}, {"--code", "--address", "build-box"}, {"--code", "--name", "build-box", "--address"},
		{"--code", "--name", "", "--address", "build-box"}, {"--code", "--name", "build.box", "--address", "build-box"},
		{"--code", "--name", strings.Repeat("a", 33), "--address", "build-box"}, {"--code", "--name", "build-box", "--address", ""},
		{"--code", "--name", "build-box", "--address", "-oProxyCommand=id"}, {"--code", "--name", "build-box", "--address", "build-box;id"},
		{"--stopped"}, {"--stopped", "add_1"}, {"--stopped", "../devices"}, {"--stopped", "add_01mc4x2j5k8m1n4p7q0r3s6t9v", "--hub"},
		{"--whole-folder"}, {"--whole-folder", "../adds"}, {"--whole-folder", "gpu-box"}, {"--whole-folder", "dev_01m2h6rpe8nq3q1hhw4qwhkr9d", "--agreed"}, {"--hub", "--agreed"},
		append(slices.Clone(addCodeArgs), "more"), append(slices.Clone(addCodeArgs), "--yes"), append(slices.Clone(addCodeArgs), "--yes=1"),
	} {
		e, out, errOut := r.env("")
		if refused(e, errOut, args...); out.Len() != 0 {
			t.Fatalf("%q: %q on stdout", args, out)
		}
	}

	notOnAPC(t, standInTerminal)
	screen, tty, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer screen.Close()
	defer tty.Close()
	for _, args := range [][]string{{"--hub"}, addCodeArgs} {
		e, _, errOut := r.env("")
		e.Stdout = tty
		refused(e, errOut, args...)
	}
	const end = "the end"
	if _, err := tty.WriteString(end); err != nil {
		t.Fatal(err)
	}
	shown := make([]byte, 100)
	if n, err := screen.Read(shown); err != nil || string(shown[:n]) != end {
		t.Fatalf("on the screen: %q, %v", shown[:n], err)
	}
}
