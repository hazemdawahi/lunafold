package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const (
	machineAdmin   = "lfa_FAKE-machine-admin"
	paidPlanReason = "Needs a paid Fly plan (the Free plan has no performance machines)"
)

// machineRouter answers the machine routes like router/src/control (files-api.md §13): the GETs for any
// reader (here the laptop's device token), the POSTs only for an owner (here the admin token of the
// device-authorization flow, auth.md §4.1).
type machineRouter struct {
	mu       sync.Mutex
	status   contract.MachineStatus
	sizes    contract.MachineSizesResponse
	busy     []string
	purposes []string
	posts    []string // "<action> <JSON body>"
}

func flySize(id contract.SizeID, label, kind string, cpus, mb int64, hour, month float64, unavailable string) contract.SizeOption {
	s := contract.SizeOption{ID: id, Label: label, CPUKind: kind, CPUs: cpus, MemoryMb: mb, RegionMultiplier: 1.154,
		PricePerHourUsd: hour, PricePerMonthUsd: month, Available: unavailable == ""}
	if unavailable != "" {
		s.UnavailableReason = &unavailable
	}
	return s
}

// newMachineRouter serves a running Fly machine in fra (factor 1.154) on the Free Fly plan.
func newMachineRouter(r *rig) *machineRouter {
	region := "fra"
	small := flySize(contract.SizeSmall, "Small: 2 shared CPUs, 4 GB", "shared", 2, 4096, 0.0407, 29.30, "")
	m := &machineRouter{
		status: contract.MachineStatus{Provider: "fly", State: contract.MachineReady, Size: &small, Region: &region},
		sizes: contract.MachineSizesResponse{Current: contract.SizeSmall, Sizes: []contract.SizeOption{small,
			flySize(contract.SizeMedium, "Medium: 2 performance CPUs, 4 GB", "performance", 2, 4096, 0.1058, 76.16, paidPlanReason),
			flySize(contract.SizeLarge, "Large: 4 performance CPUs, 8 GB", "performance", 4, 8192, 0.2115, 152.34, paidPlanReason)}},
	}
	write := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	fail := func(w http.ResponseWriter, status int, code contract.ErrorCode, msg string, details map[string]any) {
		write(w, status, contract.ErrorResponse{Error: contract.ErrorBody{Code: code, Message: msg, Details: details}})
	}
	reader := func(h func(w http.ResponseWriter)) http.HandlerFunc {
		return func(w http.ResponseWriter, req *http.Request) {
			if req.Header.Get("Authorization") != "Bearer "+cliToken {
				fail(w, http.StatusUnauthorized, contract.CodeUnauthorized, "unknown token", nil)
				return
			}
			m.mu.Lock()
			defer m.mu.Unlock()
			h(w)
		}
	}
	r.router.Handle("GET /v1/machine", reader(func(w http.ResponseWriter) { write(w, http.StatusOK, m.status) }))
	r.router.Handle("GET /v1/machine/sizes", reader(func(w http.ResponseWriter) { write(w, http.StatusOK, m.sizes) }))
	r.router.Handle("POST /v1/admin-token-requests", func(w http.ResponseWriter, req *http.Request) {
		var body contract.AdminTokenRequestCreateRequest
		_ = json.NewDecoder(req.Body).Decode(&body)
		m.mu.Lock()
		m.purposes = append(m.purposes, body.Purpose)
		m.mu.Unlock()
		write(w, http.StatusCreated, contract.AdminTokenRequest{RequestID: "atr_1", UserCode: "ABCD-EFGH", VerifyURL: "https://x/approve#atr_1", State: "pending"})
	})
	r.router.Handle("GET /v1/admin-token-requests/atr_1", func(w http.ResponseWriter, req *http.Request) {
		write(w, http.StatusOK, contract.AdminTokenRequest{RequestID: "atr_1", State: "delivered", Token: machineAdmin})
	})
	r.router.Handle("POST /v1/machine/{action}", func(w http.ResponseWriter, req *http.Request) {
		raw, _ := io.ReadAll(req.Body)
		var body struct {
			Size  contract.SizeID `json:"size"`
			Force bool            `json:"force"`
		}
		_ = json.Unmarshal(raw, &body)
		action := req.PathValue("action")
		m.mu.Lock()
		defer m.mu.Unlock()
		m.posts = append(m.posts, action+" "+strings.TrimSpace(string(raw)))
		switch {
		case req.Header.Get("Authorization") != "Bearer "+machineAdmin:
			fail(w, http.StatusForbidden, contract.CodeForbidden, "owner only", nil)
		case m.status.Provider == "own" && action == "resize":
			fail(w, http.StatusNotImplemented, contract.CodeNotSupported, "an own machine cannot be resized here", nil)
		case m.status.Provider == "own":
			fail(w, http.StatusConflict, contract.CodeMachineAlwaysOn, "an own machine is always on", nil)
		case action != "start" && len(m.busy) > 0 && !body.Force:
			fail(w, http.StatusConflict, contract.CodeMachineBusy, "turns are running on the machine", map[string]any{"sessions": m.busy})
		default:
			m.busy = nil
			m.status.State = contract.MachineDraining
			switch action {
			case "start":
				m.status.State = contract.MachineStarting
			case "resize":
				m.sizes.Current = body.Size
			}
			write(w, http.StatusAccepted, m.status)
		}
	})
	return m
}

