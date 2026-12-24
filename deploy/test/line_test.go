package deploytest

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The pasted line on the server's own console (contracts/machine.md §6.5 and §6.6): the word that the owner compares, his
// yes, his no and the end of the hour, and the sign-in after that.

const (
	signInPrompt = "(it stays hidden): "
	goesOn       = "    The setup goes on here. Paste the same line again to see how it ended.\n"
)

// pasted is the line of the contract, for this hub, this code and this install.sh.
func pasted(t *testing.T, script string) string {
	t.Helper()
	form := regexp.MustCompile("(?m)^`(LUNAFOLD_ENROLL_CODE=lfe_… sh -c .*)`$").FindStringSubmatch(readFile(t, filepath.Join(deployDir, "../contracts/machine.md")))
	if form == nil {
		t.Fatal("contracts/machine.md §6.6 has no line")
	}
	return strings.NewReplacer("<version>", "0.1.0", "<sha256>", fmt.Sprintf("%x", sha256.Sum256([]byte(script))), "lfe_…", enrollCode,
		"https://<host>", router, "<reference>", image).Replace(form[1])
}

// paste pastes the line on the server's console and types the answers when prompt shows.
func (s *server) paste(t *testing.T, prompt string, answers ...string) (string, int) {
	t.Helper()
	script := readFile(t, installScript)
	s.write("download", script)
	screen, code := onTerminal(t, s.command("-c", pasted(t, script)), prompt, answers...)
	for _, secret := range secrets {
		if strings.Contains(screen, secret) {
			t.Error("the console shows a secret")
		}
	}
	return strings.ReplaceAll(screen, "\r\n", "\n"), code
}

// add runs install.sh on the console as the line does. The status of the line itself is that of its last command.
func (s *server) add(t *testing.T, prompt string, answers ...string) (string, int) {
	t.Helper()
	s.env = append(s.env, "LUNAFOLD_ENROLL_CODE="+enrollCode)
	screen, code := onTerminal(t, s.command(s.script, "--router-url", router, "--image", image, "--install-docker"), prompt, answers...)
	return strings.ReplaceAll(screen, "\r\n", "\n"), code
}

// The whole way on a new server: what the owner sees is this and nothing else, with the word alone on the last line
// until he has answered.
func TestAddLine(t *testing.T) {
	eachShell(t, func(t *testing.T, sh addShell) {
		for _, program := range []string{"curl", "wget"} {
			s := newServer(t, sh)
			s.noDocker()
			if program == "wget" {
				s.without("bin/curl")
			}
			s.write("who", "nothing\nconnecting - -\nasks K7QM -\nasks K7QM -\nasks K7QM -\nasks K7QM -\nconnected - dev_0a1b2c3d4e5f6071\n")
			screen, _ := s.paste(t, signInPrompt, "\n")
			want := `    Looking at this server.
ok  build-box: Ubuntu 24.04, 2 CPUs, 4 GB memory. Docker is missing.
Sign in to Claude on this server.
Press Enter to use your Claude plan: Claude's own sign-in opens at the end.
Or paste an Anthropic API key (it stays hidden): 
    Setting up Docker. This takes about a minute.
    Downloading Lunafold. This can take a few minutes.
    Starting Lunafold.
ok  Lunafold runs on this server.
    Now answer on your phone. It asks about this word:

K7QM
ok  Lunafold runs here and is connected to your hub.
SIGN-IN SCREEN
`
			if screen != want {
				t.Errorf("%s: the console shows\n%s\ninstead of\n%s", program, screen, want)
			}
			plain(t, screen)
			s.installed(t, machineEnv())
			if has(s.dir(), "install.lock/made") {
				t.Errorf("%s: the hub let the server in, and a later no would still take it away", program)
			}
			if !strings.HasSuffix(s.calls(), "\ndocker exec -it lunafold-machine lunafold agent login claude\nrm -f "+s.temporary(t)+"\n") {
				t.Errorf("%s: the last calls are not the sign-in:\n%s", program, s.calls())
			}
		}

		// An install.sh that is not the hub's never runs, and none does where nothing can tell.
		for name, prepare := range map[string]func(s *server){
			"another install.sh": func(s *server) { s.write("download", readFile(t, installScript)+"\n") },
			"no sha256sum":       func(s *server) { s.without("bin/sha256sum") },
		} {
			s := newServer(t, sh)
			s.write("download", readFile(t, installScript))
			prepare(s)
			before := s.snapshot()
			screen, _ := onTerminal(t, s.command("-c", pasted(t, readFile(t, installScript))), "")
			if !strings.HasSuffix(screen, "x   install.sh did not arrive whole. This server needs curl and the internet.\r\n") {
				t.Errorf("%s: %s", name, screen)
			}
			sameServer(t, before, s.snapshot())
		}
	})
}

