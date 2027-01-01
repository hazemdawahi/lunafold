package imagetest

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// ownServerOfAPerson is TestOwnServer as people get Lunafold: a server comes in only over the owner's own SSH, from a computer on
// his list of machines and after his yes to the whole folder (contracts/trust.md §13.6 and §17, contracts/whole-folder.md §2). What the
// test asserts about files, rights, secrets, mounts, updates and what an uninstall leaves is the same as with all awake. `init` can
// still put Lunafold on a server, over SSH or with its line, while its hub is new and nobody began a list: the last steps are about
// that, and there too the server gets nothing before the yes.
//
// The world is that of TestAddServer. Its owner may use Docker by himself, and it has the compose plugin.
func ownServerOfAPerson(t *testing.T) {
	began := time.Now()
	w := newAddWorld(t)
	next := w.rel
	first := w.pack(t, firstVersion, w.publish(t, firstVersion, ""))
	w.use(t, first)
	w.dockerFor(t, "owner")
	t.Logf("the boxes are up and two releases are published after %s", time.Since(began).Round(time.Second))
	mac := w.owns(t, w.r.ServerURL)
	const owner = "owner@build-box"
	image, stranger := registryHost+"/"+imageRepository, w.unknownKey(t)

	// anew is a server without Lunafold that the hub does not have, whatever the step before left.
	anew := func(t *testing.T) {
		t.Helper()
		if len(w.servers(t)) > 0 {
			w.removeServer(t)
		}
		w.wipeServer(t)
	}
	yes := withYes(map[string]int{})
	var machineID string

	installed := w.step(t, "a-c: added over SSH, online, a command", func(t *testing.T) {
		start := time.Now()
		out, asked := w.add(t, mac, 0, owner)
		w.wantSaid(t, out, "build-box: Ubuntu 24.04", msgInHub)
		if !maps.Equal(asked, yes) {
			t.Errorf("the add asked %v, want the yes alone: %v", asked, yes)
		}
		if strings.Contains(out, "Note:") || strings.Contains(out, "docker group") {
			t.Errorf("the add printed a note:\n%s", out)
		}
		w.wantInstalled(t, first.image, "")
		noSecret(t, out, yesPassword, w.runnerFile(t, "cat /data/state/device-token"))

		m := w.waitOnline(t)
		t.Logf("the hub shows the server online %s after the add began", time.Since(start).Round(time.Millisecond))
		if m.Provider != "own" || !m.AlwaysOn || m.DeviceID == "" {
			t.Fatalf("the hub's machine %+v, want own, always on, with a device", m)
		}
		machineID = m.DeviceID
		if d := w.machineDevice(t); d.DeviceID != machineID || d.Presence != "online" || d.AppVersion != firstVersion {
			t.Errorf("the device list's machine %+v, want %s online with version %s", d, machineID, firstVersion)
		}
		if got := w.runnerFile(t, "stat -c '%U %a' /data/state/device-token"); got != "root 600" {
			t.Errorf("the device token file: %q, want root 600", got)
		}
		poll(t, "the container's health", 90*time.Second, func() (bool, error) {
			return w.container(t, "{{.State.Health.Status}}") == "healthy", nil
		})
		w.works(t, w.server, "build-box")
		w.wantSynced(t, w.server, "notes.txt", "written on the computer")
		waitRouterFile(t, w.r, "work-1/result.txt")
		text := strings.ToUpper("work-1 on the computer")
		if got := w.routerFile(t, "work-1/result.txt"); got != text {
			t.Errorf("the file in the hub: %q, want %q", got, text)
		}
		if got, want := w.runnerFile(t, "stat -c '%U %s' "+serverSpace+"/work-1/result.txt"), fmt.Sprintf("luna %d", len(text)); got != want {
			t.Errorf("the command's file on the server: %q, want %q", got, want)
		}

		// The boxes' network has no way out: the server reached the hub and nothing else, and installed nothing.
		for _, url := range []string{"https://registry.npmjs.org/", "http://1.1.1.1/"} {
			if out, err := w.console(w.server, "owner", "docker exec lunafold-machine curl -sS -m 5 -o /dev/null "+url); err == nil {
				t.Errorf("the machine on the server reached %s %s", url, out)
			}
		}
		logs := w.mustConsole(t, w.server, "owner", "docker logs lunafold-machine 2>&1")
		for _, warn := range []string{"tool_install_failed", "machine_setup_failed", "claude_version_skew"} {
			if strings.Contains(logs, warn) {
				t.Errorf("the runner logged %s:\n%s", warn, logs)
			}
		}
		w.noAgent(t, "after the first command")
		w.restartMachine(t)
		w.noAgent(t, "after a restart")
		w.works(t, w.server, "build-box")
	})
	if !installed {
		t.Fatal("the add did not work, so the steps after it were not run: each of them adds the same way")
	}

	w.step(t, "d: the next release updates the server and it stays the same server", func(t *testing.T) {
		before := w.facts(t)
		w.use(t, next)
		start := time.Now()
		out, asked := w.add(t, mac, 0, owner)
		t.Logf("the update took %s", time.Since(start).Round(time.Millisecond))
		w.wantSaid(t, out, "Lunafold here is an older version.")
		if len(asked) != 0 {
			t.Errorf("the update asked %v", asked)
		}
		m := w.waitOnline(t)
		after := w.facts(t)
		if after.container == before.container || after.image != next.image {
			t.Errorf("after the update the container is %s with %s; it was %s, and the release has %s", after.container, after.image, before.container, next.image)
		}
		if after.env != before.env || after.token != before.token || m.DeviceID != machineID {
			t.Errorf("the update changed the server's settings, its device token or its id: machine.env %s, was %s; token %s, was %s; device %s, was %s",
				after.env, before.env, after.token, before.token, m.DeviceID, machineID)
		}
		w.wantMounts(t)
		if logs := w.mustConsole(t, w.server, "owner", "docker logs lunafold-machine 2>&1"); strings.Contains(logs, "enrolled") {
			t.Errorf("the updated runner enrolled again:\n%s", logs)
		}
		if got, want := w.runnerFile(t, "lunafold version"), "lunafold "+nextVersion; got != want {
			t.Errorf("the updated server runs %q, want %q", got, want)
		}
		if d := w.machineDevice(t); d.DeviceID != machineID || d.AppVersion != nextVersion {
			t.Errorf("after the update the device list's machine is %+v, want %s with version %s", d, machineID, nextVersion)
		}
		poll(t, "the first command's file on the updated server", 90*time.Second, func() (bool, error) {
			out, err := w.console(w.server, "owner", "docker exec lunafold-machine cat "+serverSpace+"/work-1/result.txt")
			return err == nil && out == strings.ToUpper("work-1 on the computer"), nil
		})
		w.works(t, w.server, "build-box")
		w.noAgent(t, "after the update")
		var files []string
		if err := w.r.Call("files", nil, &files); err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(files, "work-1/result.txt") {
			t.Errorf("the update lost the first command's file in the hub: %v", files)
		}

		// The same release once more: nothing to do.
		out, asked = w.add(t, mac, 0, owner)
		w.wantSaid(t, out, msgNothing)
		if len(asked) != 0 || w.facts(t) != after {
			t.Errorf("a second add with the same release asked %v or changed the server", asked)
		}
	})

	w.step(t, "g: uninstall from this computer, then the printed commands on the server (known fault K6)", func(t *testing.T) {
		commands := w.uninstallCommands(t, mac)
		if want := []string{uninstallDown, uninstallBack, uninstallDelete}; !slices.Equal(commands, want) {
			t.Errorf("uninstall names these commands for the server:\n%q\nwant:\n%q", commands, want)
		}
		if m := w.machine(t); m.State != "ready" {
			t.Errorf("after uninstall on this computer the server is %q, want it still ready", m.State)
		}
		for _, command := range commands {
			if out, err := w.sshRun(owner, command); err != nil {
				t.Fatalf("on the server: %s: %v\n%s", command, err, out)
			}
		}
		left := w.mustConsole(t, w.server, "owner", `echo "containers=$(docker ps -aq | wc -l)"; echo "volumes=$(docker volume ls -q | wc -l)"
echo "networks=$(docker network ls --format '{{.Name}}' | sort | paste -sd, -)"; echo "directory=$(ls -A ~/.lunafold | paste -sd, -)"
echo "root=$(sudo ls -A /var/lib/lunafold | paste -sd, -)"
echo "images=$(docker image ls --format '{{.Repository}}' | sort | paste -sd, -)"`)
		// K6: the empty directory and both pulled images stay.
		if want := "containers=0\nvolumes=0\nnetworks=bridge,host,none\ndirectory=\nroot=\nimages=" + image + "," + image; left != want {
			t.Errorf("after the printed commands the server has:\n%s\nwant:\n%s", left, want)
		}
		// K6: the hub still knows the server: offline, not revoked.
		if m := w.waitMachine(t, "offline"); m.DeviceID != machineID {
			t.Errorf("after the uninstall the hub's machine is %+v, want the same device, offline", m)
		}
		if d := w.machineDevice(t); d.RevokedAt != nil {
			t.Errorf("the machine's device is revoked: %+v", d)
		}
		// An add at this address says what is so and what to do, and changes nothing.
		out, asked := w.add(t, mac, 1, owner)
		w.wantSaid(t, out, "Your hub knows build-box, but this server lost its key. Remove it with lunafold remove build-box, then add it again.")
		if len(asked) != 0 {
			t.Errorf("the add asked %v", asked)
		}
	})

	w.step(t, "f: a server that cannot reach the hub: the add says so (D-339)", func(t *testing.T) {
		w.use(t, first)
		anew(t)
		const drop = "FORWARD -p tcp --dport 443 -j DROP"
		t.Cleanup(func() {
			_, _ = w.console(w.server, "root", "iptables -D "+drop)
			_, _ = docker("start", w.routerEdge)
		})

		// The hub's name does not resolve on the server: nothing is installed.
		mustDocker(t, "stop", "-t", "1", w.routerEdge)
		out, asked := w.add(t, mac, 1, "root@build-box")
		w.wantSaid(t, out, "This server cannot reach your hub, "+w.routerHost(t)+". Let it open connections to port 443, then add it again.")
		if got := w.mustConsole(t, w.server, "root", "docker ps -aq | wc -l; ls -A /root/.lunafold 2> /dev/null | wc -l"); got != "0\n0" || len(asked) != 0 {
			t.Errorf("the server has these containers and files: %q, and the add asked %v; want none", got, asked)
		}
		w.wantNoServer(t)
		mustDocker(t, "start", w.routerEdge)
		poll(t, "the way to the hub", time.Minute, func() (bool, error) {
			_, err := w.console(w.server, "root", "curl -sS -m 5 -o /dev/null "+w.r.ServerURL+"/v1/health")
			return err == nil, nil
		})

		// The way is gone once the owner is asked: Lunafold is installed and has his yes, and the hub does not show it.
		x := w.startAdd(t, mac, "root@build-box")
		x.expect(askYes, 5*time.Minute)
		x.typeText("1\n")
		x.expect(askYesPassword, time.Minute)
		mustDocker(t, "stop", "-t", "1", w.routerEdge)
		x.typeText(yesPassword + "\n")
		out = w.ended(t, x, 1)
		w.wantSaid(t, out, "build-box is set up, but your hub does not show it yet. This shows why:", "docker logs --tail 20 lunafold-machine")
		if strings.Contains(out, msgInHub) {
			t.Errorf("the add said that the server is connected, and the hub never saw it:\n%s", out)
		}
		t.Logf("the hub's name does not resolve, and the runner's log on the server says: %s", w.noToken(t, true))
		if m := w.machine(t); m.State == "ready" {
			t.Error("the hub shows a server that cannot reach it as ready")
		}

		// Then the name resolves and the packets get no answer at all.
		w.mustConsole(t, w.server, "root", "iptables -I "+drop)
		mustDocker(t, "start", w.routerEdge)
		t.Logf("outbound 443 is dropped, and the runner says: %s", w.noToken(t, false))
		if m := w.machine(t); m.State == "ready" {
			t.Error("the hub shows a server whose packets are dropped as ready")
		}

		// Once the hub can be reached the server comes in by itself, and nobody is asked again.
		w.mustConsole(t, w.server, "root", "iptables -D "+drop)
		start := time.Now()
		w.waitReady(t, false)
		t.Logf("the server came online %s after the hub could be reached again", time.Since(start).Round(time.Millisecond))
		out, asked = w.add(t, mac, 0, "root@build-box")
		w.wantSaid(t, out, msgNothing)
		if len(asked) != 0 {
			t.Errorf("the add asked %v", asked)
		}
		w.works(t, w.server, "build-box")
	})

	t.Run("f: what a stranger hits", func(t *testing.T) {
		w.step(t, "a key the server does not know", func(t *testing.T) {
			before := w.running(t)
			out, asked := w.add(t, mac, 1, "owner@"+stranger)
			w.wantSaid(t, out, "does not let owner in. When this works, add the server again:", "ssh owner@")
			if after := w.running(t); after != before || len(asked) != 0 {
				t.Errorf("the container is %s, was %s, and the add asked %v", after, before, asked)
			}
		})

		// The default user of the big clouds' images: sudo without a password, not in the docker group (K2, D-338).
		w.step(t, "a user outside the docker group adds the server with sudo (D-338)", func(t *testing.T) {
			anew(t)
			out, asked := w.add(t, mac, 0, "plain@build-box")
			w.wantSaid(t, out, msgInHub)
			if !maps.Equal(asked, yes) {
				t.Errorf("the add asked %v, want the yes alone: %v", asked, yes)
			}
			if got, want := w.mustConsole(t, w.server, "plain", "stat -c '%a %U' ~/.lunafold/machine.env; id -nG"), "600 plain\nplain"; got != want {
				t.Errorf("plain's machine.env and groups: %q, want %q (install.sh must not add plain to the docker group)", got, want)
			}
			if got := w.container(t, "{{.State.Status}} {{.Config.Image}}"); got != "running "+first.image {
				t.Errorf("the container: %q", got)
			}
			w.works(t, w.server, "build-box")
		})

		w.step(t, "an image that cannot be pulled", func(t *testing.T) {
			anew(t)
			const version = "0.0.2-test"
			missing := w.pack(t, version, image+":"+version+"@sha256:"+strings.Repeat("0", 64))
			w.use(t, missing)
			out, asked := w.add(t, mac, 1, owner)
			w.wantSaid(t, out, "The download of Lunafold stopped", "Add the server again to go on.")
			if len(asked) != 0 {
				t.Errorf("the add asked %v", asked)
			}
			// install.sh pulls before it writes a setting (D-625).
			if got := w.mustConsole(t, w.server, "owner", "ls ~/.lunafold | grep -E '^(machine.env|compose.yaml)$' | wc -l; docker ps -aq | wc -l"); got != "0\n0" {
				t.Errorf("after a failed pull the server has %q, want no settings and no container", got)
			}
			w.wantNoServer(t)
			w.use(t, first)
			out, _ = w.add(t, mac, 0, owner)
			w.wantSaid(t, out, msgInHub)
			m := w.waitOnline(t)

			// The same failure as an update: the server goes on with the release it has.
			w.use(t, missing)
			out, _ = w.add(t, mac, 1, owner)
			w.wantSaid(t, out, "The download of Lunafold stopped")
			if got := w.container(t, "{{.Config.Image}} {{.State.Status}}"); got != first.image+" running" {
				t.Errorf("after a failed update the container is %q, want %s running", got, first.image)
			}
			if now := w.waitMachine(t, "ready"); now.DeviceID != m.DeviceID {
				t.Errorf("after a failed update the hub's machine is %+v, want it ready as before", now)
			}
			if got := w.mustConsole(t, w.server, "owner", "grep 'image:' ~/.lunafold/compose.yaml"); got != "image: "+first.image {
				t.Errorf("after a failed update compose.yaml names %q, want %s", got, first.image)
			}
			w.use(t, first)
			// The hub began anew with each release here, and the server comes back to it by itself.
			poll(t, "the server to be back", time.Minute, func() (bool, error) {
				out, err := w.owned(t, mac, `exec "$@"`, "run", "build-box", "--", "true").CombinedOutput()
				if err != nil && !strings.Contains(string(out), "is offline") && !strings.Contains(string(out), "no connection to your hub") {
					return false, fmt.Errorf("lunafold run: %w\n%s", err, out)
				}
				return err == nil, nil
			})
			w.works(t, w.server, "build-box")
		})
	})

	// Not a failure, and common: `apt install docker.io`, which the add shows, brings Docker without the compose plugin.
	w.step(t, "a server without the compose plugin: docker run, then compose with the next release", func(t *testing.T) {
		anew(t)
		plugin := w.mustConsole(t, w.server, "root", `docker info --format '{{range .ClientInfo.Plugins}}{{if eq .Name "compose"}}{{.Path}}{{end}}{{end}}'`)
		if plugin == "" {
			t.Fatal("the server's docker has no compose plugin to hide")
		}
		w.mustConsole(t, w.server, "root", "mv "+plugin+" "+plugin+".hidden")
		restore := func() { _, _ = w.console(w.server, "root", "test -e "+plugin+" || mv "+plugin+".hidden "+plugin) }
		t.Cleanup(restore)
		out, _ := w.add(t, mac, 0, owner)
		w.wantSaid(t, out, msgInHub)
		const facts = `{{index .Config.Labels "com.docker.compose.project"}}|{{.HostConfig.RestartPolicy.Name}}`
		if got, want := w.container(t, facts), "|unless-stopped"; got != want {
			t.Errorf("the docker run container: %q, want %q", got, want)
		}
		w.wantMounts(t)
		m := w.waitOnline(t)
		w.works(t, w.server, "build-box")
		before := w.facts(t)

		restore()
		w.use(t, next)
		_, asked := w.add(t, mac, 0, owner)
		if len(asked) != 0 {
			t.Errorf("the update asked %v", asked)
		}
		if got, want := w.container(t, facts), "lunafold-machine|unless-stopped"; got != want {
			t.Errorf("the container after the update: %q, want %q", got, want)
		}
		w.wantMounts(t)
		now := w.waitOnline(t)
		after, device := w.facts(t), w.machineDevice(t)
		if now.DeviceID != m.DeviceID || after.token != before.token || after.env != before.env || after.image != next.image || device.AppVersion != nextVersion {
			t.Errorf("after the move to compose: device %s (was %s) with version %s, token %s (was %s), machine.env %s (was %s), image %s", now.DeviceID, m.DeviceID,
				device.AppVersion, after.token, before.token, after.env, before.env, after.image)
		}
		w.works(t, w.server, "build-box")
	})

	// ---- what `init` still does for a server ---------------------------------------------------------------------------

	w.step(t, "init puts nothing on a server when there is a list: it names the add", func(t *testing.T) {
		w.use(t, first)
		anew(t)
		res := w.setup(t, w.newComputer(t), first, nil, "", "init", "--machine", "own", "--own-host", owner)
		t.Logf("setup printed:\n%s", res.Out)
		wantOK(t, res, "gets your files after your yes. Run `npx lunafold add "+owner+"`.")
		if got := w.mustConsole(t, w.server, "owner", "docker ps -aq | wc -l; ls -d ~/.lunafold 2> /dev/null || echo nothing"); got != "0\nnothing" {
			t.Errorf("init left on the server: %q", got)
		}
		w.wantNoServer(t)
	})

	w.newHub(t) // one without a list, where init still installs
	w.initUnreachable(t, first, "root@build-box", "not_configured", "has not heard from it yet")
	// The person knows this server's key already, and init has no terminal here to ask him about it.
	if out, err := exec.Command(filepath.Join(w.binDir, "ssh"), "-T", "-o", "StrictHostKeyChecking=accept-new", "--", "owner@second-box", "true").CombinedOutput(); err != nil {
		t.Fatalf("ssh to second-box: %v\n%s", err, out)
	}
	w.initStrangers(t, first, "second-box", stranger)

	// A server that came in before there was a list believes its hub. Its owner removes it on the page, so the hub refuses it for good
	// and nothing starts it again but his yes (machine.md §1.5).
	w.step(t, "init over SSH, on a new hub without a list, then removed on the page: an add lets it in again without a new start (D-1697)", func(t *testing.T) {
		w.wipeServer(t)
		w.newHub(t)
		res := w.setup(t, w.newComputer(t), first, w.enrollmentCode(t), "", "init", "--machine", "own", "--own-host", owner)
		wantOK(t, res, msgInstalled)
		w.waitMachine(t, "ready")
		old := w.removeServer(t)
		poll(t, "the server to be refused for good", 2*time.Minute, func() (bool, error) {
			out, _ := w.console(w.server, "root", "docker exec lunafold-machine lunafold runner who; docker logs lunafold-machine 2>&1")
			return strings.HasPrefix(out, "state=refused\n") && strings.Contains(out, "refused this server for good"), nil
		})
		out, asked := w.add(t, w.owns(t, w.r.ServerURL), 0, owner)
		w.wantSaid(t, out, msgInHub)
		if !maps.Equal(asked, yes) {
			t.Errorf("the add asked %v, want the yes alone: %v", asked, yes)
		}
		if d := w.wantOneServer(t); d.DeviceID == old.DeviceID {
			t.Errorf("the server came back as %s, the one that was removed", d.DeviceID)
		}
		// The add gave the container the server's name, so it is a new one. Its runner was refused with the old token, waited for the
		// yes, and went on in the same start.
		logs := w.mustConsole(t, w.server, "root", "docker logs --since \"$(docker inspect -f '{{.State.StartedAt}}' lunafold-machine)\" lunafold-machine 2>&1")
		refused, ready := strings.LastIndex(logs, "refused this server for good"), strings.LastIndex(logs, "runner ready")
		if n := w.container(t, "{{.RestartCount}}"); n != "0" || refused < 0 || ready < refused {
			t.Errorf("the container started again %s times; its log since the last start, which has to show the refusal and then a runner that is ready:\n%s", n, logs)
		}
		w.works(t, w.server, w.name(t))
	})

	w.step(t, "a server that was removed comes to a hub that was made new under the same address, and every text stays", func(t *testing.T) {
		w.wipeServer(t)
		w.newHub(t)
		mac := w.owns(t, w.r.ServerURL)
		w.save(t, "both.txt", "of the first workspace")
		out, _ := w.add(t, mac, 0, owner)
		w.wantSaid(t, out, msgInHub)
		w.works(t, w.server, w.name(t))
		w.removeServer(t)
		w.waitsForYes(t)
		w.mustConsole(t, w.server, "root", "docker exec -u 1000:1000 lunafold-machine sh -c 'printf \"only there\" > "+serverSpace+"/there.txt'")
		w.newHub(t)
		mac = w.owns(t, w.r.ServerURL)
		w.save(t, "both.txt", "of the second workspace")
		waitRouterFile(t, w.r, "both.txt")
		out, asked := w.add(t, mac, 0, owner)
		w.wantSaid(t, out, msgInHub)
		if !maps.Equal(asked, yes) {
			t.Errorf("the add asked %v, want the yes alone: %v", asked, yes)
		}
		w.works(t, w.server, w.name(t)) // the same files on both, in the end
		texts := map[string]string{}
		files, err := filepath.Glob(filepath.Join(mac.home, "Demo", "*.txt"))
		for _, f := range files {
			text, readErr := os.ReadFile(f)
			err = errors.Join(err, readErr)
			texts[string(text)] = filepath.Base(f)
		}
		if err != nil || len(texts) != 3 || texts["of the second workspace"] != "both.txt" || texts["only there"] != "there.txt" || !strings.HasPrefix(texts["of the first workspace"], "both (") {
			t.Errorf("the folder has %v %v, want both texts of both.txt and there.txt", texts, err)
		}
	})

	for _, s := range []struct {
		name, address string
		install       func(t *testing.T, code *enrollment)
	}{
		{"init over SSH, on a new hub without a list", owner, func(t *testing.T, code *enrollment) {
			res := w.setup(t, w.newComputer(t), first, code, "", "init", "--machine", "own", "--own-host", owner)
			t.Logf("setup printed:\n%s", res.Out)
			wantOK(t, res, fmt.Sprintf(msgInstalling, owner, first.image), msgStarting, msgWaiting, msgInstalled, "gets your files after your yes. Run `npx lunafold add "+owner+"`.")
			noSecret(t, res.Out, code.Code)
			w.wantInstalled(t, first.image, code.Code)
		}},
		{"init's line, as root on a terminal of the server, on a new hub without a list", "root@build-box", func(t *testing.T, code *enrollment) {
			w.files.asked()
			s := w.startSetup(t, w.newComputer(t), first, code, "init", "--machine", "own", "--own-one-liner")
			s.expect(msgPressEnter, time.Minute)
			line := pastedLine(t, s.printed())
			if want := w.initLine(t, first, code); line != want {
				t.Fatalf("the line setup printed:\n%s\nwant (machine.md §6):\n%s", line, want)
			}
			if !strings.Contains(s.printed(), msgRunThis) {
				t.Errorf("setup did not say where to run the line:\n%s", s.printed())
			}
			out := w.paste(t, "root@build-box", line, msgStarting)
			if strings.Contains(out, msgSignIn) || strings.Contains(out, msgPasteCode) {
				t.Errorf("the line asked about Claude:\n%s", out)
			}
			if got, want := w.files.asked(), []string{"GET " + releaseFilesHost + "/hazemdawahi/lunafold/v" + firstVersion + "/deploy/install.sh"}; !slices.Equal(got, want) {
				t.Errorf("the line asked the release host for %v, want %v", got, want)
			}
			s.typeText("\n")
			wantOK(t, s.finish(t), msgWaiting, msgInstalled)
			if got := w.mustConsole(t, w.server, "root", "stat -c '%a %U' /root/.lunafold/machine.env; grep -c -e sk-ant- -e SET_AT /root/.lunafold/machine.env || true"); got != "600 root\n0" {
				t.Errorf("root's machine.env: %q, want mode 600 and no credential", got)
			}
		}},
	} {
		w.step(t, s.name+": the server gets nothing before the yes", func(t *testing.T) {
			w.wipeServer(t)
			w.newHub(t)
			s.install(t, w.enrollmentCode(t))
			w.waitMachine(t, "ready")
			const before = "saved before the yes"
			if err := w.r.Call("putFile", map[string]any{"path": "before.txt", "text": before, "computer": true}, nil); err != nil {
				t.Fatal(err)
			}
			waitRouterFile(t, w.r, "before.txt")
			nothing := func(when string) {
				t.Helper()
				if got := w.runnerFile(t, "find /work /Users -type f"); got != "" {
					t.Errorf("%s the server has files without a yes: %q", when, got)
				}
			}
			// A server asks for all that is new when it starts, and then only once a minute.
			const waits = `docker logs lunafold-machine 2>&1 | grep -c "waits for the owner's yes to the whole folder" || true`
			starts := w.mustConsole(t, w.server, "root", waits)
			w.mustConsole(t, w.server, "root", "docker restart -t 30 lunafold-machine")
			poll(t, "the server to wait for the yes again", 2*time.Minute, func() (bool, error) {
				now, _ := w.console(w.server, "root", waits)
				files, err := w.console(w.server, "root", "docker exec lunafold-machine find /work /Users -type f")
				return strings.TrimSpace(now) != starts || err == nil && files != "", nil
			})
			time.Sleep(10 * time.Second)
			nothing("before the list")

			// The first list does not name this server, so the hub ends it.
			mac := w.owns(t, w.r.ServerURL)
			w.save(t, "before.txt", before)
			w.save(t, "list.txt", "saved after the list began")
			waitRouterFile(t, w.r, "list.txt")
			if out, err := w.owned(t, mac, `exec "$@"`, "run", "build-box", "--", "true").CombinedOutput(); err == nil {
				t.Errorf("a command ran on a server without a yes:\n%s", out)
			}
			poll(t, "the server to be refused", 2*time.Minute, func() (bool, error) {
				who, _ := w.console(w.server, "root", "docker exec lunafold-machine lunafold runner who")
				return strings.HasPrefix(who, "state=refused\n"), nil
			})
			nothing("with a list")
			out, asked := w.add(t, mac, 0, s.address)
			w.wantSaid(t, out, "is connected")
			if !maps.Equal(asked, yes) {
				t.Errorf("the add asked %v, want the yes alone: %v", asked, yes)
			}
			w.wantOneServer(t)
			w.works(t, w.server, w.name(t))
			w.noAgent(t, "after the yes")
		})
	}
	t.Logf("the whole test took %s", time.Since(began).Round(time.Second))
}

