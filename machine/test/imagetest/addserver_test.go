package imagetest

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/hazemdawahi/lunafold/machine/test/routerfixture"
)

// What the add says, word for word (machine.md §6.3, §6.5, §6.7 and §6.8), and the programs that ask on its terminal.
const (
	msgDocker     = "Lunafold sets up Docker on build-box."
	msgAgree      = "Press Enter to go on, or type ? to see every change"
	msgInHub      = "build-box is connected to your hub."
	msgNothing    = "build-box is connected, and nothing is missing."
	msgLost       = "The connection to build-box was lost. The setup goes on there. Add the server again to see how it ended."
	msgOtherHub   = "This server belongs to another hub, router.lunafold.test."
	msgWord       = "Now answer on your dashboard. It asks about this word:"
	msgSignInTo   = "Sign in to Claude on"
	msgNotLetIn   = "This server was not let in. To try again, type on your computer:"
	msgLineOver   = "This line does not work any more. To add this server, type on your computer:"
	msgHere       = "Lunafold runs here and is connected to your hub."
	msgByHand     = "Docker is missing. This installs it:"
	msgAsleep     = "Not in this version."
	askLogin      = "'s password: "
	askPassphrase = "Enter passphrase for key"
	askSudo       = "[sudo] password for asks: "

	// The owner's yes on his computer (contracts/trust.md §13): the first button, and the password behind it.
	askYes         = "Type a number: "
	askYesPassword = "Password for your yes on this computer (not shown): "

	// What the add shows for the owner to run there: under msgByHand on Ubuntu, and where Docker does not run after it. The
	// box's packages start no service.
	dockerCommand = "apt-get update && apt-get install -y docker.io"
	dockerStart   = "systemctl enable --now docker"

	boxPassword = "correct horse" // machine/test/serverbox/Dockerfile
	passphrase  = "battery staple"
	otherHub    = "other-hub.lunafold.test" // machine/test/router/fixture.ts
)

// addWorld is the world of TestAddServer: the one of the own-server test (serverbox_test.go) with these differences.
//
//	build-box    a server without Docker, with systemd: its owner installs Docker with the real apt-get, or the add does
//	             with all awake
//	second-box   another one like it
//	source       the hub of that world, with Ubuntu's Docker packages
//	names        the resolver of the containers in the boxes, which cannot reach the one that Docker gives a box
//	door         the way in to the SSH servers, which the test can shut
//	router       a hub of its own that was made without a server, at its own address: a computer reaches it through a
//	             proxy of the test, as it has no name outside of the boxes' network
//
// The first `server` of the world below is build-box, and `bare` is second-box.
type addWorld struct {
	*serverWorld
	door, names string
	dns         string // the address of names
	logins      string // the public keys that may log in, a line each
	trusted     string // the certificates that the boxes trust
	known       string // this computer's known_hosts
	hubs        int
	port        int // of the hub
	proxy       string
	rel         release
	owner       *computer // on the list of the hub that is there, or nil: nobody began one
	daemon      func()    // ends the owner's Lunafold in the background, or nil
	worked      int       // how often works ran
}

