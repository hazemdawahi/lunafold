package deploytest

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const credentialPrompt = "Claude Code OAuth token (from claude setup-token) or Anthropic API key: "

// sttyStandIn goes first on PATH. It says on the terminal when install.sh calls stty, then does what was asked with
// the system's own stty, so a test sees both the order of the calls and their effect.
const sttyStandIn = `#!/bin/sh
printf '<stty %s>' "$*" > /dev/tty
for real in /bin/stty /usr/bin/stty; do
  if [ -x "$real" ]; then exec "$real" "$@"; fi
done
exit 127
`

// onTerminal runs cmd with a terminal of its own as its stdin, stdout, stderr and /dev/tty, types answer and Enter the
// moment the command has shown prompt, and returns what the terminal showed and the command's exit status.
func onTerminal(t *testing.T, cmd *exec.Cmd, prompt, answer string) (string, int) {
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
	cmd.Stdin, cmd.Stdout, cmd.Stderr = theirs, theirs, theirs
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
	typed := false
	for {
		if !typed && strings.Contains(shown(), prompt) {
			if _, err := ours.WriteString(answer + "\n"); err != nil {
				t.Fatalf("typing at the prompt: %v", err)
			}
			typed = true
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
			if !typed {
				t.Fatalf("%v ended with %d before it asked %q:\n%s", cmd.Args, code, prompt, shown())
			}
			return shown(), code
		case <-limit:
			_ = cmd.Process.Kill()
			t.Fatalf("%v did not end within a minute; the terminal shows:\n%s", cmd.Args, shown())
		case <-time.After(time.Millisecond):
		}
	}
}

// The credential typed at install.sh's prompt, which is how the pasted line of machine.md §6 gets it. The echo is off
// before the question shows, so a credential typed or pasted the moment it appears is never printed, and it is on
// again afterwards. What was typed lands in machine.env under the name its form tells: an API key or an OAuth token.
func TestCredentialPromptOnATerminal(t *testing.T) {
	type start func(home, bin string, args ...string) *exec.Cmd
	shells := map[string]start{
		"sh": func(home, bin string, args ...string) *exec.Cmd {
			cmd := exec.Command("sh", append([]string{installScript}, args...)...)
			cmd.Env = append([]string{"PATH=" + bin + ":" + os.Getenv("PATH"), "HOME=" + home}, dockerEnv()...)
			return cmd
		},
	}
	if img := os.Getenv("DEPLOY_TEST_SHELL_IMAGE"); img != "" {
		// As dockerDash, with a terminal in the container (-t): docker hands this test's terminal on to it.
		shells["dash"] = func(home, bin string, args ...string) *exec.Cmd {
			root := filepath.Dir(home)
			name := fmt.Sprintf("%sdash-%d-%d", namePrefix(), os.Getpid(), dashRuns.Add(1))
			argv := []string{"run", "--rm", "-i", "-t", "--name", name, "--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()),
				"-v", deployDir + ":/deploy:ro", "-v", root + ":" + root, "-e", "HOME=" + home,
				"-e", "PATH=" + bin + ":/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "--entrypoint", "dash", img, "/deploy/install.sh"}
			return exec.Command("docker", append(argv, args...)...)
		}
	}
	credentials := map[string]string{"CLAUDE_CODE_OAUTH_TOKEN": oauthToken, "ANTHROPIC_API_KEY": apiKey}
	for shell, start := range shells {
		for key, credential := range credentials {
			t.Run(shell+"/"+key, func(t *testing.T) {
				home, dir := workspace(t)
				bin := filepath.Join(filepath.Dir(home), "bin")
				if err := os.Mkdir(bin, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(bin, "stty"), []byte(sttyStandIn), 0o755); err != nil {
					t.Fatal(err)
				}
				cmd := start(home, bin, "--dry-run", "--router-url", router, "--enroll-code", enrollCode, "--image", image, "--dir", dir,
					"--name", namePrefix()+"prompt", "--volume", namePrefix()+"prompt-data")
				screen, code := onTerminal(t, cmd, credentialPrompt, credential)
				if code != 0 {
					t.Fatalf("exit %d; the terminal showed:\n%s", code, screen)
				}
				off, asked, on := strings.Index(screen, "<stty -echo>"), strings.Index(screen, credentialPrompt), strings.LastIndex(screen, "<stty echo>")
				if off < 0 || asked < off || on < asked {
					t.Errorf("the terminal showed %q; want the echo off before the question shows, and on again after the answer", screen)
				}
				if strings.Contains(screen, credential) {
					t.Errorf("the terminal showed the credential that was typed at the prompt")
				}
				env := readEnv(t, filepath.Join(dir, "machine.env"))
				for k, v := range credentials {
					if want := map[bool]string{true: v, false: ""}[k == key]; env[k] != want {
						t.Errorf("machine.env has %s=%q after %s was typed, want %q", k, env[k], key, want)
					}
				}
			})
		}
	}
}
