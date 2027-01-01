package cli

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// These tests knock at the doors of what this version does not have (contracts/launch.md), as people get Lunafold: nothing in
// the environment wakes anything.

// asPeople is what an environment can say without waking anything: LUNAFOLD_AWAKE and LUNAFOLD_SESSIONS count only in a test.
var asPeople = map[string][]string{"nothing": nil, "a test that wakes none": {"LUNAFOLD_TEST_HOOKS=1"}, "no test": {"LUNAFOLD_AWAKE=all"},
	"sessions, and no test": {"LUNAFOLD_SESSIONS=on"}}

func TestTheCommandsOfWhatSleeps(t *testing.T) {
	r := newRig(t, true)
	for name, environ := range asPeople {
		for _, line := range []string{"start", "start gpu-box", "stop", "stop gpu-box", "stop gpu-box --now --yes", "at-home", "machine", "machine stop --yes",
			"ports", "ports --json", "ports open 3000", "hooks install", "back --look", "back --off", "back --on", "back --json --on", "copies", "copies list", "copies --help"} {
			e, out, errOut := r.env("", strings.Fields(line)...)
			e.Environ = environ
			if code := Run(t.Context(), e); code != exitError || out.String() != "" || errOut.String() != "Not in this version.\n" {
				t.Errorf("%s: %s: exit %d, %q, %q", name, line, code, out, errOut)
			}
		}
		for _, line := range []string{"mode cloud", "sessions", "agent login claude", "bring-back 0b6a8f0e-1c2d-4e5f-8a9b-0c1d2e3f4a5b"} {
			e, out, errOut := r.env("", strings.Fields(line)...)
			e.Environ = environ
			if code := Run(t.Context(), e); code != exitError || out.String() != "" || errOut.String() != noSessions+"\n" {
				t.Errorf("%s: %s: exit %d, %q, %q", name, line, code, out, errOut)
			}
		}
		// The settings of an agent still name the hooks of an earlier version: each ends well, and nobody reads what came.
		for _, event := range []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PermissionRequest", "Stop"} {
			e, out, errOut := r.env("", "hook", event)
			e.Environ, e.Stdin = environ, unread{t}
			if code := Run(t.Context(), e); code != exitOK || out.String()+errOut.String() != "" {
				t.Errorf("%s: hook %s: exit %d, %q, %q", name, event, code, out, errOut)
			}
		}
	}
	e, _, _ := r.env("", "daemon", "ports")
	e.Environ, e.Stdin = nil, unread{t}
	if code := Run(t.Context(), e); code != exitError {
		t.Errorf("the process of the ports: exit %d", code)
	}
}

type unread struct{ t *testing.T }

func (u unread) Read([]byte) (int, error) {
	u.t.Error("the command reads its input")
	return 0, io.EOF
}

func TestNoHelpNamesWhatSleeps(t *testing.T) {
	r := newRig(t, true)
	for name, environ := range asPeople {
		for _, line := range []string{"", "help", "help --all", "no-such-command", "back --nonsense", "hooks nonsense"} {
			e, out, errOut := r.env("", strings.Fields(line)...)
			e.Environ = environ
			Run(t.Context(), e)
			said := out.String() + errOut.String()
			for _, word := range []string{"lunafold start ", "stop <server>", "at-home", "lunafold machine ", "lunafold ports", "install|", "lunafold hook ", "--look", "--off", "--on",
				"copies", "lunafold mode", "lunafold sessions", "lunafold agent", "bring-back"} {
				if strings.Contains(said, word) {
					t.Errorf("%s: %q names %q:\n%s", name, line, word, said)
				}
			}
			if line == "help --all" && !(strings.Contains(said, "\n  lunafold stop <job id>\n") && strings.Contains(said, "\n  lunafold hooks uninstall\n") && strings.Contains(said, "\n  lunafold run ")) {
				t.Errorf("%s: the help leaves out what is here:\n%s", name, said)
			}
		}
	}
}