// TestAddServer is `npx lunafold add <user@server>` and the line from the phone, from a server without Docker to a
// command that runs there, or a session with sessions of our own: setup's own main, this computer's lunafold with its list
// of machines and its yes, the hub, ssh, sudo, apt-get, Docker and the server image are all real. Claude is the stand-in,
// the server is a box in this computer's Docker (serverbox), and the phone is the harness's. As people get it, the owner of
// the server installs Docker there, his computer runs Lunafold in the background, and a pasted line does nothing
// (contracts/launch.md §7). With all awake the test plays that computer's part of the sync, with the computer's own keys.
func TestAddServer(t *testing.T) {
	if v := os.Getenv("LUNAFOLD_TEST_OWN_SERVER"); v != "1" && v != "add" {
		t.Skip("LUNAFOLD_TEST_OWN_SERVER is not 1 or add; sh machine/test/run.sh --own-server runs this test")
	}
	began := time.Now()
	w := newAddWorld(t)
	t.Logf("the boxes are up and the release is published after %s", time.Since(began).Round(time.Second))
	mac := w.owns(t, w.r.ServerURL)
	root := "root@build-box"

	first := w.step(t, "a bare server, root: Docker, the owner's yes, connected, signed in, a session", func(t *testing.T) {
		if m := w.machine(t); m.Provider != "none" || m.DeviceID != "" {
			t.Fatalf("a hub that was made without a server shows %+v", m)
		}
		docker, want, packages := msgDocker, withSignIn(withYes(map[string]int{msgAgree: 1})), "docker-compose-v2 installed\ndocker.io installed"
		x := w.startAdd(t, mac, root)
		if !allAwake {
			docker, want, packages = msgByHand, withYes(map[string]int{}), "docker.io installed"
			w.dockerByHand(t, w.server, x)
		}
		asked := x.person(t, w.answers())
		w.wantSaid(t, w.ended(t, x, 0), "build-box: Ubuntu 24.04", docker, msgInHub)
		if !maps.Equal(asked, want) {
			t.Errorf("the add asked %v, want %v", asked, want)
		}
		if got := w.mustConsole(t, w.server, "root", "dpkg-query -W -f '${Package} ${db:Status-Status}\n' docker.io docker-compose-v2 2> /dev/null | grep ' installed$'; getent group docker | cut -d: -f4"); got != packages {
			t.Errorf("Docker's packages, and who joined the docker group: %q, want %q and nobody", got, packages)
		}
		d := w.wantOneServer(t)
		if d.Name != "build-box" {
			t.Errorf("the server is called %q, want build-box", d.Name)
		}
		if m := w.machine(t); m.Provider != "own" || !m.AlwaysOn {
			t.Errorf("the hub's machine %+v, want own and always on", m)
		}

		start := time.Now()
		if !sessionsOn {
			w.works(t, w.server, "build-box")
			w.noAgent(t, "after the first job")
			w.restartMachine(t)
			w.noAgent(t, "after a restart")
			w.works(t, w.server, "build-box")
			w.wantSynced(t, w.server, "notes.txt", "written on the computer")
			return
		}
		w.waitClaude(t, "claude.ai")
		t.Logf("time: the hub knew of the sign-in %s after the add had ended", time.Since(start).Round(100*time.Millisecond))
		start = time.Now()
		var req sessionRequest
		if err := w.r.Call("createSession", map[string]any{"prompt": "fake:write own-server/hello.md hello\nfake:echo done", "deviceId": d.DeviceID}, &req); err != nil {
			t.Fatal(err)
		}
		s := waitTurnDone(t, w.r, waitCreated(t, w.r, req.RequestID))
		if s.RunnerDeviceID == nil || *s.RunnerDeviceID != d.DeviceID {
			t.Errorf("session %+v, want it on the server %s", s, d.DeviceID)
		}
		waitRouterFile(t, w.r, "own-server/hello.md")
		t.Logf("time: a session ran there and its file reached the hub in %s", time.Since(start).Round(100*time.Millisecond))
		w.wantSynced(t, w.server, "notes.txt", "written on the computer")
	})
	if !first {
		t.Fatal("the first add did not work, so the steps after it were not run")
	}

	w.step(t, "the same command again asks nothing and changes nothing", func(t *testing.T) {
		before, server := w.running(t), w.wantOneServer(t)
		out, asked := w.add(t, mac, 0, root)
		w.wantSaid(t, out, msgNothing)
		if len(asked) != 0 {
			t.Errorf("the add asked %v", asked)
		}
		if after := w.running(t); after != before {
			t.Errorf("the container is %s, was %s", after, before)
		}
		if d := w.wantOneServer(t); d.DeviceID != server.DeviceID {
			t.Errorf("the server is %s, was %s", d.DeviceID, server.DeviceID)
		}
	})

	w.step(t, "a second server gets nothing after a no, comes in beside the first after a yes and goes again, and the first hears nothing of it", func(t *testing.T) {
		first, before := w.wantOneServer(t), w.running(t)
		w.dockerByHand(t, w.bare, nil)
		x := w.startAdd(t, mac, "root@second-box")
		asked := x.person(t, append([]typed{{askYes, "2\n"}}, w.answers()...))
		w.ended(t, x, 1)
		if asked[askYes] != 1 || asked[askYesPassword] != 0 {
			t.Errorf("the add asked %v, want the yes once, and no password behind a no", asked)
		}
		if all := w.servers(t); len(all) != 1 || all[0].DeviceID != first.DeviceID {
			t.Errorf("after a no the hub has %+v, want build-box alone", all)
		}
		if got := w.mustConsole(t, w.bare, "root", "docker exec lunafold-machine sh -c 'lunafold runner who | head -n 1; ls -A /data/state | grep -x device-token; find /work /Users -type f'"); got != "state=waits" {
			t.Errorf("after a no the server has %q, want that it waits, without a token and without a file", got)
		}

		out, asked := w.add(t, mac, 0, "root@second-box")
		w.wantSaid(t, out, "second-box is connected to your hub.")
		if want := withSignIn(withYes(map[string]int{})); !maps.Equal(asked, want) {
			t.Errorf("the add after the no asked %v, want %v", asked, want)
		}
		w.works(t, w.bare, "second-box")
		w.wantSynced(t, w.bare, "second.txt", "for both servers")
		boxes := map[string]string{"build-box": w.server, "second-box": w.bare}
		all := w.servers(t)
		if len(all) != len(boxes) {
			t.Fatalf("the hub has %+v, want both servers", all)
		}
		for _, d := range all {
			if boxes[d.Name] == "" {
				t.Fatalf("the hub calls a server %q", d.Name)
			}
			// Each says itself which one it is.
			if who := w.mustConsole(t, boxes[d.Name], "root", "docker exec lunafold-machine lunafold runner who"); !strings.Contains(who, "state=connected\nword=\ndevice="+d.DeviceID+"\n") {
				t.Errorf("%s is %s in the hub, and says %q", d.Name, d.DeviceID, who)
			}
			delete(boxes, d.Name)
			if d.Name == "second-box" {
				defer func() {
					w.takeFromList(t, d.Name)
					w.newBox(t, w.bare, "second-box")
					if d := w.wantOneServer(t); d.DeviceID != first.DeviceID {
						t.Errorf("the hub's server is %s, was %s", d.DeviceID, first.DeviceID)
					}
				}()
			}
		}
		out, asked = w.add(t, mac, 0, root)
		w.wantSaid(t, out, msgNothing)
		if after := w.running(t); after != before || len(asked) != 0 {
			t.Errorf("build-box runs as %s, was %s, and was asked %v", after, before, asked)
		}
	})

	// A server that was removed and is added again is a new one, with new keys, and its owner is asked for the whole folder again
	// (trust.md §18).
	w.step(t, "removed and added again", func(t *testing.T) {
		keys := w.keys(t)
		old := w.removeServer(t)
		if m := w.machine(t); m.Provider != "none" {
			t.Errorf("after the removal the hub's machine is %+v, want none", m)
		}
		out, asked := w.add(t, mac, 0, root)
		w.wantSaid(t, out, msgInHub)
		if want := withYes(map[string]int{}); !maps.Equal(asked, want) {
			t.Errorf("the add asked %v, want the yes alone: %v; Docker is there, and so is Claude's sign-in", asked, want)
		}
		if d := w.wantOneServer(t); d.DeviceID == old.DeviceID {
			t.Errorf("the server came back as %s, the one that was removed", d.DeviceID)
		}
		if now := w.keys(t); now.Day == keys.Day || now.Seal == keys.Seal {
			t.Error("the server came back with a key of the one that was removed")
		}
		w.works(t, w.server, "build-box")
	})

	w.step(t, "removed while it does not reach the hub: it waits once it hears of that, and an add starts nothing there", func(t *testing.T) {
		t.Cleanup(func() { _, _ = docker("start", w.routerEdge) })
		mustDocker(t, "stop", "-t", "1", w.routerEdge)
		old := w.removeServer(t)
		mustDocker(t, "start", w.routerEdge)
		w.waitsForYes(t)
		before := w.running(t)
		out, asked := w.add(t, mac, 0, root)
		w.wantSaid(t, out, msgInHub)
		if want := withYes(map[string]int{}); !maps.Equal(asked, want) {
			t.Errorf("the add asked %v, want the yes alone: %v", asked, want)
		}
		if d := w.wantOneServer(t); d.DeviceID == old.DeviceID {
			t.Errorf("the server came back as %s, the one that was removed", d.DeviceID)
		}
		if after := w.running(t); after != before {
			t.Errorf("the container is %s, was %s", after, before)
		}
		w.works(t, w.server, "build-box")
	})

	// The record of setup still says of this address that Claude is signed in there: that was the server before.
	w.step(t, "the connection is cut in the download, on a new server at the same address", func(t *testing.T) {
		w.removeServer(t)
		w.newBox(t, w.server, "build-box")
		w.dockerByHand(t, w.server, nil)
		x := w.startAdd(t, mac, root)
		if allAwake {
			x.expect(msgAgree, time.Minute)
			x.typeText("\n")
		}
		w.waitStep(t, "image")
		w.openDoor(t, false)
		w.wantSaid(t, w.ended(t, x, 1), msgLost)
		// The server goes on alone, up to the owner's yes.
		w.waitsForYes(t)
		w.openDoor(t, true)
		out, asked := w.add(t, mac, 0, root)
		w.wantSaid(t, out, msgInHub)
		if want := withSignIn(withYes(map[string]int{})); !maps.Equal(asked, want) {
			t.Errorf("the second add asked %v, want the yes and Claude's sign-in: %v", asked, want)
		}
		w.wantOneServer(t)
		w.works(t, w.server, "build-box")
	})

	w.step(t, "the server does not take the list after the yes, and the next add asks nothing", func(t *testing.T) {
		w.removeServer(t)
		w.wipeServer(t)
		x := w.startAdd(t, mac, root)
		x.expect(askYes, 5*time.Minute)
		x.typeText("1\n")
		x.expect(askYesPassword, time.Minute)
		w.mustConsole(t, w.server, "root", "docker pause lunafold-machine")
		x.typeText(yesPassword + "\n")
		w.wantSaid(t, w.ended(t, x, 1), "build-box did not take your yes. Add the server again to go on from there.")
		w.mustConsole(t, w.server, "root", "docker unpause lunafold-machine")
		out, asked := w.add(t, mac, 0, root)
		w.wantSaid(t, out, msgInHub)
		if want := withSignIn(map[string]int{}); !maps.Equal(asked, want) {
			t.Errorf("the second add asked %v, want %v: he said yes to this server", asked, want)
		}
		w.wantOneServer(t)
		w.works(t, w.server, "build-box")
	})

	for _, u := range []struct {
		name, address, asks string
		times               int
	}{
		{"a user with sudo", "owner@build-box", "", 0},
		// Once for the install, for the server's keys and for the list: sudo remembers a password for one terminal only.
		{"a user whose sudo wants a password", "asks@build-box", askSudo, 3},
		{"an account that takes a password only", "typed@build-box", askLogin, 1},
		{"a key with a passphrase", "root@locked-box", askPassphrase, 1},
	} {
		w.step(t, u.name, func(t *testing.T) {
			w.removeServer(t)
			w.wipeServer(t)
			x := w.startAdd(t, mac, u.address)
			asked := x.person(t, w.answers())
			out := w.ended(t, x, 0)
			w.wantSaid(t, out, "is connected")
			if strings.Contains(strings.Join(strings.Fields(out), " "), msgSignInTo) != sessionsOn {
				t.Errorf("sessions of our own: %t, and the add said of Claude's sign-in:\n%s", sessionsOn, out)
			}
			if strings.Contains(out, boxPassword) || strings.Contains(out, passphrase) || strings.Contains(out, yesPassword) {
				t.Error("the add showed what was typed")
			}
			want := withSignIn(withYes(map[string]int{}))
			if u.asks != "" {
				want[u.asks] = u.times
			}
			if u.asks == askSudo && sessionsOn {
				want[u.asks]++ // for the sign-in, which opens after the yes
			}
			if !maps.Equal(asked, want) {
				t.Errorf("the add asked %v, want %v", asked, want)
			}
			w.wantOneServer(t)
			w.works(t, w.server, w.name(t))
		})
	}

	// ---- an add that stopped half way ------------------------------------------------------------------------------

	for _, k := range []struct {
		name string
		// until is a condition on the server: once it is true, the install there and the add here are killed.
		until string
		// container: what `docker ps` counts after that.
		container string
		newImage  bool
	}{
		{"the install is killed in the download", "grep -qx step=image /root/.lunafold/install.log", "0", true},
		{"the install is killed before the start", "[ -e /root/.lunafold/compose.yaml ]", "0", false},
		{"the add and the server are killed while the server waits for the yes", "docker exec lunafold-machine lunafold runner who | grep -qx state=waits", "1", false},
	} {
		w.step(t, k.name, func(t *testing.T) {
			w.removeServer(t)
			w.wipeServer(t)
			if k.newImage {
				w.mustConsole(t, w.server, "root", "docker image rm -f "+w.rel.image)
			}
			// It waits on the server itself, so that it is there within milliseconds. The process that works is the one
			// that the lock names (machine.md §6.1), and all that it started goes with it.
			mustDocker(t, "exec", "-d", w.server, "sh", "-c", "end() { kill -STOP $1; for child in $(pgrep -P $1); do end $child; done; kill -KILL $1; }; "+
				"until "+k.until+" 2> /dev/null; do sleep 0.01; done; read -r pid _ < /root/.lunafold/install.lock/process; end $pid; "+
				"docker kill lunafold-machine; touch /run/killed")
			x := w.startAdd(t, mac, root)
			poll(t, "the install to be killed", 5*time.Minute, func() (bool, error) {
				_, err := w.console(w.server, "root", "mv /run/killed /run/killed.seen")
				return err == nil, nil
			})
			_ = syscall.Kill(-x.cmd.Process.Pid, syscall.SIGKILL)
			<-x.done
			if got := w.mustConsole(t, w.server, "root", "docker ps -aq | wc -l; docker ps -q | wc -l"); got != k.container+"\n0" {
				t.Fatalf("after the kill the server has these containers, and these run: %q, want %s and 0", got, k.container)
			}
			if has, err := w.console(w.server, "root", "docker image inspect "+w.rel.image); k.newImage && err == nil {
				t.Fatalf("the download had ended already: %.80s", has)
			}

			out, asked := w.add(t, mac, 0, root)
			w.wantSaid(t, out, msgInHub)
			if want := withSignIn(withYes(map[string]int{})); !maps.Equal(asked, want) {
				t.Errorf("the second add asked %v, want the yes and Claude's sign-in: %v", asked, want)
			}
			w.wantOneServer(t)
			w.works(t, w.server, "build-box")
		})
	}

	// ---- the line from the phone -----------------------------------------------------------------------------------

	pasted := w.step
	if !allAwake {
		pasted = func(*testing.T, string, func(*testing.T)) bool { return true }
		if err := w.r.Call("serverLine", nil, &lineView{}); err == nil {
			t.Error("a hub with a list of machines gave a line to paste")
		}
		w.newHub(t) // one where nobody began a list, and which gives a line
		w.step(t, "a pasted line does nothing", func(t *testing.T) {
			line := w.serverLine(t).Command
			w.wantUntouched(t, func() {
				x := w.pasteLine(t, w.bare, line)
				x.expect(msgAsleep, time.Minute)
				x.leave(t)
			})
			path := "/hazemdawahi/lunafold/v" + w.rel.version + "/deploy/install.sh"
			installer, err := os.ReadFile(filepath.Join(w.repo, "deploy", "install.sh"))
			if err != nil {
				t.Fatal(err)
			}
			w.files.put(path, append(slices.Clone(installer), "echo changed on the way\n"...))
			defer w.files.put(path, installer)
			w.wantUntouched(t, func() {
				x := w.pasteLine(t, w.bare, line)
				x.expect("install.sh did not arrive whole.", time.Minute)
				if out := x.leave(t); strings.Contains(out, "changed on the way") {
					t.Errorf("the line ran a changed installer:\n%s", out)
				}
			})
			w.wantNoServer(t)
		})
	} else {
		// A hub whose owner began no list: only there does a line let a server in (trust.md §3.5).
		w.newHub(t)
		w.laptopHello(t)
		if err := w.r.Call("saysYes", nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	pasted(t, "the pasted line and a no", func(t *testing.T) {
		w.wipeServer(t)
		x := w.pasteLine(t, w.server, w.serverLine(t).Command)
		word := x.word(t)
		a := w.asks(t)
		if a.Word != word || a.Name == nil || *a.Name != "build-box" {
			t.Errorf("the phone asks about %+v, and the server shows %q", a, word)
		}
		w.wantNoServer(t)
		w.answer(t, a, false)
		x.expect("not let in", time.Minute)
		w.wantSaid(t, x.leave(t), msgNotLetIn)
		w.wantNoServer(t)
		if got := w.mustConsole(t, w.server, "root", "docker ps -aq | wc -l; docker volume ls -q | wc -l; ls -A /root/.lunafold 2> /dev/null | wc -l"); got != "0\n0\n0" {
			t.Errorf("after a no the server has these containers, volumes and files: %q", got)
		}
	})

	pasted(t, "the pasted line and a thief who was first: nothing changes on a server without Docker", func(t *testing.T) {
		line := w.serverLine(t)
		thief := w.enroll(t, line.Code)
		if thief.Status != http.StatusAccepted || thief.Body.Word == "" {
			t.Fatalf("the thief's answer %+v, want 202 with a word", thief)
		}
		w.wantUntouched(t, func() {
			x := w.pasteLine(t, w.bare, line.Command)
			x.expect("any more", time.Minute)
			out := x.leave(t)
			w.wantSaid(t, out, msgLineOver)
			if strings.Contains(out, thief.Body.Word) || strings.Contains(out, msgWord) {
				t.Errorf("the owner's server shows a word, and the thief has %s:\n%s", thief.Body.Word, out)
			}
		})
		a := w.asks(t)
		if a.Word != thief.Body.Word {
			t.Errorf("the phone asks about %q, want the thief's word %q", a.Word, thief.Body.Word)
		}
		w.answer(t, a, false)
		if again := w.enroll(t, line.Code); again.Status != http.StatusUnauthorized {
			t.Errorf("after the no the thief gets %+v", again)
		}
		w.wantNoServer(t)
	})

	pasted(t, "the pasted line and a yes", func(t *testing.T) {
		start := time.Now()
		x := w.pasteLine(t, w.server, w.serverLine(t).Command)
		word := x.word(t)
		t.Logf("time: the word %s", time.Since(start).Round(100*time.Millisecond))
		a := w.asks(t)
		if a.Word != word {
			t.Fatalf("the phone asks about %q, and the server shows %q", a.Word, word)
		}
		w.answer(t, a, true)
		if sessionsOn {
			x.expect(msgPasteCode, time.Minute)
			x.typeText(fakeCode + "\n")
		}
		w.waitMachine(t, "ready")
		w.wantSaid(t, x.leave(t), msgHere)
		t.Logf("time: the pasted line, with the sign-in, %s", time.Since(start).Round(100*time.Millisecond))
		if d := w.wantOneServer(t); d.Name != "build-box" {
			t.Errorf("the server is called %q, want its own name build-box", d.Name)
		}
	})

	// ---- another hub -----------------------------------------------------------------------------------------------

	w.newHub(t)
	w.step(t, "a server that belongs to another hub", func(t *testing.T) {
		// The hub under its address does not know it any more. The runner of a server that a line let in ends at that, and the
		// outer process stays up and starts nothing more, so nobody asks this hub again.
		// One with a list of machines believes no hub alone (trust.md §3.5): it keeps what it has and asks again later.
		poll(t, "the server to hear that", 2*time.Minute, func() (bool, error) {
			out, _ := w.console(w.server, "root", "docker exec lunafold-machine lunafold runner who; docker logs lunafold-machine 2>&1")
			if !allAwake {
				return strings.Contains(out, "no token from the hub; asking again later"), nil
			}
			return strings.HasPrefix(out, "state=refused\n") && strings.Contains(out, "refused this server for good"), nil
		})
		before := w.running(t)
		out, asked := w.add(t, w.newMac(t, "https://"+otherHub), 1, root)
		w.wantSaid(t, out, msgOtherHub)
		if len(asked) != 0 {
			t.Errorf("the add asked %v", asked)
		}
		if after := w.running(t); after != before {
			t.Errorf("the container is %s, was %s", after, before)
		}
		w.wantNoServer(t)
	})

	w.step(t, "a hub that was made new under the same address", func(t *testing.T) {
		mac := w.owns(t, w.r.ServerURL)
		if !allAwake {
			// The server has the list of the workspace before, and its files. Only its owner takes that away.
			before := w.running(t)
			out, asked := w.add(t, mac, 1, root)
			w.wantSaid(t, out, "build-box belongs to another workspace of Lunafold. To move it to yours, run this first. It deletes the Lunafold there, with its files:")
			if after := w.running(t); after != before || len(asked) != 0 {
				t.Errorf("the container is %s, was %s, and the add asked %v", after, before, asked)
			}
			w.wantNoServer(t)
			_, command, _ := strings.Cut(strings.Join(strings.Fields(out), " "), "ssh -t root@build-box '")
			command, _, found := strings.Cut(command, "'")
			if !found {
				t.Fatal("the add shows no command for the server")
			}
			if out, err := w.sshRun(root, command); err != nil {
				t.Fatalf("on the server: %s: %v\n%s", command, err, out)
			}
		}
		out, asked := w.add(t, mac, 0, root)
		w.wantSaid(t, out, msgInHub)
		if asked[askYes] != 1 || asked[askYesPassword] != 1 {
			t.Errorf("the add asked %v, want the yes once", asked)
		}
		w.wantOneServer(t)
		w.works(t, w.server, "build-box")
		w.wantSynced(t, w.server, "new-hub.txt", "written after the hub was made new")
	})
	t.Logf("time: the whole test %s", time.Since(began).Round(time.Second))
}

func newAddWorld(t *testing.T) *addWorld {
	t.Helper()
	desktop := needBoxes(t)
	repo, err := routerfixture.RepoRoot()
	if err != nil {
		t.Fatal(err)
	}
	// Not t.TempDir(): below it a computer's home would have a path that is too long for ssh's shared connection.
	dir, err := os.MkdirTemp("/tmp", "lunafold-add-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("the hub's logs are kept in %s", dir)
		} else {
			_ = os.RemoveAll(dir)
		}
	})
	p := testPrefix() + "add-"
	w := &addWorld{door: p + "door", names: p + "names", port: routerPort(t) + 2, known: filepath.Join(dir, "ssh", "known_hosts"), serverWorld: &serverWorld{repo: repo, dir: dir, desktop: desktop,
		network: p + "net", hub: p + "source", routerEdge: p + "router", releaseEdge: p + "release", server: p + "build-box", bare: p + "second-box",
		volume: p + "none", images: map[string]string{"net": p + "serverbox:net", "server": p + "serverbox:server", "source": p + "serverbox:source"}}}
	w.more = []string{w.door, w.names}
	for name, bin := range map[string]*string{"ssh": &w.ssh, "node": &w.node, filepath.Join(testTools(t), "lunafold-computer"): &w.lunafoldBin} {
		if *bin, err = exec.LookPath(name); err != nil {
			t.Fatalf("%v (machine/test/run.sh builds lunafold-computer: this computer's lunafold)", err)
		}
	}
	w.claim(t)
	t.Cleanup(func() {
		if t.Failed() && !w.stateLogged {
			w.logState(t)
		}
		w.remove()
	})
	for stage, tag := range w.images {
		mustDocker(t, "buildx", "build", "--quiet", "--target", stage, "-t", tag, filepath.Join(repo, "machine", "test", "serverbox"))
	}
	w.startHub(t)
	t.Cleanup(func() { _ = w.r.Close() })

	ca := newAuthority(t)
	routerCA, err := os.ReadFile(w.r.CAFile)
	if err != nil {
		t.Fatal(err)
	}
	w.trusted = ca.pem + string(routerCA)
	w.files = serveReleaseFiles(t, ca, releaseFilesHost)
	cert, key := ca.issue(t, registryHost)
	mustDockerEnv(t, []string{"SERVERBOX_TLS_CERT=" + cert, "SERVERBOX_TLS_KEY=" + key}, "run", "-d", "--name", w.hub, "-p", "127.0.0.1::443",
		"-e", "SERVERBOX_TLS_CERT", "-e", "SERVERBOX_TLS_KEY", "--entrypoint", "serverbox-hub", w.images["source"])
	mustDocker(t, "network", "connect", "--alias", registryHost, "--alias", "packages.lunafold.test", w.network, w.hub)
	// No cache: a name that is gone is gone at once.
	mustDocker(t, "run", "-d", "--name", w.names, "--network", w.network, "--entrypoint", "dnsmasq", w.images["source"], "--keep-in-foreground", "--cache-size=0", "--no-hosts")
	w.dns = strings.TrimSpace(mustDocker(t, "inspect", "-f", `{{(index .NetworkSettings.Networks "`+w.network+`").IPAddress}}`, w.names))
	w.forward(t, w.routerEdge, strconv.Itoa(w.port), w.routerHost(t), otherHub)
	w.forward(t, w.releaseEdge, w.files.port, releaseFilesHost)
	mustDocker(t, "run", "-d", "--name", w.door, "-p", "127.0.0.1::2201", "-p", "127.0.0.1::2202", "--entrypoint", "serverbox-door",
		w.images["source"], "2201="+w.server, "2202="+w.bare)
	mustDocker(t, "network", "connect", w.network, w.door)
	w.registry = w.registryAddress(t)
	w.proxy = w.serveProxy(t)

	w.rel = w.pack(t, nextVersion, w.publish(t, nextVersion, nextRunner(t)))
	w.release(t)
	w.writeSSH(t)
	w.newBox(t, w.server, "build-box")
	w.newBox(t, w.bare, "second-box")
	return w
}

