package deploytest

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

func TestInstallWritesFilesAndStartsWithCompose(t *testing.T) {
	for _, sh := range shells(t) {
		t.Run(sh.name, func(t *testing.T) {
			home, dir := workspace(t)
			stdin := envLines("LUNAFOLD_ROUTER_URL="+router, "LUNAFOLD_ENROLL_CODE="+enrollCode, "ANTHROPIC_API_KEY="+apiKey)
			r := sh.run(t, home, stdin, false, "--dry-run", "--env-stdin", "--image", image, "--dir", dir)
			if r.code != 0 {
				t.Fatalf("exit %d: %s", r.code, r.stderr)
			}
			noSecrets(t, r)
			want := "+ docker pull " + image + "\n+ docker compose --project-directory " + dir + " -f " + dir + "/compose.yaml up -d\n"
			if r.stdout != want {
				t.Errorf("commands:\n%s\nwant:\n%s", r.stdout, want)
			}
			env := readEnv(t, filepath.Join(dir, "machine.env"))
			setAt := env["LUNAFOLD_AGENT_CREDENTIAL_SET_AT"]
			if !regexp.MustCompile(`^[0-9]{13}$`).MatchString(setAt) {
				t.Errorf("LUNAFOLD_AGENT_CREDENTIAL_SET_AT %q is not epoch ms", setAt)
			}
			wantEnv := map[string]string{
				"LUNAFOLD_ROUTER_URL":              router,
				"LUNAFOLD_ENROLL_CODE":             enrollCode,
				"ANTHROPIC_API_KEY":                apiKey,
				"LUNAFOLD_AGENT_CREDENTIAL_SET_AT": setAt,
				"LUNAFOLD_PROVIDER":                "own",
				"LUNAFOLD_IDLE_EXIT":               "0",
			}
			if !reflect.DeepEqual(env, wantEnv) {
				t.Errorf("machine.env %v, want %v", env, wantEnv)
			}
			for path, perm := range map[string]os.FileMode{dir: 0o700, filepath.Join(dir, "machine.env"): 0o600, filepath.Join(dir, "compose.yaml"): 0o600} {
				if got := mode(t, path); got != perm {
					t.Errorf("%s mode %o, want %o", path, got, perm)
				}
			}
			compose, err := os.ReadFile(filepath.Join(dir, "compose.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			for _, line := range []string{"    image: " + image, "    container_name: lunafold-machine", "    env_file: ./machine.env",
				"      - lunafold-data:/data", "      - lunafold-home:/home/luna", "      - lunafold-users:/Users", "      - lunafold-work:/work",
				"    restart: unless-stopped", "    stop_grace_period: 30s", "    ulimits:\n      core: 0"} {
				if !strings.Contains(string(compose), line+"\n") {
					t.Errorf("compose.yaml lacks %q", line)
				}
			}
			if strings.Contains(string(compose), "init:") {
				t.Error("compose.yaml sets init; tini is in the image")
			}
			leftovers, _ := filepath.Glob(filepath.Join(dir, "*.tmp.*"))
			if len(leftovers) != 0 {
				t.Errorf("temporary files left: %v", leftovers)
			}
		})
	}
}

// A server without an API key signs in to Claude itself later (D-355): with no credential and nobody to ask, as in
// setup's SSH stream for the owner's Claude plan and in a start script, install.sh goes on, and machine.env has neither a
// credential line nor a date, not even one that came without a credential.
func TestInstallWithoutACredential(t *testing.T) {
	for _, sh := range shells(t) {
		for name, date := range map[string]string{"nothing given": "", "a date alone": "LUNAFOLD_AGENT_CREDENTIAL_SET_AT=1797431405000"} {
			t.Run(sh.name+"/"+name, func(t *testing.T) {
				home, dir := workspace(t)
				r := sh.run(t, home, envLines("LUNAFOLD_ROUTER_URL="+router, "LUNAFOLD_ENROLL_CODE="+enrollCode, date), false,
					"--dry-run", "--env-stdin", "--image", image, "--dir", dir)
				if r.code != 0 || r.stderr != "" {
					t.Fatalf("exit %d: %s", r.code, r.stderr)
				}
				want := "+ docker pull " + image + "\n+ docker compose --project-directory " + dir + " -f " + dir + "/compose.yaml up -d\n"
				if r.stdout != want {
					t.Errorf("commands:\n%s\nwant:\n%s", r.stdout, want)
				}
				if got, want := readFile(t, filepath.Join(dir, "machine.env")), "LUNAFOLD_ROUTER_URL="+router+"\nLUNAFOLD_ENROLL_CODE="+enrollCode+
					"\nLUNAFOLD_PROVIDER=own\nLUNAFOLD_IDLE_EXIT=0\n"; got != want {
					t.Errorf("machine.env:\n%s\nwant:\n%s", got, want)
				}
			})
		}
	}
}

func TestInstallFromArgumentsAndDefaults(t *testing.T) {
	for _, sh := range shells(t) {
		t.Run(sh.name, func(t *testing.T) {
			home, _ := workspace(t)
			stdin := envLines("ANTHROPIC_API_KEY="+apiKey, "LUNAFOLD_AGENT_CREDENTIAL_SET_AT=1797431405000", "LUNAFOLD_PATH_MODE=rewrite", "LUNAFOLD_LOG_LEVEL=debug")
			r := sh.run(t, home, stdin, false, "--dry-run", "--router-url", router+"/", "--enroll-code", enrollCode, "--image", image, "--env-stdin")
			if r.code != 0 {
				t.Fatalf("exit %d: %s", r.code, r.stderr)
			}
			env := readEnv(t, filepath.Join(home, ".lunafold", "machine.env"))
			want := map[string]string{
				"LUNAFOLD_ROUTER_URL": router + "/", "LUNAFOLD_ENROLL_CODE": enrollCode, "ANTHROPIC_API_KEY": apiKey,
				"LUNAFOLD_AGENT_CREDENTIAL_SET_AT": "1797431405000", "LUNAFOLD_PROVIDER": "own", "LUNAFOLD_IDLE_EXIT": "0",
				"LUNAFOLD_PATH_MODE": "rewrite", "LUNAFOLD_LOG_LEVEL": "debug",
			}
			if !reflect.DeepEqual(env, want) {
				t.Errorf("machine.env %v, want %v", env, want)
			}
		})
	}
}

func TestInstallWithDockerRun(t *testing.T) {
	for _, sh := range shells(t) {
		t.Run(sh.name, func(t *testing.T) {
			home, dir := workspace(t)
			stdin := envLines("LUNAFOLD_ROUTER_URL="+router, "LUNAFOLD_MACHINE_TOKEN="+machineToken, "ANTHROPIC_API_KEY="+apiKey)
			r := sh.run(t, home, stdin, false, "--dry-run", "--env-stdin", "--image", image, "--dir", dir, "--no-compose", "--no-pull",
				"--name", "lunafold-c1-own", "--volume", "lunafold-c1-own-data")
			if r.code != 0 {
				t.Fatalf("exit %d: %s", r.code, r.stderr)
			}
			want := "+ docker run -d --name lunafold-c1-own --restart unless-stopped --env-file " + dir + "/machine.env -v lunafold-c1-own-data:/data" +
				" -v lunafold-c1-own-home:/home/luna -v lunafold-c1-own-users:/Users -v lunafold-c1-own-work:/work" +
				" --stop-timeout 30 --ulimit core=0 --log-driver json-file --log-opt max-size=10m --log-opt max-file=5 " + image + "\n"
			if r.stdout != want {
				t.Errorf("commands:\n%s\nwant:\n%s", r.stdout, want)
			}
			env := readEnv(t, filepath.Join(dir, "machine.env"))
			if env["LUNAFOLD_MACHINE_TOKEN"] != machineToken || env["LUNAFOLD_ENROLL_CODE"] != "" {
				t.Errorf("machine.env token lines: %v", env)
			}
		})
	}
}

// Over SSH the script and a printf with the secrets arrive on stdin of `sh -s` (the recipe in install.sh), D-359.
func TestInstallOverSSHRecipe(t *testing.T) {
	script, err := os.ReadFile(installScript)
	if err != nil {
		t.Fatal(err)
	}
	for _, sh := range shells(t) {
		t.Run(sh.name, func(t *testing.T) {
			home, dir := workspace(t)
			stream := "LUNAFOLD_INSTALL_DEFER=1\n" + string(script) +
				"printf '%s\\n' 'LUNAFOLD_ROUTER_URL=" + router + "' 'LUNAFOLD_ENROLL_CODE=" + enrollCode + "' 'ANTHROPIC_API_KEY=" + apiKey + "'" +
				" | lunafold_install --dry-run --dir '" + dir + "' --image '" + image + "' --env-stdin\n"
			r := sh.run(t, home, stream, true)
			if r.code != 0 {
				t.Fatalf("exit %d: %s", r.code, r.stderr)
			}
			noSecrets(t, r)
			env := readEnv(t, filepath.Join(dir, "machine.env"))
			if env["LUNAFOLD_ENROLL_CODE"] != enrollCode || env["ANTHROPIC_API_KEY"] != apiKey || env["LUNAFOLD_ROUTER_URL"] != router {
				t.Errorf("machine.env %v", env)
			}

			// A value install.sh refuses fails the whole stream, although install.sh runs at the end of a pipe there.
			bad := sh.run(t, home, strings.Replace(stream, apiKey, oauthToken, 1), true)
			if bad.code != 1 || !strings.Contains(bad.stderr, "claude setup-token") {
				t.Errorf("a refused value: exit %d, stderr %q; want 1 and the reason", bad.code, bad.stderr)
			}
			noSecrets(t, bad)
		})
	}
}

// Without the defer line the same stream runs install.sh's own main first, which needs no secrets to fail safely.
func TestScriptOnStdinWithoutDeferRunsMain(t *testing.T) {
	script, err := os.ReadFile(installScript)
	if err != nil {
		t.Fatal(err)
	}
	home, _ := workspace(t)
	r := hostShell(t, home, string(script), true)
	if r.code != 1 || !strings.Contains(r.stderr, "--image is required") {
		t.Errorf("exit %d, stderr %q", r.code, r.stderr)
	}
}

// The settings of an earlier install stay unless a run gives them. The token that an older install.sh took is one of
// them (D-355), and a new key takes its place, with a date of its own.
func TestInstallKeepsEarlierSettings(t *testing.T) {
	for _, sh := range shells(t) {
		t.Run(sh.name, func(t *testing.T) {
			home, dir := workspace(t)
			olderInstall(t, dir, "lunafold-machine", "lunafold-data", "CLAUDE_CODE_OAUTH_TOKEN="+oauthToken)
			newImage := strings.Replace(image, "0.1.0@sha256:0", "0.2.0@sha256:f", 1)
			if r := sh.run(t, home, "", false, "--dry-run", "--image", newImage, "--dir", dir); r.code != 0 {
				t.Fatalf("image update: %s", r.stderr)
			}
			env := readEnv(t, filepath.Join(dir, "machine.env"))
			if env["CLAUDE_CODE_OAUTH_TOKEN"] != oauthToken || env["LUNAFOLD_ENROLL_CODE"] != enrollCode || env["LUNAFOLD_AGENT_CREDENTIAL_SET_AT"] != "1797431405000" ||
				env["LUNAFOLD_LOG_LEVEL"] != "debug" || env["LUNAFOLD_ROUTER_URL"] != router {
				t.Errorf("after an image update machine.env is %v", env)
			}
			compose, _ := os.ReadFile(filepath.Join(dir, "compose.yaml"))
			if !strings.Contains(string(compose), "image: "+newImage+"\n") {
				t.Error("compose.yaml does not have the new image")
			}

			if r := sh.run(t, home, envLines("ANTHROPIC_API_KEY="+apiKey), false, "--dry-run", "--env-stdin", "--image", newImage, "--dir", dir); r.code != 0 {
				t.Fatalf("credential change: %s", r.stderr)
			}
			env = readEnv(t, filepath.Join(dir, "machine.env"))
			if _, ok := env["CLAUDE_CODE_OAUTH_TOKEN"]; ok || env["ANTHROPIC_API_KEY"] != apiKey || env["LUNAFOLD_AGENT_CREDENTIAL_SET_AT"] == "1797431405000" ||
				!regexp.MustCompile(`^[0-9]{13}$`).MatchString(env["LUNAFOLD_AGENT_CREDENTIAL_SET_AT"]) {
				t.Errorf("after a credential change machine.env is %v", env)
			}
		})
	}
}

// Setup updates an own machine with only --image (machine.md §6 "Upgrade", sec-supply S-3), run directly or over SSH
// with nothing but the script and that one call on stdin: machine.env stays byte for byte, compose.yaml gets the new
// image under the container and volume names of the first install, and no credential is asked for. That holds for a
// server with the token an older install.sh took, whatever its value, for one with a key, and for one that signs in to
// Claude itself and has neither (D-355). A server from before D-356 gets the volumes of the agents' homes.
func TestUpdateWithOnlyTheImage(t *testing.T) {
	script, err := os.ReadFile(installScript)
	if err != nil {
		t.Fatal(err)
	}
	newImage := strings.Replace(image, "0.1.0@sha256:0", "0.2.0@sha256:f", 1)
	name, volume := namePrefix()+"own", namePrefix()+"own-data"
	credentials := map[string]string{"a token": "CLAUDE_CODE_OAUTH_TOKEN=" + oauthToken, "an odd old token": "CLAUDE_CODE_OAUTH_TOKEN=not-of-todays-form",
		"a key": "ANTHROPIC_API_KEY=" + apiKey, "no credential": ""}
	type update struct {
		overSSH          bool
		what, credential string
	}
	var updates []update
	for what, credential := range credentials {
		updates = append(updates, update{false, what, credential}, update{true, what, credential})
	}
	for _, sh := range shells(t) {
		for _, u := range updates {
			overSSH := u.overSSH
			t.Run(fmt.Sprintf("%s/ssh=%t/%s", sh.name, overSSH, u.what), func(t *testing.T) {
				home, _ := workspace(t)
				dir := filepath.Join(home, ".lunafold")
				envBefore := olderInstall(t, dir, name, volume, u.credential)

				var r result
				if overSSH {
					r = sh.run(t, home, "LUNAFOLD_INSTALL_DEFER=1\n"+string(script)+"lunafold_install --dry-run --image '"+newImage+"'\n", true)
				} else {
					r = sh.run(t, home, "", false, "--dry-run", "--image", newImage)
				}
				if r.code != 0 {
					t.Fatalf("update: exit %d: %s", r.code, r.stderr)
				}
				noSecrets(t, r)
				if r.stderr != "" {
					t.Errorf("the update said: %q", r.stderr)
				}
				want := "+ docker pull " + newImage + "\n+ docker compose --project-directory " + dir + " -f " + dir + "/compose.yaml up -d\n"
				if r.stdout != want {
					t.Errorf("commands:\n%s\nwant:\n%s", r.stdout, want)
				}
				if got := readFile(t, filepath.Join(dir, "machine.env")); got != envBefore {
					t.Errorf("machine.env changed:\n%s\nwas:\n%s", got, envBefore)
				}
				compose := readFile(t, filepath.Join(dir, "compose.yaml"))
				homes := strings.TrimSuffix(volume, "-data")
				for _, line := range []string{"name: " + name, "    image: " + newImage, "    container_name: " + name, "      - " + volume + ":/data", "    name: " + volume,
					"      - " + homes + "-home:/home/luna", "    name: " + homes + "-home", "      - " + homes + "-users:/Users", "    name: " + homes + "-users",
					"      - " + homes + "-work:/work", "    name: " + homes + "-work"} {
					if !strings.Contains(compose, "\n"+line+"\n") {
						t.Errorf("compose.yaml lacks %q:\n%s", line, compose)
					}
				}
				if strings.Contains(compose, image) {
					t.Errorf("compose.yaml still names the old image:\n%s", compose)
				}
			})
		}
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestInstallRejectsBadInput(t *testing.T) {
	base := map[string]string{"LUNAFOLD_ROUTER_URL": router, "LUNAFOLD_ENROLL_CODE": enrollCode, "ANTHROPIC_API_KEY": apiKey}
	cases := []struct {
		name   string
		set    map[string]string // replaces base lines; "" drops one
		extra  []string          // more stdin lines
		args   []string          // replaces the default image arguments
		stderr string
	}{
		{name: "image without digest", args: []string{"--image", "ghcr.io/hazemdawahi/lunafold-machine:0.1.0"}, stderr: "pinned by digest"},
		{name: "image without tag", args: []string{"--image", "ghcr.io/hazemdawahi/lunafold-machine@sha256:" + strings.Repeat("ab", 32)}, stderr: "version tag"},
		{name: "image with uppercase digest", args: []string{"--image", strings.ToUpper(image[:len(image)-64]) + strings.Repeat("AB", 32)}, stderr: "digest"},
		{name: "image with short digest", args: []string{"--image", image[:len(image)-1]}, stderr: "64 lowercase hex"},
		{name: "no image", args: []string{}, stderr: "--image is required"},
		{name: "http router", set: map[string]string{"LUNAFOLD_ROUTER_URL": "http://lunafold-router.example.workers.dev"}, stderr: "https://<host>"},
		{name: "router with a path", set: map[string]string{"LUNAFOLD_ROUTER_URL": router + "/v1"}, stderr: "https://<host>"},
		{name: "router with a bad port", set: map[string]string{"LUNAFOLD_ROUTER_URL": router + ":99999"}, stderr: "https://<host>"},
		{name: "no router", set: map[string]string{"LUNAFOLD_ROUTER_URL": ""}, stderr: "router URL is required"},
		{name: "enrollment code prefix", set: map[string]string{"LUNAFOLD_ENROLL_CODE": "lfd_" + enrollCode[4:]}, stderr: "must start with lfe_"},
		{name: "enrollment code length", set: map[string]string{"LUNAFOLD_ENROLL_CODE": enrollCode + "x"}, stderr: "not a valid lfe_"},
		{name: "enrollment code characters", set: map[string]string{"LUNAFOLD_ENROLL_CODE": enrollCode[:46] + "$"}, stderr: "not a valid lfe_"},
		{name: "no enrollment code", set: map[string]string{"LUNAFOLD_ENROLL_CODE": ""}, stderr: "enrollment code is required"},
		{name: "code and token", extra: []string{"LUNAFOLD_MACHINE_TOKEN=" + machineToken}, stderr: "not both"},
		{name: "a token", set: map[string]string{"ANTHROPIC_API_KEY": ""}, extra: []string{"CLAUDE_CODE_OAUTH_TOKEN=" + oauthToken},
			stderr: "Anthropic does not let other programs collect or store one"},
		{name: "two credentials", extra: []string{"CLAUDE_CODE_OAUTH_TOKEN=" + oauthToken}, stderr: "claude setup-token"},
		{name: "a token as the key", set: map[string]string{"ANTHROPIC_API_KEY": oauthToken}, stderr: "claude setup-token"},
		{name: "another kind of key", set: map[string]string{"ANTHROPIC_API_KEY": "sk-ant-admin01-fake_admin_key_for_tests"}, stderr: "starts with sk-ant-api"},
		{name: "key with a space", set: map[string]string{"ANTHROPIC_API_KEY": "sk-ant-api03-fake key with spaces"}, stderr: "characters"},
		{name: "key with a quote", set: map[string]string{"ANTHROPIC_API_KEY": `sk-ant-api03-fake"quote_quote_q`}, stderr: "characters"},
		{name: "short key", set: map[string]string{"ANTHROPIC_API_KEY": "sk-ant-api03-x"}, stderr: "too short"},
		{name: "unknown key", extra: []string{"FLY_API_TOKEN=FlyV1-fake"}, stderr: "FLY_API_TOKEN is not a setting"},
		{name: "line without =", extra: []string{"just-a-line"}, stderr: "KEY=VALUE"},
		{name: "bad path mode", extra: []string{"LUNAFOLD_PATH_MODE=copy"}, stderr: "mirror or rewrite"},
		{name: "bad log level", extra: []string{"LUNAFOLD_LOG_LEVEL=trace"}, stderr: "debug, info, warn or error"},
		{name: "bad timestamp", extra: []string{"LUNAFOLD_AGENT_CREDENTIAL_SET_AT=yesterday"}, stderr: "epoch milliseconds"},
		{name: "bad name", args: []string{"--image", image, "--name", "../etc"}, stderr: "invalid --name"},
		{name: "name compose would rewrite", args: []string{"--image", image, "--name", "Lunafold.Machine"}, stderr: "invalid --name"},
		{name: "router with port 0", set: map[string]string{"LUNAFOLD_ROUTER_URL": router + ":0"}, stderr: "https://<host>"},
		{name: "router with userinfo", set: map[string]string{"LUNAFOLD_ROUTER_URL": "https://user:pass@lunafold-router.example.workers.dev"}, stderr: "https://<host>"},
		{name: "router with a query", set: map[string]string{"LUNAFOLD_ROUTER_URL": router + "?x=1"}, stderr: "https://<host>"},
		{name: "bad volume", args: []string{"--image", image, "--volume", "/var/lib"}, stderr: "invalid --volume"},
		{name: "unknown option", args: []string{"--image", image, "--force"}, stderr: "unknown option --force"},
		{name: "option without value", args: []string{"--image"}, stderr: "--image needs a value"},
	}
	for _, sh := range shells(t) {
		for _, c := range cases {
			t.Run(sh.name+"/"+c.name, func(t *testing.T) {
				home, dir := workspace(t)
				var lines []string
				for _, k := range []string{"LUNAFOLD_ROUTER_URL", "LUNAFOLD_ENROLL_CODE", "ANTHROPIC_API_KEY"} {
					v := base[k]
					if nv, ok := c.set[k]; ok {
						v = nv
					}
					if v != "" {
						lines = append(lines, k+"="+v)
					}
				}
				lines = append(lines, c.extra...)
				args := []string{"--dry-run", "--env-stdin", "--dir", dir}
				if c.args == nil {
					args = append(args, "--image", image)
				} else {
					args = append(args, c.args...)
				}
				r := sh.run(t, home, envLines(lines...), false, args...)
				if r.code != 1 || !strings.Contains(r.stderr, c.stderr) {
					t.Errorf("exit %d, stderr %q; want 1 and %q", r.code, r.stderr, c.stderr)
				}
				noSecrets(t, r)
				if _, err := os.Stat(filepath.Join(dir, "machine.env")); err == nil {
					t.Error("machine.env was written for bad input")
				}
			})
		}
	}
}

// install.sh looks for Docker before it asks how Claude signs in: the pasted line of machine.md §6 runs it at a
// terminal, and on a host without Docker nobody should type a secret first. So with a terminal the question must not
// show. The host's sh runs with nothing on PATH (install.sh needs no command before it looks for docker), and dash runs
// in the machine image, which has no docker.
func TestDockerIsCheckedBeforeTheQuestion(t *testing.T) {
	for name, start := range terminalShells(t) {
		t.Run(name, func(t *testing.T) {
			home, dir := workspace(t)
			bin, _ := standIns(t, home, nil)
			env := []string{"LUNAFOLD_SESSIONS=on"} // as in the other harnesses (config.md §3)
			if name == "sh" {
				env = append(env, "PATH="+bin)
			}
			screen, code := onTerminal(t, start(home, bin, env, "--router-url", router, "--enroll-code", enrollCode, "--image", image, "--dir", dir), "", "")
			if code != 1 || !strings.Contains(screen, "Docker is not installed") || strings.Contains(screen, "Sign in to Claude") {
				t.Errorf("exit %d, the terminal showed %q; want 1 and only the missing Docker", code, screen)
			}
			noSecrets(t, result{stdout: screen})
			if _, err := os.Stat(dir); err == nil {
				t.Error("install.sh wrote its directory on a host without Docker")
			}
		})
	}
}

func TestInstallHelp(t *testing.T) {
	home, _ := workspace(t)
	r := hostShell(t, home, "", false, "--help")
	if r.code != 0 || !strings.Contains(r.stdout, "usage: install.sh") || !strings.Contains(r.stdout, "--env-stdin") {
		t.Errorf("exit %d stdout %q", r.code, r.stdout)
	}
}

// Every shell runs install.sh as the user running these tests, as an owner runs it on their host (machine.md §6). As
// another user (dash's container as root) the 0700 directory and 0600 files it writes are not the tests': on a Linux
// host they can neither read them nor remove their temporary directory, which Docker Desktop's file sharing hides.
func TestEveryShellRunsAsTheTestUser(t *testing.T) {
	want := fmt.Sprintf("%d\n%d\n", os.Getuid(), os.Getgid())
	for _, sh := range shells(t) {
		t.Run(sh.name, func(t *testing.T) {
			home, _ := workspace(t)
			if r := sh.run(t, home, "id -u\nid -g\n", true); r.code != 0 || r.stdout != want {
				t.Errorf("exit %d, uid and gid %q (stderr %q), want %q", r.code, r.stdout, r.stderr, want)
			}
		})
	}
}
