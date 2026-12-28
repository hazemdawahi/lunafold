package deploytest

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func needCompose(t *testing.T) {
	t.Helper()
	if err := exec.Command("docker", "compose", "version").Run(); err != nil {
		t.Skip("docker compose is not available")
	}
}

// composeConfig is `docker compose config` of a compose file in dir, as JSON.
func composeConfig(t *testing.T, dir string, env ...string) (map[string]any, string) {
	t.Helper()
	cmd := exec.Command("docker", "compose", "--project-directory", dir, "-f", filepath.Join(dir, "compose.yaml"), "config", "--format", "json")
	cmd.Env = append(append([]string{}, os.Environ()...), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, string(out)
	}
	var cfg map[string]any
	if err := json.Unmarshal(out, &cfg); err != nil {
		t.Fatalf("compose config: %v\n%s", err, out)
	}
	return cfg, ""
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	b, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestComposeFileMatchesTheContract(t *testing.T) {
	needCompose(t)
	home, generated := workspace(t)
	stdin := envLines("LUNAFOLD_ROUTER_URL="+router, "LUNAFOLD_ENROLL_CODE="+enrollCode, "ANTHROPIC_API_KEY="+apiKey)
	if r := hostShell(t, home, stdin, false, "--dry-run", "--env-stdin", "--image", image, "--dir", generated); r.code != 0 {
		t.Fatalf("install: %s", r.stderr)
	}
	repo := t.TempDir()
	copyFile(t, filepath.Join(deployDir, "compose.yaml"), filepath.Join(repo, "compose.yaml"))
	copyFile(t, filepath.Join(generated, "machine.env"), filepath.Join(repo, "machine.env"))

	if _, out := composeConfig(t, repo, "LUNAFOLD_IMAGE="); !strings.Contains(out, "set LUNAFOLD_IMAGE") {
		t.Errorf("without LUNAFOLD_IMAGE: %q", out)
	}
	cfg, out := composeConfig(t, repo, "LUNAFOLD_IMAGE="+image)
	if cfg == nil {
		t.Fatalf("compose config: %s", out)
	}
	svc, _ := cfg["services"].(map[string]any)["lunafold-machine"].(map[string]any)
	if svc == nil {
		t.Fatalf("no lunafold-machine service: %v", cfg)
	}
	mount := func(source, target string) any {
		return map[string]any{"type": "volume", "source": source, "target": target, "volume": map[string]any{}}
	}
	want := map[string]any{
		"image":             image,
		"container_name":    "lunafold-machine",
		"restart":           "unless-stopped",
		"stop_grace_period": "30s",
		"volumes":           []any{mount("lunafold-data", "/data"), mount("lunafold-home", "/home/luna"), mount("lunafold-users", "/Users"), mount("lunafold-work", "/work")},
		"logging":           map[string]any{"driver": "json-file", "options": map[string]any{"max-size": "10m", "max-file": "5"}},
	}
	for k, v := range want {
		if !reflect.DeepEqual(svc[k], v) {
			t.Errorf("service %s = %#v, want %#v", k, svc[k], v)
		}
	}
	if _, ok := svc["init"]; ok {
		t.Error("the service sets init; tini is in the image (machine.md §6)")
	}
	env, _ := svc["environment"].(map[string]any)
	if env["LUNAFOLD_PROVIDER"] != "own" || env["LUNAFOLD_IDLE_EXIT"] != "0" || env["LUNAFOLD_ENROLL_CODE"] != enrollCode {
		t.Errorf("environment from machine.env: %v", env)
	}
	for _, name := range volumes("lunafold-data") {
		if vol, _ := cfg["volumes"].(map[string]any)[name].(map[string]any); vol["name"] != name {
			t.Errorf("volume %v, want the name %s (the same volume as with docker run -v)", vol, name)
		}
	}

	gen, out := composeConfig(t, generated)
	if gen == nil {
		t.Fatalf("generated compose config: %s", out)
	}
	for _, c := range []map[string]any{cfg, gen} {
		delete(c["services"].(map[string]any)["lunafold-machine"].(map[string]any), "env_file")
	}
	if !reflect.DeepEqual(gen, cfg) {
		a, _ := json.MarshalIndent(cfg, "", "  ")
		b, _ := json.MarshalIndent(gen, "", "  ")
		t.Errorf("install.sh's compose.yaml differs from deploy/compose.yaml:\n%s\nvs\n%s", a, b)
	}
	// No program in the container leaves a core file, which would hold what it had in memory (machine.md §1.2).
	// `docker compose config` prints a limit of 0 as an empty object, so this reads the two files themselves, and
	// checkContainer looks at the running container.
	for _, file := range []string{filepath.Join(deployDir, "compose.yaml"), filepath.Join(generated, "compose.yaml")} {
		if !strings.Contains(readFile(t, file), "    ulimits:\n      core: 0\n") {
			t.Errorf("%s does not set the core limit to 0", file)
		}
	}
}

// With DEPLOY_TEST_LIVE_IMAGE (a local image as <name>:<tag>@sha256:<digest>, e.g. lunafold-c1-machine:dev@sha256:…),
// install.sh really starts the container under namePrefix() names: with docker run, then with compose (stopping the
// docker run container first), then with docker run again (stopping the compose one).
func TestLiveInstall(t *testing.T) {
	img := os.Getenv("DEPLOY_TEST_LIVE_IMAGE")
	if img == "" {
		t.Skip("DEPLOY_TEST_LIVE_IMAGE is not set")
	}
	needCompose(t)
	home, dir := workspace(t)
	name, volume := namePrefix()+"deploy", namePrefix()+"deploy-data"
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "-f", "-v", name).Run()
		_ = exec.Command("docker", append([]string{"volume", "rm", "-f"}, volumes(volume)...)...).Run()
		// compose up made the project's default network; docker rm leaves it behind.
		_ = exec.Command("docker", "network", "rm", name+"_default").Run()
	})
	stdin := envLines("LUNAFOLD_ROUTER_URL="+router, "LUNAFOLD_ENROLL_CODE="+enrollCode, "ANTHROPIC_API_KEY="+apiKey)
	install := func(extra ...string) result {
		t.Helper()
		args := append([]string{"--env-stdin", "--no-pull", "--image", img, "--dir", dir, "--name", name, "--volume", volume}, extra...)
		r := hostShell(t, home, stdin, false, args...)
		if r.code != 0 {
			t.Fatalf("install %v: exit %d\n%s\n%s", extra, r.code, r.stdout, r.stderr)
		}
		noSecrets(t, r)
		return r
	}
	replace := "+ docker stop -t 30 " + name + "\n+ docker rm " + name + "\n"
	up := "+ docker compose --project-directory " + dir + " -f " + dir + "/compose.yaml up -d\n"

	install("--no-compose")
	checkContainer(t, name, volume, "")
	if r := install("--dry-run"); r.stdout != replace+up {
		t.Errorf("dry run over the docker run container:\n%s\nwant:\n%s", r.stdout, replace+up)
	}
	install()
	checkContainer(t, name, volume, name)
	if r := install("--dry-run"); r.stdout != up {
		t.Errorf("dry run over the compose container:\n%s\nwant:\n%s", r.stdout, up)
	}
	install("--no-compose")
	checkContainer(t, name, volume, "")
}

