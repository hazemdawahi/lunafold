package imagetest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// What the product says today, word for word. A text that changes in the product changes here with it.
const (
	// setup/src/steps/own-machine.ts
	msgInstalling  = "Installing the machine on %s over SSH with install.sh (Docker image %s)."
	msgWaiting     = "Waiting for the machine to come online in Lunafold (at most 2 minutes)."
	msgInstalled   = "Own machine installed and online."
	msgUpdating    = "Updating the machine on %s to %s over SSH."
	msgUpdated     = "Own machine updated to %s and online."
	msgNotOnline   = "is not online after 2 minutes: your hub "
	msgTodoLogs    = "The one thing to do: on the server, run `docker logs --tail 20 lunafold-machine` (`sudo docker logs ...` when your user may not use Docker) and fix what its last lines say. Most often the server cannot reach %s over HTTPS (port 443 out)."
	msgTodoLine    = "The one thing to do: if the line you ran on the server stopped with an error, fix what it said and run the line again;"
	msgSSHFailed   = "Installing on %s failed (exit %d)."
	hintSSHFailed  = "Fix the problem shown above and re-run setup; it continues from here."
	msgSSHConnect  = "Could not connect to %s over SSH (ssh exit 255)."
	hintSSHConnect = "ssh's own message is above. Check that `ssh %s true` works from this Mac, then re-run setup."
	msgRunThis     = "Run this on your Linux machine:"
	msgPressEnter  = "Press Enter after the command has finished on the machine."
	msgPastedToken = "serverbox still uses the Claude token you pasted. Sign in to Claude there now, with your plan? (Y/n)"
	// deploy/install.sh
	msgStarting     = "Lunafold machine lunafold-machine is starting; it appears in Lunafold once it has enrolled. Logs: docker logs -f lunafold-machine"
	msgStartingSudo = "Lunafold machine lunafold-machine is starting; it appears in Lunafold once it has enrolled. Logs: sudo docker logs -f lunafold-machine"
	msgSudo         = "install.sh: %[1]s may not use Docker directly, so install.sh runs docker with sudo; it does not add %[1]s to the docker group, which would make %[1]s root on this host"
	msgNoDocker     = "install.sh: Docker is not installed (https://docs.docker.com/engine/install/)"
	msgSignIn       = "Or paste an Anthropic API key (it stays hidden): "
	// What the question says to a claude setup-token token, and the question again.
	msgNoToken = "  that is a token from claude setup-token, and Anthropic does not let other programs collect or store one; an API key starts with sk-ant-api\r\n" +
		"Sign in to Claude on this server.\r\nPress Enter to use your Claude plan: Claude's own sign-in opens at the end.\r\n" + msgSignIn
	msgChecksum = "install.sh: checksum mismatch"
	// e2e/src/fake-claude-auth.sh, the stand-in's `claude auth login`, and the code it takes
	msgPasteCode = "Paste code here if prompted > "
	fakeCode     = "fake-code"
	fakeLogin    = "login-of-the-claude-stand-in" // in the login file
	// app/internal/runtime/cli/agentlogin.go, with the end date of the stand-in's login
	msgSignedIn = "Signed in to Claude on %s with your plan, until Dec 31, 2099 at the latest."
	msgKeyInUse = "Claude uses your API key on %s, so it needs no sign-in there."
	msgPlanWay  = "To use your Claude plan instead, run lunafold agent login claude --on %s"
	// setup/src/steps/uninstall.ts
	uninstallLogout = "docker exec lunafold-machine lunafold agent logout claude"
	uninstallDown   = "docker compose --project-directory ~/.lunafold -f ~/.lunafold/compose.yaml down"
	uninstallBack   = "sudo sh -c 'cd /var/lib/lunafold/lunafold-machine 2>/dev/null || exit 0; left=0; " +
		`for p in $(ls -r pieces/[0-9][0-9]-*.sh 2>/dev/null); do sh "$p" remove --name lunafold-machine </dev/null || left=1; done; ` +
		"cd /; [ $left = 1 ] || rm -rf /var/lib/lunafold/lunafold-machine'"
	uninstallDelete = "docker volume rm -f lunafold-data lunafold-home lunafold-users lunafold-work && rm -f ~/.lunafold/machine.env ~/.lunafold/compose.yaml ~/.lunafold/host.lines; rm -rf ~/.lunafold/install.*"
)

// wantHostLines are the last lines of machine.env where install.sh had root: this server has no systemd, so nothing here
// can switch it off (machine.md §6.9).
const wantHostLines = "\nLUNAFOLD_HOST_FACTS=[A-Za-z0-9_-]+\nLUNAFOLD_HOST_POWEROFF=no$"

// Known faults of the product that this test pins as today's behaviour, most serious first. A step whose name ends in
// one of these marks passes because the fault is there. When the fault is fixed that step fails, and its expectation
// changes with the fix. A run that passes names them once more at its end, so that a green run does not hide them.
//
//	K1  (fixed, D-337) After a first `init` the machine stopped syncing files at its first reconnect: file sync now
//	    moves to the laptop's folders. TestOwnServerLatePaths shows it, in the order of a first init.
//	K2  (fixed, D-338) A user with sudo who is not in the docker group could not install: install.sh now runs docker
//	    with sudo and says so.
//	K3  (fixed, D-339) Setup said "Own machine installed." without asking the router: it now waits until the router
//	    shows the machine online, and else says what is wrong and the one thing to do.
//	K4  A server without Docker gets a link and no offer to install it, and only at the last step of `init`.
//	K5  Setup's hint for an image that cannot be pulled ("Fix the problem shown above") names nothing a stranger can do.
//	    (Its other half is fixed, D-625: install.sh pulls before it writes, so a pull that fails leaves nothing behind.)
//	K6  Uninstall leaves the pulled images and the empty directory on the server, and the device in the router.
const knownFaults = "K4 no Docker gets a link and no offer, K5 a failed pull has no hint of its own, K6 uninstall leaves the images, " +
	"the directory and the device (see the top of ownserver_test.go)"

// The answers to setup's question about Claude's sign-in: an API key, or Enter for the owner's Claude plan (D-355).
const (
	answerAPIKey = fakeAPIKey + "\n"
	answerPlan   = "\n"
)

// The primary laptop's paths: with them the machine mirrors the laptop's folders (machine.md §1.3), which is what a
// machine installed by setup does, since setup sets no path mode.
const (
	laptopHome  = "/Users/alice"
	laptopSpace = "/Users/alice/Demo"
)

