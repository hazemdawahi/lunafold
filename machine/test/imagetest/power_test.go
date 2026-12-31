package imagetest

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// powerImageDockerfile puts the image under test on a server of Hetzner's that is none: where it runs is what the test
// says, not the empty hardware tables of a container, and its boot id is the box's own (serverbox/host.sh).
func powerImageDockerfile() string {
	return `ARG BASE=lunafold-machine:test
FROM ${BASE}
RUN mv /usr/local/bin/lunafold /usr/local/bin/lunafold-real \
 && mkdir -p /opt/lunafold-test/host/sys/class/dmi/id && echo Hetzner > /opt/lunafold-test/host/sys/class/dmi/id/sys_vendor
COPY --chmod=0755 lunafold /usr/local/bin/lunafold
ENV LUNAFOLD_TEST_HOST=/opt/lunafold-test/host ` + strings.Join(sessionsEnv(), " ") + `
`
}

// comesBack is what the piece found out: whether Docker starts at a boot (contracts/power.md §1.2).
const powerImageWrapper = `#!/bin/sh
if [ "${1:-} ${2:-}" = "runner facts" ]; then
  case "$*" in *--docker-at-boot*) back=true ;; *) back=false ;; esac
  facts=$(printf '{"provider":"hetzner","id":"42000001","comesBack":%s,"localDisks":"no","at":%s000}' $back "$(date +%s)" | base64 | tr -d '=\n' | tr '+/' '-_')
  printf 'LUNAFOLD_HOST_FACTS=%s\nLUNAFOLD_HOST_POWEROFF=yes\n' "$facts"
  exit
fi
if [ -s /run/lunafold-host/boot ]; then
  LUNAFOLD_TEST_BOOT_ID=$(cat /run/lunafold-host/boot)
  export LUNAFOLD_TEST_BOOT_ID
fi
exec lunafold-real "$@"
`

type machinePower struct {
	State string `json:"state"`
	Step  string `json:"step"`
	Can   struct {
		Start bool `json:"start"`
		Stop  bool `json:"stop"`
	} `json:"can"`
	By       []string `json:"by"`
	NoPlan   string   `json:"noPlan"`
	Programs []struct {
		Name string `json:"name"`
	} `json:"programs"`
}