// temporary is the file that the line downloaded to, from the call that deletes it.
func (s *server) temporary(t *testing.T) string {
	t.Helper()
	calls := strings.Split(strings.TrimSpace(s.calls()), "\n")
	return strings.TrimPrefix(calls[len(calls)-1], "rm -f ")
}

// After a no, or when the hour is over, one line says so, and what this add made goes again: the container, its files,
// its volumes and the folder. What was there before stays, and Docker stays.
func TestAddLineAfterANo(t *testing.T) {
	lines := map[string]string{}
	for _, row := range contractTable(t, "6.3", "Outcome", "When", "Line", "Command") {
		lines[inBackticks(row[0])[0]] = row[2]
	}
	eachShell(t, func(t *testing.T, sh addShell) {
		for _, outcome := range []string{"refused", "expired"} {
			s := newServer(t, sh)
			s.noDocker()
			s.write("who", "asks K7QM -\n"+outcome+" - -\n")
			screen, code := s.add(t, signInPrompt, "\n")
			if want := "\n\nK7QM\n" + folded("x", lines[outcome]); code != 1 || !strings.HasSuffix(screen, want) {
				t.Errorf("%s: status %d\n%s", outcome, code, screen)
			}
			if has(s.home, ".lunafold") || has(s.root, "server/docker/containers/lunafold-machine") || has(s.root, "server/docker/volumes/lunafold-data") ||
				has(s.root, "server/docker/volumes/lunafold-home") || has(s.root, "server/docker/volumes/lunafold-users") {
				t.Errorf("%s: something of this add is still there", outcome)
			}
			if s.read("server/docker/daemon") != "running\n" || !has(s.root, "bin/docker") {
				t.Errorf("%s: Docker is gone", outcome)
			}
			s.keepsSecrets(t)

			// An earlier Lunafold of this hub, without its container.
			s = newServer(t, sh)
			s.lunafold("exited", image, hub, true)
			s.without("server/docker/containers/lunafold-machine")
			s.write("who", outcome+" - -\n")
			if _, code := s.add(t, signInPrompt, "\n"); code != 1 || has(s.root, "server/docker/containers/lunafold-machine") ||
				!has(s.dir(), "machine.env") || !has(s.dir(), "compose.yaml") || !has(s.root, "server/docker/volumes/lunafold-data") {
				t.Errorf("%s: what was there before did not stay, or the new container did", outcome)
			}
			// And with it.
			s = newServer(t, sh)
			s.lunafold("exited", image, hub, true)
			s.write("who", outcome+" - -\n")
			if _, code := s.add(t, ""); code != 1 || s.read("server/docker/containers/lunafold-machine/status") != "running\n" {
				t.Errorf("%s: the container that was there before is gone", outcome)
			}
		}

		// A server that was in the hub once has an id, and with it everything that the owner had there.
		s := newServer(t, sh)
		s.write("who", "asks K7QM dev_0a1b2c3d4e5f6071\nrefused - dev_0a1b2c3d4e5f6071\n")
		if _, code := s.add(t, signInPrompt, "\n"); code != 1 || has(s.dir(), "install.lock/made") || !has(s.dir(), "machine.env") ||
			!has(s.dir(), "compose.yaml") || !has(s.root, "server/docker/containers/lunafold-machine") || !has(s.root, "server/docker/volumes/lunafold-home") {
			t.Errorf("a server that was in the hub once, status %d: a no took away what it had, or a later one would", code)
		}

		// Nobody answered in the hour: this copy's hour has three questions.
		s = newServer(t, sh)
		s.number("enrollmentCodeTtlMs", "9000")
		s.write("who", "asks K7QM -\n")
		screen, code := s.add(t, signInPrompt, "\n")
		if code != 1 || !strings.HasSuffix(screen, "\n\nK7QM\n"+folded("x", lines["expired"])) || strings.Count(s.calls(), "\nsleep 3\n") != 3 || has(s.home, ".lunafold") {
			t.Errorf("no answer in the hour: status %d\n%s", code, screen)
		}
	})
}