// sleepingOrders are the messages of launch.md §4 that a hub sends to a device, each as its first example.
func sleepingOrders(t *testing.T) map[string]contract.Message {
	t.Helper()
	contracts := filepath.Join("..", "..", "..", "..", "contracts")
	raw, err := os.ReadFile(filepath.Join(contracts, "launch.md"))
	if err != nil {
		t.Fatal(err)
	}
	orders := map[string]contract.Message{}
	for _, line := range strings.Split(string(raw), "\n") {
		if cells := strings.Split(line, "|"); len(cells) == 5 && strings.TrimSpace(cells[2]) == "R→D" {
			orders[strings.Trim(cells[1], " `")] = nil
		}
	}
	files, err := filepath.Glob(filepath.Join(contracts, "examples", "stream", "[A-Z]*Msg*.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var head struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal(raw, &head)
		if had, ours := orders[head.Type]; ours && had == nil {
			if orders[head.Type], err = contract.DecodeMessage(contract.DeviceChannel, raw); err != nil {
				t.Fatalf("%s: %v", file, err)
			}
		}
	}
	for name, m := range orders {
		if m == nil {
			t.Errorf("%s has no example", name)
		}
	}
	if len(orders) < 18 {
		t.Fatalf("launch.md §4 has only %d messages to a device", len(orders))
	}
	return orders
}

// Whatever a hub sends, the daemon and the runner refuse each order of what sleeps, and an ack never says that it was taken.
// They name no capability of it, and the state sync of an agent is not even made.
func TestTheDaemonAndTheRunnerRefuseWhatSleeps(t *testing.T) {
	for _, command := range []string{"daemon", "runner"} {
		t.Run(command, func(t *testing.T) {
			if command == "runner" && runtime.GOOS == "windows" {
				t.Skip("a server runs Linux")
			}
			r := newRig(t, command == "daemon")
			e, _, errOut := r.env("", command)
			e.Environ = []string{"LUNAFOLD_TEST_HOOKS=1"}
			if command == "runner" {
				e.Args = append(e.Args, "work")
				e.Environ = append(e.Environ, "LUNAFOLD_ROUTER_URL="+r.router.URL, "LUNAFOLD_MACHINE_TOKEN="+cliToken, "LUNAFOLD_PROVIDER=local",
					"LUNAFOLD_IDLE_EXIT=0", "LUNAFOLD_PATH_MODE=rewrite", "LUNAFOLD_DATA="+filepath.Join(r.home, "data"), "HOME="+r.home, "CLAUDE_CODE_TMPDIR="+r.home,
					`LUNAFOLD_ACP_AGENT_COMMAND=["/bin/fake-acp-agent"]`)
			}
			e.Components.AgentSync = func(contract.AgentDeps) (contract.AgentStateSync, error) {
				t.Error("the state sync of an agent is made")
				return nil, contract.NewError(contract.CodeInternal, "asleep")
			}
			ctx, stop := context.WithCancel(t.Context())
			ended := make(chan int, 1)
			go func() { ended <- Run(ctx, e) }()
			defer func() { stop(); <-ended }()
			if !r.router.WaitFor(30*time.Second, func([]contract.Message) bool { return len(r.router.Welcomed()) > 0 }) {
				t.Fatalf("no hello: %s", errOut)
			}
			h := r.router.Hellos()[0]
			for _, c := range h.Capabilities {
				if f, sleeps := contract.SleepingCapabilities[c]; sleeps {
					t.Errorf("the hub is told of %s (%s)", c, f)
				}
			}
			if !slices.Contains(h.Capabilities, contract.CapabilityJobs) && command == "runner" || !slices.Contains(h.Capabilities, contract.CapabilityKeepHere) {
				t.Errorf("what is here is missing in %v", h.Capabilities)
			}
			orders := sleepingOrders(t)
			refused := func(got []contract.Message) map[string]int {
				n := map[string]int{}
				for _, m := range got {
					if no, ok := m.(*contract.ErrorMsg); ok && no.Code == contract.CodeNotSupported && no.Message == contract.NotInThisVersion && no.Details["reason"] == contract.ReasonNotInThisVersion {
						n[no.Details["feature"].(string)]++
					}
				}
				return n
			}
			want := map[string]int{}
			for _, name := range slices.Sorted(maps.Keys(orders)) {
				// One that never has an id gets no answer (launch.md §3): TestWhatSleepsDoesNotPass sees that it is dropped.
				if raw, err := contract.EncodeMessage(orders[name], "an-id", 1); err != nil {
					t.Fatalf("%s: %v", name, err)
				} else if strings.Contains(string(raw), `"an-id"`) {
					want[string(contract.SleepingMessages[name])]++
				}
				if err := r.router.Push(orders[name]); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
			}
			if !r.router.WaitFor(30*time.Second, func(got []contract.Message) bool { return maps.Equal(refused(got), want) }) {
				t.Errorf("refused %v, want %v", refused(r.router.Received()), want)
			}
			for _, m := range r.router.Received() {
				if _, taken := m.(*contract.AckMsg); taken {
					t.Errorf("an order was taken: %+v", m)
				}
				if f, sleeps := contract.SleepingMessages[m.MsgType()]; sleeps {
					t.Errorf("the hub gets %s (%s)", m.MsgType(), f)
				}
				if st, ok := m.(*contract.DeviceStatusMsg); ok && (st.Status.Power != nil || st.Status.Powers != nil || st.Status.Ports != nil) {
					t.Errorf("the hub is told of a power or a port: %+v", st)
				}
			}
			if command == "daemon" {
				knockAtTheSocket(t, r)
			}
		})
	}
}

// knockAtTheSocket asks the daemon itself, as a program can that leaves the commands out.
func knockAtTheSocket(t *testing.T, r *rig) {
	t.Helper()
	socket := config.PathsIn(filepath.Join(r.home, ".lunafold")).Socket
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", socket)
	}}}
	defer client.CloseIdleConnections()
	ask := func(route, body string) (int, contract.Error) {
		method, path, _ := strings.Cut(route, " ")
		req, err := http.NewRequestWithContext(t.Context(), method, "http://daemon"+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s: %v", route, err)
		}
		defer res.Body.Close()
		var answer struct {
			Error contract.Error `json:"error"`
		}
		_ = json.NewDecoder(res.Body).Decode(&answer)
		return res.StatusCode, answer.Error
	}
	for _, c := range []struct {
		route, body string
		of          contract.Feature
	}{
		{"PUT /v1/mode", `{"mode":"cloud"}`, contract.FeatureSessions},
		{"GET /v1/sessions", "", contract.FeatureSessions},
		{"POST /v1/hooks/SessionStart", `{}`, contract.FeatureAgentState},
		{"POST /v1/wrapper", `{}`, contract.FeatureAgentState},
		{"GET /v1/wrapper/wrp_1/events", "", contract.FeatureAgentState},
		{"POST /v1/wrapper/wrp_1/state", `{}`, contract.FeatureAgentState},
		{"DELETE /v1/wrapper/wrp_1", "", contract.FeatureAgentState},
		{"GET /v1/servers/dev_1/whose", "", contract.FeaturePower},
		{"POST /v1/servers/dev_1/whose", `{}`, contract.FeaturePower},
		{"GET /v1/ports", "", contract.FeaturePorts},
		{"POST /v1/ports/open", `{"port":3000}`, contract.FeaturePorts},
		{"POST /v1/ports/close", `{"port":3000}`, contract.FeaturePorts},
		{"GET /v1/back/look", "", contract.FeatureReady},
		{"POST /v1/back/look", `{"id":"x"}`, contract.FeatureReady},
	} {
		status, e := ask(c.route, c.body)
		if status != http.StatusNotImplemented || e.Message != contract.NotInThisVersion || e.Details["feature"] != string(c.of) {
			t.Errorf("%s: %d %+v", c.route, status, e)
		}
	}
	for _, route := range []string{"GET /v1/status", "GET /v1/back", "GET /v1/projects", "GET /v1/review"} {
		if _, e := ask(route, ""); e.Details["reason"] != nil {
			t.Errorf("%s is in this version: %+v", route, e)
		}
	}
}

// `lunafold back --off` of an earlier version is still in config.json: `lunafold back` names no way back that sleeps.
func TestBackNamesNoOptionThatSleeps(t *testing.T) {
	r := newRig(t, true)
	r.backDaemon(t, nil)
	if code, _, _ := r.run(t, "", "back", "--off"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	e, out, errOut := r.env("", "back")
	e.Environ = nil
	if code := Run(t.Context(), e); code != 0 || out.String() != nothingBack+"\n" {
		t.Errorf("exit %d, %q, %q", code, out, errOut)
	}
}
