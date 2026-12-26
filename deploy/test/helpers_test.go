// Package deploytest checks deploy/install.sh (in --dry-run mode, with temporary directories) and deploy/compose.yaml
// (contracts/machine.md §6). Every scenario runs with the host's sh and, when DEPLOY_TEST_SHELL_IMAGE names an image
// with dash (e.g. lunafold-c1-machine:test), with dash in Docker: the shell of Debian and Ubuntu hosts.
package deploytest

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
)

// Obviously fake values in the formats of auth.md §1 and machine.md §1.4. The live installs run the real runner,
// which posts the enrollment code to the router: the router's host is in .invalid, so that never leaves the machine.
// An OAuth token is only ever what an older install left (D-355): install.sh takes no new one.
var (
	image        = "ghcr.io/hazemdawahi/lunafold-machine:0.1.0@sha256:" + strings.Repeat("0123456789abcdef", 4)
	router       = "https://lunafold-router.invalid"
	enrollCode   = "lfe_" + strings.Repeat("Fake", 10) + "_-9"
	machineToken = "lfd_" + strings.Repeat("fAkE", 10) + "-_7"
	oauthToken   = "sk-ant-oat01-fake_oauth_token_for_deploy_tests"
	apiKey       = "sk-ant-api03-fake_api_key_for_deploy_tests"
	secrets      = []string{enrollCode, machineToken, oauthToken, apiKey}
)

var deployDir = func() string {
	d, err := filepath.Abs("..")
	if err != nil {
		panic(err)
	}
	return d
}()

var installScript = filepath.Join(deployDir, "install.sh")

type result struct {
	stdout, stderr string
	code           int
}

// A shell runs install.sh with args and stdin; with scriptOnStdin, stdin is the whole script stream (`sh -s`).
type shell struct {
	name string
	run  func(t *testing.T, home, stdin string, scriptOnStdin bool, args ...string) result
}

func shells(t *testing.T) []shell {
	t.Helper()
	list := []shell{{name: "sh", run: hostShell}}
	if img := os.Getenv("DEPLOY_TEST_SHELL_IMAGE"); img != "" {
		list = append(list, shell{name: "dash", run: dockerDash(img)})
	}
	return list
}

func hostShell(t *testing.T, home, stdin string, scriptOnStdin bool, args ...string) result {
	t.Helper()
	argv := append([]string{installScript}, args...)
	if scriptOnStdin {
		argv = []string{"-s"}
	}
	cmd := exec.Command("sh", argv...)
	cmd.Env = append([]string{"PATH=" + filepath.Join(deployDir, "test/testdata/nosudo") + ":" + os.Getenv("PATH"), "HOME=" + home}, dockerEnv()...)
	// A new session has no controlling terminal, so the credential prompt cannot block a test.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return execute(t, cmd, stdin)
}

// dockerEnv lets docker under the temporary HOME reach the same daemon and CLI plugins (compose) as this test.
func dockerEnv() []string {
	var env []string
	for _, k := range []string{"DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_CONFIG"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	if _, ok := os.LookupEnv("DOCKER_CONFIG"); !ok {
		if h, err := os.UserHomeDir(); err == nil {
			if _, err := os.Stat(filepath.Join(h, ".docker")); err == nil {
				env = append(env, "DOCKER_CONFIG="+filepath.Join(h, ".docker"))
			}
		}
	}
	return env
}

// namePrefix starts the names of Docker containers and volumes these tests create: LUNAFOLD_TEST_PREFIX, default
// lunafold-c1-.
func namePrefix() string {
	if p := os.Getenv("LUNAFOLD_TEST_PREFIX"); p != "" {
		return p
	}
	return "lunafold-c1-"
}

var dashRuns atomic.Int64

// dockerDash runs install.sh with the image's dash as the user running the tests, who owns the temporary root it
// mounts, as an owner runs install.sh on their host; the image's own user (root) would own what it writes.
func dockerDash(img string) func(*testing.T, string, string, bool, ...string) result {
	return func(t *testing.T, home, stdin string, scriptOnStdin bool, args ...string) result {
		t.Helper()
		root := filepath.Dir(home)
		name := fmt.Sprintf("%sdash-%d-%d", namePrefix(), os.Getpid(), dashRuns.Add(1))
		argv := []string{"run", "--quiet", "--rm", "-i", "--name", name, "--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()),
			"-v", deployDir + ":/deploy:ro", "-v", root + ":" + root, "-e", "HOME=" + home, "--entrypoint", "dash", img}
		if scriptOnStdin {
			argv = append(argv, "-s")
		} else {
			argv = append(append(argv, "/deploy/install.sh"), args...)
		}
		return execute(t, exec.Command("docker", argv...), stdin)
	}
}

func execute(t *testing.T, cmd *exec.Cmd, stdin string) result {
	t.Helper()
	var out, errOut bytes.Buffer
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("run %v: %v", cmd.Args, err)
	}
	return result{stdout: out.String(), stderr: errOut.String(), code: code}
}

// workspace is a fresh HOME and install directory under one temporary root.
func workspace(t *testing.T) (home, dir string) {
	t.Helper()
	root := t.TempDir()
	home = filepath.Join(root, "home")
	if err := os.Mkdir(home, 0o755); err != nil {
		t.Fatal(err)
	}
	return home, filepath.Join(root, "install")
}

// olderInstall leaves in dir what install.sh left there before D-355 and D-356: a machine.env with the credential line
// (none when it is "") and the credential's date, and a compose.yaml with the one volume /data. It returns machine.env.
func olderInstall(t *testing.T, dir, name, volume, credential string) string {
	t.Helper()
	env := "LUNAFOLD_ROUTER_URL=" + router + "\nLUNAFOLD_ENROLL_CODE=" + enrollCode + "\n"
	if credential != "" {
		env += credential + "\nLUNAFOLD_AGENT_CREDENTIAL_SET_AT=1797431405000\n"
	}
	env += "LUNAFOLD_PROVIDER=own\nLUNAFOLD_IDLE_EXIT=0\nLUNAFOLD_PATH_MODE=rewrite\nLUNAFOLD_LOG_LEVEL=debug\n"
	compose := "name: " + name + "\nservices:\n  lunafold-machine:\n    image: " + image + "\n    container_name: " + name +
		"\n    restart: unless-stopped\n    env_file: ./machine.env\n    volumes:\n      - " + volume + ":/data\n    stop_grace_period: 30s\n" +
		"volumes:\n  " + volume + ":\n    name: " + volume + "\n"
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for file, text := range map[string]string{"machine.env": env, "compose.yaml": compose} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return env
}

func envLines(kv ...string) string {
	return strings.Join(kv, "\n") + "\n"
}

func readEnv(t *testing.T, path string) map[string]string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			t.Fatalf("machine.env line without '=': %q", line)
		}
		if _, dup := env[k]; dup {
			t.Fatalf("machine.env repeats %s", k)
		}
		env[k] = v
	}
	return env
}

func noSecrets(t *testing.T, r result) {
	t.Helper()
	for _, s := range secrets {
		if strings.Contains(r.stdout+r.stderr, s) {
			t.Errorf("a secret value appears in the output")
		}
	}
}

func mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}