// The console closes, or the power goes, after any change of a pasted line, and the line is pasted again. When the owner
// says no then, all that the two made goes, and nothing says that this server ever had a Lunafold.
func TestAddLineAfterANoInASecondRun(t *testing.T) {
	eachShell(t, func(t *testing.T, sh addShell) {
		first := func(t *testing.T, after int) *server {
			s := newServer(t, sh)
			s.number("enrollmentCodeTtlMs", "6000") // two questions, and then this first run takes back what it made
			s.env = []string{fmt.Sprintf("CUT_AFTER=%d", after)}
			s.write("who", "asks K7QM -\n")
			s.line()
			s.env = nil
			return s
		}
		changes := atoi(t, first(t, 1000).read("server.changes"))
		if changes < 20 {
			t.Fatalf("%d changes without a cut", changes)
		}
		all := map[string]int{}
		for i := range changes {
			all[fmt.Sprint(i+1)] = i + 1
		}
		each(t, all, func(t *testing.T, _ string, after int) {
			s := first(t, after)
			s.script = installScript
			// Where the container runs already, the two looks ask as well.
			s.write("who", "asks K7QM -\nasks K7QM -\nasks K7QM -\nrefused - -\n")
			if r := s.line(); r.code != 1 || !strings.Contains(r.stdout, "\n\nK7QM\nx   This server was not let in.") {
				t.Errorf("%+v", r)
			}
			left, _ := os.ReadDir(filepath.Join(s.root, "server/docker/volumes"))
			if has(s.home, ".lunafold") || has(s.root, "server/docker/containers/lunafold-machine") || len(left) != 0 {
				t.Errorf("something of this add is still there:\n%s", s.calls())
			}
		})
	})
}

// The word on the console is the one that the phone asks about, also when another line's word stood there first.
func TestAddLineWithAnotherWord(t *testing.T) {
	eachShell(t, func(t *testing.T, sh addShell) {
		s := newServer(t, sh)
		s.write("who", "asks W2XY -\nasks W2XY -\nasks K7QM -\nconnected - dev_0a1b2c3d4e5f6071\n")
		screen, code := s.add(t, signInPrompt, "\n")
		const asks = "    Now answer on your phone. It asks about this word:\n\n"
		if want := asks + "W2XY\n" + asks + "K7QM\nok  Lunafold runs here and is connected to your hub.\n"; code != 0 || !strings.Contains(screen, want) {
			t.Errorf("status %d\n%s", code, screen)
		}
	})
}

// A container that does not reach the hub is no silent hour: one note says so, with the command that shows why, and the
// wait goes on.
func TestAddLineWhileTheHubDoesNotAnswer(t *testing.T) {
	eachShell(t, func(t *testing.T, sh addShell) {
		s := newServer(t, sh)
		s.number("setupOwnMachineOnlineMs", "6000")
		s.write("who", "nothing\nconnecting - -\nconnecting - -\nconnecting - -\nasks K7QM -\nconnected - dev_0a1b2c3d4e5f6071\n")
		screen, code := s.add(t, signInPrompt, "\n")
		if want := `
ok  Lunafold runs on this server.
!   Lunafold runs here but does not reach your hub yet. This shows why:
sudo docker logs --tail 20 lunafold-machine
    Now answer on your phone. It asks about this word:

K7QM
ok  Lunafold runs here and is connected to your hub.
SIGN-IN SCREEN
`; code != 0 || !strings.HasSuffix(screen, want) {
			t.Errorf("status %d\n%s", code, screen)
		}
	})
}

// An image from before does not know the question about the word: the sign-in opens at once, as it always did.
func TestAddLineWithAnImageFromBefore(t *testing.T) {
	eachShell(t, func(t *testing.T, sh addShell) {
		s := newServer(t, sh)
		s.write("who", "old\n")
		screen, code := s.add(t, signInPrompt, "\n")
		if code != 0 || !strings.HasSuffix(screen, "\nok  Lunafold runs on this server.\nSIGN-IN SCREEN\n") || has(s.dir(), "install.lock/made") {
			t.Errorf("status %d\n%s", code, screen)
		}
		s.installed(t, machineEnv())
	})
}