// use makes a release the newest: the one of this computer and of its hub.
func (w *addWorld) use(t *testing.T, rel release) {
	t.Helper()
	w.rel = rel
	w.release(t)
}

// wantInstalled checks what an install leaves for the user owner: his files, their rights and what is in them, and the container.
// code: the enrollment code that let the server in, or "" where the owner's yes does.
func (w *addWorld) wantInstalled(t *testing.T, image, code string) {
	t.Helper()
	if got, want := w.mustConsole(t, w.server, "owner", "stat -c '%a %U %n' ~/.lunafold ~/.lunafold/machine.env ~/.lunafold/compose.yaml"),
		"700 owner /home/owner/.lunafold\n600 owner /home/owner/.lunafold/machine.env\n600 owner /home/owner/.lunafold/compose.yaml"; got != want {
		t.Errorf("the installer's files:\n%s\nwant:\n%s", got, want)
	}
	want := "LUNAFOLD_ROUTER_URL=" + w.r.ServerURL
	if code != "" {
		want += "\nLUNAFOLD_ENROLL_CODE=" + code
	}
	want += "\nLUNAFOLD_PROVIDER=own\nLUNAFOLD_IDLE_EXIT=0"
	if code == "" {
		want += "\nLUNAFOLD_HOST_NAME=build-box" // the server's own name, which only an add writes
	}
	env := w.mustConsole(t, w.server, "owner", "cat ~/.lunafold/machine.env")
	if env != want { // no lines about the GPU and sleeping either: the launch has neither
		if code != "" {
			env = strings.ReplaceAll(env, code, "<code>")
		}
		t.Errorf("machine.env is not what the install was given, with no credential:\n%s", env)
	}
	if got, want := w.container(t, `{{.Config.Image}} {{index .Config.Labels "com.docker.compose.project"}} {{.HostConfig.RestartPolicy.Name}}`),
		image+" lunafold-machine unless-stopped"; got != want {
		t.Errorf("the container: %q, want %q", got, want)
	}
	w.wantMounts(t)
}