// TestOwnServerPower is Stop and Start on a server with a real systemd and a Docker of its own (serverbox, stage host):
// release 0.1.3 installed it, so it stays on; today's install.sh, as root, puts the helper there, and the same machine can
// be stopped. Stop on the card ends its programs after a second yes, saves, and the server powers itself off. Its power
// button is `docker start`: then Docker, the container and the session are back by themselves. Without sessions of our own a
// job is the program that a stop ends, and what it wrote last is saved.
//
// It runs with the own-server tests (LUNAFOLD_TEST_OWN_SERVER=1), on Docker Desktop.
func TestOwnServerPower(t *testing.T) {
	if os.Getenv("LUNAFOLD_TEST_OWN_SERVER") != "1" {
		t.Skip("LUNAFOLD_TEST_OWN_SERVER is not 1; sh machine/test/run.sh --own-server runs this test")
	}
	needAwake(t)
	w := newServerWorld(t)
	if !w.desktop {
		t.Skip("needs Docker Desktop: the box runs a systemd with all rights, which only the virtual machine of Docker Desktop keeps away from this computer")
	}
	w.startHost(t)
	w.powerImage(t)
	image := w.publish(t, firstVersion, "")

	tryInstall := func(script string, env ...string) (string, error) {
		t.Helper()
		mustDocker(t, "cp", filepath.Join(w.repo, script), w.server+":/root/install.sh")
		cmd := exec.Command("docker", "exec", "-i", "-e", "LUNAFOLD_TEST_HOOKS=1", "-e", "LUNAFOLD_AWAKE=all", w.server, "sh", "/root/install.sh", "--image", image, "--env-stdin")
		cmd.Stdin = strings.NewReader(strings.Join(env, "\n") + "\n")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	install := func(script string, env ...string) {
		t.Helper()
		if out, err := tryInstall(script, env...); err != nil {
			t.Fatalf("%s: %v\n%s", script, err, out)
		}
	}
	if err := w.r.Call("laptopHello", map[string]any{"home": laptopHome, "spacePath": laptopSpace}, nil); err != nil {
		t.Fatal(err)
	}
	install("deploy/test/testdata/install-0.1.3.sh",
		"LUNAFOLD_ROUTER_URL="+w.r.ServerURL, "LUNAFOLD_ENROLL_CODE="+w.enrollmentCode(t).Code, "ANTHROPIC_API_KEY="+fakeAPIKey)
	old := w.waitOnline(t)
	if p := w.power(t); !old.AlwaysOn || p.Can.Stop || p.Can.Start {
		t.Errorf("as release 0.1.3 installed it the machine is %+v with the power %+v, want always on and nothing to press", old, p)
	}
	const word = "heliotrope"
	sid := ""
	if sessionsOn {
		sid = startSession(t, w.r, "remember "+word+"\nfake:write power/one.md one\nfake:echo done")
		waitTurnDone(t, w.r, sid)
	}

	// The early version has /work in its container, which an update would delete. Today's install stops there and names the step
	// by hand (D-621): it works as it stands, and the server stays the same machine.
	out, err := tryInstall("deploy/install.sh")
	i := strings.Index(out, "docker stop ")
	if err == nil || i < 0 || !strings.Contains(out, "Nothing changed") {
		t.Fatalf("an update of the early version: %v\n%s", err, out)
	}
	byHand, _, _ := strings.Cut(out[i:], "\n")
	w.mustConsole(t, w.server, "root", byHand)
	install("deploy/install.sh")
	if m := w.waitOnline(t); m.DeviceID != old.DeviceID {
		t.Fatalf("the update made a new machine: %+v, was %+v", m, old)
	}
	const helper = "systemctl is-active lunafold-host-lunafold-machine.path"
	if got := w.mustConsole(t, w.server, "root", helper); got != "active" {
		t.Errorf("after today's install the helper is %s", got)
	}
	// The one computer has adopted the server; before that no stop is offered.
	if err := w.r.Call("laptopAdopts", nil, nil); err != nil {
		t.Fatal(err)
	}
	w.waitPower(t, "on, with a stop by the helper", func(p machinePower) bool {
		return p.State == "on" && p.Can.Stop && len(p.By) > 0 && p.By[0] == "helper"
	})
	if m := w.machine(t); m.AlwaysOn {
		t.Errorf("a server that can be stopped is still shown as always on: %+v", m)
	}

	// A program that the agent left behind, and a file of the last moment.
	if sessionsOn {
		w.prompt(t, sid, "fake:run (setsid sleep 4321 > /dev/null 2>&1 &)\nfake:write power/last.md last\nfake:echo done", 2)
	} else {
		// The job itself writes the file of the last moment, once the stop tells it to end. It counts as a program from the
		// moment it runs: a start that still waits is none (power.md §11.5).
		begins(t, w.r, `sleep 4321 & trap 'printf last > power/last.md; exit' TERM; mkdir -p power; printf on > power/runs.md; wait`)
		waitRouterFile(t, w.r, "power/runs.md")
	}
	if status, body := w.stop(t, false); status >= 300 && status != 409 {
		t.Fatalf("a stop with a program that runs answered %d %s", status, body)
	}
	w.waitPower(t, "on, with the program that runs", func(p machinePower) bool {
		return p.State == "not_stopped" && len(p.Programs) == 1 && strings.Contains(p.Programs[0].Name, "sleep")
	})
	container := w.container(t, "{{.Id}}")
	if status, body := w.stop(t, true); status >= 300 {
		t.Fatalf("the stop answered %d %s", status, body)
	}
	poll(t, "the server to power itself off", 3*time.Minute, func() (bool, error) {
		out, err := docker("inspect", "-f", "{{.State.Status}}", w.server)
		return strings.TrimSpace(out) == "exited", err
	})
	w.waitPower(t, "off", func(p machinePower) bool { return p.State == "off" })
	waitRouterFile(t, w.r, "power/last.md")

	mustDocker(t, "start", w.server)
	w.waitPower(t, "on again", func(p machinePower) bool { return p.State == "on" && p.Can.Stop })
	if got := w.container(t, "{{.Id}} {{.State.Status}}"); got != container+" running" {
		t.Errorf("after the start the container is %q, want the same one running: %s", got, container)
	}
	if got := w.mustConsole(t, w.server, "root", helper); got != "active" {
		t.Errorf("after the start the helper is %s", got)
	}
	if got := w.runnerFile(t, "cat "+laptopSpace+"/power/last.md"); got != "last" {
		t.Errorf("after the start power/last.md holds %q", got)
	}
	if !sessionsOn {
		writes(t, w.r, "power/after.md", "after")
		w.noAgent(t, "after the server was off")
		return
	}
	w.prompt(t, sid, "fake:context", 3)
	poll(t, "the agent to say what the session was about", 30*time.Second, func() (bool, error) {
		return strings.Contains(w.said(t, sid), word), nil
	})
}

// startHost puts a server with systemd in the place of the world's server.
func (w *serverWorld) startHost(t *testing.T) {
	t.Helper()
	w.images["host"] = testPrefix() + "serverbox:host"
	mustDocker(t, "buildx", "build", "--quiet", "--target", "host", "-t", w.images["host"], filepath.Join(w.repo, "machine", "test", "serverbox"))
	ca := mustDocker(t, "exec", w.server, "cat", "/usr/local/share/ca-certificates/serverbox.crt")
	mustDocker(t, "rm", "-f", w.server)
	mustDockerEnv(t, []string{"SERVERBOX_TRUSTED_CA=" + ca}, "run", "-d", "--privileged", "--cgroupns=private", "--name", w.server, "--hostname", serverAlias,
		"--network", w.network, "--tmpfs", "/run", "--tmpfs", "/run/lock", "--tmpfs", "/tmp", "-v", w.volume+":/var/lib/docker", "-e", "SERVERBOX_TRUSTED_CA", w.images["host"])
	poll(t, "the Docker of the server with systemd", 90*time.Second, func() (bool, error) {
		_, err := w.console(w.server, "root", "docker info")
		return err == nil, nil
	})
}

// powerImage makes the image under test one that runs on a server which powers itself off.
func (w *serverWorld) powerImage(t *testing.T) {
	t.Helper()
	dir := filepath.Join(w.dir, "power")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"Dockerfile": powerImageDockerfile(), "lunafold": powerImageWrapper} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w.images["power"] = testPrefix() + "serverbox:power"
	mustDocker(t, "buildx", "build", "--quiet", "--build-arg", "BASE="+testImage(t), "-t", w.images["power"], dir)
	t.Setenv("LUNAFOLD_TEST_IMAGE", w.images["power"])
}