// The line pasted again: the word stands there again while the hub asks, and a server that is connected only opens the
// sign-in where one is missing. A server with an API key needs none.
func TestAddLineAgain(t *testing.T) {
	eachShell(t, func(t *testing.T, sh addShell) {
		// The console was closed before the hub asked.
		s := newServer(t, sh)
		s.write("who", "old\n")
		if r := s.line(); r.code != 0 {
			t.Fatalf("%+v", r)
		}
		// Ctrl-C at the word leaves the container waiting: the owner's yes counts all the same. The line's own file goes.
		s.write("who", "asks K7QM -\n")
		screen, _ := s.paste(t, "K7QM", "\x03")
		if !strings.HasSuffix(screen, "\n\nK7QM\n^C\n"+goesOn) || !strings.HasPrefix(s.temporary(t), "/") || has("", s.temporary(t)) {
			t.Errorf("Ctrl-C at the word:\n%s\n%s", screen, s.temporary(t))
		}
		s.installed(t, machineEnv())
		code := 0
		s.write("who", "asks K7QM -\nasks K7QM -\nasks K7QM -\nconnected - dev_0a1b2c3d4e5f6071\n")
		screen, code = s.add(t, "")
		if want := `
ok  build-box: Ubuntu 24.04, 2 CPUs, 4 GB memory. Lunafold is here. This
    connects it to your hub.
ok  Lunafold runs on this server.
    Now answer on your phone. It asks about this word:

K7QM
ok  Lunafold runs here and is connected to your hub.
SIGN-IN SCREEN
`; code != 0 || !strings.HasSuffix(screen, want) || s.count("server.starts") != 1 {
			t.Errorf("again: status %d, %d starts\n%s", code, s.count("server.starts"), screen)
		}

		for login, want := range map[string]string{
			"0": "SIGN-IN SCREEN\n",
			"3": "SIGN-IN SCREEN\n", // it uses an API key
			"1": "SIGN-IN SCREEN\n!   That sign-in did not finish. This opens it again:\nsudo docker exec -it lunafold-machine lunafold agent login claude\n",
		} {
			s.write("login", login+"\n")
			before := s.snapshot()
			screen, code = s.add(t, "")
			if code != 0 || !strings.HasSuffix(screen, " Lunafold runs here and is\n    connected to your hub.\n"+want) ||
				!strings.HasSuffix(s.calls(), "\ndocker exec -it lunafold-machine lunafold agent login claude --if-needed\n") {
				t.Errorf("a connected server, sign-in %s: status %d\n%s", login, code, screen)
			}
			sameServer(t, before, s.snapshot())
		}

		s.file("home/.lunafold/machine.env", machineEnv("ANTHROPIC_API_KEY="+apiKey, "LUNAFOLD_AGENT_CREDENTIAL_SET_AT=1797431405000"))
		if screen, code = s.add(t, ""); code != 0 || strings.Contains(screen, "SIGN-IN SCREEN") {
			t.Errorf("a server with an API key: status %d\n%s", code, screen)
		}
	})
}

// The question about the sign-in comes before the first change: Ctrl-C there leaves the server as it was, and an API key
// goes into machine.env alone.
func TestAddLineAsksBeforeItChangesAnything(t *testing.T) {
	eachShell(t, func(t *testing.T, sh addShell) {
		s := newServer(t, sh)
		s.noDocker()
		before := s.snapshot()
		// The line's end after it, since bash 3.2 misses a Ctrl-C that comes in the instant before it reads.
		if screen, code := s.add(t, signInPrompt, "\x03\n"); code != 130 {
			t.Errorf("Ctrl-C: status %d\n%s", code, screen)
		}
		sameServer(t, before, s.snapshot())

		s.write("who", "connected - dev_0a1b2c3d4e5f6071\n")
		screen, code := s.add(t, signInPrompt, apiKey+"\n")
		if code != 0 || strings.Contains(screen, apiKey) || strings.Contains(screen, "SIGN-IN SCREEN") {
			t.Errorf("an API key: status %d\n%s", code, screen)
		}
		if env := readEnv(t, filepath.Join(s.dir(), "machine.env")); env["ANTHROPIC_API_KEY"] != apiKey || env["LUNAFOLD_AGENT_CREDENTIAL_SET_AT"] == "" {
			t.Errorf("machine.env has %v", env)
		}
		s.keepsSecrets(t)
	})
}