// startHub starts a hub that was made without a server. The second one is another hub under the address of the first.
func (w *addWorld) startHub(t *testing.T) {
	t.Helper()
	w.owner, w.adminToken = nil, ""
	w.hubs++
	dir := filepath.Join(w.dir, fmt.Sprintf("hub%d", w.hubs))
	tls := filepath.Join(dir, "tls")
	if err := os.MkdirAll(tls, 0o700); err != nil {
		t.Fatal(err)
	}
	if w.r != nil {
		for _, name := range []string{"ca.pem", "server.key", "server.pem"} {
			copyFile(t, filepath.Join(filepath.Dir(w.r.CAFile), name), filepath.Join(tls, name), 0o600)
		}
	}
	r, err := routerfixture.StartNone(dir, w.port)
	if err != nil {
		t.Fatal(err)
	}
	w.r = r
}

// newHub puts another hub in the place of the one that is there.
func (w *addWorld) newHub(t *testing.T) {
	t.Helper()
	if w.daemon != nil {
		w.daemon()
	}
	if err := w.r.Close(); err != nil {
		t.Fatal(err)
	}
	w.startHub(t)
	w.release(t)
}

// release makes the hub one of the test's release: only such a hub offers the line.
func (w *addWorld) release(t *testing.T) {
	t.Helper()
	if err := w.r.Call("release", map[string]any{"version": w.rel.version, "image": w.rel.image, "installSha256": w.installerSHA256(t)}, nil); err != nil {
		t.Fatal(err)
	}
}

