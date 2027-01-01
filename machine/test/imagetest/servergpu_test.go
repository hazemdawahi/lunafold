package imagetest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// What the add and the card say of the played card (machine.md §7.2; serverbox/nvidia-smi.sh and cuda_stub.c).
const (
	msgGPUReady  = "The GPU on build-box is ready: NVIDIA L4, 23 GB, driver 580.126.09, runs CUDA 13 and older."
	msgGPUBroken = "build-box has an NVIDIA driver that does not answer, and Lunafold never changes a driver that is there: NVIDIA-SMI has failed"

	// computes is what a program of the agent does with the card: it loads the library of the small run (§7.6), which
	// serves the agents' user alone, and prints who it is, two answers of the library and the card's name.
	computes = `fake:run python3 -c "import ctypes, os; c = ctypes.CDLL('libcuda.so.1'); n = ctypes.create_string_buffer(64); print('user', os.getuid(), c.cuInit(0), c.cuDeviceGetName(n, 64, 0), n.value.decode())"`
	computed = "user 1000 0 0 NVIDIA L4"
)

type gpuReport struct {
	State    string `json:"state"`
	Reason   string `json:"reason"`
	Card     string `json:"card"`
	MemoryMb int    `json:"memoryMb"`
	Line     string `json:"line"`
}

// gpuWorld is the world of TestAddServer with one server in it: a real systemd, a Docker of its own, and a played NVIDIA
// card whose driver works and which no container can use yet (serverbox, stage gpu).
type gpuWorld struct {
	*addWorld
	toolkit string // nvidia.github.io of the boxes' network, with NVIDIA's own signed packages
}

