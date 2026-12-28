package deploytest

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// Stand-ins for docker and sudo, first on PATH. docker logs each call and, like a daemon whose socket only root and
// the docker group may use, answers only under sudo (or never, with DOCKER_DOWN). It knows no container, and `docker
// exec` fails, as a sign-in to Claude that did not happen. sudo logs each call and runs the
// command when SUDO_NOPASSWD is set, as a sudoers line with NOPASSWD does; else it wants a password. usermod, gpasswd
// and adduser only log, so a test sees whether the installer tried to put the user in the docker group.
const (
	dockerStandIn = `#!/bin/sh
printf '%s\n' "${SUDO_STUB:+sudo }docker $*" >> "$DOCKER_LOG"
if [ -n "${DOCKER_DOWN:-}" ]; then
  echo "Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?" >&2
  exit 1
fi
if [ -z "${SUDO_STUB:-}" ]; then
  echo "permission denied while trying to connect to the Docker daemon socket at unix:///var/run/docker.sock" >&2
  exit 1
fi
case $1 in container | exec) exit 1 ;; esac
exit 0
`
	sudoStandIn = `#!/bin/sh
printf 'sudo %s\n' "$*" >> "$DOCKER_LOG"
[ "$1" = -n ] && shift
if [ -z "${SUDO_NOPASSWD:-}" ]; then
  echo "sudo: a password is required" >&2
  exit 1
fi
SUDO_STUB=1 exec "$@"
`
	groupStandIn = `#!/bin/sh
printf '%s %s\n' "$(basename "$0")" "$*" >> "$DOCKER_LOG"
`
)