func (w *addWorld) laptopHello(t *testing.T) {
	t.Helper()
	if err := w.r.Call("laptopHello", map[string]any{"home": laptopHome, "spacePath": laptopSpace}, nil); err != nil {
		t.Fatal(err)
	}
}

// writeSSH makes the keys and the configuration of the test's own ssh, which stands first on the PATH of an add.
func (w *addWorld) writeSSH(t *testing.T) {
	t.Helper()
	dir := filepath.Join(w.dir, "ssh")
	w.binDir = filepath.Join(w.dir, "bin")
	for _, d := range []string{dir, w.binDir} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, words := range map[string]string{"key": "", "lockedkey": passphrase} {
		if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", words, "-C", "lunafold-add-server-test", "-f", filepath.Join(dir, name)).CombinedOutput(); err != nil {
			t.Fatalf("ssh-keygen: %v\n%s", err, out)
		}
		pub, err := os.ReadFile(filepath.Join(dir, name+".pub"))
		if err != nil {
			t.Fatal(err)
		}
		w.logins += string(pub)
	}
	_, first, _ := net.SplitHostPort(strings.TrimSpace(mustDocker(t, "port", w.door, "2201/tcp")))
	_, second, _ := net.SplitHostPort(strings.TrimSpace(mustDocker(t, "port", w.door, "2202/tcp")))
	config := ""
	for _, h := range [][3]string{{"build-box", first, "key"}, {"locked-box", first, "lockedkey"}, {"second-box", second, "key"}} {
		config += fmt.Sprintf("Host %s\n  HostName 127.0.0.1\n  Port %s\n  HostKeyAlias %s\n  IdentityFile %s\n", h[0], h[1], h[0], filepath.Join(dir, h[2]))
	}
	config += "Host *\n  IdentitiesOnly yes\n  IdentityAgent none\n  AddKeysToAgent no\n  UserKnownHostsFile " + w.known + "\n  GlobalKnownHostsFile /dev/null\n"
	w.sshConfig = filepath.Join(dir, "config")
	for path, text := range map[string]string{w.sshConfig: config, filepath.Join(w.binDir, "ssh"): "#!/bin/sh\n" +
		"# The add-server test's ssh: the system's, with the test's own configuration, keys and known hosts, and no agent.\n" +
		"SSH_AUTH_SOCK= exec '" + w.ssh + "' -F '" + w.sshConfig + "' \"$@\"\n"} {
		if err := os.WriteFile(path, []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

// newBox makes a server as a provider hands it over, in the place of the one that is there.
func (w *addWorld) newBox(t *testing.T, box, hostname string) {
	t.Helper()
	_, _ = docker("rm", "-f", "-v", box)
	mustDockerEnv(t, []string{"SERVERBOX_AUTHORIZED_KEY=" + strings.TrimSpace(w.logins), "SERVERBOX_TRUSTED_CA=" + w.trusted, boxSwitches()}, "run", "-d", "--privileged",
		"--name", box, "--hostname", hostname, "--network", w.network, "-e", "SERVERBOX_AUTHORIZED_KEY", "-e", "SERVERBOX_TRUSTED_CA", "-e", "SERVERBOX_SWITCHES",
		"-e", "SERVERBOX_PACKAGES=http://packages.lunafold.test", "-e", "SERVERBOX_DNS="+w.dns, w.images["server"])
	// A new server has a new key, and this computer has never seen it.
	if err := os.WriteFile(w.known, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	poll(t, "the start of "+hostname, 60*time.Second, func() (bool, error) {
		out, _ := w.console(box, "root", "systemctl is-system-running; systemctl is-active ssh.socket")
		return out == "running\nactive\n", nil
	})
}

// dockerByHand is the owner of a server without Docker, who runs there what the add shows, or before an add of nil. With all
// awake the add installs it.
func (w *addWorld) dockerByHand(t *testing.T, box string, add *terminal) {
	t.Helper()
	for _, command := range []string{dockerCommand, dockerStart} {
		if allAwake {
			return
		}
		if add != nil {
			add.expect("'"+command+"'", 2*time.Minute)
		}
		w.mustConsole(t, box, "root", command)
	}
}

// dockerFor installs Docker with the compose plugin on build-box, for a user who may use it by himself.
func (w *addWorld) dockerFor(t *testing.T, user string) {
	t.Helper()
	w.mustConsole(t, w.server, "root", "{ apt-get update && apt-get install -y docker.io docker-compose-v2; } > /root/apt.log 2>&1 || { tail -n 20 /root/apt.log; exit 1; }; "+
		dockerStart+" && usermod -aG docker "+user)
}

// serveProxy is a proxy for https that knows the hub's names, which only the boxes' network resolves, and nothing else.
// Go's http client takes it from HTTPS_PROXY.
func (w *addWorld) serveProxy(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	names := []string{w.routerHost(t) + ":443", otherHub + ":443"}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				req, err := http.ReadRequest(bufio.NewReader(c))
				if err != nil || req.Method != http.MethodConnect || !slices.Contains(names, req.Host) {
					_, _ = io.WriteString(c, "HTTP/1.1 403 Forbidden\r\n\r\n")
					_ = c.Close()
					return
				}
				// Nothing of the connection itself came yet: the client waits for this.
				_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\n")
				relay(c, net.JoinHostPort("localhost", strconv.Itoa(w.port)))
			}()
		}
	}()
	return "http://" + ln.Addr().String()
}