// update changes what the router answers.
func (m *machineRouter) update(fn func(status *contract.MachineStatus, sizes *contract.MachineSizesResponse)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	fn(&m.status, &m.sizes)
}

// paidPlan makes every size available, as on a paid Fly plan.
func (m *machineRouter) paidPlan() {
	m.update(func(_ *contract.MachineStatus, sizes *contract.MachineSizesResponse) {
		for i := range sizes.Sizes {
			sizes.Sizes[i].Available, sizes.Sizes[i].UnavailableReason = true, nil
		}
	})
}

func (m *machineRouter) setBusy(sessions ...string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.busy = sessions
}

// ownServer is an enrolled own machine: always on, no sizes (machine.md §4).
func (m *machineRouter) ownServer() {
	m.update(func(status *contract.MachineStatus, sizes *contract.MachineSizesResponse) {
		*status = contract.MachineStatus{Provider: "own", State: contract.MachineReady, AlwaysOn: true}
		*sizes = contract.MachineSizesResponse{Sizes: []contract.SizeOption{}, Current: contract.SizeSmall}
	})
}

// calls returns the admin-token purposes and the machine POSTs so far.
func (m *machineRouter) calls() ([]string, []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.purposes...), append([]string(nil), m.posts...)
}

// runTerminal is run with stdin on a terminal, where questions are asked.
func (r *rig) runTerminal(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	e, out, errOut := r.env(stdin, args...)
	e.Interactive = true
	code := Run(context.Background(), e)
	return code, out.String(), errOut.String()
}

func TestMachineSizeListsTheOptionsLikeThePage(t *testing.T) {
	r := newRig(t, true)
	m := newMachineRouter(r)
	code, out, errOut := r.run(t, "", "machine", "size")
	want := "current size: small\n" +
		"prices for region fra (1.154 × the iad price)\n" +
		"  small   2 shared CPU · 4 GB · $0.0407/h · $29.30/month always on (current)\n" +
		"  medium  2 performance CPU · 4 GB · $0.1058/h · $76.16/month always on\n" +
		"          unavailable: " + paidPlanReason + "\n" +
		"  large   4 performance CPU · 8 GB · $0.2115/h · $152.34/month always on\n" +
		"          unavailable: " + paidPlanReason + "\n" +
		"switch with: lunafold machine size <small|medium|large>\n"
	if code != 0 || out != want {
		t.Fatalf("machine size: %d %q\n%s\nwant:\n%s", code, errOut, out, want)
	}
	code, out, _ = r.run(t, "", "machine", "size", "--json")
	var got contract.MachineSizesResponse
	if code != 0 || json.Unmarshal([]byte(out), &got) != nil || len(got.Sizes) != 3 || got.Current != contract.SizeSmall {
		t.Fatalf("machine size --json: %d %s", code, out)
	}
	// What the router's list answers needs no approval: the current size, an unavailable one.
	if code, out, errOut := r.run(t, "", "machine", "size", "small"); code != 0 || out != "the cloud machine is already small\n" {
		t.Fatalf("current size: %d %q %q", code, out, errOut)
	}
	if code, _, errOut := r.run(t, "", "machine", "size", "large"); code != exitError || !strings.Contains(errOut, "large is not available: "+paidPlanReason) {
		t.Fatalf("unavailable size: %d %q", code, errOut)
	}
	if code, _, _ := r.run(t, "", "machine", "size", "huge"); code != exitUsage {
		t.Fatalf("unknown size: %d", code)
	}
	if code, _, _ := r.run(t, "", "machine", "size", "medium", "now"); code != exitUsage {
		t.Fatalf("extra argument: %d", code)
	}
	if purposes, posts := m.calls(); len(purposes) != 0 || len(posts) != 0 {
		t.Fatalf("asked for approval: %v %v", purposes, posts)
	}
	if code, _, errOut := r.run(t, "", "help", "--all"); code != 0 || !strings.Contains(strings.Join(strings.Fields(errOut), " "), "lunafold machine [status|start|stop|size [small|medium|large]] [--yes] [--json]") {
		t.Fatalf("help: %d %s", code, errOut)
	}
}