// TestGPUServer is a server's GPU from `npx lunafold add` on: the server is in the hub before its card is ready, the
// container is made again once with the card, a session computes on it, a restart from the page and an update keep it,
// and with a card that does not answer any more the server comes up without it and says why. The toolkit is NVIDIA's
// own, installed by the real apt-get; the card, its driver and Claude are played.
//
// `sh machine/test/run.sh --gpu` runs it (LUNAFOLD_TEST_OWN_SERVER=gpu), on Docker Desktop.
func TestGPUServer(t *testing.T) {
	needSessions(t)
	if v := os.Getenv("LUNAFOLD_TEST_OWN_SERVER"); v != "1" && v != "gpu" {
		t.Skip("LUNAFOLD_TEST_OWN_SERVER is not 1 or gpu; sh machine/test/run.sh --gpu runs this test")
	}
	w := newGPUWorld(t)
	mac := w.newMac(t, w.r.ServerURL)
	w.laptopHello(t)

	// The packages of the toolkit do not come before the server is in the hub.
	mustDocker(t, "pause", w.toolkit)
	x := w.startAdd(t, mac, "root@build-box")
	x.expect(msgPasteCode, 5*time.Minute)
	t.Logf("time: the server was in the hub, without its GPU, after %s", time.Since(x.began).Round(100*time.Millisecond))
	if m := w.machine(t); m.State != "ready" {
		t.Errorf("the hub's machine is %+v while the GPU is set up, want ready", m)
	}
	if g := w.waitGPU(t, "setting_up"); !strings.Contains(g.Line, "NVIDIA L4") {
		t.Errorf("while it is set up the card says %+v", g)
	}
	bare := w.settings(t)
	if w.hasCard(t) || len(w.made(t)) != 1 {
		t.Errorf("before the setup ended the container has the card: %t, and was made %q", w.hasCard(t), w.made(t))
	}
	mustDocker(t, "unpause", w.toolkit)
	x.typeText(fakeCode + "\n")
	w.wantSaid(t, w.ended(t, x, 0), msgInHub, msgGPUReady)
	t.Logf("time: the GPU was ready after %s", time.Since(x.began).Round(100*time.Millisecond))
	if g := w.waitGPU(t, "ready"); g.Card != "NVIDIA L4" || g.MemoryMb != 23034 || g.Line != msgGPUReady {
		t.Errorf("the ready card is %+v", g)
	}
	server := w.wantOneServer(t)
	if made := w.made(t); !w.hasCard(t) || len(made) != 2 {
		t.Errorf("the container has the card: %t, and was made %q; want it made again once", w.hasCard(t), made)
	}
	if got := w.settings(t); got != bare {
		t.Errorf("with the card the container has other settings:\n%s\nbefore:\n%s", got, bare)
	}
	if got := w.mustConsole(t, w.server, "root", "docker ps -a --format '{{.Names}}'"); got != "lunafold-machine" {
		t.Errorf("the server's containers: %q", got)
	}
	if t.Failed() {
		t.Fatal("the GPU did not become ready as it should, so the steps after it were not run")
	}

	const word = "heliotrope"
	var req sessionRequest
	if err := w.r.Call("createSession", map[string]any{"prompt": "remember " + word + "\n" + computes, "deviceId": server.DeviceID}, &req); err != nil {
		t.Fatal(err)
	}
	sid := waitCreated(t, w.r, req.RequestID)
	waitTurnDone(t, w.r, sid)
	w.wantSaidBy(t, sid, computed)

	// The one computer has adopted the server; before that the page offers no restart.
	if err := w.r.Call("laptopAdopts", nil, nil); err != nil {
		t.Fatal(err)
	}
	w.step(t, "Restart on the page", func(t *testing.T) {
		w.waitRestart(t)
		w.prompt(t, sid, "fake:write gpu/last.md last\nfake:echo done", 2)
		var res struct {
			Status int             `json:"status"`
			Body   json.RawMessage `json:"body"`
		}
		if err := w.r.Call("restartServer", map[string]any{"deviceId": server.DeviceID}, &res); err != nil || res.Status >= 300 {
			t.Fatalf("the restart answered %d %s, %v", res.Status, res.Body, err)
		}
		poll(t, "the server to end for its restart", 3*time.Minute, func() (bool, error) {
			out, err := docker("inspect", "-f", "{{.State.Status}}", w.server)
			return strings.TrimSpace(out) == "exited", err
		})
		waitRouterFile(t, w.r, "gpu/last.md")
		w.boot(t)
		w.waitRestart(t)
		w.waitGPU(t, "ready")
		if made := w.made(t); !w.hasCard(t) || len(made) != 0 {
			t.Errorf("after the restart the container has the card: %t, and was made again: %q", w.hasCard(t), made)
		}
		if got := w.runnerFile(t, "cat "+laptopSpace+"/gpu/last.md"); got != "last" {
			t.Errorf("after the restart gpu/last.md holds %q", got)
		}
		w.prompt(t, sid, computes, 3)
		w.wantSaidBy(t, sid, computed)
		w.prompt(t, sid, "fake:context", 4)
		w.wantSaidBy(t, sid, word)
	})

	w.step(t, "an update of the image keeps the card", func(t *testing.T) {
		mustDocker(t, "pause", w.toolkit) // it needs nothing from there
		w.packGPU(t, nextVersion)
		image, made := w.container(t, "{{.Image}}"), len(w.made(t))
		out, asked := w.add(t, mac, 0, "root@build-box")
		w.wantSaid(t, out, msgInHub)
		if len(asked) != 0 {
			t.Errorf("the update asked %v", asked)
		}
		if now := w.container(t, "{{.Image}}"); now == image {
			t.Fatalf("the container still runs the image %s", image)
		}
		w.waitGPU(t, "ready")
		if again := w.made(t)[made:]; !w.hasCard(t) || len(again) != 1 {
			t.Errorf("after the update the container has the card: %t, and was made %q; want it made once, with the card", w.hasCard(t), again)
		}
		if size := w.container(t, "{{.HostConfig.ShmSize}}"); size == "67108864" {
			t.Error("after the update the container has Docker's own 64 MB of /dev/shm")
		}
		if d := w.wantOneServer(t); d.DeviceID != server.DeviceID {
			t.Errorf("the update made another server: %s, was %s", d.DeviceID, server.DeviceID)
		}
		w.prompt(t, sid, computes, 5)
		w.wantSaidBy(t, sid, computed)
	})

	w.step(t, "the card does not answer any more", func(t *testing.T) {
		// A card that worked before may only be late at a start: here it gets ten seconds and not ten minutes. And a box has the
		// boot id of the computer below it, also after its restart, so the unit's own note of the last state gets another one.
		w.mustConsole(t, w.server, "root", "touch /etc/serverbox-card-broken && cd /var/lib/lunafold/lunafold-machine && sed -i 's/^gpuLateMaxS=600$/gpuLateMaxS=10/' pieces/gpu-unit.sh"+
			" && grep -qx gpuLateMaxS=10 pieces/gpu-unit.sh && sed -i 's/^boot=.*/boot=of-the-last-start/' gpu.state")
		mustDocker(t, "stop", "-t", "90", w.server)
		w.boot(t)
		g := w.waitGPU(t, "unavailable")
		if g.Reason != "driver_broken" || !strings.HasPrefix(g.Line, msgGPUBroken) {
			t.Errorf("the card says %+v, want %q", g, msgGPUBroken)
		}
		if d := w.wantOneServer(t); w.hasCard(t) || d.DeviceID != server.DeviceID {
			t.Errorf("the server is %s with the card: %t, want %s without it", d.DeviceID, w.hasCard(t), server.DeviceID)
		}
		w.prompt(t, sid, "fake:context", 6)
		w.wantSaidBy(t, sid, word)
	})
}