// A user outside the docker group, the default user of the big clouds' images, installs through sudo; install.sh says
// so and never adds the user to the group, which is root on the host (contracts/machine.md §6, D-338). Where sudo would
// need a password and nothing can ask for it (setup's SSH stream has no terminal), and where the daemon does not run,
// install.sh says what to do and writes nothing.
func TestDockerThroughSudo(t *testing.T) {
	stdin := envLines("LUNAFOLD_ROUTER_URL="+router, "LUNAFOLD_ENROLL_CODE="+enrollCode, "ANTHROPIC_API_KEY="+apiKey)
	type run func(t *testing.T, home, bin, log string, env ...string) result
	runs := map[string]run{
		"sh": func(t *testing.T, home, bin, log string, env ...string) result {
			cmd := exec.Command("sh", installScript, "--env-stdin", "--image", image, "--dir", filepath.Join(filepath.Dir(home), "install"))
			cmd.Env = append([]string{"PATH=" + bin + ":/usr/bin:/bin", "HOME=" + home, "DOCKER_LOG=" + log}, env...)
			cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // no terminal, as over setup's SSH stream
			return execute(t, cmd, stdin)
		},
	}
	if img := os.Getenv("DEPLOY_TEST_SHELL_IMAGE"); img != "" {
		runs["dash"] = func(t *testing.T, home, bin, log string, env ...string) result {
			root := filepath.Dir(home)
			name := fmt.Sprintf("%sdash-%d-%d", namePrefix(), os.Getpid(), dashRuns.Add(1))
			argv := []string{"run", "--rm", "-i", "--name", name, "--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()),
				"-v", deployDir + ":/deploy:ro", "-v", root + ":" + root, "-e", "HOME=" + home, "-e", "DOCKER_LOG=" + log,
				"-e", "PATH=" + bin + ":/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"}
			for _, e := range env {
				argv = append(argv, "-e", e)
			}
			argv = append(argv, "--entrypoint", "dash", img, "/deploy/install.sh", "--env-stdin", "--image", image, "--dir", filepath.Join(root, "install"))
			return execute(t, exec.Command("docker", argv...), stdin)
		}
	}
	for shell, run := range runs {
		setup := func(t *testing.T) (home, dir, bin, log string) {
			home, dir = workspace(t)
			bin, log = standIns(t, home, map[string]string{"docker": dockerStandIn, "sudo": sudoStandIn, "usermod": groupStandIn, "gpasswd": groupStandIn, "adduser": groupStandIn})
			return home, dir, bin, log
		}
		calls := func(t *testing.T, log string) []string {
			b, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			return strings.Split(strings.TrimSpace(string(b)), "\n")
		}

		t.Run(shell+"/sudo without a password", func(t *testing.T) {
			home, dir, bin, log := setup(t)
			r := run(t, home, bin, log, "SUDO_NOPASSWD=1")
			if r.code != 0 {
				t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
			}
			noSecrets(t, r)
			if !strings.Contains(r.stderr, "may not use Docker directly, so install.sh runs docker with sudo; it does not add") ||
				!strings.Contains(r.stderr, "to the docker group, which would make") {
				t.Errorf("install.sh did not say that it runs docker with sudo: %q", r.stderr)
			}
			if !strings.Contains(r.stdout, "Logs: sudo docker logs -f lunafold-machine") {
				t.Errorf("the logs command for a user outside the docker group: %q", r.stdout)
			}
			got := calls(t, log)
			const names = "docker ps -a --filter label=com.docker.compose.project=lunafold-machine --format {{.Names}} {{.Status}}"
			const mounts = "docker container inspect --format {{range .Mounts}}{{println .Destination}}{{end}} lunafold-machine"
			want := []string{"docker info", "sudo -n docker info", "sudo docker info", "sudo -n docker compose version", "sudo docker compose version",
				"sudo -n " + names, "sudo " + names, "sudo -n " + mounts, "sudo " + mounts,
				"sudo -n docker pull " + image, "sudo docker pull " + image}
			if len(got) < len(want) || strings.Join(got[:len(want)], "\n") != strings.Join(want, "\n") {
				t.Errorf("calls:\n%s\nwant them to start with:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
			if last := got[len(got)-1]; last != "sudo docker compose --project-directory "+dir+" -f "+dir+"/compose.yaml up -d" {
				t.Errorf("the last call %q, want compose up through sudo", last)
			}
			for _, c := range got {
				if !strings.HasPrefix(c, "docker info") && !strings.HasPrefix(c, "sudo ") {
					t.Errorf("a call that did not go through sudo: %q", c)
				}
			}
			if env := readEnv(t, filepath.Join(dir, "machine.env")); env["ANTHROPIC_API_KEY"] != apiKey || mode(t, filepath.Join(dir, "machine.env")) != 0o600 {
				t.Errorf("machine.env: %v", mode(t, filepath.Join(dir, "machine.env")))
			}
		})

		t.Run(shell+"/sudo at a terminal, with the owner's Claude plan", func(t *testing.T) {
			home, dir, bin, log := setup(t)
			cmd := terminalShells(t)[shell](home, bin, []string{withSessions, "DOCKER_LOG=" + log, "SUDO_NOPASSWD=1"}, "--router-url", router, "--enroll-code", enrollCode, "--image", image, "--dir", dir)
			screen, code := onTerminal(t, cmd, signInQuestion, "\n")
			signIn := "docker exec -it lunafold-machine lunafold agent login claude"
			if want := "Claude is not signed in on this server yet. To sign in, run: sudo " + signIn + "\r\n"; code != 0 || !strings.Contains(screen, want) {
				t.Errorf("exit %d, the terminal showed %q; want 0 and %q", code, screen, want)
			}
			if got := calls(t, log); got[len(got)-1] != "sudo "+signIn {
				t.Errorf("the last call %q, want the sign-in through sudo", got[len(got)-1])
			}
		})

		t.Run(shell+"/sudo that needs a password, with no terminal", func(t *testing.T) {
			home, dir, bin, log := setup(t)
			r := run(t, home, bin, log)
			if r.code != 1 || !strings.Contains(r.stderr, "may not use Docker, and sudo needs a password for it, which it cannot ask for without a terminal: run the install as root, or at a terminal on this server, where sudo can ask\n") {
				t.Errorf("exit %d, stderr %q", r.code, r.stderr)
			}
			if got := calls(t, log); strings.Join(got, "\n") != "docker info\nsudo -n docker info" {
				t.Errorf("calls:\n%s", strings.Join(got, "\n"))
			}
			if _, err := os.Stat(dir); err == nil {
				t.Error("install.sh wrote its directory although it cannot run docker")
			}
		})

		t.Run(shell+"/a daemon that does not run", func(t *testing.T) {
			home, dir, bin, log := setup(t)
			r := run(t, home, bin, log, "DOCKER_DOWN=1", "SUDO_NOPASSWD=1")
			if r.code != 1 || r.stderr != "install.sh: cannot reach the Docker daemon: start it (for example: sudo systemctl start docker), then run the install again\n" {
				t.Errorf("exit %d, stderr %q", r.code, r.stderr)
			}
			if got := calls(t, log); strings.Join(got, "\n") != "docker info" {
				t.Errorf("calls:\n%s", strings.Join(got, "\n"))
			}
			if _, err := os.Stat(dir); err == nil {
				t.Error("install.sh wrote its directory although the daemon does not run")
			}
		})
	}
}