func TestMachineResizeAsksBeforeStoppingTurns(t *testing.T) {
	r := newRig(t, true)
	m := newMachineRouter(r)
	m.paidPlan()
	m.setBusy("ses_1", "ses_2")
	question := "2 sessions are running a turn on the machine. Resize now stops them; each continues when it runs again. Resize anyway? [y/N] "
	code, out, errOut := r.runTerminal(t, "n\n", "machine", "size", "medium")
	if code != 0 || out != "nothing changed\n" || !strings.Contains(errOut, "code: ABCD-EFGH") || !strings.Contains(errOut, question) {
		t.Fatalf("declined: %d %q %q", code, out, errOut)
	}
	code, out, errOut = r.runTerminal(t, "y\n", "machine", "size", "medium")
	if code != 0 || out != "resizing the cloud machine to medium; it is finishing turns\n" || !strings.Contains(errOut, question) {
		t.Fatalf("confirmed: %d %q %q", code, out, errOut)
	}
	// Scripts: without a terminal the question is not asked; --yes answers it.
	m.setBusy("ses_3")
	one := "A session is running a turn on the machine. Resize now stops it; each continues when it runs again."
	if code, out, errOut := r.run(t, "", "machine", "size", "large"); code != exitError || out != "" || !strings.Contains(errOut, one) || !strings.Contains(errOut, "--yes") {
		t.Fatalf("no terminal: %d %q %q", code, out, errOut)
	}
	code, out, errOut = r.run(t, "", "machine", "size", "large", "--yes")
	if code != 0 || out != "resizing the cloud machine to large; it is finishing turns\n" || !strings.Contains(errOut, one) {
		t.Fatalf("--yes: %d %q %q", code, out, errOut)
	}
	purposes, posts := m.calls()
	wantPosts := []string{`resize {"size":"medium"}`, `resize {"size":"medium"}`, `resize {"size":"medium","force":true}`,
		`resize {"size":"large"}`, `resize {"size":"large"}`, `resize {"size":"large","force":true}`}
	if strings.Join(posts, "\n") != strings.Join(wantPosts, "\n") {
		t.Fatalf("posts:\n%s", strings.Join(posts, "\n"))
	}
	if strings.Join(purposes, ",") != "resize the cloud machine to medium,resize the cloud machine to medium,resize the cloud machine to large,resize the cloud machine to large" {
		t.Fatalf("purposes %q", purposes)
	}
	entries, _ := os.ReadDir(filepath.Join(r.home, ".lunafold"))
	for _, e := range entries {
		data, _ := os.ReadFile(filepath.Join(r.home, ".lunafold", e.Name()))
		if bytes.Contains(data, []byte("lfa_")) {
			t.Fatalf("admin token written to %s", e.Name())
		}
	}
}