// With DEPLOY_TEST_LIVE_IMAGE, the update setup runs on an own machine (only --image; --no-pull because the images
// are local) recreates the container from the new image under the same name, with the same volumes and machine.env. A
// login in either home of the agents, which Claude keeps in a file only its user may read, outlives the old container
// (D-356).
func TestLiveUpdate(t *testing.T) {
	img := os.Getenv("DEPLOY_TEST_LIVE_IMAGE")
	if img == "" {
		t.Skip("DEPLOY_TEST_LIVE_IMAGE is not set")
	}
	needCompose(t)
	home, _ := workspace(t)
	dir := filepath.Join(home, ".lunafold")
	name, volume := namePrefix()+"update", namePrefix()+"update-data"
	newTag := namePrefix() + "update-image:next"
	commit := namePrefix() + "update-commit"
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "-f", "-v", name).Run()
		_ = exec.Command("docker", "rm", "-f", commit).Run()
		_ = exec.Command("docker", append([]string{"volume", "rm", "-f"}, volumes(volume)...)...).Run()
		_ = exec.Command("docker", "network", "rm", name+"_default").Run()
		_ = exec.Command("docker", "image", "rm", "-f", newTag).Run()
	})
	docker := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("docker", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	// The next release: the same image with one more label, so another digest.
	docker("create", "--name", commit, img)
	docker("commit", "--change", "LABEL dev.lunafold.test=next", commit, newTag)
	next := newTag + "@" + docker("image", "inspect", "--format", "{{.Id}}", newTag)

	stdin := envLines("LUNAFOLD_ROUTER_URL="+router, "LUNAFOLD_ENROLL_CODE="+enrollCode, "ANTHROPIC_API_KEY="+apiKey)
	if r := hostShell(t, home, stdin, false, "--env-stdin", "--no-pull", "--image", img, "--name", name, "--volume", volume); r.code != 0 {
		t.Fatalf("install: exit %d\n%s\n%s", r.code, r.stdout, r.stderr)
	}
	checkContainer(t, name, volume, name)
	before := docker("container", "inspect", "--format", "{{.Id}}", name)
	env, err := os.ReadFile(filepath.Join(dir, "machine.env"))
	if err != nil {
		t.Fatal(err)
	}
	// The container itself starts again and again here (checkContainer), so another one looks at its homes.
	homes := volumes(volume)
	inHomes := func(user, script string) string {
		t.Helper()
		return docker("run", "--rm", "--name", name+"-homes", "--network", "none", "--user", user, "-v", homes[1]+":/home/luna", "-v", homes[2]+":/Users",
			"--entrypoint", "sh", img, "-c", script)
	}
	if got, want := inHomes("root", "stat -c '%n %U %a' /home/luna /Users; install -d -o luna -g luna /Users/alice"), "/home/luna luna 700\n/Users root 755"; got != want {
		t.Errorf("the new volumes' folders:\n%s\nwant the image's own:\n%s", got, want)
	}
	inHomes("luna", "umask 077; for home in /home/luna /Users/alice; do mkdir $home/.claude; echo a fake login of $home > $home/.claude/.credentials.json; done")

	r := hostShell(t, home, "", false, "--no-pull", "--image", next)
	if r.code != 0 {
		t.Fatalf("update: exit %d\n%s\n%s", r.code, r.stdout, r.stderr)
	}
	noSecrets(t, r)
	checkContainer(t, name, volume, name)
	if after := docker("container", "inspect", "--format", "{{.Id}}", name); after == before {
		t.Error("the container was not recreated")
	}
	if got := docker("container", "inspect", "--format", "{{.Config.Image}}", name); got != next {
		t.Errorf("container image %q, want %q", got, next)
	}
	if again, _ := os.ReadFile(filepath.Join(dir, "machine.env")); string(again) != string(env) {
		t.Error("the update changed machine.env")
	}
	if got, want := inHomes("luna", "cd /; stat -c '%U %a' home/luna/.claude/.credentials.json Users/alice/.claude/.credentials.json; cat home/luna/.claude/.credentials.json Users/alice/.claude/.credentials.json"),
		"luna 600\nluna 600\na fake login of /home/luna\na fake login of /Users/alice"; got != want {
		t.Errorf("after the update the homes have:\n%s\nwant:\n%s", got, want)
	}
}

