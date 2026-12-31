//go:build !windows

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store/storetest"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/databases"
)

// asCLI makes this test program stand for `lunafold`: it runs the command line that it gets.
const asCLI = "LUNAFOLD_TEST_AS_CLI"

func TestMain(m *testing.M) {
	databases.Apart("") // no test meets the Docker or the databases of the computer that it runs on
	storetest.Main()    // it stands for a kept command too
	holdSending()
	if os.Getenv(asCLI) == "" {
		os.Exit(m.Run())
	}
	exe, err := os.Executable()
	if err != nil {
		panic(err)
	}
	os.Exit(Run(context.Background(), Env{Args: os.Args[1:], Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Environ: os.Environ(),
		Home: os.Getenv("HOME"), Version: "0.1.0", Executable: exe}))
}

// listing is all that is in the folder dir, with the time of its last change.
func listing(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	if err := filepath.Walk(dir, func(p string, i os.FileInfo, err error) error {
		if err == nil {
			fmt.Fprintln(&b, p, i.Mode(), i.ModTime().UnixNano())
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func put(t *testing.T, p, text string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

func TestFirstLookCommandLine(t *testing.T) {
	r := newRig(t, false)
	for _, args := range [][]string{
		{},
		{"--cwd"},
		{"--cwd", "dev"},
		{"--cwd", ""},
		{"--cwd", "/x", "--folder", "dev"},
		{"--cwd", "/x", "--folder", ""},
		{"--cwd", "/x", "--folder", "~/dev"},
		{"--folder", "/x"},
		{"--cwd", "/x", "--hub"},
		{"--cwd", "/x", "more"},
		{"more", "--hub"},
		{"--hub=1"},
		{"--size", "/x"},
		{"--max-bytes", "5"},
		{"--size", "x", "--max-bytes", "5"},
		{"--room", "x"},
		{"--room", "/x", "--cwd", "/x"},
		{"--size", "/x", "--max-bytes", "-1"},
		{"--size", "/x", "--max-bytes", "1e9"},
		{"--size", "/x", "--max-bytes", ""},
		{"--size", "/x", "--max-bytes", "99999999999999999999"},
		{"--size", "/x", "--max-bytes", "5", "--cwd", "/x"},
		{"--signed-in", "nobody", "--program", "/x"},
		{"--signed-in", "nobody"},
		{"--projects", "dev"},
		{"--projects", "/x", "--cwd", "/x"},
		{"--what"},
	} {
		if code, out, errOut := r.run(t, "", append([]string{"first-look"}, args...)...); code != exitUsage || out != "" || !strings.Contains(errOut, "usage: lunafold first-look") {
			t.Errorf("%q: exit %d, printed %q, %q", args, code, out, errOut)
		}
	}
	if _, _, help := r.run(t, "", "help"); strings.Contains(help, "first-look") || !strings.Contains(help, "doctor") {
		t.Errorf("the help lists it:\n%s", help)
	}
}

// The folders and the size, on a computer without a config, a token and a hub. Nothing is written.
func TestFirstLookWithoutConfig(t *testing.T) {
	r := newRig(t, false)
	t.Setenv("HOME", r.home) // or the person's own agent would be found
	home, err := filepath.EvalSymlinks(r.home)
	if err != nil {
		t.Fatal(err)
	}
	r.home = home
	put(t, home+"/dev/app/.git/HEAD", "ref: refs/heads/main\n", 0o644)
	put(t, home+"/dev/app/main.go", "package main\n", 0o644)
	put(t, home+"/dev/app/.env", "A=1\n", 0o644)
	put(t, home+"/somewhere/papers/tax.txt", "1\n", 0o644)
	before := listing(t, home)

	code, out, errOut := r.run(t, "", "first-look", "--cwd", home+"/dev/app")
	want := `{"complete":true,"agents":[],"folders":[{"path":"` + home + `/dev/app","why":"repository","projects":1,"lastProject":null},` +
		`{"path":"` + home + `/dev","why":"usual_name","projects":1,"lastProject":null},` +
		`{"path":"` + home + `/my-workspace","why":"new","projects":0,"lastProject":null}]}` + "\n"
	if code != 0 || out != want || errOut != "" {
		t.Errorf("exit %d, %s%s, want %s", code, out, errOut, want)
	}
	code, out, _ = r.run(t, "", "first-look", "--cwd", home, "--folder", home)
	if want := `{"complete":true,"agents":[],"folders":[],"refused":{"path":"` + home + `","why":"home"}}` + "\n"; code != 0 || out != want {
		t.Errorf("exit %d, %s, want %s", code, out, want)
	}
	for max, want := range map[string]string{
		"34": `{"files":2,"folders":2,"bytes":34,"over":false}` + "\n", // HEAD and main.go, and not .env
		"12": `"over":true}` + "\n",
	} {
		if code, out, _ := r.run(t, "", "first-look", "--size", home+"/dev", "--max-bytes", max); code != 0 || !strings.HasSuffix(out, want) {
			t.Errorf("--max-bytes %s: exit %d, %s, want %s", max, code, out, want)
		}
	}
	var list contract.FolderProjects
	code, out, _ = r.run(t, "", "first-look", "--projects", home+"/somewhere")
	if err := json.Unmarshal([]byte(out), &list); err != nil || code != 0 || !list.Complete || len(list.Projects) != 1 || list.Projects[0].Path != "papers" || list.Projects[0].LastUsedAt == nil {
		t.Errorf("--projects: exit %d, %s", code, out)
	}
	for _, args := range [][]string{{"--size", home + "/gone", "--max-bytes", "5"}, {"--hub"}} {
		if code, out, errOut := r.run(t, "", append([]string{"first-look"}, args...)...); code != exitError || out != "" || errOut == "" {
			t.Errorf("%q: exit %d, printed %q, %q", args, code, out, errOut)
		}
	}
	if after := listing(t, home); after != before {
		t.Errorf("it wrote something:\n%s\nwas\n%s", after, before)
	}
	r.home = "home"
	if code, out, _ := r.run(t, "", "first-look", "--cwd", home); code != exitError || out != "" {
		t.Errorf("without a home folder: exit %d, %q", code, out)
	}
}

// --hub prints what the hub says as it came, also what this version does not know.
func TestFirstLookHub(t *testing.T) {
	r := newRig(t, true)
	answer, status := `{"deploymentId":"dep_1","later":{"a":[1,2.50]},"devices":[]}`, http.StatusOK
	r.router.Handle("GET /v1/status", func(w http.ResponseWriter, req *http.Request) {
		if got := req.Header.Get("Authorization"); got != "Bearer "+cliToken {
			t.Errorf("the hub got %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		fmt.Fprint(w, answer)
	})
	if code, out, errOut := r.run(t, "", "first-look", "--hub"); code != 0 || out != answer+"\n" {
		t.Errorf("exit %d, %s, %s", code, out, errOut)
	}
	answer, status = `{"error":{"code":"unauthorized","message":"no","retryable":false}}`, http.StatusUnauthorized
	if code, out, errOut := r.run(t, "", "first-look", "--hub"); code != exitSignedOut || out != "" || errOut != "" {
		t.Errorf("the hub refuses this computer: exit %d, %q, %q", code, out, errOut)
	}
	answer, status = `{"error":{"code":"forbidden","message":"no","retryable":false}}`, http.StatusForbidden
	if code, out, errOut := r.run(t, "", "first-look", "--hub"); code != exitError || out != "" || errOut == "" {
		t.Errorf("another error of the hub: exit %d, %q, %q", code, out, errOut)
	}
	if err := r.secrets.Delete(t.Context(), contract.KeychainDeviceToken); err != nil {
		t.Fatal(err)
	}
	// Not the hub's no: a computer that only cannot read its key would join a second time.
	if code, out, _ := r.run(t, "", "first-look", "--hub"); code != exitNoToken || exitNoToken == exitSignedOut || out != "" {
		t.Errorf("without a token: exit %d, %q", code, out)
	}
}

// computer is a made-up home folder with a stand-in for the shown agent whose sign-in command runs status, and with an agent
// that the person added.
func computer(t *testing.T, status string) (home string, p contract.AgentProfile, lunafold func(args ...string) (*exec.Cmd, *bytes.Buffer)) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	put(t, home+"/.lunafold/agents/acme.json", `{"name":"Acme","command":["acme-cli","acp"],"modesThatAsk":["ask"]}`, 0o600)
	put(t, home+"/bin/acme-cli", "#!/bin/sh\necho started >> "+home+"/other\n", 0o755)
	for _, p = range contract.AgentProfiles() {
		if p.Shown && p.SignIn.Status != nil {
			break
		}
	}
	put(t, filepath.Join(home, "bin", p.Find.Commands[0]), "#!/bin/sh\n"+
		`if [ "$*" = "`+strings.Join(p.Find.VersionArgs, " ")+`" ]; then echo `+p.Find.TestedUpTo+"; exit 0; fi\n"+
		`if [ "$*" != "`+strings.Join(p.SignIn.Status.Args, " ")+`" ]; then echo "$*" >> `+home+"/other; exit 9; fi\n"+status+"\n", 0o755)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return home, p, func(args ...string) (*exec.Cmd, *bytes.Buffer) {
		out := &bytes.Buffer{}
		cmd := exec.Command(exe, append([]string{"first-look"}, args...)...)
		cmd.Env = []string{asCLI + "=1", "HOME=" + home, "PATH=" + home + "/bin", "TMPDIR=" + os.TempDir(), "LUNAFOLD_SESSIONS=on"}
		cmd.Stdout, cmd.Stderr = out, os.Stderr
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		return cmd, out
	}
}

// The whole command as a program of its own, which asks a stand-in for the agent.
func TestFirstLookAsksTheAgent(t *testing.T) {
	for status, state := range map[string]contract.LookAgentState{
		"exit 0": contract.LookSignedIn, "exit 1": contract.LookSignedOut, "exit 127": contract.LookUnknown,
		"echo secret-of-the-agent; echo secret-of-the-agent >&2; exit 0": contract.LookSignedIn,
	} {
		home, p, lunafold := computer(t, status)
		var l contract.FirstLook
		var out *bytes.Buffer
		for try := 1; ; try++ {
			var cmd *exec.Cmd
			cmd, out = lunafold("--cwd", home)
			cmd.Stderr = out
			if err := cmd.Run(); err != nil || strings.Contains(out.String(), "secret") {
				t.Fatalf("%s: %v, %s", status, err, out)
			}
			l = contract.FirstLook{}
			d := json.NewDecoder(bytes.NewReader(out.Bytes()))
			d.DisallowUnknownFields()
			if err := d.Decode(&l); err != nil {
				t.Fatalf("%s: %v in %s", status, err, out)
			}
			if try == 5 || len(l.Agents) == 0 || l.Agents[0].State == state {
				break
			}
			t.Logf("%s: the agent did not answer in time: %s", status, out) // on a machine that has too much to do
		}
		want := contract.LookAgent{Kind: p.Kind, Name: p.Name, Command: p.Find.Commands[0], Version: &p.Find.TestedUpTo, State: state}
		if state == contract.LookSignedOut {
			for _, way := range p.SignIn.Ways {
				if way.Way == "own_login" {
					want.SignIn = &contract.LookSignIn{Program: home + "/bin/" + p.Find.Commands[0], Args: way.Args}
					break
				}
			}
		}
		own := contract.LookAgent{Kind: "myacme", Name: "Acme", Command: "acme-cli", State: contract.LookUnknown}
		if !reflect.DeepEqual(l.Agents, []contract.LookAgent{want, own}) {
			t.Errorf("%s: %s, want %+v and %+v", status, out, want, own)
		}
		if other, err := os.ReadFile(home + "/other"); err == nil {
			t.Errorf("%s: the agent was also asked %q", status, other)
		}
	}
}

// An agent may renew its sign-in while it is asked, and one that is stopped then can lose it. So the check goes on when the
// look is over, and also when setup stops the look with all that it started. The process that asks goes on too: it has to end
// an agent that hangs.
func TestFirstLookLeavesTheSignInAlone(t *testing.T) {
	for _, stopped := range []bool{false, true} {
		dir := t.TempDir()
		asked, renewed := dir+"/asked", dir+"/renewed"
		home, _, lunafold := computer(t, "echo $PPID > "+asked+".new; /bin/mv "+asked+".new "+asked+"; /bin/sleep 3; echo > "+renewed+"; exit 0")
		there := func(file string) bool { _, err := os.Stat(file); return err == nil }
		wait := func(file string) {
			t.Helper()
			for end := time.Now().Add(20 * time.Second); !there(file); time.Sleep(20 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatalf("no %s after 20 s", filepath.Base(file))
				}
			}
		}
		cmd, out := lunafold("--cwd", home)
		start := time.Now()
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		if stopped {
			wait(asked)
			// A Mac says EPERM of a group whose only process ended and is not waited for yet: on a slow one the look is over then.
			if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.EPERM) {
				t.Error(err)
			}
		}
		// It ends when nobody holds its output open any more, as setup sees it.
		err := cmd.Wait()
		took := time.Since(start)
		if there(renewed) {
			t.Errorf("stopped %v: it waited for the agent, %v", stopped, took)
		}
		if !stopped {
			if err != nil || !strings.Contains(out.String(), `"state":"unknown"`) || !strings.Contains(out.String(), `"complete":true`) {
				t.Errorf("%v, %s", err, out)
			}
			if limit := 2 * contract.SetupLookMs * time.Millisecond; took > limit {
				t.Errorf("it took %v, and setup waits %v", took, limit)
			}
			t.Logf("it took %v", took)
		}
		time.Sleep(100 * time.Millisecond)
		text, _ := os.ReadFile(asked)
		asks, err := strconv.Atoi(strings.TrimSpace(string(text)))
		if err != nil || syscall.Kill(asks, 0) != nil {
			t.Errorf("stopped %v: the process that asks (%q) is gone", stopped, text)
		}
		wait(renewed)
	}
}

// `first-look` answers for its own environment, and the process of its own that asks an agent has the same.
func TestTheSwitchReachesFirstLook(t *testing.T) {
	for value, want := range map[string]bool{"on": false, "ON": true, "": true} {
		e := Env{Environ: []string{"LUNAFOLD_SESSIONS=" + value}}
		if got := e.backgroundOnly(); got != want {
			t.Errorf("%q: %v", value, got)
		}
		home, p, lunafold := computer(t, `printf '%s' "$LUNAFOLD_SESSIONS" > "$HOME/new"; /bin/mv "$HOME/new" "$HOME/told"; exit 0`)
		var b []byte
		err := os.ErrNotExist
		for try := 1; err != nil && try <= 5; try++ { // a machine that has too much to do may not come to the check
			cmd, out := lunafold("--cwd", home)
			cmd.Env = append(cmd.Env, "LUNAFOLD_SESSIONS="+value)
			if err := cmd.Run(); err != nil {
				t.Fatalf("%q: %v %s", value, err, out)
			}
			if want {
				var l contract.FirstLook
				if err := json.Unmarshal(out.Bytes(), &l); err != nil {
					t.Fatalf("%q: %v %s", value, err, out)
				}
				i := slices.IndexFunc(l.Agents, func(a contract.LookAgent) bool { return a.Kind == p.Kind })
				if i < 0 || l.Agents[i].State != contract.LookUnknown || l.Agents[i].SignIn != nil {
					t.Errorf("%q: the agent is not shown as one that nobody asked: %+v", value, l.Agents)
				}
				time.Sleep(2 * time.Second) // a check would go on in a process of its own
				b, err = os.ReadFile(filepath.Join(home, "told"))
				break
			}
			// A slow check goes on when the look has ended without it.
			for end := time.Now().Add(5 * time.Second); err != nil && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
				b, err = os.ReadFile(filepath.Join(home, "told"))
			}
		}
		if want {
			if !errors.Is(err, os.ErrNotExist) {
				t.Errorf("%q: the agent was asked for its sign-in: %q, %v", value, b, err)
			}
		} else if err != nil || string(b) != value {
			t.Errorf("%q: the agent's check has %q, %v", value, b, err)
		}
	}
}

// --room counts the linked folder and asks the hub for its room, and for its files only when not everything fits.
func TestFirstLookRoom(t *testing.T) {
	r := newRig(t, true)
	work := filepath.Join(r.home, "work")
	put(t, filepath.Join(work, "shop", ".git", "HEAD"), "ref: refs/heads/main\n", 0o600)
	put(t, filepath.Join(work, "shop", "a.txt"), strings.Repeat("a", 50_000), 0o600)
	put(t, filepath.Join(work, "video", "b.txt"), strings.Repeat("b", 90_000), 0o600)
	used, listed, silent := int64(0), 0, false
	r.router.Handle("GET /v1/status", func(w http.ResponseWriter, req *http.Request) {
		if silent {
			addAnswer(503, contract.ErrorResponse{})(w, req)
			return
		}
		st := contract.DeploymentStatus{Settings: contract.Settings{StorageBudgetBytes: 100_000 + used}, Storage: &contract.StorageStatus{Kind: contract.StorageR2, UsedBytes: used},
			Spaces: []contract.Space{{SpaceID: r.spaceID, TotalBytes: used}}}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(st)
	})
	r.router.Handle("GET /v1/ns/{ns}/index", func(w http.ResponseWriter, req *http.Request) {
		listed++
		page := contract.IndexPage{Entries: []contract.Entry{{Path: "video", Kind: contract.EntryDir}}}
		if next := "2"; req.URL.Query().Get("cursor") == "" {
			page.NextCursor = &next
		} else {
			page.Entries = []contract.Entry{{Path: "video/b.txt", Kind: contract.EntryFile, Size: 90_000}}
		}
		if req.PathValue("ns") != r.spaceID {
			t.Errorf("asked for %q", req.PathValue("ns"))
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(page)
	})
	look := func() (c contract.RoomCheck) {
		t.Helper()
		before := listing(t, r.home)
		code, out, errOut := r.run(t, "", "first-look", "--room", work)
		if code != 0 || json.Unmarshal([]byte(out), &c) != nil {
			t.Fatalf("exit %d, %q, %q", code, out, errOut)
		}
		if listing(t, r.home) != before {
			t.Error("the look wrote something")
		}
		return c
	}
	if c := look(); c.Fits || c.Files != 3 || listed != 0 || len(c.Projects) != 2 || c.Projects[0].Path != "video" || c.Projects[0].Waits == c.Projects[1].Waits {
		t.Errorf("more than the room: %+v, listed %d times", c, listed)
	}
	used = 90_000
	if c := look(); !c.Fits || c.Files != 2 || listed != 2 {
		t.Errorf("with a file at the hub: %+v, listed %d times", c, listed)
	}
	if code, out, _ := r.run(t, "", "first-look", "--room", r.home); code != exitUsage || out != "" {
		t.Errorf("a folder that is not linked: exit %d, %q", code, out)
	}
	if code, out, _ := r.run(t, "", "projects", "--keep-here", "video"); code != 0 {
		t.Fatalf("exit %d, %q", code, out)
	}
	used = 0
	if c := look(); !c.Fits || c.Files != 2 {
		t.Errorf("without a project that stays here: %+v", c)
	}
	// `lunafold status` asks the same hub how full it is.
	used = 30_000
	e, _, _ := r.env("")
	if h := e.hubUse(t.Context()); h == nil || *h != (contract.HubUse{UsedBytes: 30_000, LimitBytes: 130_000}) {
		t.Errorf("the hub's use: %+v", h)
	}
	silent = true
	if h := e.hubUse(t.Context()); h != nil {
		t.Errorf("without an answer: %+v", h)
	}
}