func TestMachineStatusStartAndStop(t *testing.T) {
	r := newRig(t, true)
	m := newMachineRouter(r)
	version := "2.1.347"
	started := time.Now().Add(-12 * time.Minute).UnixMilli()
	m.update(func(status *contract.MachineStatus, _ *contract.MachineSizesResponse) {
		status.ClaudeCodeVersion, status.StartedAt = &version, &started
		status.UsageToday = &contract.MachineUsage{Day: "2026-12-17", RunS: 5400, APICostUsd: 0.42}
	})
	code, out, _ := r.run(t, "", "machine")
	for _, line := range []string{"cloud machine: running\n", "provider: Fly.io\n", "size: small (Small: 2 shared CPUs, 4 GB)\n", "region: fra\n",
		"running for: 12 min\n", "Claude Code: 2.1.347\n", "today: 1.5 h running · $0.42 API\n"} {
		if code != 0 || !strings.Contains(out, line) {
			t.Fatalf("machine: %d, no %q in\n%s", code, line, out)
		}
	}
	var st contract.MachineStatus
	if code, out, _ := r.run(t, "", "machine", "status", "--json"); code != 0 || json.Unmarshal([]byte(out), &st) != nil || st.Provider != "fly" {
		t.Fatalf("status --json: %d %s", code, out)
	}
	if code, out, _ := r.run(t, "", "machine", "start"); code != 0 || out != "the cloud machine is already running\n" {
		t.Fatalf("start while running: %d %q", code, out)
	}
	m.setBusy("ses_1", "ses_2")
	stop := "2 sessions are running a turn on the machine. Stop now stops them; each continues when it runs again."
	if code, _, errOut := r.run(t, "", "machine", "stop"); code != exitError || !strings.Contains(errOut, stop) || !strings.Contains(errOut, "--yes") {
		t.Fatalf("stop without --yes: %d %q", code, errOut)
	}
	if code, out, errOut := r.run(t, "", "machine", "stop", "--yes"); code != 0 || out != "the cloud machine is finishing turns\n" || !strings.Contains(errOut, stop) {
		t.Fatalf("stop --yes: %d %q %q", code, out, errOut)
	}
	m.update(func(status *contract.MachineStatus, _ *contract.MachineSizesResponse) {
		status.State = contract.MachineStopped
	})
	if code, out, _ := r.run(t, "", "machine", "stop"); code != 0 || out != "the cloud machine is already stopped\n" {
		t.Fatalf("stop while stopped: %d %q", code, out)
	}
	if code, out, _ := r.run(t, "", "machine", "start"); code != 0 || out != "the cloud machine is starting\n" {
		t.Fatalf("start: %d %q", code, out)
	}
	purposes, posts := m.calls()
	if strings.Join(posts, ",") != `stop {},stop {},stop {"force":true},start {}` {
		t.Fatalf("posts %q", posts)
	}
	if strings.Join(purposes, ",") != "stop the cloud machine,stop the cloud machine,start the cloud machine" {
		t.Fatalf("purposes %q", purposes)
	}
	if code, _, _ := r.run(t, "", "machine", "reboot"); code != exitUsage {
		t.Fatalf("unknown action: %d", code)
	}
}

func TestMachineOnAnOwnServer(t *testing.T) {
	r := newRig(t, true)
	m := newMachineRouter(r)
	m.ownServer()
	if code, out, _ := r.run(t, "", "machine", "size"); code != 0 || out != "no sizes to choose from: only a Fly.io machine has sizes (provider: own)\n" {
		t.Fatalf("sizes: %d %q", code, out)
	}
	// Without a size list the router refuses every resize, so no approval is asked for.
	code, out, errOut := r.run(t, "", "machine", "size", "medium")
	if code != exitError || out != "" || errOut != "lunafold: no sizes to choose from: only a Fly.io machine has sizes (provider: own)\n" {
		t.Fatalf("resize: %d %q %q", code, out, errOut)
	}
	if code, _, errOut := r.run(t, "", "machine", "stop"); code != exitError || !strings.Contains(errOut, "this machine is always on; start and stop do not apply") {
		t.Fatalf("stop: %d %q", code, errOut)
	}
	if code, out, _ := r.run(t, "", "machine"); code != 0 || !strings.Contains(out, "provider: own machine\n") || !strings.Contains(out, "this machine is always on; start and stop do not apply\n") {
		t.Fatalf("status: %d %q", code, out)
	}
	// A local machine (end-to-end tests) has no sizes either; its router answers 422 invalid_request.
	m.update(func(status *contract.MachineStatus, _ *contract.MachineSizesResponse) {
		*status = contract.MachineStatus{Provider: "local", State: contract.MachineReady}
	})
	if code, _, errOut := r.run(t, "", "machine", "size", "large", "--yes"); code != exitError || !strings.Contains(errOut, "only a Fly.io machine has sizes (provider: local)") {
		t.Fatalf("local resize: %d %q", code, errOut)
	}
	if purposes, posts := m.calls(); len(purposes) != 0 || len(posts) != 0 {
		t.Fatalf("asked for approval: %q %q", purposes, posts)
	}
}