// volumes are the four volumes install.sh gives a container for --volume data (machine.md §6).
func volumes(data string) []string {
	homes := strings.TrimSuffix(data, "-data")
	return []string{data, homes + "-home", homes + "-users", homes + "-work"}
}

// checkContainer checks the running container against machine.md §6; project is its compose project ("" for docker run).
func checkContainer(t *testing.T, name, volume, project string) {
	t.Helper()
	var info []struct {
		State struct {
			Status    string
			StartedAt time.Time
		}
		Config struct {
			Env         []string
			Labels      map[string]string
			StopTimeout *int
		}
		HostConfig struct {
			RestartPolicy struct{ Name string }
			Ulimits       []struct {
				Name       string
				Soft, Hard int64
			}
		}
		Mounts []struct{ Type, Name, Destination string }
	}
	out, err := exec.Command("docker", "container", "inspect", name).Output()
	if err != nil || json.Unmarshal(out, &info) != nil || len(info) != 1 {
		t.Fatalf("docker container inspect %s: %v", name, err)
	}
	c := info[0]
	// The real runner cannot enroll at the test router (it does not resolve), exits 1 and Docker restarts it, so the
	// container is started and running or restarting, never created only or stopped.
	if c.State.StartedAt.IsZero() || (c.State.Status != "running" && c.State.Status != "restarting") ||
		c.HostConfig.RestartPolicy.Name != "unless-stopped" {
		t.Errorf("status %q started %v restart %q", c.State.Status, c.State.StartedAt, c.HostConfig.RestartPolicy.Name)
	}
	if c.Config.StopTimeout == nil || *c.Config.StopTimeout != 30 {
		t.Errorf("stop timeout %v, want 30", c.Config.StopTimeout)
	}
	if u := c.HostConfig.Ulimits; len(u) != 1 || u[0].Name != "core" || u[0].Soft != 0 || u[0].Hard != 0 {
		t.Errorf("ulimits %v, want a core limit of 0 and no other", u)
	}
	if got := c.Config.Labels["com.docker.compose.project"]; got != project {
		t.Errorf("compose project %q, want %q", got, project)
	}
	env := strings.Join(c.Config.Env, "\n")
	for _, kv := range []string{"LUNAFOLD_PROVIDER=own", "LUNAFOLD_IDLE_EXIT=0", "LUNAFOLD_ROUTER_URL=" + router} {
		if !strings.Contains(env, kv) {
			t.Errorf("container env lacks %s", kv)
		}
	}
	mounts := map[string]string{}
	for _, m := range c.Mounts {
		mounts[m.Destination] = m.Type + " " + m.Name
	}
	v := volumes(volume)
	if want := map[string]string{"/data": "volume " + v[0], "/home/luna": "volume " + v[1], "/Users": "volume " + v[2], "/work": "volume " + v[3]}; !reflect.DeepEqual(mounts, want) {
		t.Errorf("mounts %v, want %v", mounts, want)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		logs, _ := exec.Command("docker", "logs", name).CombinedOutput()
		if strings.Contains(string(logs), `"msg":"runner starting"`) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the runner did not start:\n%s", logs)
		}
		time.Sleep(300 * time.Millisecond)
	}
}
