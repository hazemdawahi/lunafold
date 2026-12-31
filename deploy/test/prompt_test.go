package deploytest

import (
	"bytes"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// What install.sh asks on the terminal, and what the stand-in for docker shows in place of Claude's own sign-in.
const (
	signInQuestion = "Sign in to Claude on this server.\r\n" +
		"Press Enter to use your Claude plan: Claude's own sign-in opens at the end.\r\n" +
		"Or paste an Anthropic API key (it stays hidden): "
	signInScreen = "<the sign-in of Claude>"
	// withSessions is the switch of sessions of our own. install.sh asks about an agent only with it and hooksOn.
	withSessions = "LUNAFOLD_SESSIONS=on"
	// hooksOn and allAwake wake what sleeps in this version, as in every test from before the switch (contracts/launch.md).
	// launch_test.go runs the scripts as people get them.
	hooksOn  = "LUNAFOLD_TEST_HOOKS=1"
	allAwake = "LUNAFOLD_AWAKE=all"
)

// sttyStandIn goes first on PATH. It says on the terminal when install.sh calls stty, then does what was asked with
// the system's own stty, so a test sees both the order of the calls and their effect.
const sttyStandIn = `#!/bin/sh
printf '<stty %s>' "$*" > /dev/tty
for real in /bin/stty /usr/bin/stty; do
  if [ -x "$real" ]; then exec "$real" "$@"; fi
done
exit 127
`

// dockerOnTerminal is docker for a run on a terminal, first on PATH. It logs each call, knows a container of any name
// when CONTAINER_THERE is set, with /work on a volume and without a job, and takes `docker exec -it` for the sign-in: like docker it wants a terminal as its
// stdin, and it ends with SIGN_IN_EXIT.
const dockerOnTerminal = `#!/bin/sh
printf 'docker %s\n' "$*" >> "$DOCKER_LOG"
case "$*" in
  *.Mounts*) [ -n "${CONTAINER_THERE:-}" ] && echo /work ; exit ;;
  *' pgrep '*) exit 1 ;;
esac
case $1 in
  container) [ -n "${CONTAINER_THERE:-}" ] && echo "$CONTAINER_THERE" ;;
  exec) [ -t 0 ] || { echo "the input device is not a TTY" >&2; exit 1; }
    echo "` + signInScreen + `"
    exit "${SIGN_IN_EXIT:-0}" ;;
esac
`

// terminalShells starts install.sh for onTerminal with each shell of shells(t), with bin first on PATH and env in its
// environment.
func terminalShells(t *testing.T) map[string]func(home, bin string, env []string, args ...string) *exec.Cmd {
	t.Helper()
	list := map[string]func(home, bin string, env []string, args ...string) *exec.Cmd{
		"sh": func(home, bin string, env []string, args ...string) *exec.Cmd {
			cmd := exec.Command("sh", append([]string{installScript}, args...)...)
			cmd.Env = append([]string{"PATH=" + bin + ":/usr/bin:/bin", "HOME=" + home, hooksOn}, env...)
			return cmd
		},
	}
	if img := os.Getenv("DEPLOY_TEST_SHELL_IMAGE"); img != "" {
		// As dockerDash, with a terminal in the container (-t): docker hands this test's terminal on to it.
		list["dash"] = func(home, bin string, env []string, args ...string) *exec.Cmd {
			root := filepath.Dir(home)
			name := fmt.Sprintf("%sdash-%d-%d", namePrefix(), os.Getpid(), dashRuns.Add(1))
			argv := []string{"run", "--rm", "-i", "-t", "--name", name, "--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()),
				"-v", deployDir + ":/deploy:ro", "-v", root + ":" + root, "-e", "HOME=" + home,
				"-e", "PATH=" + bin + ":/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "-e", hooksOn}
			for _, e := range env {
				argv = append(argv, "-e", e)
			}
			return exec.Command("docker", append(append(argv, "--entrypoint", "dash", img, "/deploy/install.sh"), args...)...)
		}
	}
	return list
}

// standIns makes a directory for PATH with these commands, and an empty log for their calls beside it.
func standIns(t *testing.T, home string, commands map[string]string) (bin, log string) {
	t.Helper()
	bin, log = filepath.Join(filepath.Dir(home), "bin"), filepath.Join(filepath.Dir(home), "calls.log")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	all := map[string]string{"sudo": "#!/bin/sh\nexit 1\n"} // never this computer's own
	maps.Copy(all, commands)
	for name, text := range all {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(log, nil, 0o666); err != nil {
		t.Fatal(err)
	}
	return bin, log
}

// onTerminal runs cmd with a terminal of its own as its stdin, stdout (unless cmd has one), stderr and /dev/tty, types
// each answer the moment the command has shown prompt once more, and returns what the terminal showed and the command's
// exit status. With no prompt it types nothing.
func onTerminal(t *testing.T, cmd *exec.Cmd, prompt string, answers ...string) (string, int) {
	t.Helper()
	ours, name, err := openTerminal()
	if err != nil {
		t.Fatalf("a terminal for the test: %v", err)
	}
	defer ours.Close()
	theirs, err := os.OpenFile(name, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatalf("a terminal for the test: %v", err)
	}
	cmd.Stdin, cmd.Stderr = theirs, theirs
	if cmd.Stdout == nil {
		cmd.Stdout = theirs
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	err = cmd.Start()
	_ = theirs.Close()
	if err != nil {
		t.Fatalf("run %v: %v", cmd.Args, err)
	}

	var mu sync.Mutex
	var screen bytes.Buffer
	shown := func() string {
		mu.Lock()
		defer mu.Unlock()
		return screen.String()
	}
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		buf := make([]byte, 4096)
		for {
			n, err := ours.Read(buf)
			mu.Lock()
			screen.Write(buf[:n])
			mu.Unlock()
			if err != nil {
				return // the command has ended and its end of the terminal is closed
			}
		}
	}()
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	limit := time.After(time.Minute)
	if prompt == "" {
		answers = nil
	}
	typed := 0
	for {
		if typed < len(answers) && strings.Count(shown(), prompt) > typed {
			if _, err := ours.WriteString(answers[typed]); err != nil {
				t.Fatalf("typing at the prompt: %v", err)
			}
			typed++
		}
		select {
		case err := <-exited:
			select {
			case <-drained:
			case <-time.After(2 * time.Second):
			}
			code := 0
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			} else if err != nil {
				t.Fatalf("run %v: %v", cmd.Args, err)
			}
			if typed < len(answers) {
				t.Fatalf("%v ended with %d before it asked %q %d times:\n%s", cmd.Args, code, prompt, len(answers), shown())
			}
			return shown(), code
		case <-limit:
			_ = cmd.Process.Kill()
			t.Fatalf("%v did not end within a minute; the terminal shows:\n%s", cmd.Args, shown())
		case <-time.After(time.Millisecond):
		}
	}
}

// The question of a first install at a terminal, which is how the pasted line of machine.md §6 learns how Claude signs in
// (D-355). Enter is the owner's Claude plan: Claude's own sign-in opens in the container once that runs, on this
// terminal, and the install counts whether or not it worked. A pasted API key lands in machine.env. A claude setup-token
// token and any other text get the reason and the question again, and are never used. Ctrl-C ends the install before
// it wrote or started anything, also after an answer that was refused. The echo is off before the question shows, so
// what is typed or pasted the moment it appears is never printed, and it is on again afterwards.
func TestSignInQuestionOnATerminal(t *testing.T) {
	command := "docker exec -it lunafold-machine lunafold agent login claude"
	const noToken = "  that is a token from claude setup-token, and Anthropic does not let other programs collect or store one; an API key starts with sk-ant-api\r\n"
	const noKey = "  that is not an Anthropic API key: one starts with sk-ant-api\r\n"
	cases := []struct {
		name    string
		answers []string // one for each time the question shows
		env     []string
		code    int
		key     string // in machine.env; with an exit status that is not 0 there is no machine.env
		opens   bool
		says    string
	}{
		{name: "Enter", answers: []string{"\n"}, opens: true},
		{name: "Enter, and the sign-in does not happen", answers: []string{"\n"}, env: []string{"SIGN_IN_EXIT=1"}, opens: true,
			says: "Claude is not signed in on this server yet. To sign in, run: " + command + "\r\n"},
		{name: "an API key", answers: []string{apiKey + "\n"}, key: apiKey},
		// What is no API key is asked again in place: the whole line need not be pasted once more.
		{name: "a token, then Enter", answers: []string{oauthToken + "\n", "\n"}, opens: true, says: noToken + signInQuestion},
		{name: "something else, then an API key", answers: []string{"fake-answer-of-no-kind-at-all\n", apiKey + "\n"}, key: apiKey,
			says: noKey + signInQuestion},
		{name: "two lines pasted at once", answers: []string{"fake-answer-of-no-kind-at-all\n" + apiKey + "\n"}, key: apiKey,
			says: noKey + signInQuestion},
		{name: "a key that is too short, then a token, then Enter", answers: []string{"sk-ant-api03-short\n", oauthToken + "\n", "\n"}, opens: true,
			says: "  the API key is too short\r\n" + signInQuestion + "\r\n" + noToken + signInQuestion},
		// The Enter after it is for a shell whose read goes on after the signal (bash 3.2).
		{name: "Ctrl-C", answers: []string{"\x03\n"}, code: 130},
		{name: "a token, then Ctrl-C", answers: []string{oauthToken + "\n", "\x03\n"}, code: 130, says: noToken + signInQuestion},
	}
	for shell, start := range terminalShells(t) {
		for _, c := range cases {
			t.Run(shell+"/"+c.name, func(t *testing.T) {
				home, dir := workspace(t)
				bin, log := standIns(t, home, map[string]string{"stty": sttyStandIn, "docker": dockerOnTerminal})
				cmd := start(home, bin, append([]string{withSessions, "DOCKER_LOG=" + log}, c.env...), "--router-url", router, "--enroll-code", enrollCode, "--image", image, "--dir", dir)
				screen, code := onTerminal(t, cmd, signInQuestion, c.answers...)
				if code != c.code || !strings.Contains(screen, c.says) {
					t.Fatalf("exit %d, want %d; the terminal showed %q, want it to say %q", code, c.code, screen, c.says)
				}
				off, asked, on := strings.Index(screen, "<stty -echo>"), strings.Index(screen, signInQuestion), strings.Index(screen, "<stty echo>")
				if off < 0 || asked < off || on < strings.LastIndex(screen, signInQuestion) {
					t.Errorf("the terminal showed %q; want the echo off before the question shows, and on again only after the last answer", screen)
				}
				for _, typed := range strings.Fields(strings.ReplaceAll(strings.Join(c.answers, ""), "\x03", "")) {
					if strings.Contains(screen, typed) {
						t.Errorf("the terminal showed what was typed at the question")
					}
				}
				calls := readFile(t, log)
				if c.code != 0 {
					if _, err := os.Stat(dir); err == nil {
						t.Error("install.sh wrote its directory")
					}
					if strings.Contains(calls, " pull ") || strings.Contains(calls, " up ") {
						t.Errorf("install.sh went on; docker was called with:\n%s", calls)
					}
					return
				}
				env := readEnv(t, filepath.Join(dir, "machine.env"))
				_, dated := env["LUNAFOLD_AGENT_CREDENTIAL_SET_AT"]
				if _, token := env["CLAUDE_CODE_OAUTH_TOKEN"]; token || env["ANTHROPIC_API_KEY"] != c.key || dated != (c.key != "") {
					t.Errorf("machine.env %v, want the key %q and a date only with it", env, c.key)
				}
				// The sign-in is the last call, and what Claude shows comes after install.sh said that the machine starts. He
				// chose his plan just now, so a login that the volumes may still hold does not count: no --if-needed.
				up := "docker compose --project-directory " + dir + " -f " + dir + "/compose.yaml up -d\n"
				want := up
				if c.opens {
					want += command + "\n"
				}
				if !strings.HasSuffix(calls, want) {
					t.Errorf("docker was called with:\n%s\nwant at the end:\n%s", calls, want)
				}
				if opened := strings.Index(screen, signInScreen); (opened > strings.Index(screen, "is starting")) != c.opens {
					t.Errorf("the terminal showed %q; want Claude's sign-in after the start: %t", screen, c.opens)
				}
			})
		}
	}
}

// A dry run asks as well, and prints the sign-in it would open as its last command.
func TestSignInQuestionInADryRun(t *testing.T) {
	for shell, start := range terminalShells(t) {
		t.Run(shell, func(t *testing.T) {
			home, dir := workspace(t)
			bin, log := standIns(t, home, map[string]string{"docker": dockerOnTerminal})
			cmd := start(home, bin, []string{withSessions, "DOCKER_LOG=" + log}, "--dry-run", "--router-url", router, "--enroll-code", enrollCode, "--image", image, "--dir", dir)
			screen, code := onTerminal(t, cmd, signInQuestion, "\n")
			if want := "compose.yaml up -d\r\n+ docker exec -it lunafold-machine lunafold agent login claude\r\n"; code != 0 || !strings.HasSuffix(screen, want) {
				t.Errorf("exit %d, the terminal showed %q, want %q at the end", code, screen, want)
			}
			if calls := readFile(t, log); strings.Contains(calls, " up ") || strings.Contains(calls, " exec ") {
				t.Errorf("a dry run called docker with:\n%s", calls)
			}
		})
	}
}

// What Claude shows at its sign-in goes to the terminal alone, also when the output of install.sh goes somewhere else.
func TestSignInScreenIsNotInTheOutput(t *testing.T) {
	home, dir := workspace(t)
	bin, log := standIns(t, home, map[string]string{"docker": dockerOnTerminal})
	cmd := terminalShells(t)["sh"](home, bin, []string{withSessions, "DOCKER_LOG=" + log}, "--router-url", router, "--enroll-code", enrollCode, "--image", image, "--dir", dir)
	var out bytes.Buffer
	cmd.Stdout = &out
	screen, code := onTerminal(t, cmd, signInQuestion, "\n")
	if code != 0 || !strings.Contains(screen, signInScreen) || !strings.Contains(out.String(), "is starting") || strings.Contains(out.String(), signInScreen) {
		t.Errorf("exit %d, the terminal showed %q and the output had %q; want the sign-in on the terminal only", code, screen, out.String())
	}
}

// An update at a terminal asks nothing, whatever the server signs in with, and opens no sign-in: the container is there.
func TestUpdateAsksNothingOnATerminal(t *testing.T) {
	for shell, start := range terminalShells(t) {
		for what, credential := range map[string]string{"a token": "CLAUDE_CODE_OAUTH_TOKEN=" + oauthToken, "no credential": ""} {
			t.Run(shell+"/"+what, func(t *testing.T) {
				home, dir := workspace(t)
				env := olderInstall(t, dir, "lunafold-machine", "lunafold-data", credential)
				bin, log := standIns(t, home, map[string]string{"stty": sttyStandIn, "docker": dockerOnTerminal})
				cmd := start(home, bin, []string{withSessions, "DOCKER_LOG=" + log, "CONTAINER_THERE=lunafold-machine"}, "--image", image, "--dir", dir)
				screen, code := onTerminal(t, cmd, "", "")
				if code != 0 || strings.Contains(screen, "<stty") || strings.Contains(screen, "Sign in to Claude") || strings.Contains(screen, signInScreen) {
					t.Errorf("exit %d, the terminal showed %q; want an update without a question", code, screen)
				}
				if calls := readFile(t, log); !strings.HasSuffix(calls, "compose.yaml up -d\n") || strings.Contains(calls, "docker rm") {
					t.Errorf("docker was called with:\n%s", calls)
				}
				if got := readFile(t, filepath.Join(dir, "machine.env")); got != env {
					t.Errorf("machine.env changed:\n%s\nwas:\n%s", got, env)
				}
			})
		}
	}
}

// Without sessions of our own nobody is asked about an agent, also at a terminal: a first install starts the container and
// ends, and nothing of an agent is in machine.env.
func TestFirstInstallAsksNothingWithoutSessions(t *testing.T) {
	for shell, start := range terminalShells(t) {
		for name, env := range map[string][]string{"no switch": nil, "off": {"LUNAFOLD_SESSIONS=off"}, "empty": {"LUNAFOLD_SESSIONS="}} {
			t.Run(shell+"/"+name, func(t *testing.T) {
				home, dir := workspace(t)
				bin, log := standIns(t, home, map[string]string{"stty": sttyStandIn, "docker": dockerOnTerminal})
				cmd := start(home, bin, append(env, "DOCKER_LOG="+log), "--router-url", router, "--enroll-code", enrollCode, "--image", image, "--dir", dir)
				screen, code := onTerminal(t, cmd, "", "")
				if code != 0 || !strings.Contains(screen, "is starting") || strings.Contains(screen, "<stty") || strings.Contains(screen, "Claude") {
					t.Errorf("exit %d, the terminal showed %q; want an install without a question", code, screen)
				}
				calls := readFile(t, log)
				// The one look into a container is for a running job.
				if rest := strings.Replace(calls, "docker exec lunafold-machine "+jobQuestion(t)+"\n", "", 1); !strings.HasSuffix(rest, "compose.yaml up -d\n") || strings.Contains(rest, " exec ") {
					t.Errorf("docker was called with:\n%s", calls)
				}
				for name := range readEnv(t, filepath.Join(dir, "machine.env")) {
					if name == "LUNAFOLD_SESSIONS" || strings.Contains(name, "ANTHROPIC") || strings.Contains(name, "CLAUDE") || strings.Contains(name, "CREDENTIAL") {
						t.Errorf("machine.env has %s", name)
					}
				}
			})
		}
	}
}