// A switch takes no value: --yes=false must not force a stop that stops running turns.
func TestMachineSwitchesTakeNoValue(t *testing.T) {
	r := newRig(t, true)
	m := newMachineRouter(r)
	m.paidPlan()
	m.setBusy("ses_1")
	for _, args := range [][]string{{"machine", "stop", "--yes=false"}, {"machine", "size", "medium", "--yes=0"}, {"machine", "--json=false"},
		{"spaces", "allow-secret", "Work", ".env", "--yes=false"}} {
		if code, _, errOut := r.run(t, "", args...); code != exitUsage || !strings.Contains(errOut, "takes no value") {
			t.Fatalf("%v: %d %q", args, code, errOut)
		}
	}
	if purposes, posts := m.calls(); len(purposes) != 0 || len(posts) != 0 {
		t.Fatalf("calls %q %q", purposes, posts)
	}
}

func TestMachineNotSetUp(t *testing.T) {
	r := newRig(t, true)
	m := newMachineRouter(r)
	m.update(func(status *contract.MachineStatus, sizes *contract.MachineSizesResponse) {
		*status = contract.MachineStatus{Provider: "none", State: contract.MachineNotConfigured}
		*sizes = contract.MachineSizesResponse{Sizes: []contract.SizeOption{}, Current: contract.SizeSmall}
	})
	none := "this deployment has no cloud machine: while the laptop sleeps, its sessions wait"
	if code, out, _ := r.run(t, "", "machine"); code != 0 || out != "cloud machine: not set up\n"+none+"\n" {
		t.Fatalf("status: %d %q", code, out)
	}
	for _, args := range [][]string{{"machine", "start"}, {"machine", "stop"}, {"machine", "size", "medium"}} {
		if code, _, errOut := r.run(t, "", args...); code != exitError || !strings.Contains(errOut, none) {
			t.Fatalf("%v: %d %q", args, code, errOut)
		}
	}
	// A plain re-run of setup leaves a machine it set up alone; only recovery mints a machine device (Fly,
	// e.g. after Revoke on the Devices page) or an enrollment code (own).
	cost := ", and every earlier device token, web session and app password stops working\n"
	for provider, want := range map[string]string{
		"fly": "the machine has no device token, so it cannot connect: `lunafold setup --recover` gives it one" + cost,
		"own": "the Linux machine has not enrolled: run the command setup printed on it; once its code is used or expired, " +
			"`lunafold setup --recover` makes a new one" + cost,
	} {
		m.update(func(status *contract.MachineStatus, _ *contract.MachineSizesResponse) { status.Provider = provider })
		if code, out, _ := r.run(t, "", "machine"); code != 0 || out != "cloud machine: not set up\n"+want {
			t.Fatalf("%s: %d %q", provider, code, out)
		}
		if code, _, errOut := r.run(t, "", "machine", "start"); code != exitError || errOut != "lunafold: "+want {
			t.Fatalf("%s start: %d %q", provider, code, errOut)
		}
	}
	if purposes, posts := m.calls(); len(purposes) != 0 || len(posts) != 0 {
		t.Fatalf("asked for approval: %v %v", purposes, posts)
	}
}