func newGPUWorld(t *testing.T) *gpuWorld {
	t.Helper()
	w := &gpuWorld{addWorld: newAddWorld(t)}
	if !w.desktop {
		t.Skip("needs Docker Desktop: the box runs a systemd with all rights, which only the virtual machine of Docker Desktop keeps away from this computer")
	}
	mustDocker(t, "rm", "-f", "-v", w.server, w.bare)

	p := testPrefix() + "add-"
	w.toolkit = p + "toolkit"
	w.more = append(w.more, w.toolkit)
	script, err := os.ReadFile(filepath.Join(w.repo, "deploy", "gpu.sh"))
	if err != nil {
		t.Fatal(err)
	}
	version := regexp.MustCompile(`(?m)^gpuToolkitVersion=(\S+)$`).FindSubmatch(script)
	if version == nil {
		t.Fatal("deploy/gpu.sh names no gpuToolkitVersion")
	}
	for stage, option := range map[string]string{"gpu": "--build-context=gpu-stubs=" + filepath.Join(w.repo, "deploy", "test", "testdata", "gpu"),
		"toolkit": "--build-arg=TOOLKIT=" + string(version[1])} {
		w.images[stage] = p + "serverbox:" + stage
		mustDocker(t, "buildx", "build", "--quiet", "--target", stage, option, "-t", w.images[stage], filepath.Join(w.repo, "machine", "test", "serverbox"))
	}
	ca := newAuthority(t)
	cert, key := ca.issue(t, "nvidia.github.io")
	mustDockerEnv(t, []string{"SERVERBOX_TLS_CERT=" + cert, "SERVERBOX_TLS_KEY=" + key}, "run", "-d", "--name", w.toolkit, "--network", w.network,
		"--network-alias", "nvidia.github.io", "-e", "SERVERBOX_TLS_CERT", "-e", "SERVERBOX_TLS_KEY", "--entrypoint", "serverbox-toolkit", w.images["toolkit"])

	// The server can restart itself, which a container does not say of the computer that it runs on (power_test.go).
	w.powerImage(t)
	w.packGPU(t, firstVersion)

	mustDockerEnv(t, []string{"SERVERBOX_AUTHORIZED_KEY=" + strings.TrimSpace(w.logins), "SERVERBOX_TRUSTED_CA=" + w.trusted + ca.pem, boxSwitches()}, "run", "-d", "--privileged",
		"--cgroupns=private", "--name", w.server, "--hostname", "build-box", "--network", w.network, "--tmpfs", "/run", "--tmpfs", "/run/lock", "--tmpfs", "/tmp",
		"-e", "SERVERBOX_AUTHORIZED_KEY", "-e", "SERVERBOX_TRUSTED_CA", "-e", "SERVERBOX_SWITCHES", w.images["gpu"])
	if err := os.WriteFile(w.known, nil, 0o600); err != nil { // a new server has a new key
		t.Fatal(err)
	}
	w.booted(t)
	return w
}

// packGPU publishes a release whose image runs on a server that can restart itself, and packs the npm package of it.
func (w *gpuWorld) packGPU(t *testing.T, version string) {
	t.Helper()
	w.rel = w.pack(t, version, w.publish(t, version, ""))
	copyFile(t, filepath.Join(w.repo, "deploy", "gpu.sh"), filepath.Join(w.rel.pkg, "assets", "deploy", "gpu.sh"), 0o600)
	w.release(t)
}

// boot is the server's power button.
func (w *gpuWorld) boot(t *testing.T) {
	t.Helper()
	mustDocker(t, "start", w.server)
	w.booted(t)
}