// noToken waits until the server's runner has logged that the hub gave it no token, and returns that line. With lookup the failure
// must be that of a name that does not resolve; without it, any other, so a line of an earlier failure does not count.
func (w *addWorld) noToken(t *testing.T, lookup bool) (line string) {
	t.Helper()
	poll(t, "the runner to log that it gets no token", 3*time.Minute, func() (bool, error) {
		logs, _ := w.console(w.server, "root", "docker logs lunafold-machine 2>&1")
		for l := range strings.Lines(logs) {
			if strings.Contains(l, "no token from the hub") && strings.Contains(l, "lookup ") == lookup {
				line = strings.TrimSpace(l)
				return true, nil
			}
		}
		return false, nil
	})
	return line
}

// unknownKey is another name for build-box, whose key no user of the server knows.
func (w *addWorld) unknownKey(t *testing.T) string {
	t.Helper()
	const name = "stranger-box"
	key := filepath.Join(w.dir, "ssh", "strangerkey")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "lunafold-own-server-test", "-f", key).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v\n%s", err, out)
	}
	config, err := os.ReadFile(w.sshConfig)
	if err != nil {
		t.Fatal(err)
	}
	_, block, _ := strings.Cut(string(config), "Host build-box\n")
	block, _, _ = strings.Cut(block, "Host ")
	block = regexp.MustCompile(`IdentityFile .*`).ReplaceAllLiteralString(block, "IdentityFile "+key)
	if err := os.WriteFile(w.sshConfig, append([]byte("Host "+name+"\n"+block), config...), 0o700); err != nil {
		t.Fatal(err)
	}
	return name
}

// initLine is the line that `init` prints for a server without SSH (machine.md §6).
func (w *serverWorld) initLine(t *testing.T, rel release, code *enrollment) string {
	t.Helper()
	return `f=$(mktemp) && curl -fsSL https://` + releaseFilesHost + `/hazemdawahi/lunafold/v` + rel.version + `/deploy/install.sh -o "$f" && if [ "$(sha256sum "$f" | cut -d' ' -f1)" = "` +
		w.installerSHA256(t) + `" ]; then sh "$f" --router-url ` + w.r.ServerURL + ` --enroll-code ` + code.Code + ` --image '` + rel.image +
		`'; else echo "install.sh: checksum mismatch" >&2; fi; rm -f "$f"`
}