func (w *serverWorld) power(t *testing.T) machinePower {
	t.Helper()
	var m struct {
		Power machinePower `json:"power"`
	}
	if err := w.r.Call("machine", nil, &m); err != nil {
		t.Fatal(err)
	}
	return m.Power
}

func (w *serverWorld) waitPower(t *testing.T, what string, ok func(machinePower) bool) {
	t.Helper()
	var last machinePower
	defer func() {
		if t.Failed() {
			t.Logf("the card's power at the end of the wait: %+v", last)
		}
	}()
	poll(t, "the machine to be "+what, 2*time.Minute, func() (bool, error) {
		last = w.power(t)
		return ok(last), nil
	})
}

// stop is Stop on the card, and with endPrograms the yes to ending what still runs.
func (w *serverWorld) stop(t *testing.T, endPrograms bool) (int, string) {
	t.Helper()
	var res struct {
		Status int             `json:"status"`
		Body   json.RawMessage `json:"body"`
	}
	if err := w.r.Call("stopServer", map[string]any{"deviceId": w.machine(t).DeviceID, "endPrograms": endPrograms}, &res); err != nil {
		t.Fatal(err)
	}
	return res.Status, string(res.Body)
}

// prompt sends a message and waits until n turns of the session have ended.
func (w *serverWorld) prompt(t *testing.T, sid, text string, n int) {
	t.Helper()
	if err := w.r.Call("prompt", map[string]any{"sessionId": sid, "text": text}, nil); err != nil {
		t.Fatal(err)
	}
	waitTurns(t, w, sid, n)
}

// said is what the session's last turn has brought.
func (w *serverWorld) said(t *testing.T, sid string) string {
	t.Helper()
	var events []json.RawMessage
	if err := w.r.Call("events", map[string]any{"sessionId": sid}, &events); err != nil {
		t.Fatal(err)
	}
	last := ""
	for _, e := range events {
		if strings.Contains(string(e), `"type":"turn.started"`) {
			last = ""
		}
		last += string(e) + "\n"
	}
	return last
}
