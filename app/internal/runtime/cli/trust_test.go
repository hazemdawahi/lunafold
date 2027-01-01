package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// lastLine is the one JSON object of an answer.
func lastLine(t *testing.T, out string) (m map[string]any) {
	t.Helper()
	if strings.Count(out, "\n") != 1 {
		t.Fatalf("not one line: %q", out)
	}
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		t.Fatalf("%q: %v", out, err)
	}
	return m
}

// TestTrustWithoutAPerson: in an agent's shell nothing is shown, nothing is signed, and setup is told why.
func TestTrustWithoutAPerson(t *testing.T) {
	r := newRig(t, false)
	hub := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case req.URL.Path == "/v1/trust":
			_, _ = w.Write([]byte(`{"lists":[]}`))
		case req.URL.Path == "/v1/join-requests":
			_, _ = w.Write([]byte(`{"requestId":"jrq_01kdq00000000000000000zz01","deviceId":"dev_01kdq00000000000000000zz01","deploymentId":"` + signtest.Workspace + `"}`))
		case req.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"state":"asks","on":["MacBook Air"],"steps":{}}`))
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer hub.Close()
	host := strings.TrimPrefix(hub.URL, "https://")
	for _, c := range []struct{ call, in, code string }{
		{"join", `{"host":"` + host + `","accountProof":"p","name":"My-PC","os":"linux","arch":"amd64","appVersion":"0.2.0"}`, "no_screen"},
		{"code", `{"host":"` + host + `","accountProof":"p","name":"My-PC","os":"linux","arch":"amd64","appVersion":"0.2.0"}`, "no_screen"},
		{"join", `{}`, "failed"},
		{"server", `{"server":{"v":1}}`, "failed"}, // this computer is on no list
	} {
		e, out, errOut := r.env(c.in, "trust", c.call)
		e.HTTPClient = hub.Client()
		e.Environ = append(e.Environ, "CLAUDECODE=1")
		code := Run(t.Context(), e)
		m := lastLine(t, out.String())
		if code != exitError || m["ok"] != false || m["code"] != c.code || m["what"] == "" {
			t.Errorf("%s: %d %v %q", c.call, code, m, errOut)
		}
	}
	if signing.Open(filepath.Join(r.home, ".lunafold", "state")).Begun() {
		t.Error("a list was made")
	}
}

func TestRunnerKeysAndTrust(t *testing.T) {
	notOnAPC(t, runsOnAServer)
	r := newRig(t, false)
	data := t.TempDir()
	run := func(in string, args ...string) (int, map[string]any) {
		e, out, _ := r.env(in, args...)
		e.Environ = []string{"LUNAFOLD_DATA=" + data, "LUNAFOLD_HOST_NAME=gpu-box"}
		code := Run(t.Context(), e)
		return code, lastLine(t, out.String())
	}
	_, k := run("", "runner", "keys")
	if _, again := run("", "runner", "keys"); again["day"] != k["day"] || k["v"] != 1.0 || k["hostname"] != "gpu-box" || k["workspace"] != nil {
		t.Fatalf("keys: %v, then %v", k, again)
	}
	if code, m := run("{", "runner", "trust"); code != exitError || m["reason"] != "form" {
		t.Errorf("half a text: %d %v", code, m)
	}
	w := signtest.New(t, contract.KindComputer)
	const id = "dev_01kdq00000000000000000srv1"
	send := func(day string) string {
		l := w.Next(0, func(l *contract.MachineList) {
			l.Machines = append(l.Machines, contract.Machine{ID: id, Name: "gpu-box", Kind: contract.KindServer, Since: 1, Day: day, Seal: k["seal"].(string),
				Files: contract.FilesAll, Values: contract.ValuesScope{Only: []contract.ValuesProject{}}})
		})
		b, err := json.Marshal(contract.RunnerTrust{Workspace: signtest.Workspace, Device: id, List: l})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	other, err := signing.LoadKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if code, m := run(send(other.Day()), "runner", "trust"); code != exitError || m["reason"] != "not_me" {
		t.Errorf("another key: %d %v", code, m)
	}
	if code, m := run(send(k["day"].(string)), "runner", "trust"); code != 0 || m["ok"] != true {
		t.Errorf("its own list: %d %v", code, m)
	}
	if _, m := run("", "runner", "keys"); m["workspace"] != signtest.Workspace || m["device"] != id {
		t.Errorf("keys with a list: %v", m)
	}

	// A computer removed this server, which has not heard of it (trust.md §17): it forgets both keys, and what it had goes.
	book := signing.Open(filepath.Join(data, "state"))
	code, fresh := run("", "runner", "keys", "--new")
	if code != 0 || fresh["day"] == k["day"] || fresh["seal"] == k["seal"] || fresh["workspace"] != nil || !book.Removed() {
		t.Errorf("new keys: %d %v, removed %v", code, fresh, book.Removed())
	}
	if _, m := run("", "runner", "keys"); m["day"] != fresh["day"] || m["seal"] != fresh["seal"] {
		t.Errorf("after the new keys it has others: %v", m)
	}
	// A list that still names the old one, beside the new one: it is on that computer's list although it was taken off.
	old := k
	k = fresh
	l := w.Next(0, func(l *contract.MachineList) {
		for i, k := range []map[string]any{old, fresh} {
			l.Machines = append(l.Machines, contract.Machine{ID: []string{id, "dev_01kdq00000000000000000srv2"}[i], Name: []string{"gpu-box", "gpu-box 2"}[i],
				Kind: contract.KindServer, Since: 1, Day: k["day"].(string), Seal: k["seal"].(string), Files: contract.FilesAll,
				Values: contract.ValuesScope{Only: []contract.ValuesProject{}}})
		}
	})
	text, _ := json.Marshal(contract.RunnerTrust{Workspace: signtest.Workspace, Device: "dev_01kdq00000000000000000srv2", List: l})
	if code, m := run(string(text), "runner", "trust"); code != exitError || m["reason"] != "dropped" || m["name"] != "gpu-box" || book.Me() != "" {
		t.Errorf("a list with the one that was taken off: %d %v, it is %q", code, m, book.Me())
	}
	if code, m := run(send(fresh["day"].(string)), "runner", "trust"); code != exitError || m["reason"] != "dropped" || book.Me() != "" {
		t.Errorf("its old id with the new keys: %d %v", code, m)
	}
}

// The question for a server (trust.md §17) has the size of what comes: the hub leaves the private projects out of it.
func TestTheSizeInTheQuestion(t *testing.T) {
	for answer, want := range map[string]int64{
		`{"folder":{"projects":1,"bytes":500},"spaces":[{"spaceId":"spc_1","totalBytes":6500}]}`: 500,
		`{"folder":{"projects":0,"bytes":0}}`:                                                    0,
		`{"spaces":[{"spaceId":"spc_1","totalBytes":6500}]}`:                                     -1, // an older hub does not say it
		"": -1,
	} {
		hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if answer == "" || req.URL.Path != "/v1/status" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(answer))
		}))
		if got := folderBytes(t.Context(), (&routerapi.Client{BaseURL: hub.URL, HTTP: hub.Client()}).WithToken("t")); got != want {
			t.Errorf("%s: %d bytes, want %d", answer, got, want)
		}
		hub.Close()
	}
}