// Ctrl-C while the server works gives the console back, and the work goes on.
func TestAddLineCtrlC(t *testing.T) {
	eachShell(t, func(t *testing.T, sh addShell) {
		s := newServer(t, sh)
		s.lunafold("running", strings.Replace(image, ":0.1.0@", ":0.0.9@", 1), hub, true)
		s.write("docker/pull_waits", "")
		screen, code := s.add(t, "Downloading Lunafold", "\x03")
		if code != 130 || !strings.HasSuffix(screen, "\n^C\n"+goesOn) {
			t.Errorf("status %d\n%s", code, screen)
		}
		s.without("server/docker/pull_waits")
		s.finished(t)
		s.installed(t, machineEnv())
	})
}

// Notes come once, before the work, and stop nothing.
func TestAddLineNotes(t *testing.T) {
	rows := contractTable(t, "6.3", "Note", "When", "Line")
	eachShell(t, func(t *testing.T, sh addShell) {
		s := newServer(t, sh)
		s.write("who", "old\n")
		s.write("cpus", "1\n")
		want := "ok  build-box: Ubuntu 24.04, 1 CPU, 2 GB memory. Ready for Lunafold.\n"
		for _, row := range rows {
			if name := inBackticks(row[0])[0]; name != "sudo_password" {
				notes[name](s)
				line, _ := s.words(row, "")
				want += folded("!", strings.Replace(line, "7 GB are free", "12 GB are free", 1))
			}
		}
		if r := s.line(); r.code != 0 || !strings.Contains(r.stdout, "\n"+want+"    Downloading Lunafold.") {
			t.Errorf("%+v, instead of\n%s", r, want)
		}
	})
}

// The answer to a password for sudo on the console, and one line before it that says that sudo will ask.
func TestAddLineWithAPasswordForSudo(t *testing.T) {
	var again string
	for _, row := range contractTable(t, "6.3", "Outcome", "When", "Line", "Command") {
		if row[0] == "`sudo_again`" {
			again = row[2]
		}
	}
	eachShell(t, func(t *testing.T, sh addShell) {
		s := newServer(t, sh)
		s.noDocker()
		s.write("sudo", "opensesame\n")
		s.write("who", "asks K7QM -\nconnected - dev_0a1b2c3d4e5f6071\n")
		// An API key was given before, so the only question is sudo's.
		s.file("home/.lunafold/machine.env", envLines("LUNAFOLD_ROUTER_URL="+router, "ANTHROPIC_API_KEY="+apiKey, "LUNAFOLD_AGENT_CREDENTIAL_SET_AT=1797431405000"))
		screen, code := s.add(t, "password for sam: ", "opensesame\n")
		if code != 0 || !strings.Contains(screen, "Docker is missing.\n!   sudo on this server asks for your password.\n[sudo] password for sam: ") ||
			strings.Count(screen, "[sudo]") != 1 || !strings.HasSuffix(screen, "\n\nK7QM\nok  Lunafold runs here and is connected to your hub.\n") {
			t.Errorf("status %d\n%s", code, screen)
		}
		if _, err := os.Stat(filepath.Join(s.dir(), "machine.env")); err != nil {
			t.Error(err)
		}
		s.keepsSecrets(t)

		s = newServer(t, sh)
		s.stoppedDocker()
		s.write("sudo", "opensesame\n")
		s.write("sudo.forgets", "")
		s.file("home/.lunafold/machine.env", envLines("LUNAFOLD_ROUTER_URL="+router, "ANTHROPIC_API_KEY="+apiKey, "LUNAFOLD_AGENT_CREDENTIAL_SET_AT=1797431405000"))
		if screen, code = s.add(t, "password for sam: ", "opensesame\n"); code != 1 || again == "" || !strings.HasSuffix(screen, "\n"+folded("x", again)) {
			t.Errorf("a sudo that asks each time: status %d\n%s", code, screen)
		}
	})
}