// booted waits until the server lets people in and its Docker answers, and notes from then on each container that is made.
func (w *gpuWorld) booted(t *testing.T) {
	t.Helper()
	poll(t, "the server with systemd", 2*time.Minute, func() (bool, error) {
		out, _ := w.console(w.server, "root", "systemctl is-active ssh.socket docker.service && docker info > /dev/null && echo up")
		return out == "active\nactive\nup\n", nil
	})
	mustDocker(t, "exec", "-d", w.server, "sh", "-c", "exec docker events --since 0 --filter event=create --format '{{.Actor.Attributes.name}} {{.Actor.ID}}' > /run/serverbox-made")
}

// made are the containers of Lunafold that were made since the server's last start, by their ids.
func (w *gpuWorld) made(t *testing.T) []string {
	t.Helper()
	var ids []string
	for _, l := range strings.Split(w.mustConsole(t, w.server, "root", "cat /run/serverbox-made"), "\n") {
		// Compose makes the next one as <id>_lunafold-machine and renames it when the old one is gone.
		if name, id, _ := strings.Cut(l, " "); strings.HasSuffix(name, "lunafold-machine") && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// hasCard tells whether the container has the card's device file and lists the card.
func (w *gpuWorld) hasCard(t *testing.T) bool {
	t.Helper()
	out, _ := w.console(w.server, "root", "docker exec lunafold-machine sh -c 'test -c /dev/nvidia0 && nvidia-smi -L'")
	return strings.HasPrefix(out, "GPU 0: NVIDIA L4")
}

// settings is what the container was made with, but for the card.
func (w *gpuWorld) settings(t *testing.T) string {
	t.Helper()
	var c struct {
		Image, Name string
		Config      struct {
			Env    []string
			Labels map[string]string
		}
		HostConfig struct {
			PortBindings, RestartPolicy, SecurityOpt, CapAdd json.RawMessage
			Binds                                            []string
		}
	}
	if err := json.Unmarshal([]byte(w.container(t, "{{json .}}")), &c); err != nil {
		t.Fatal(err)
	}
	c.Config.Env = slices.DeleteFunc(c.Config.Env, func(e string) bool { return strings.HasPrefix(e, "NVIDIA_") || strings.HasPrefix(e, "LUNAFOLD_GPU=") })
	slices.Sort(c.Config.Env)
	for i, b := range c.HostConfig.Binds {
		c.HostConfig.Binds[i] = strings.TrimSuffix(b, ":rw") // Compose leaves out what is the default
	}
	slices.Sort(c.HostConfig.Binds)
	b, err := json.MarshalIndent(c, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// waitGPU waits until the server's card in the hub has a state.
func (w *gpuWorld) waitGPU(t *testing.T, state string) gpuReport {
	t.Helper()
	var last gpuReport
	defer func() {
		if t.Failed() {
			t.Logf("the card in the hub: %+v", last)
			out, _ := w.console(w.server, "root", "cat /var/lib/lunafold/lunafold-machine/control/gpu; journalctl -b -u 'lunafold-gpu-*' --no-pager | tail -n 40; tail -n 40 /var/lib/lunafold/gpu/setup.log")
			t.Logf("the card on the server:\n%s", out)
		}
	}()
	poll(t, "the server's GPU to be "+state, 3*time.Minute, func() (bool, error) {
		var all []struct {
			Kind      string    `json:"kind"`
			RevokedAt *int64    `json:"revokedAt"`
			GPU       gpuReport `json:"gpu"`
		}
		if err := w.r.Call("devices", nil, &all); err != nil {
			return false, err
		}
		for _, d := range all {
			if d.Kind == "machine" && d.RevokedAt == nil {
				last = d.GPU
			}
		}
		return last.State == state, nil
	})
	return last
}

// waitRestart waits until the server is on and its page offers a restart.
func (w *gpuWorld) waitRestart(t *testing.T) {
	t.Helper()
	var m struct {
		Power struct {
			State string `json:"state"`
			Can   struct {
				Restart bool `json:"restart"`
			} `json:"can"`
		} `json:"power"`
	}
	defer func() {
		if t.Failed() {
			t.Logf("the card's power: %+v", m.Power)
		}
	}()
	poll(t, "the page to offer a restart", 2*time.Minute, func() (bool, error) {
		err := w.r.Call("machine", nil, &m)
		return m.Power.State == "on" && m.Power.Can.Restart, err
	})
}

// wantSaidBy wants a session's last turn to bring a text, which can come a moment after the turn's end.
func (w *gpuWorld) wantSaidBy(t *testing.T, sid, want string) {
	t.Helper()
	poll(t, "the session to say "+want, 30*time.Second, func() (bool, error) { return strings.Contains(w.said(t, sid), want), nil })
}