// TestOwnServerLatePaths is a server that is installed, and enrolls, before the laptop's daemon has said hello for the
// first time. `init` starts the daemon first (setup/src/steps/init.ts, D-356), as it did not before; still the server
// can be the faster one. Its first welcome carries no laptop paths, so it works in /work/<space>; it learns the paths at
// its next connection (stream.md §4.1) and moves to the laptop's folder (K1, D-337): the runner releases the session it
// holds there, commits what is left in the old folder and starts file sync on the new one. That session and an earlier
// one whose lease had gone back go on in the new folder, and a new one starts there; their files reach the router, the
// space's earlier files are in the new folder, and nothing more lands in the old one. The agents' home stays where the
// owner has signed in to Claude, also at the runner's next start and in the container of the next release (D-356).
//
// As people get it the server comes in by `add` and the owner's yes, and the rest is the same with commands.
//
// It runs with TestOwnServer (LUNAFOLD_TEST_OWN_SERVER=1), on a hub of its own that no laptop has said hello to.
// LUNAFOLD_TEST_OWN_SERVER=late-paths runs it alone.
func TestOwnServerLatePaths(t *testing.T) {
	if v := os.Getenv("LUNAFOLD_TEST_OWN_SERVER"); v != "1" && v != "late-paths" {
		t.Skip("LUNAFOLD_TEST_OWN_SERVER is not 1 or late-paths; sh machine/test/run.sh --own-server runs this test")
	}
	var w *serverWorld
	var next release
	var mac computer
	var update func() // to next, and nobody is asked anything
	if allAwake {
		w = newServerWorld(t)
		first := w.pack(t, firstVersion, w.publish(t, firstVersion, ""))
		next = w.pack(t, nextVersion, w.publish(t, nextVersion, nextRunner(t)))
		mac = w.newComputer(t)
		setup := w.startSetup(t, mac, first, w.enrollmentCode(t), "init", "--machine", "own", "--own-host", "owner@"+serverAlias)
		setup.plan()
		setup.signIn()
		wantOK(t, setup.finish(t), append(signedIn(serverAlias), msgWaiting, msgInstalled)...)
		update = func() {
			wantOK(t, w.setup(t, mac, next, nil, "", "init", "--machine", "own", "--own-host", "owner@"+serverAlias), fmt.Sprintf(msgUpdated, next.image))
		}
	} else {
		// As people get it the server comes in by `add` and the owner's yes. His computer has said nothing to the hub but its list.
		a := newAddWorld(t)
		w, next = a.serverWorld, a.rel
		a.use(t, a.pack(t, firstVersion, a.publish(t, firstVersion, "")))
		a.dockerFor(t, "owner")
		mac = a.newMac(t, w.r.ServerURL)
		a.firstList(t, mac)
		out, asked := a.add(t, mac, 0, "owner@build-box")
		a.wantSaid(t, out, msgInHub)
		if want := withYes(map[string]int{}); !maps.Equal(asked, want) {
			t.Errorf("the add asked %v, want the yes alone: %v", asked, want)
		}
		a.usesList(t, mac)
		update = func() {
			a.use(t, next)
			if out, asked := a.add(t, mac, 0, "owner@build-box"); len(asked) != 0 {
				t.Errorf("the update asked %v:\n%s", asked, out)
			}
		}
	}
	w.waitOnline(t)
	if got := w.runnerFile(t, "cat /data/state/welcome.json"); !strings.Contains(got, `"laptopPaths":null`) {
		// Not a skip: a test that sent a laptop's hello first would hide this test for good.
		t.Fatalf("the router knows a laptop's paths already, so this is no first setup: %s", got)
	}

	// The laptop's daemon is not up yet: the machine works in its own folder, and that syncs. The first session's lease
	// goes back once it has been idle for leaseIdleReleaseMs (30 s), so at the move the machine holds no lease of it,
	// as of most sessions it ran in the old folder; the second one runs right before the move, and the machine holds it.
	// Without sessions of our own these are jobs, and no lease is there.
	sid := writes(t, w.r, "late-paths/one.md", "one")
	if sessionsOn {
		poll(t, "the machine to give back the idle session's lease", 90*time.Second, func() (bool, error) {
			var s sessionSummary
			if err := w.r.Call("session", map[string]any{"sessionId": sid}, &s); err != nil {
				return false, err
			}
			return s.RunnerDeviceID == nil, nil
		})
	}
	held := writes(t, w.r, "late-paths/four.md", "four")
	if got := w.runnerFile(t, "sh -c 'ls /work/*/late-paths'"); got != "four.md\none.md" {
		t.Fatalf("before the laptop's hello the machine's folder for the space holds %q, want four.md and one.md", got)
	}

	// The daemon starts and says hello. Later the machine's connection drops once, as any connection does, and it
	// connects again: the welcome now has the laptop's paths, and file sync moves there.
	if err := w.r.Call("laptopHello", map[string]any{"home": laptopHome, "spacePath": laptopSpace}, nil); err != nil {
		t.Fatal(err)
	}
	mustDocker(t, "restart", "-t", "1", w.routerEdge)
	poll(t, "the runner to learn the laptop's paths", 2*time.Minute, func() (bool, error) {
		out, err := w.console(w.server, "owner", "docker exec lunafold-machine cat /data/state/welcome.json")
		return err == nil && strings.Contains(out, `"home":"`+laptopHome+`"`), nil
	})
	poll(t, "the space's earlier file in the laptop's folder on the machine", 2*time.Minute, func() (bool, error) {
		out, err := w.console(w.server, "owner", "docker exec lunafold-machine cat "+laptopSpace+"/late-paths/one.md")
		return err == nil && out == "one", nil
	})
	w.waitMachine(t, "ready")

	// The sessions from before go on in the laptop's folder, where the agent finds their transcripts, and a new one
	// starts there. Each writes a file, and every file must arrive.
	if sessionsOn {
		for s, text := range map[string]string{sid: "fake:write late-paths/two.md two\nfake:echo done", held: "fake:write late-paths/five.md five\nfake:echo done"} {
			if err := w.r.Call("prompt", map[string]any{"sessionId": s, "text": text}, nil); err != nil {
				t.Fatal(err)
			}
		}
		waitTurns(t, w, sid, 2)
		waitTurns(t, w, held, 2)
		waitTurnDone(t, w.r, startSession(t, w.r, "fake:write late-paths/three.md three\nfake:echo done"))
	} else {
		for path, text := range map[string]string{"two": "two", "five": "five", "three": "three"} {
			runs(t, w.r, writing("late-paths/"+path+".md", text))
		}
	}
	deadline := time.Now().Add(time.Minute)
	for _, path := range []string{"late-paths/two.md", "late-paths/five.md", "late-paths/three.md"} {
		for {
			var files []string
			if err := w.r.Call("files", nil, &files); err != nil {
				t.Fatal(err)
			}
			if slices.Contains(files, path) {
				break
			}
			if time.Now().After(deadline) {
				t.Errorf("%s was written on the machine and did not reach the router", path)
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
	}
	if got := w.runnerFile(t, "sh -c 'ls "+laptopSpace+"/late-paths; echo; ls /work/*/late-paths'"); got != "five.md\nfour.md\none.md\nthree.md\ntwo.md\n\nfour.md\none.md" {
		t.Errorf("the laptop's folder and the old folder on the machine hold:\n%s\nwant five.md, four.md, one.md, three.md, two.md in the first and only four.md and one.md, from before the move, in the second", got)
	}
	logs := w.mustConsole(t, w.server, "owner", "docker logs lunafold-machine 2>&1")
	if !strings.Contains(logs, `"msg":"file sync moved to the new paths"`) || strings.Contains(logs, "file sync did not restart") {
		t.Errorf("the runner's log does not say that file sync moved:\n%s", lastLines(logs, 40))
	}

	// The runner starts again and now knows the laptop's home from the start.
	w.restartMachine(t)
	if !sessionsOn {
		writes(t, w.r, "late-paths/six.md", "six")
		if got := w.runnerFile(t, "cat "+laptopSpace+"/late-paths/six.md"); got != "six" {
			t.Errorf("after a restart the laptop's folder on the machine has %q in six.md", got)
		}
		w.noAgent(t, "after a restart")
		// The next release replaces the container, and no question is asked.
		update()
		w.waitOnline(t)
		if got := w.container(t, "{{.Config.Image}}"); got != next.image {
			t.Errorf("after the update the container runs %s, want %s", got, next.image)
		}
		writes(t, w.r, "late-paths/seven.md", "seven")
		return
	}
	// Its agents stay in the one with the login: the session runs, and nobody has to sign in again.
	if got := w.agentHome(t); got != "/home/luna" {
		t.Errorf("after a restart the agents' home is %q, want /home/luna, where the owner signed in to Claude", got)
	}
	waitTurnDone(t, w.r, startSession(t, w.r, "fake:write late-paths/six.md six\nfake:echo done"))
	waitRouterFile(t, w.r, "late-paths/six.md")
	if env := w.agentEnv(t); env["HOME"] != "/home/luna" {
		t.Errorf("after a restart the agent's HOME is %q", env["HOME"])
	}
	if got := w.runnerFile(t, "sh -c 'ls "+laptopSpace+"/late-paths/six.md; ls -A "+laptopHome+"/.claude/.credentials.json 2> /dev/null || echo no login there'"); got != laptopSpace+"/late-paths/six.md\nno login there" {
		t.Errorf("after a restart the laptop's folder and home on the machine have:\n%s", got)
	}

	// The next release replaces the container. The login outlives it in that home, which is on a volume: setup finds the
	// server signed in, and the agents go on there.
	const login = "sha256sum /home/luna/.claude/.credentials.json"
	before := w.runnerFile(t, login)
	res := w.setup(t, mac, next, nil, "", "init", "--machine", "own", "--own-host", "owner@"+serverAlias)
	wantOK(t, res, fmt.Sprintf(msgUpdated, next.image), fmt.Sprintf(msgSignedIn, serverAlias))
	w.waitOnline(t)
	if got := w.container(t, "{{.Config.Image}}"); got != next.image {
		t.Errorf("after the update the container runs %s, want %s", got, next.image)
	}
	if got := w.runnerFile(t, login); got != before || strings.Contains(res.Out, msgPasteCode) {
		t.Errorf("the update lost the login: its file is %s, was %s, and setup said:\n%s", got, before, res.Out)
	}
	if got := w.agentHome(t); got != "/home/luna" {
		t.Errorf("after the update the agents' home is %q, want /home/luna, where the login is", got)
	}
	waitTurnDone(t, w.r, startSession(t, w.r, "fake:write late-paths/seven.md seven\nfake:echo done"))
	waitRouterFile(t, w.r, "late-paths/seven.md")
	if t.Failed() {
		out, _ := w.console(w.server, "owner", `docker exec lunafold-machine find /work /Users -name '*.md'; docker logs lunafold-machine 2>&1 | grep -E '"level":"(ERROR|WARN)"|paths changed|file sync'`)
		t.Logf("the files on the machine, and what its runner logged:\n%s", out)
	}
}

// The own-server path from end to end (machine.md §6), on a local Linux server in Docker with
// its own Docker daemon and SSH server (serverbox_test.go), and with setup's own code on this side:
//
//	a. `npx lunafold init --machine own --own-host owner@server`, with Enter for the owner's Claude plan: the installer
//	   travels over SSH, the server pulls the image from the registry by the name the release gives it, and compose
//	   starts it;
//	b. the runner enrolls with the single-use code and the router shows the machine online;
//	c. a session waits until Claude's own sign-in is done (D-355, with the stand-in claude), then runs on the machine
//	   with the fake ACP agent, and the file it writes arrives in the router;
//	d. the next release, with a runner of its own version, updates the machine through setup: same device, same
//	   token, same settings, still signed in to Claude (D-356), the new version in the router, and the session goes on
//	   with its files;
//	e. the pasted line of `--own-one-liner`, typed on a terminal of the server as root, with Claude's sign-in there;
//	f. what a stranger hits, with today's messages: no Docker, another key, a user outside the docker group (who
//	   installs with sudo), a server that cannot reach the router (its name does not resolve, then its packets are
//	   dropped: setup says it is not online and what to do), an image that cannot be pulled, an installer that was
//	   changed on the way;
//	   Without sessions of our own nothing asks how Claude signs in, a job does what the session does in c and d, and no
//	   agent comes to the server;
//	g. `npx lunafold uninstall` and the commands it prints for the server: what goes and what stays;
//	h. a server that an earlier setup gave a pasted token: it goes on with it through the update, one sign-in takes its
//	   place with no restart, and a key set after that takes the place of the login, through the next update too
//	   (sessions of our own only).
//
// And one server more: its Docker has no compose plugin, so install.sh uses docker run, and compose takes the
// container over at the next update.
//
// When a-c fail the test stops there: every later step installs the same way and would wait minutes for a machine
// that cannot come. A step that fails prints the server's state at that moment.
//
// It runs only when LUNAFOLD_TEST_OWN_SERVER=1 (sh machine/test/run.sh --own-server), on Docker Desktop or on the
// Docker engine of a Linux computer.
//
// As people get it a server comes in by `npx lunafold add` and the owner's yes alone: ownServerOfAPerson (launchserver_test.go) plays the
// same steps that way. What is below runs with all awake, every night.
func TestOwnServer(t *testing.T) {
	if os.Getenv("LUNAFOLD_TEST_OWN_SERVER") != "1" {
		t.Skip("LUNAFOLD_TEST_OWN_SERVER is not 1; sh machine/test/run.sh --own-server runs this test")
	}
	if !allAwake {
		ownServerOfAPerson(t)
		return
	}
	began := time.Now()
	w := newServerWorld(t)
	first := w.pack(t, firstVersion, w.publish(t, firstVersion, ""))
	next := w.pack(t, nextVersion, w.publish(t, nextVersion, nextRunner(t)))
	t.Logf("the boxes are up and two releases are published after %s", time.Since(began).Round(time.Second))
	// The laptop's daemon has said hello before the machine is installed, so the machine knows the laptop's paths from
	// its first start. A first `init` installs the machine before it starts the daemon: TestOwnServerLatePaths, which
	// runs before this test, covers that order (K1, D-337).
	if err := w.r.Call("laptopHello", map[string]any{"home": laptopHome, "spacePath": laptopSpace}, nil); err != nil {
		t.Fatal(err)
	}

	owner := "owner@" + serverAlias
	mac := w.newComputer(t)
	var machineID, sessionID string

	installed := w.step(t, "a-c: install over SSH, online, a session", func(t *testing.T) {
		code := w.enrollmentCode(t)
		start := time.Now()
		w.keepMemory = true
		s := w.startSetup(t, mac, first, code, "init", "--machine", "own", "--own-host", owner)
		w.keepMemory = false
		s.plan()
		s.expect(msgInstalled, 5*time.Minute)

		// The machine is online and nobody has signed in there: a session that the phone asks for waits for that.
		asked := time.Now()
		const text = "hello from the own server"
		request := ""
		if sessionsOn {
			w.waitClaude(t, "none")
			request = requestSession(t, w.r, "fake:write own-server/hello.md "+text+"\nfake:echo done")
			poll(t, "the session to wait for Claude's sign-in", 30*time.Second, func() (bool, error) {
				var req sessionRequest
				err := w.r.Call("sessionRequest", map[string]any{"requestId": request}, &req)
				return req.State == "pending" && req.PausedReason != nil && *req.PausedReason == "agent_auth_missing", err
			})
		}
		s.signIn()
		res := s.finish(t)
		t.Logf("setup took %s and printed:\n%s", time.Since(start).Round(time.Millisecond), res.Out)
		wantOK(t, res, append(signedIn(serverAlias), fmt.Sprintf(msgInstalling, owner, first.image), msgStarting, msgWaiting, msgInstalled)...)
		// No warning stands at the sign-in (D-355). Who on a server can read what Claude holds there is in the head of
		// compose.yaml and in machine.md §6.
		if strings.Contains(res.Out, "Note:") || strings.Contains(res.Out, "docker group") {
			t.Errorf("setup or install.sh printed a note at the sign-in:\n%s", res.Out)
		}
		// Setup reads its answers from a pipe here, not from a terminal. So this shows that neither setup nor the
		// installer prints a secret it was given, and not that setup's prompt hides what is typed: that is
		// setup/test/unit/prompt.test.ts.
		noSecret(t, res.Out, code.Code, fakeLogin)

		if got, want := w.mustConsole(t, w.server, "owner", "stat -c '%a %U %n' ~/.lunafold ~/.lunafold/machine.env ~/.lunafold/compose.yaml"),
			"700 owner /home/owner/.lunafold\n600 owner /home/owner/.lunafold/machine.env\n600 owner /home/owner/.lunafold/compose.yaml"; got != want {
			t.Errorf("the installer's files:\n%s\nwant:\n%s", got, want)
		}
		env := w.mustConsole(t, w.server, "owner", "cat ~/.lunafold/machine.env")
		if want := "LUNAFOLD_ROUTER_URL=" + w.r.ServerURL + "\nLUNAFOLD_ENROLL_CODE=" + code.Code + "\nLUNAFOLD_PROVIDER=own\nLUNAFOLD_IDLE_EXIT=0"; !regexp.MustCompile("^" + regexp.QuoteMeta(want) + wantHostLines).MatchString(env) {
			t.Errorf("machine.env is not what setup sent, with no credential for the owner's Claude plan:\n%s", strings.ReplaceAll(env, code.Code, "<code>"))
		}
		if got, want := w.container(t, `{{.Config.Image}} {{index .Config.Labels "com.docker.compose.project"}} {{.HostConfig.RestartPolicy.Name}}`),
			first.image+" lunafold-machine unless-stopped"; got != want {
			t.Errorf("the container: %q, want %q", got, want)
		}
		w.wantMounts(t)

		m := w.waitOnline(t)
		t.Logf("the router shows the machine online %s after setup began", time.Since(start).Round(time.Millisecond))
		if m.Provider != "own" || !m.AlwaysOn || m.DeviceID == "" {
			t.Fatalf("the router's machine %+v, want own, always on, with a device", m)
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

		if sessionsOn { // The sign-in let the session go on by itself.
			sessionID = waitCreated(t, w.r, request)
			if s := waitTurnDone(t, w.r, sessionID); s.Where != "cloud" || s.RunnerDeviceID == nil || *s.RunnerDeviceID != machineID {
				t.Errorf("session %+v, want it run on the machine %s", s, machineID)
			}
		} else {
			runs(t, w.r, writing("own-server/hello.md", text))
		}
		waitRouterFile(t, w.r, "own-server/hello.md")
		t.Logf("the first reply ran on the server and its file reached the router %s after the phone asked", time.Since(asked).Round(time.Millisecond))
		if got := w.routerFile(t, "own-server/hello.md"); got != text {
			t.Errorf("the file in the router: %q, want %q", got, text)
		}
		if got, want := w.runnerFile(t, "stat -c '%U %s' "+laptopSpace+"/own-server/hello.md"), fmt.Sprintf("luna %d", len(text)); got != want {
			t.Errorf("the agent's file on the server: %q, want %q (the laptop's path, mirrored)", got, want)
		}

		// The boxes' network has no way out: the machine reached the router and nothing else, and installed nothing.
		installedNothing := func() {
			t.Helper()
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
		}
		if !sessionsOn {
			installedNothing()
			w.noAgent(t, "after the first job")
			w.restartMachine(t)
			w.noAgent(t, "after a restart")
			return
		}

		// Claude keeps its login in its own file, in the home the agents have had since the first start: the laptop's, since
		// the laptop had said hello (D-356). The agent gets no credential, and what Claude showed is in no log.
		login := laptopHome + "/.claude/.credentials.json"
		if got := w.runnerFile(t, "stat -c '%U %a' "+login); got != "luna 600" {
			t.Errorf("Claude's login file: %q, want luna 600", got)
		}
		agent := w.agentEnv(t)
		for _, name := range []string{"CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY"} {
			if _, ok := agent[name]; ok {
				t.Errorf("the agent of a server without a credential has %s", name)
			}
		}
		if agent["HOME"] != laptopHome {
			t.Errorf("the agent's HOME is %q, want %s", agent["HOME"], laptopHome)
		}
		// The agent goes after leaseIdleReleaseMs without a turn, so this comes before the long search below.
		// Claude runs with user id 1000 there, which is also the id of this server's first user. He is not in the docker
		// group and can still read what an agent's process holds, its login too: the head of compose.yaml says so.
		if got := w.mustConsole(t, w.server, "ubuntu", "id -u; id -nG | grep -cw docker; pid=$(pgrep -nx fake-acp-agent); head -c 1 /proc/$pid/environ > /dev/null && echo environment; "+
			"grep -q "+fakeLogin+" /proc/$pid/root"+login+" && echo login"); got != "1000\n0\nenvironment\nlogin" {
			t.Errorf("what the server's user with id 1000 can read of an agent changed: %q; the head of compose.yaml and machine.md §6 say that he may read both", got)
		}
		installedNothing()
	})
	if !installed {
		t.Fatal("the install over SSH did not work, so the steps after it were not run: each of them installs the same way")
	}

	w.step(t, "d: the next release updates the machine and it stays the same machine", func(t *testing.T) {
		before := w.facts(t)
		start := time.Now()
		res := w.setup(t, mac, next, nil, "", "init", "--machine", "own", "--own-host", owner)
		t.Logf("the update took %s and printed:\n%s", time.Since(start).Round(time.Millisecond), res.Out)
		wantOK(t, res, fmt.Sprintf(msgUpdating, owner, next.image), fmt.Sprintf(msgUpdated, next.image))
		m := w.waitOnline(t)
		after := w.facts(t)
		if after.container == before.container || after.image != next.image {
			t.Errorf("after the update the container is %s with %s; it was %s, and the release has %s", after.container, after.image, before.container, next.image)
		}
		if after.env != before.env || after.token != before.token {
			t.Errorf("the update changed the server's settings or its device token: machine.env %s, was %s; token %s, was %s", after.env, before.env, after.token, before.token)
		}
		// Setup looked again, and nobody had to sign in: the login is on a volume, and is the same file (D-356).
		if strings.Contains(res.Out, fmt.Sprintf(msgSignedIn, serverAlias)) != sessionsOn || strings.Contains(res.Out, msgPasteCode) || after.login != before.login {
			t.Errorf("after the update Claude's login is %s, was %s, and setup said:\n%s", after.login, before.login, res.Out)
		}
		w.wantMounts(t)
		if logs := w.mustConsole(t, w.server, "owner", "docker logs lunafold-machine 2>&1"); strings.Contains(logs, "enrolled") {
			t.Errorf("the updated runner enrolled again:\n%s", logs)
		}
		if m.DeviceID != machineID {
			t.Errorf("after the update the machine is device %s, was %s", m.DeviceID, machineID)
		}
		// The release brought a runner of its own: the server runs it, and the router knows its version.
		if got, want := w.runnerFile(t, "lunafold version"), "lunafold "+nextVersion; got != want {
			t.Errorf("the updated server runs %q, want %q", got, want)
		}
		if d := w.machineDevice(t); d.DeviceID != machineID || d.AppVersion != nextVersion {
			t.Errorf("after the update the device list's machine is %+v, want %s with version %s", d, machineID, nextVersion)
		}

		// Its files: the folder lives in the container, which is new, so the runner brings it back from the router.
		poll(t, "the first reply's file on the updated server", 90*time.Second, func() (bool, error) {
			out, err := w.console(w.server, "owner", "docker exec lunafold-machine cat "+laptopSpace+"/own-server/hello.md")
			return err == nil && out == "hello from the own server", nil
		})
		// Its session: one more prompt to the session that began before the update.
		if sessionsOn {
			if err := w.r.Call("prompt", map[string]any{"sessionId": sessionID, "text": "fake:write own-server/after-update.md written after the update\nfake:echo done"}, nil); err != nil {
				t.Fatal(err)
			}
			waitTurns(t, w, sessionID, 2)
		} else {
			runs(t, w.r, writing("own-server/after-update.md", "written after the update"))
			w.noAgent(t, "after the update")
		}
		waitRouterFile(t, w.r, "own-server/after-update.md")
		var files []string
		if err := w.r.Call("files", nil, &files); err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(files, "own-server/hello.md") {
			t.Errorf("the update lost the first reply's file in the router: %v", files)
		}

		// The same release once more: nothing to do, and setup does not even connect.
		res = w.setup(t, mac, next, nil, "", "init", "--machine", "own", "--own-host", owner)
		wantOK(t, res)
		if strings.Contains(res.Out, "over SSH") || w.facts(t).container != after.container {
			t.Errorf("a second run with the same release touched the server:\n%s", res.Out)
		}
	})

	w.step(t, "g: uninstall from this computer, then the printed commands on the server (known fault K6)", func(t *testing.T) {
		res := w.setup(t, mac, next, nil, "y\n", "uninstall")
		t.Logf("uninstall printed:\n%s", res.Out)
		commands := []string{uninstallDown, uninstallBack, uninstallDelete}
		wantOK(t, res, "    "+uninstallDown, "    "+uninstallBack, "then delete its data and settings: "+uninstallDelete)
		if sessionsOn {
			wantOK(t, res, "on the Linux machine, sign out of Claude there:", "    "+uninstallLogout, "then stop and remove the container:")
			commands = append([]string{uninstallLogout}, commands...)
		} else if wantOK(t, res, "on the Linux machine, stop and remove the container:"); strings.Contains(res.Out, "lunafold agent") {
			t.Errorf("uninstall names a command that this server refuses:\n%s", res.Out)
		}
		if !slices.Equal(res.Calls, []string{"launchd bootout com.github.hazemdawahi.lunafold"}) {
			t.Errorf("uninstall asked for %v, want only the daemon's launchd job stopped", res.Calls)
		}
		// On this computer the state file stays (uninstall --purge removes it). The server is as it was: uninstall
		// does not connect to it.
		if _, err := os.Stat(filepath.Join(mac.home, ".lunafold", "setup-state.json")); err != nil {
			t.Errorf("setup's state after uninstall: %v", err)
		}
		if m := w.machine(t); m.State != "ready" {
			t.Errorf("after uninstall on this computer the machine is %q, want it still ready", m.State)
		}

		for _, command := range commands {
			start := time.Now()
			if out, err := w.sshRun(owner, command); err != nil {
				t.Fatalf("on the server: %s: %v\n%s", command, err, out)
			}
			t.Logf("on the server, %s took %s", command, time.Since(start).Round(time.Millisecond))
			if command == uninstallLogout {
				if out, err := w.console(w.server, "owner", "docker exec lunafold-machine test -e "+laptopHome+"/.claude/.credentials.json"); err == nil {
					t.Errorf("after the sign-out Claude's login file is still there %s", out)
				}
			}
		}
		gone := time.Now()
		left := w.mustConsole(t, w.server, "owner", `echo "containers=$(docker ps -aq | wc -l)"; echo "volumes=$(docker volume ls -q | wc -l)"
echo "networks=$(docker network ls --format '{{.Name}}' | sort | paste -sd, -)"; echo "directory=$(ls -A ~/.lunafold | paste -sd, -)"
echo "root=$(sudo ls -A /var/lib/lunafold | paste -sd, -)"
echo "images=$(docker image ls --format '{{.Repository}}' | sort | paste -sd, -)"`)
		t.Logf("left on the server:\n%s", left)
		// K6: the empty directory and both pulled images stay.
		image := registryHost + "/" + imageRepository
		want := "containers=0\nvolumes=0\nnetworks=bridge,host,none\ndirectory=\nroot=\nimages=" + image + "," + image
		if left != want {
			t.Errorf("after the printed commands the server has:\n%s\nwant:\n%s", left, want)
		}
		// K6: the router still knows the machine: offline, not revoked.
		if m := w.waitMachine(t, "offline"); m.DeviceID != machineID {
			t.Errorf("after the uninstall the router's machine is %+v, want the same device, offline", m)
		}
		t.Logf("the router showed the machine offline %s after its container was gone", time.Since(gone).Round(time.Millisecond))
		if d := w.machineDevice(t); d.RevokedAt != nil {
			t.Errorf("the machine's device is revoked: %+v", d)
		}
	})

	// One of f's cases, here because it starts from a machine the router shows offline, which the step before left:
	// after any other step the router goes on showing the machine for wsCloseGraceMs (20 s).
	w.initUnreachable(t, first, "root@"+serverAlias, "offline", "shows it offline")

	w.step(t, "e: the pasted line, as root on a terminal of the server", func(t *testing.T) {
		w.wipeServer(t)
		code := w.enrollmentCode(t)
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

		// A claude setup-token token at the question: install.sh says why it takes none, never shows it and asks again in
		// place, so the line is pasted once. Then Enter, for the owner's Claude plan. machine.env, below, has no credential.
		// Only with sessions of our own does install.sh ask (machine.md §6.1).
		start := time.Now()
		last, answers := msgStarting, []typed(nil)
		if sessionsOn {
			last, answers = fmt.Sprintf(msgSignedIn, "this server"), []typed{{msgSignIn, fakeOAuth + "\n"}, {msgNoToken, answerPlan}, {msgPasteCode, fakeCode + "\n"}}
		}
		out := w.paste(t, "root@"+serverAlias, line, last, answers...)
		t.Logf("the line and Claude's sign-in took %s on the server's terminal", time.Since(start).Round(time.Millisecond))
		if strings.Contains(out, fakeOAuth) {
			t.Errorf("the terminal showed the credential that was typed at the prompt:\n%s", out)
		}
		if !sessionsOn && (strings.Contains(out, msgSignIn) || strings.Contains(out, msgPasteCode)) {
			t.Errorf("the line asked about Claude:\n%s", out)
		}
		if !strings.Contains(out, msgStarting) || sessionsOn && strings.Index(out, msgPasteCode) < strings.Index(out, msgStarting) {
			t.Errorf("Claude's sign-in did not come after the start:\n%s", out)
		}
		if got, want := w.files.asked(), []string{"GET " + releaseFilesHost + "/hazemdawahi/lunafold/v" + firstVersion + "/deploy/install.sh"}; !slices.Equal(got, want) {
			t.Errorf("the line asked the release host for %v, want %v", got, want)
		}
		s.typeText("\n")
		wantOK(t, s.finish(t), msgWaiting, msgInstalled)

		if got := w.mustConsole(t, w.server, "root", "stat -c '%a %U' /root/.lunafold/machine.env; grep -c -e sk-ant- -e SET_AT /root/.lunafold/machine.env || true"); got != "600 root\n0" {
			t.Errorf("root's machine.env: %q, want mode 600 and no credential", got)
		}
		m := w.waitOnline(t)
		if m.DeviceID != machineID {
			t.Errorf("the machine enrolled as device %s; the router's one machine device was %s", m.DeviceID, machineID)
		}
		if sessionsOn {
			sid := startSession(t, w.r, "fake:write own-server/pasted.md from the pasted line\nfake:echo done")
			if s := waitTurnDone(t, w.r, sid); s.Where != "cloud" || s.RunnerDeviceID == nil || *s.RunnerDeviceID != m.DeviceID {
				t.Errorf("session %+v, want it run on the machine %s", s, m.DeviceID)
			}
		} else {
			runs(t, w.r, writing("own-server/pasted.md", "from the pasted line"))
			w.noAgent(t, "after the pasted line")
		}
		waitRouterFile(t, w.r, "own-server/pasted.md")
	})

	t.Run("f: what a stranger hits", func(t *testing.T) {
		w.initStrangers(t, first, bareAlias, otherKeyAlias)

		// The default user of the big clouds' images: sudo without a password, not in the docker group (K2, D-338). Claude's
		// sign-in goes through sudo too.
		w.step(t, "a user outside the docker group installs and signs in to Claude with sudo (D-338)", func(t *testing.T) {
			w.wipeServer(t)
			w.waitMachine(t, "offline")
			login := "plain@" + serverAlias
			s := w.startSetup(t, w.newComputer(t), first, w.enrollmentCode(t), "init", "--machine", "own", "--own-host", login)
			s.plan()
			s.signIn()
			res := s.finish(t)
			t.Logf("setup printed:\n%s", res.Out)
			wantOK(t, res, append(signedIn(serverAlias), fmt.Sprintf(msgSudo, "plain"), msgStartingSudo, msgInstalled)...)
			if got, want := w.mustConsole(t, w.server, "plain", "stat -c '%a %U' ~/.lunafold/machine.env; id -nG"), "600 plain\nplain"; got != want {
				t.Errorf("plain's machine.env and groups: %q, want %q (install.sh must not add plain to the docker group)", got, want)
			}
			if got := w.container(t, "{{.State.Status}} {{.Config.Image}}"); got != "running "+first.image {
				t.Errorf("the container: %q", got)
			}
		})

		w.step(t, "an image that cannot be pulled (known fault K5)", func(t *testing.T) {
			w.wipeServer(t)
			for _, d := range w.servers(t) { // a first setup: the hub has no server
				if err := w.r.Call("removeDevice", map[string]any{"deviceId": d.DeviceID}, nil); err != nil {
					t.Fatal(err)
				}
			}
			const version = "0.0.2-test"
			missing := w.pack(t, version, registryHost+"/"+imageRepository+":"+version+"@sha256:"+strings.Repeat("0", 64))
			mac, code := w.newComputer(t), w.enrollmentCode(t)
			res := w.setup(t, mac, missing, code, withKey(), "init", "--machine", "own", "--own-host", owner)
			t.Logf("setup printed:\n%s", res.Out)
			wantSSHFailure(t, res, fmt.Sprintf(msgSSHFailed, owner, 1), hintSSHFailed, "not found")
			// install.sh pulls before it writes anything (D-625): the folder of its lock is there, and nothing in it.
			if got := w.mustConsole(t, w.server, "owner", "find ~/.lunafold -type f | wc -l; docker ps -aq | wc -l"); got != "0\n0" {
				t.Errorf("after a failed pull the server has %q, want no file and no container", got)
			}
			// The run after it, with a release whose image exists. The hint says "it continues from here", and this
			// test does not show all of that: real setup has lost the first run's code and admin token, so its next run
			// is a recovery with new tokens (setup/test/e2e/variants.test.ts has that run). Here the run keeps the admin
			// token, as a recovery run has one, and setup's own router client mints the new code. What is shown is the
			// server's side: nothing of the failed run is there, and the machine comes online with the new code.
			res = w.setup(t, mac, first, nil, withKey(), "init", "--machine", "own", "--own-host", owner)
			wantOK(t, res, msgInstalled)
			if got := w.mustConsole(t, w.server, "owner", "grep -c '^LUNAFOLD_ENROLL_CODE=lfe_' ~/.lunafold/machine.env; grep -c '^LUNAFOLD_ENROLL_CODE="+code.Code+"$' ~/.lunafold/machine.env; true"); got != "1\n0" {
				t.Errorf("machine.env after the second run has %q lines with a code and with the failed run's code, want one and none", got)
			}
			m := w.waitOnline(t)

			// The same failure as an update: the machine goes on with the release it has.
			res = w.setup(t, mac, missing, nil, "", "init", "--machine", "own", "--own-host", owner)
			wantSSHFailure(t, res, fmt.Sprintf(msgSSHFailed, owner, 1), hintSSHFailed, "not found")
			if got := w.container(t, "{{.Config.Image}} {{.State.Status}}"); got != first.image+" running" {
				t.Errorf("after a failed update the container is %q, want %s running", got, first.image)
			}
			if now := w.machine(t); now.State != "ready" || now.DeviceID != m.DeviceID {
				t.Errorf("after a failed update the router's machine is %+v, want it ready as before", now)
			}
			if got := w.mustConsole(t, w.server, "owner", "grep 'image:' ~/.lunafold/compose.yaml"); got != "image: "+first.image {
				t.Errorf("after a failed update compose.yaml names %q, want %s", got, first.image)
			}
		})
	})

	// Not a failure, and common: `apt install docker.io` brings Docker without the compose plugin.
	w.step(t, "a server without the compose plugin: docker run, then compose with the next release", func(t *testing.T) {
		w.wipeServer(t)
		plugin := w.mustConsole(t, w.server, "root", `docker info --format '{{range .ClientInfo.Plugins}}{{if eq .Name "compose"}}{{.Path}}{{end}}{{end}}'`)
		if plugin == "" {
			t.Fatal("the server's docker has no compose plugin to hide")
		}
		w.mustConsole(t, w.server, "root", "mv "+plugin+" "+plugin+".hidden")
		restore := func() { _, _ = w.console(w.server, "root", "test -e "+plugin+" || mv "+plugin+".hidden "+plugin) }
		t.Cleanup(restore)

		mac, code := w.newComputer(t), w.enrollmentCode(t)
		res := w.setup(t, mac, first, code, withKey(), "init", "--machine", "own", "--own-host", owner)
		wantOK(t, res, "install.sh: docker compose is not available, so the container starts with docker run", msgStarting, msgInstalled)
		const facts = `{{index .Config.Labels "com.docker.compose.project"}}|{{.HostConfig.RestartPolicy.Name}}`
		if got, want := w.container(t, facts), "|unless-stopped"; got != want {
			t.Errorf("the docker run container: %q, want %q", got, want)
		}
		w.wantMounts(t)
		m := w.waitOnline(t)
		before := w.facts(t)

		// The plugin arrives, and the next release updates the machine: install.sh stops the container compose does
		// not know and lets compose start the new one on the same volumes.
		restore()
		res = w.setup(t, mac, next, nil, "", "init", "--machine", "own", "--own-host", owner)
		wantOK(t, res, fmt.Sprintf(msgUpdated, next.image))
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
	})

	w.step(t, "h: a server with a pasted token: one sign-in, and only then the token goes; then a key (D-355)", func(t *testing.T) {
		needSessions(t)
		w.wipeServer(t)
		mac, code := w.newComputer(t), w.enrollmentCode(t)
		res := w.setup(t, mac, first, code, withKey(), "init", "--machine", "own", "--own-host", owner)
		wantOK(t, res, msgInstalled)
		noSecret(t, res.Out, code.Code, fakeAPIKey)
		// The key goes to machine.env, dated by the server's own clock, and nobody has to sign in to anything.
		env := w.mustConsole(t, w.server, "owner", "cat ~/.lunafold/machine.env")
		wantEnv := regexp.MustCompile("^" + regexp.QuoteMeta("LUNAFOLD_ROUTER_URL="+w.r.ServerURL+"\nLUNAFOLD_ENROLL_CODE="+code.Code+"\nANTHROPIC_API_KEY="+fakeAPIKey) +
			"\nLUNAFOLD_AGENT_CREDENTIAL_SET_AT=[0-9]{13}\nLUNAFOLD_PROVIDER=own\nLUNAFOLD_IDLE_EXIT=0" + wantHostLines)
		if !wantEnv.MatchString(env) || strings.Contains(res.Out, "Sign in to Claude on "+serverAlias+"\n") {
			t.Errorf("machine.env is not what setup sent, or it opened a sign-in:\n%s", strings.ReplaceAll(strings.ReplaceAll(env, code.Code, "<code>"), fakeAPIKey, "<key>"))
		}
		// The server and this computer as a setup from before D-355 and D-356 left them: the token in machine.env, one volume,
		// and the kind of credential in setup's state.
		w.mustConsole(t, w.server, "owner", "cd ~/.lunafold && sed -i 's/^ANTHROPIC_API_KEY=.*/CLAUDE_CODE_OAUTH_TOKEN="+fakeOAuth+"/' machine.env && sed -i '/lunafold-home/d; /lunafold-users/d' compose.yaml && "+
			"docker compose --project-directory ~/.lunafold -f ~/.lunafold/compose.yaml up -d --force-recreate 2>&1 && docker volume rm lunafold-home lunafold-users")
		mac.pastedToken(t)
		const token = "CLAUDE_CODE_OAUTH_TOKEN"
		// inspected tells whether the container was started with the token; agent is the environment of a new session's agent.
		inspected := func() bool { return strings.Contains(w.container(t, "{{.Config.Env}}"), token+"="+fakeOAuth) }
		agent := func(name string) map[string]string {
			t.Helper()
			waitTurnDone(t, w.r, startSession(t, w.r, "fake:write own-server/"+name+".md "+name+"\nfake:echo done"))
			return w.agentEnv(t)
		}

		// The update brings the volumes and keeps the token, and the agents work with it. Then setup asks.
		w.keepMemory = true
		defer func() { w.keepMemory = false }()
		s := w.startSetup(t, mac, next, nil, "init", "--machine", "own", "--own-host", owner)
		s.expect(msgPastedToken, 5*time.Minute)
		w.wantMounts(t)
		w.waitClaude(t, "oauth_token")
		if env := agent("token"); env[token] != fakeOAuth {
			t.Errorf("after the update the agent has no token: it has %d variables", len(env))
		}
		before := w.facts(t)
		s.typeText("\n")
		s.signIn()
		signedIn := s.finish(t)
		t.Logf("setup printed:\n%s", signedIn.Out)
		wantOK(t, signedIn, fmt.Sprintf(msgSignedIn, serverAlias))
		noSecret(t, signedIn.Out, fakeOAuth, fakeLogin)

		// The token and its date are gone from machine.env. The container was not touched, since that would end what runs in
		// it; it still has the token in its environment, and no agent gets it any more, also after a restart.
		if got := w.mustConsole(t, w.server, "owner", "stat -c %a ~/.lunafold/machine.env; grep -c -e sk-ant- -e SET_AT ~/.lunafold/machine.env || true"); got != "600\n0" {
			t.Errorf("machine.env after the sign-in: %q, want mode 600 and no credential", got)
		}
		if after := w.facts(t); after.container != before.container || !inspected() {
			t.Errorf("the sign-in recreated the container: %s, was %s", after.container, before.container)
		}
		w.waitClaude(t, "claude.ai")
		if _, ok := agent("login")[token]; ok {
			t.Error("after the sign-in a new agent still gets the token")
		}
		w.restartMachine(t)
		if _, ok := agent("restarted")[token]; ok || !inspected() {
			t.Error("after a restart with the old environment a new agent gets the token again")
		}

		// The next update's container is signed in, and the token is nowhere any more.
		res = w.setup(t, mac, first, nil, "", "init", "--machine", "own", "--own-host", owner)
		wantOK(t, res, fmt.Sprintf(msgUpdated, first.image), fmt.Sprintf(msgSignedIn, serverAlias))
		if inspected() || strings.Contains(res.Out, msgPastedToken) {
			t.Errorf("after the next update the container has the token, or setup asked again:\n%s", res.Out)
		}
		w.waitOnline(t)
		login := laptopHome + "/.claude/.credentials.json"
		w.wantTraces(t, mac, map[string][]string{fakeOAuth: nil, fakeLogin: {"container " + login}, fakeCode: nil}, signedIn, res)
		w.keepMemory = false

		// A key set later is the newer one: Claude is signed out there, and the agents get the key.
		out, err := w.lunafold(mac, fakeAPIKey+"\n", "agent", "auth", "set", "--ssh", owner, "--now")
		if err != nil {
			t.Fatalf("lunafold agent auth set: %v\n%s", err, out)
		}
		noSecret(t, out, fakeAPIKey)
		w.waitOnline(t)
		w.waitClaude(t, "api_key")
		if env := agent("key"); env["ANTHROPIC_API_KEY"] != fakeAPIKey {
			t.Errorf("after a new key the agent does not have it: it has %d variables", len(env))
		}
		if out, err := w.console(w.server, "owner", "docker exec lunafold-machine test -e "+login); err == nil {
			t.Errorf("after a new key Claude's login file is still there %s", out)
		}

		// The update after that looks at Claude's sign-in again, and leaves the key the owner has set since (agents.md §3.10).
		res = w.setup(t, mac, next, nil, "", "init", "--machine", "own", "--own-host", owner)
		wantOK(t, res, fmt.Sprintf(msgUpdated, next.image), fmt.Sprintf(msgKeyInUse, serverAlias), fmt.Sprintf(msgPlanWay, owner))
		noSecret(t, res.Out, fakeAPIKey)
		w.waitOnline(t)
		if env := agent("key-kept"); env["ANTHROPIC_API_KEY"] != fakeAPIKey {
			t.Errorf("after an update the agent has lost the key that was set last: it has %d variables", len(env))
		}
	})
	if !t.Failed() {
		t.Logf("passed with these known faults of the product as they are today: %s", knownFaults)
	}
	t.Logf("the whole test took %s", time.Since(began).Round(time.Second))
}

// signedIn is setup's word about Claude's sign-in on a server, which only sessions of our own need.
func signedIn(server string) []string {
	if sessionsOn {
		return []string{fmt.Sprintf(msgSignedIn, server)}
	}
	return nil
}

// initUnreachable is `init` for a server that cannot reach the hub, in both positions. state is what the hub says of its server
// before, and shows what setup makes of that.
func (w *serverWorld) initUnreachable(t *testing.T, first release, login, state, shows string) {
	w.step(t, "f: a server that cannot reach the router, as root over SSH: setup says it is not online (D-339)", func(t *testing.T) {
		w.wipeServer(t)
		w.waitMachine(t, state)
		w.fastSetupClock(t)
		// What a firewall that lets nothing out on 443 does to the server's containers. The pull is the daemon's own
		// traffic and does not pass this chain.
		const drop = "FORWARD -p tcp --dport 443 -j DROP"
		t.Cleanup(func() {
			_, _ = w.console(w.server, "root", "iptables -D "+drop)
			_, _ = docker("start", w.routerEdge)
		})

		// First the router's name does not resolve on the server. The install itself works; setup waits for the machine
		// to come online, and when it does not, says so and what to do instead of "installed" (K3, D-339).
		mustDocker(t, "stop", "-t", "1", w.routerEdge)
		res := w.setup(t, w.newComputer(t), first, w.enrollmentCode(t), withKey(), "init", "--machine", "own", "--own-host", login)
		t.Logf("setup printed:\n%s", res.Out)
		wantOK(t, res, fmt.Sprintf(msgInstalling, login, first.image), msgWaiting, "The machine on "+login+" "+msgNotOnline+shows+".",
			fmt.Sprintf(msgTodoLogs, w.r.ServerURL))
		if strings.Contains(res.Out, "Own machine installed") {
			t.Errorf("setup said the machine is installed although the router never saw it:\n%s", res.Out)
		}
		t.Logf("the router's name does not resolve, and the runner's log on the server says: %s", w.enrollmentFailure(t, true))
		if m := w.machine(t); m.State != state {
			t.Errorf("the router shows a machine that cannot reach it as %q", m.State)
		}

		// Then the name resolves and the packets get no answer at all. The runner must give up by itself and say so.
		w.mustConsole(t, w.server, "root", "iptables -I "+drop)
		mustDocker(t, "start", w.routerEdge)
		start := time.Now()
		line := w.enrollmentFailure(t, false)
		t.Logf("outbound 443 is dropped, and the runner gave up within %s and says: %s", time.Since(start).Round(time.Second), line)
		if m := w.machine(t); m.State != state {
			t.Errorf("the router shows a machine whose packets are dropped as %q", m.State)
		}

		// Docker starts the runner again and again; once the router can be reached it enrolls by itself.
		w.mustConsole(t, w.server, "root", "iptables -D "+drop)
		start = time.Now()
		if allAwake {
			w.waitReady(t, true)
		} else { // as people get it, it comes in and then waits for the yes
			w.waitMachine(t, "ready")
		}
		t.Logf("the machine came online %s after the router could be reached again", time.Since(start).Round(time.Millisecond))
	})
}

// initStrangers is what `init` says to a stranger, in both positions: bare is a server without Docker, and stranger one that does
// not know this computer's key.
func (w *serverWorld) initStrangers(t *testing.T, first release, bare, stranger string) {
	w.step(t, "no Docker on the server (known fault K4)", func(t *testing.T) {
		login := "owner@" + bare
		res := w.setup(t, w.newComputer(t), first, w.enrollmentCode(t), withKey(), "init", "--machine", "own", "--own-host", login)
		t.Logf("setup printed:\n%s", res.Out)
		wantSSHFailure(t, res, fmt.Sprintf(msgSSHFailed, login, 1), hintSSHFailed, msgNoDocker)
		if got := w.mustConsole(t, w.bare, "owner", "ls -d ~/.lunafold 2> /dev/null || echo nothing"); got != "nothing" {
			t.Errorf("install.sh wrote on a server without Docker: %s", got)
		}
	})

	w.step(t, "the pasted line: a changed installer, then no Docker: setup says it is not online (D-339)", func(t *testing.T) {
		// No other runner is online: the router's one machine is this server's.
		w.wipeServer(t)
		w.waitMachine(t, "offline")
		w.fastSetupClock(t)
		code := w.enrollmentCode(t)
		s := w.startSetup(t, w.newComputer(t), first, code, "init", "--machine", "own", "--own-one-liner")
		s.expect(msgPressEnter, time.Minute)
		line := pastedLine(t, s.printed())
		path := "/hazemdawahi/lunafold/v" + firstVersion + "/deploy/install.sh"
		installer, err := os.ReadFile(filepath.Join(w.repo, "deploy", "install.sh"))
		if err != nil {
			t.Fatal(err)
		}

		// Someone changed the file on its way: the line says so and runs nothing of it.
		w.files.put(path, append(slices.Clone(installer), "echo changed on the way\n"...))
		defer w.files.put(path, installer)
		out := w.paste(t, "root@"+bare, line, msgChecksum)
		w.files.put(path, installer)
		if strings.Contains(out, "changed on the way") || strings.Contains(out, msgSignIn) {
			t.Errorf("the line ran a changed installer:\n%s", out)
		}

		// No Docker: install.sh says so before it asks how Claude signs in.
		out = w.paste(t, "root@"+bare, line, msgNoDocker)
		if strings.Contains(out, msgSignIn) {
			t.Errorf("install.sh asked for the credential on a server without Docker:\n%s", out)
		}
		// After the owner's Enter setup asks the router, which has seen no machine: it says so and what to do (D-339).
		s.typeText("\n")
		res := s.finish(t)
		t.Logf("setup printed:\n%s", res.Out)
		wantOK(t, res, msgWaiting, "The machine "+msgNotOnline+"shows it offline.", msgTodoLine)
		if strings.Contains(res.Out, "Own machine installed") {
			t.Errorf("setup said the machine is installed although the pasted line failed:\n%s", res.Out)
		}
	})

	w.step(t, "a key the server does not know", func(t *testing.T) {
		login := "owner@" + stranger
		res := w.setup(t, w.newComputer(t), first, w.enrollmentCode(t), withKey(), "init", "--machine", "own", "--own-host", login)
		t.Logf("setup printed:\n%s", res.Out)
		// ssh's own failure, which setup tells from a failure of the installer.
		wantSSHFailure(t, res, fmt.Sprintf(msgSSHConnect, login), fmt.Sprintf(hintSSHConnect, login), "Permission denied (publickey)")
	})
}

// withKey is an API key for setup's question about Claude, which nobody asks without sessions of our own.
func withKey() string {
	if sessionsOn {
		return answerAPIKey
	}
	return ""
}

func wantOK(t *testing.T, res setupResult, printed ...string) {
	t.Helper()
	if !res.OK || res.Exit != 0 {
		t.Fatalf("setup failed (exit %d, %+v):\n%s", res.Exit, res.Error, res.Out)
	}
	for _, p := range printed {
		if !strings.Contains(res.Out, p) {
			t.Errorf("setup did not print %q:\n%s", p, res.Out)
		}
	}
}

// wantSSHFailure checks how setup reports an SSH install that failed: its own message and hint, and above them the
// line that ssh or install.sh printed.
func wantSSHFailure(t *testing.T, res setupResult, message, hint, above string) {
	t.Helper()
	if res.OK || res.Error == nil || res.Exit != 1 {
		t.Fatalf("setup ended with exit %d and %+v, want a failure:\n%s", res.Exit, res.Error, res.Out)
	}
	if e := res.Error; e.Code != "ssh_failed" || e.Message != message || e.Hint == nil || *e.Hint != hint {
		t.Errorf("setup's error %+v, want ssh_failed, %q and the hint %q", e, message, hint)
	}
	if !strings.Contains(res.Out, above) {
		t.Errorf("above its error setup did not show %q:\n%s", above, res.Out)
	}
	if strings.Contains(res.Out, msgInstalled) {
		t.Errorf("setup said the machine is installed:\n%s", res.Out)
	}
}

func noSecret(t *testing.T, out string, secrets ...string) {
	t.Helper()
	for _, s := range secrets {
		if strings.Contains(out, s) {
			t.Errorf("setup or the installer printed a secret:\n%s", strings.ReplaceAll(out, s, "<the secret>"))
		}
	}
}

// pastedLine is the command setup printed for the server.
func pastedLine(t *testing.T, out string) string {
	t.Helper()
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "f=$(mktemp) && curl ") {
			return l
		}
	}
	t.Fatalf("setup printed no line to paste:\n%s", out)
	return ""
}

// typed is what a person types the moment a question shows.
type typed struct{ question, answer string }

// paste types line into a terminal on a box, gives the answers to the questions that follow, waits for the line that
// ends the run, logs out and returns what the terminal showed. The terminal also shows the typed line itself, which
// holds the words of one of those lines, so they count only at the end of a line.
func (w *serverWorld) paste(t *testing.T, login, line, last string, answers ...typed) string {
	t.Helper()
	term := w.login(t, login)
	for _, kv := range sessionsEnv() { // as in the other harnesses; ssh takes no environment along
		line = "export " + kv + "; " + line
	}
	term.typeText(line + "\n")
	for _, a := range answers {
		term.expect(a.question, 2*time.Minute)
		term.typeText(a.answer)
	}
	term.expect(last+"\r\n", 5*time.Minute)
	term.typeText("exit\n")
	out, code := term.wait(time.Minute)
	if code != 0 {
		t.Errorf("the terminal of %s ended with %d:\n%s", login, code, out)
	}
	return out
}

func (w *serverWorld) installerSHA256(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(w.repo, "deploy", "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

type machineView struct {
	State    string `json:"state"`
	DeviceID string `json:"deviceId"`
	AlwaysOn bool   `json:"alwaysOn"`
	Provider string `json:"provider"`
}

func (w *serverWorld) machine(t *testing.T) machineView {
	t.Helper()
	var m machineView
	if err := w.r.Call("machine", nil, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// waitOnline waits until the runner in the server's container says it is ready, and then for the router to show the
// machine ready. The router alone is not enough: it shows a machine for some seconds after its runner has gone.
func (w *serverWorld) waitOnline(t *testing.T) machineView {
	t.Helper()
	return w.waitReady(t, false)
}

// waitReady is waitOnline. A runner that ends before it is ready will not get there: Docker starts it again and it
// ends again. So the wait fails at once with the runner's log when the container has restarted or stopped, unless
// restarts are what the case is about (a server that cannot reach the router yet).
func (w *serverWorld) waitReady(t *testing.T, restarts bool) machineView {
	t.Helper()
	const ready = `"msg":"runner ready"`
	poll(t, "the runner to log "+ready, 2*time.Minute, func() (bool, error) {
		out, _ := w.console(w.server, "root", "docker inspect -f '{{.State.Status}} {{.RestartCount}}' lunafold-machine 2>&1; docker logs lunafold-machine 2>&1")
		state, logs, _ := strings.Cut(out, "\n")
		if strings.Contains(logs, ready) {
			return true, nil
		}
		// Two fields: the container exists. Before that the answer is docker's "no such object", and the wait goes on.
		if f := strings.Fields(state); !restarts && len(f) == 2 && (f[0] == "restarting" || f[0] == "exited" || f[0] == "dead" || f[1] != "0") {
			return false, fmt.Errorf("the runner ended before it was ready (container %s, %s restarts); its log:\n%s", f[0], f[1], lastLines(logs, 30))
		}
		return false, nil
	})
	return w.waitMachine(t, "ready")
}

// enrollmentFailure waits until the runner on the server has logged that it could not enroll, and returns that line.
// With lookup the failure must be that of a name that does not resolve; without it, any other, so a line an earlier
// kind of failure left does not count.
func (w *serverWorld) enrollmentFailure(t *testing.T, lookup bool) string {
	t.Helper()
	var line string
	poll(t, "the runner to log that it cannot enroll", 2*time.Minute, func() (bool, error) {
		logs, _ := w.console(w.server, "root", "docker logs lunafold-machine 2>&1")
		for _, l := range strings.Split(logs, "\n") {
			if strings.Contains(l, "enrollment failed") && strings.Contains(l, "lookup ") == lookup {
				line = l
				return true, nil
			}
		}
		return false, nil
	})
	return line
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n")
}

// waitMachine waits until the router shows the machine in state. It shows a machine as ready for wsCloseGraceMs (20 s)
// after its runner has gone, so offline takes that long.
func (w *serverWorld) waitMachine(t *testing.T, state string) machineView {
	t.Helper()
	var m machineView
	poll(t, "the router's machine to be "+state, 90*time.Second, func() (bool, error) {
		m = w.machine(t)
		return m.State == state, nil
	})
	return m
}

type deviceView struct {
	DeviceID   string `json:"deviceId"`
	Kind       string `json:"kind"`
	Presence   string `json:"presence"`
	AppVersion string `json:"appVersion"`
	RevokedAt  *int64 `json:"revokedAt"`
	Agents     []struct {
		Agent  string `json:"agent"`
		Method string `json:"method"`
	} `json:"agents"`
}

// waitClaude waits until the router knows by which method Claude on the machine is signed in (agents.md §3.6).
func (w *serverWorld) waitClaude(t *testing.T, method string) {
	t.Helper()
	poll(t, "the router to show Claude's sign-in on the machine as "+method, 60*time.Second, func() (bool, error) {
		for _, a := range w.machineDevice(t).Agents {
			if a.Agent == "claude" {
				return a.Method == method, nil
			}
		}
		return false, nil
	})
}

// machineDevice is the one machine in the router's device list.
func (w *serverWorld) machineDevice(t *testing.T) deviceView {
	t.Helper()
	var all, machines []deviceView
	if err := w.r.Call("devices", nil, &all); err != nil {
		t.Fatal(err)
	}
	for _, d := range all {
		if d.Kind == "machine" && d.RevokedAt == nil { // one that was removed stays in the list for a while
			machines = append(machines, d)
		}
	}
	if len(machines) != 1 {
		t.Fatalf("the router lists %d machine devices, want one: %+v", len(machines), machines)
	}
	return machines[0]
}

func (w *serverWorld) routerFile(t *testing.T, path string) string {
	t.Helper()
	var f struct {
		Text string `json:"text"`
	}
	if err := w.r.Call("fileText", map[string]any{"path": path}, &f); err != nil {
		t.Fatal(err)
	}
	return f.Text
}

// container reads the machine's container on the server with a docker inspect format.
func (w *serverWorld) container(t *testing.T, format string) string {
	t.Helper()
	return w.mustConsole(t, w.server, "owner", "docker inspect -f '"+format+"' lunafold-machine")
}

// runnerFile runs a command inside the machine's container.
func (w *serverWorld) runnerFile(t *testing.T, command string) string {
	t.Helper()
	return w.mustConsole(t, w.server, "owner", "docker exec lunafold-machine "+command)
}

// wantMounts checks the container's volumes: its data, the agents' homes and the space folders (machine.md §6).
func (w *serverWorld) wantMounts(t *testing.T) {
	t.Helper()
	got := strings.Fields(w.container(t, "{{range .Mounts}}{{.Type}}:{{.Name}}:{{.Destination}} {{end}}"))
	slices.Sort(got)
	if want := []string{"volume:lunafold-data:/data", "volume:lunafold-home:/home/luna", "volume:lunafold-users:/Users", "volume:lunafold-work:/work"}; !slices.Equal(got, want) {
		t.Errorf("the container's mounts: %q, want %q", got, want)
	}
}

// agentEnv is the environment of the agent that started last on the server, which lives on for a while after its reply
// (leaseIdleReleaseMs). Only the agents' own user can read it.
func (w *serverWorld) agentEnv(t *testing.T) map[string]string {
	t.Helper()
	env := map[string]string{}
	for _, kv := range strings.Split(w.mustConsole(t, w.server, "owner", `docker exec -u 1000:1000 lunafold-machine sh -c 'tr "\0" "\n" < /proc/$(pgrep -nx fake-acp-agent)/environ'`), "\n") {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	return env
}

// agentHome is the home the machine's agents run in, as the runner says in health.json (machine.md §1.8).
func (w *serverWorld) agentHome(t *testing.T) string {
	t.Helper()
	var h struct {
		AgentHome string `json:"agentHome"`
	}
	if err := json.Unmarshal([]byte(w.runnerFile(t, "cat /data/state/health.json")), &h); err != nil {
		t.Fatal(err)
	}
	return h.AgentHome
}

// restartMachine starts the machine's container again, with the environment it was made with, and waits for its runner.
func (w *serverWorld) restartMachine(t *testing.T) {
	t.Helper()
	const ready = `docker logs lunafold-machine 2>&1 | grep -c '"msg":"runner ready"'`
	before := w.mustConsole(t, w.server, "root", ready)
	w.mustConsole(t, w.server, "root", "docker restart -t 30 lunafold-machine")
	poll(t, "the restarted runner to be ready", 2*time.Minute, func() (bool, error) {
		now, _ := w.console(w.server, "root", ready)
		return strings.TrimSpace(now) != before, nil
	})
	w.waitMachine(t, "ready")
}

// serverFacts are what an update must and must not change; env, token and login are the hashes of machine.env, the device
// token and Claude's own login in the laptop's home.
type serverFacts struct{ container, image, env, token, login string }

func (w *serverWorld) facts(t *testing.T) serverFacts {
	t.Helper()
	f := strings.Fields(w.mustConsole(t, w.server, "owner", "docker inspect -f '{{.Id}} {{.Config.Image}}' lunafold-machine; "+
		"sha256sum < ~/.lunafold/machine.env | cut -d' ' -f1; docker exec lunafold-machine sha256sum /data/state/device-token | cut -d' ' -f1; "+
		"docker exec lunafold-machine sh -c 'cat "+laptopHome+"/.claude/.credentials.json 2> /dev/null | sha256sum'"))
	if len(f) != 6 { // sha256sum adds a "-" to the last
		t.Fatalf("the server's facts: %q", f)
	}
	return serverFacts{container: f[0], image: f[1], env: f[2], token: f[3], login: f[4]}
}

// waitTurns waits until n turns of the session have ended and it is idle.
func waitTurns(t *testing.T, w *serverWorld, sessionID string, n int) {
	t.Helper()
	poll(t, fmt.Sprintf("session %s: %d turns ended", sessionID, n), 2*time.Minute, func() (bool, error) {
		var events []struct {
			Type string          `json:"type"`
			Data json.RawMessage `json:"data"`
		}
		var s sessionSummary
		if err := w.r.Call("events", map[string]any{"sessionId": sessionID}, &events); err != nil {
			return false, err
		}
		if err := w.r.Call("session", map[string]any{"sessionId": sessionID}, &s); err != nil {
			return false, err
		}
		if s.State == "error" {
			reason, errors := "", ""
			if s.ErrorReason != nil {
				reason = *s.ErrorReason
			}
			for _, e := range events {
				if e.Type == "session.error" {
					errors += "\n" + string(e.Data)
				}
			}
			return false, fmt.Errorf("the session is in error (%s); its session.error events:%s", reason, errors)
		}
		ended := 0
		for _, e := range events {
			if e.Type == "turn.ended" {
				ended++
			}
		}
		return ended >= n && s.State == "idle", nil
	})
}