// newMac is a computer that `init` connected to the hub at url: the program, its config.json and its token.
func (w *serverWorld) newMac(t *testing.T, url string) computer {
	t.Helper()
	mac := w.newComputer(t)
	var c struct{ DeploymentID, DeviceID, Token string }
	if err := w.r.Call("computer", nil, &c); err != nil {
		t.Fatal(err)
	}
	config, err := json.Marshal(map[string]any{"version": 1, "routerUrl": url, "deploymentId": c.DeploymentID, "deviceId": c.DeviceID, "deviceName": "image-laptop",
		"spaces": []any{map[string]any{"spaceId": w.r.SpaceID, "path": filepath.Join(mac.home, "Demo"), "name": "Demo"}},
		"agents": map[string]any{"claude": map[string]any{"enabled": true, "acpAdapter": "@agentclientprotocol/claude-agent-acp@" + pinnedNpm(t, "acp", "@agentclientprotocol/claude-agent-acp")}}, "plan": "paid", "logLevel": "info"})
	if err != nil {
		t.Fatal(err)
	}
	for path, text := range map[string]string{".lunafold/config.json": string(config), "secrets/device-token": c.Token} {
		path = filepath.Join(mac.home, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(mac.home, ".lunafold", "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(w.lunafoldBin, filepath.Join(mac.home, ".lunafold", "bin", "lunafold")); err != nil {
		t.Fatal(err)
	}
	return mac
}

// owns is newMac with the first list of machines, whose owner sits there. As people get it Lunafold runs there in the background;
// with all awake the test plays the sync of a computer with the paths of laptopSpace, and signs with this one's keys.
func (w *addWorld) owns(t *testing.T, url string) computer {
	t.Helper()
	mac := w.newMac(t, url)
	w.firstList(t, mac)
	if !allAwake {
		w.startDaemon(t, mac)
		return mac
	}
	w.laptopHello(t)
	w.usesList(t, mac)
	return mac
}

// usesList lets the test's hub save files and start commands in the name of this computer, with its keys, where no Lunafold runs in
// the background there.
func (w *addWorld) usesList(t *testing.T, mac computer) {
	t.Helper()
	if err := w.r.Call("usesList", map[string]any{"state": filepath.Join(mac.home, ".lunafold", "state")}, nil); err != nil {
		t.Fatal(err)
	}
}

// startAdd starts `npx lunafold add <argv>` on a computer, at a terminal.
func (w *addWorld) startAdd(t *testing.T, mac computer, argv ...string) *terminal {
	t.Helper()
	cmd := exec.Command("/bin/sh", append([]string{"-c", `stty cols 120 rows 40 && exec "$@"`, "sh", w.node, "--experimental-transform-types", "--disable-warning=ExperimentalWarning",
		filepath.Join(w.repo, "machine", "test", "serverbox", "add.ts"), w.rel.pkg, "add"}, argv...)...)
	cmd.Dir = mac.home
	cmd.Env = append(sessionsEnv(), "PATH="+w.binDir+":/usr/bin:/bin:/usr/sbin:/sbin", "HOME="+mac.home, "TMPDIR="+os.TempDir(), "TERM=xterm", "LANG=en_US.UTF-8", "HTTPS_PROXY="+w.proxy,
		"LUNAFOLD_TEST_HOOKS=1", "LUNAFOLD_TEST_SECRETS_DIR="+filepath.Join(mac.home, "secrets"), "LUNAFOLD_TEST_CA_FILE="+w.r.CAFile)
	return startAtTerminal(t, "lunafold add "+strings.Join(argv, " "), cmd)
}

// answers are what the owner types when something asks.
func (w *addWorld) answers() []typed {
	return []typed{{msgAgree, "\n"}, {msgPasteCode, fakeCode + "\n"}, {askLogin, boxPassword + "\n"}, {askSudo, boxPassword + "\n"}, {askPassphrase, passphrase + "\n"},
		{askYes, "1\n"}, {askYesPassword, yesPassword + "\n"}}
}

// withYes adds the owner's yes to what an add asks, which every new server needs once.
func withYes(asked map[string]int) map[string]int {
	asked[askYes], asked[askYesPassword] = 1, 1
	return asked
}

// withSignIn adds Claude's own sign-in to what an add asks: sessions of our own need it, once.
func withSignIn(asked map[string]int) map[string]int {
	if sessionsOn {
		asked[msgPasteCode] = 1
	}
	return asked
}

// ended waits for the end of an add, checks its status and says how long it took.
func (w *addWorld) ended(t *testing.T, x *terminal, status int) string {
	t.Helper()
	out, code := x.wait(5 * time.Minute)
	t.Logf("time: %s took %s and showed:\n%s", x.what, time.Since(x.began).Round(100*time.Millisecond), plain(out))
	if code != status {
		t.Fatalf("%s ended with %d, want %d", x.what, code, status)
	}
	return plain(out)
}

// add runs an add to its end with a person at the terminal, and returns what it showed and how often each thing asked.
func (w *addWorld) add(t *testing.T, mac computer, status int, argv ...string) (string, map[string]int) {
	t.Helper()
	x := w.startAdd(t, mac, argv...)
	asked := x.person(t, w.answers())
	return w.ended(t, x, status), asked
}

// wantSaid looks for whole sentences, wherever the screen broke them.
func (w *addWorld) wantSaid(t *testing.T, out string, sentences ...string) {
	t.Helper()
	said := strings.Join(strings.Fields(out), " ")
	for _, s := range sentences {
		if !strings.Contains(said, s) {
			t.Errorf("it did not say %q", s)
		}
	}
}

// ---- what the server and the hub have --------------------------------------------------------------------------------

// running is the server's container and when it started: the same after a run that changed nothing.
func (w *addWorld) running(t *testing.T) string {
	t.Helper()
	return w.mustConsole(t, w.server, "root", "docker inspect -f '{{.Id}} {{.State.StartedAt}} {{.RestartCount}}' lunafold-machine")
}

type namedDevice struct {
	deviceView
	Name string `json:"name"`
}

func (w *serverWorld) servers(t *testing.T) []namedDevice {
	t.Helper()
	var all []namedDevice
	if err := w.r.Call("devices", nil, &all); err != nil {
		t.Fatal(err)
	}
	// One that was removed stays in the list for a while.
	return slices.DeleteFunc(all, func(d namedDevice) bool { return d.Kind != "machine" || d.RevokedAt != nil })
}

// wantOneServer checks what every add has to end with: one container on the server, which the hub let in, and one server
// in the hub, the same one, ready, and no add in its list.
func (w *addWorld) wantOneServer(t *testing.T) namedDevice {
	t.Helper()
	w.waitMachine(t, "ready")
	servers := w.servers(t)
	if len(servers) != 1 {
		t.Fatalf("the hub has %d servers, want one: %+v", len(servers), servers)
	}
	if got := w.mustConsole(t, w.server, "root", "docker ps -a --format '{{.Names}} {{.State}}'"); got != "lunafold-machine running" {
		t.Errorf("the server's containers: %q, want lunafold-machine alone", got)
	}
	want := "state=connected\nword=\ndevice=" + servers[0].DeviceID + "\nonline=yes"
	if got := w.mustConsole(t, w.server, "root", "docker exec lunafold-machine lunafold runner who"); got != want {
		t.Errorf("the server says %q, want %q", got, want)
	}
	if adds := w.status(t).Adds; len(adds) != 0 {
		t.Errorf("the hub still lists %+v", adds)
	}
	return servers[0]
}

// wantNoServer checks that the hub has none and takes one.
func (w *addWorld) wantNoServer(t *testing.T) {
	t.Helper()
	if s := w.servers(t); len(s) != 0 {
		t.Errorf("the hub has %+v, want no server", s)
	}
	want := []string{"computer", "server"}
	if w.owner != nil {
		want = want[1:] // with a list of machines a computer comes in by that, and no line lets a server in
	} else if w.rel.version == nextVersion {
		want = append(want, "line") // the first release is no published one, and has no line (router/src/env.ts)
	}
	if c := w.status(t).Connects; !slices.Equal(c, want) {
		t.Errorf("the hub connects %q, want %q", c, want)
	}
}

// removeServer is `lunafold remove` with the owner's yes, or Remove on the phone where nobody began a list.
func (w *addWorld) removeServer(t *testing.T) namedDevice {
	t.Helper()
	servers := w.servers(t)
	if len(servers) != 1 {
		t.Fatalf("the hub has %d servers, want one to remove: %+v", len(servers), servers)
	}
	if w.owner != nil {
		w.takeFromList(t, servers[0].Name)
	} else if err := w.r.Call("removeDevice", map[string]any{"deviceId": servers[0].DeviceID}, nil); err != nil {
		t.Fatal(err)
	}
	w.wantNoServer(t)
	return servers[0]
}

// serverSpace is the linked folder on a server when the computer's own home is in no place that a server can mirror.
const serverSpace = "/work/Demo"

// wantSynced saves a file on the owner's computer and waits until the server has it.
func (w *addWorld) wantSynced(t *testing.T, box, path, text string) {
	t.Helper()
	start, folder := time.Now(), serverSpace
	if allAwake {
		folder = laptopSpace
		if err := w.r.Call("putFile", map[string]any{"path": path, "text": text}, nil); err != nil {
			t.Fatal(err)
		}
	} else {
		w.save(t, path, text)
	}
	poll(t, path+" on the server", 2*time.Minute, func() (bool, error) {
		got, err := w.console(box, "root", "docker exec lunafold-machine cat "+folder+"/"+path)
		return err == nil && got == text, nil
	})
	t.Logf("time: a file of the computer was on the server after %s", time.Since(start).Round(100*time.Millisecond))
}

// save writes a file in the linked folder of the owner's computer.
func (w *addWorld) save(t *testing.T, path, text string) {
	t.Helper()
	path = filepath.Join(w.owner.home, "Demo", path)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// works is what a person does with a server that is connected, as people get it: a command there finds what he saved a moment ago, and
// its result comes home. What he saves goes there without a command too, within a minute: wantSynced.
func (w *addWorld) works(t *testing.T, box, name string) {
	t.Helper()
	if allAwake {
		return
	}
	w.worked++
	folder := fmt.Sprintf("work-%d", w.worked)
	w.save(t, folder+"/saved.txt", folder+" on the computer")
	start := time.Now()
	out, err := w.owned(t, *w.owner, `exec "$@"`, "run", name, "--", "tr a-z A-Z < "+folder+"/saved.txt > "+folder+"/result.txt").CombinedOutput()
	if err != nil {
		t.Fatalf("lunafold run %s: %v\n%s", name, err, out)
	}
	result := filepath.Join(w.owner.home, "Demo", folder, "result.txt")
	want := strings.ToUpper(folder + " on the computer")
	poll(t, "the command's result on the computer", 2*time.Minute, func() (bool, error) {
		got, err := os.ReadFile(result)
		return err == nil && string(got) == want, nil
	})
	t.Logf("time: a command ran on %s and its result was on the computer after %s", name, time.Since(start).Round(100*time.Millisecond))
	w.sameFolder(t, box)
	w.noCommand(t, box)
}

// sameFolder waits until a server has every file of the owner's computer with the same text, and no other.
func (w *addWorld) sameFolder(t *testing.T, box string) {
	t.Helper()
	start, root := time.Now(), filepath.Join(w.owner.home, "Demo")
	var here, there string
	defer func() {
		if here != there {
			t.Logf("the computer's folder:\n%s\nthe server's:\n%s", here, there)
		}
	}()
	poll(t, "the server to have the computer's folder", 2*time.Minute, func() (bool, error) {
		var files []string
		err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			text, err := os.ReadFile(path)
			files = append(files, fmt.Sprintf("%x  .%s", sha256.Sum256(text), strings.TrimPrefix(path, root)))
			return err
		})
		if err != nil { // a file that goes or comes while it looks
			here = err.Error()
			return false, nil
		}
		slices.Sort(files)
		out, err := w.console(box, "root", "docker exec lunafold-machine sh -c 'cd "+serverSpace+" && find . ! -type d -exec sha256sum {} + | LC_ALL=C sort'")
		here, there = strings.Join(files, "\n"), strings.TrimSpace(out)
		return err == nil && len(files) > 0 && here == there, nil
	})
	t.Logf("time: the server had all %d files of the computer after %s more", strings.Count(here, "\n")+1, time.Since(start).Round(100*time.Millisecond))
}

// name is what the hub calls its one server.
func (w *addWorld) name(t *testing.T) string {
	t.Helper()
	return w.wantOneServer(t).Name
}

type runnerKeys struct{ Day, Seal string }

// keys are the server's own, as it says them to an add.
func (w *addWorld) keys(t *testing.T) (k runnerKeys) {
	t.Helper()
	if err := json.Unmarshal([]byte(w.mustConsole(t, w.server, "root", "docker exec lunafold-machine lunafold runner keys")), &k); err != nil || k.Day == "" || k.Seal == "" {
		t.Fatalf("the server's keys: %+v %v", k, err)
	}
	return k
}

// waitsForYes waits until the server has all but the owner's yes.
func (w *addWorld) waitsForYes(t *testing.T) {
	t.Helper()
	poll(t, "the server to wait for the yes", 5*time.Minute, func() (bool, error) {
		who, _ := w.console(w.server, "root", "docker exec lunafold-machine lunafold runner who")
		return strings.HasPrefix(who, "state=waits\n"), nil
	})
	if got := w.mustConsole(t, w.server, "root", "docker exec lunafold-machine ls -A /data/state | grep -x device-token || echo none"); got != "none" {
		t.Errorf("a server that waits for the yes has a token: %q", got)
	}
}

// everyFile is every file of a server with its size, its mode and the time it changed, but what a login itself writes
// and what systemd notes of its timers.
func (w *addWorld) everyFile(t *testing.T, box string) map[string]string {
	t.Helper()
	files := map[string]string{}
	for _, l := range strings.Split(w.mustConsole(t, box, "root", `find / -xdev \( -path /proc -o -path /sys -o -path /run -o -path /var/log -o -path /var/lib/systemd -o -path /root/.cache \) -prune -o `+
		`! -type d -printf '%p\t%s %m %T@\n' -o -type d -printf '%p\t%m\n'`), "\n") {
		path, facts, _ := strings.Cut(l, "\t")
		files[path] = facts
	}
	if len(files) < 1000 {
		t.Fatalf("only %d files on %s", len(files), box)
	}
	return files
}

// wantUntouched wants every file of the server without Docker as it was before refused.
func (w *addWorld) wantUntouched(t *testing.T, refused func()) {
	t.Helper()
	before := w.everyFile(t, w.bare)
	refused()
	for path, now := range w.everyFile(t, w.bare) {
		if before[path] != now {
			t.Errorf("the refused server's %s is %q, was %q", path, now, before[path])
		}
		delete(before, path)
	}
	for path := range before {
		t.Errorf("the refused server lost %s", path)
	}
	if out, err := w.console(w.bare, "root", "command -v docker"); err == nil {
		t.Errorf("the refused server has Docker: %s", out)
	}
}

// waitStep waits until the install on the server is at a step or behind it.
func (w *addWorld) waitStep(t *testing.T, step string) {
	t.Helper()
	poll(t, "the install to come to "+step, 5*time.Minute, func() (bool, error) {
		_, err := w.console(w.server, "root", "grep -qx step="+step+" /root/.lunafold/install.log")
		return err == nil, nil
	})
}

// openDoor lets ssh in to the servers, or cuts every connection and lets nobody in.
func (w *addWorld) openDoor(t *testing.T, open bool) {
	t.Helper()
	if open {
		mustDocker(t, "exec", w.door, "sh", "-c", "echo open > /door")
		poll(t, "the way in to the server", 30*time.Second, func() (bool, error) {
			_, err := w.sshRun("root@build-box", "true")
			return err == nil, nil
		})
		return
	}
	_, _ = docker("exec", w.door, "sh", "-c", "echo shut > /door; kill -9 -1") // which ends this call too
}

// ---- the phone and the line --------------------------------------------------------------------------------------------

type serverAdd struct {
	AddID string  `json:"addId"`
	Via   string  `json:"via"`
	State string  `json:"state"`
	Name  *string `json:"name"`
	Word  string  `json:"word"`
}

type addStatus struct {
	Connects []string    `json:"connects"`
	Adds     []serverAdd `json:"adds"`
}

func (w *addWorld) status(t *testing.T) addStatus {
	t.Helper()
	var s addStatus
	if err := w.r.Call("status", nil, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

type lineView struct {
	Code    string `json:"code"`
	Command string `json:"command"`
}

// serverLine is the line that the phone shows after Face ID.
func (w *addWorld) serverLine(t *testing.T) lineView {
	t.Helper()
	var l lineView
	if err := w.r.Call("serverLine", nil, &l); err != nil {
		t.Fatal(err)
	}
	if l.Command == "" || strings.Contains(l.Command, "\n") {
		t.Fatalf("the hub gave no line to paste: %q", strings.ReplaceAll(l.Command, l.Code, "<code>"))
	}
	return l
}

// asks waits until the phone asks the owner about a word.
func (w *addWorld) asks(t *testing.T) serverAdd {
	t.Helper()
	var a serverAdd
	poll(t, "the phone to ask about a word", 30*time.Second, func() (bool, error) {
		adds := w.status(t).Adds
		if len(adds) != 1 || adds[0].State != "asks" {
			return false, nil
		}
		a = adds[0]
		return true, nil
	})
	return a
}

func (w *addWorld) answer(t *testing.T, a serverAdd, yes bool) {
	t.Helper()
	if err := w.r.Call("answerAdd", map[string]any{"addId": a.AddID, "yes": yes}, nil); err != nil {
		t.Fatal(err)
	}
}

type enrollAnswer struct {
	Status int `json:"status"`
	Body   struct {
		Word string `json:"word"`
	} `json:"body"`
}

// enroll is somebody else, who saw the line and uses its code with a claim of his own.
func (w *addWorld) enroll(t *testing.T, code string) enrollAnswer {
	t.Helper()
	var a enrollAnswer
	if err := w.r.Call("enroll", map[string]any{"code": code, "claim": strings.Repeat("A", 43), "hostname": "build-box"}, &a); err != nil {
		t.Fatal(err)
	}
	return a
}

// pasteLine pastes a line on the server's own console. The switch for sessions of our own opens the sign-ins at the end.
func (w *addWorld) pasteLine(t *testing.T, box, line string) *terminal {
	t.Helper()
	args := []string{"exec", "-it", "-u", "root", "-w", "/root", "-e", "HOME=/root", "-e", "HISTFILE="}
	for _, kv := range sessionsEnv() {
		args = append(args, "-e", kv)
	}
	cmd := exec.Command("docker", append(args, box, "bash", "-l")...)
	cmd.Env = append(os.Environ(), "DOCKER_CLI_HINTS=false")
	x := startAtTerminal(t, "the server's console", cmd)
	x.expect("# ", 30*time.Second)
	x.typeText(line + "\n")
	return x
}

var lastWord = regexp.MustCompile(`\n([A-Z2-9]{4})\n+$`)

// word is the word that the server's console ends with.
func (x *terminal) word(t *testing.T) string {
	t.Helper()
	word := ""
	poll(t, "the word on the server's console", 5*time.Minute, func() (bool, error) {
		out := plain(x.printed())
		if m := lastWord.FindStringSubmatch(out); m != nil {
			word = m[1]
			return true, nil
		}
		select {
		case <-x.done:
			return false, fmt.Errorf("the console ended:\n%s", out)
		default:
			return false, nil
		}
	})
	return word
}

// leave waits for the shell's prompt behind the line, logs out and returns what the console showed.
func (x *terminal) leave(t *testing.T) string {
	t.Helper()
	poll(t, "the server's prompt", time.Minute, func() (bool, error) { return strings.HasSuffix(plain(x.printed()), "# "), nil })
	x.typeText("exit\n")
	out, _ := x.wait(time.Minute)
	t.Logf("%s showed:\n%s", x.what, plain(out))
	return plain(out)
}

// ---- a real terminal ---------------------------------------------------------------------------------------------------

// person answers each question as it comes, until the program ends. It returns how often each one asked.
func (x *terminal) person(t *testing.T, answers []typed) map[string]int {
	t.Helper()
	asked := map[string]int{}
	for deadline := time.Now().Add(10 * time.Minute); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		ended := false
		select {
		case <-x.done:
			ended = true
		default:
		}
		for {
			open, at, next := x.printed()[x.heard:], -1, typed{}
			for _, a := range answers {
				if i := strings.Index(open, a.question); i >= 0 && (at < 0 || i < at) {
					at, next = i, a
				}
			}
			if at < 0 {
				break
			}
			x.heard += at + len(next.question)
			asked[next.question]++
			if asked[next.question] > 5 {
				t.Fatalf("%s asks %q again and again:\n%s", x.what, next.question, plain(x.printed()))
			}
			if !ended {
				x.typeText(next.answer)
			}
		}
		if ended {
			return asked
		}
	}
	t.Fatalf("%s did not end:\n%s", x.what, plain(x.printed()))
	return nil
}

var escapes = regexp.MustCompile("\x1b(\\[[0-9;?]*[ -/]*[@-~]|\\][^\x07\x1b]*(\x07|\x1b\\\\)|[@-Z\\\\-_=>])")

// plain is what a terminal shows in the end: without what steers it, and of a line that was written over its last state.
func plain(s string) string {
	lines := strings.Split(escapes.ReplaceAllString(s, ""), "\n")
	for i, l := range lines {
		l = strings.TrimRight(l, "\r")
		lines[i] = l[strings.LastIndex(l, "\r")+1:]
	}
	return strings.Join(lines, "\n")
}

// startAtTerminal starts a program at a terminal of its own, as in a window: ssh and sudo ask there and nowhere else.
func startAtTerminal(t *testing.T, what string, cmd *exec.Cmd) *terminal {
	t.Helper()
	end, name, err := openTerminal()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = end.Close() })
	tty, err := os.OpenFile(name, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer tty.Close()
	x := &terminal{t: t, what: what, cmd: cmd, in: end, done: make(chan struct{}), began: time.Now()}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = tty, tty, tty
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	read := make(chan struct{})
	go func() {
		_, _ = io.Copy(x, end)
		close(read)
	}()
	go func() {
		_ = cmd.Wait()
		// What it wrote last. A program that it left behind can hold the terminal open.
		select {
		case <-read:
		case <-time.After(time.Second):
		}
		close(x.done)
	}()
	t.Cleanup(func() {
		select {
		case <-x.done:
		default:
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-x.done
		}
	})
	return x
}

// openTerminal makes a pseudo terminal: the test's end of it, and the name of the end a program gets.
func openTerminal() (*os.File, string, error) {
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, "", err
	}
	ask := func(request uintptr, arg unsafe.Pointer) error {
		if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, m.Fd(), request, uintptr(arg)); errno != 0 {
			return errno
		}
		return nil
	}
	// The numbers, since each system's syscall package has only its own names.
	switch runtime.GOOS {
	case "darwin":
		var name [128]byte
		err = errors.Join(ask(0x20007454, nil), ask(0x20007452, nil), ask(0x40807453, unsafe.Pointer(&name))) // TIOCPTYGRANT, TIOCPTYUNLK, TIOCPTYGNAME
		if err == nil {
			text, _, _ := strings.Cut(string(name[:]), "\x00")
			return m, text, nil
		}
	case "linux":
		var unlock, number int32
		err = errors.Join(ask(0x40045431, unsafe.Pointer(&unlock)), ask(0x80045430, unsafe.Pointer(&number))) // TIOCSPTLCK, TIOCGPTN
		if err == nil {
			return m, "/dev/pts/" + strconv.Itoa(int(number)), nil
		}
	default:
		err = errors.New("no pseudo terminal on " + runtime.GOOS)
	}
	_ = m.Close()
	return nil, "", err
}
