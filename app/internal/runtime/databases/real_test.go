//go:build !windows

package databases

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine/machinetest"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/restore"
)

var realPlaces = slices.Clone(Places) // before TestMain takes them away

// TestRealDocker is the only proof that Docker and Compose take the description: the stand-in proves the calls alone. It runs by hand,
// with LUNAFOLD_TEST_REAL_DOCKER=1, and makes and removes nothing but its own project lunafold-svctest-<number>. It meets no other
// container of this computer (listsOnly). An image goes again when it was not here before. Its home folder is its own, so it uses
// no sign-in of the owner.
func TestRealDocker(t *testing.T) {
	if os.Getenv("LUNAFOLD_TEST_REAL_DOCKER") != "1" {
		t.Skip("by hand: LUNAFOLD_TEST_REAL_DOCKER=1")
	}
	const pg, rd = "postgres:17-alpine", "redis:8-alpine"
	for _, hisFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("his own up first %v", hisFirst), func(t *testing.T) {
			w := machinetest.New(t, t.TempDir())
			unhurried(t)
			home := filepath.Join(w.Dir, "home")
			w.File(filepath.Join(home, ".docker", "config.json"), 0o600, `{"cliPluginsExtraDirs":["/Applications/Docker.app/Contents/Resources/cli-plugins","/usr/libexec/docker/cli-plugins"]}`)
			env := []string{"PATH=/usr/bin:/bin", "HOME=" + home}
			w.Machine.Run = machine.ExecHere(env, filepath.Join(w.Data, "logs", "project"), false)
			name := fmt.Sprintf("lunafold-svctest-%d", os.Getpid())
			dir := filepath.Join(w.Dir, name)
			Places = realPlaces
			t.Cleanup(func() { Apart("") })
			found := Find(t.Context(), w.Machine, []string{"/usr/local/bin", "/usr/bin"}, "/none")
			if found.State != Runs {
				t.Fatalf("Docker does not run here: %+v", found)
			}
			Places = []string{listsOnly(w, found.Program, name)}
			d := Find(t.Context(), w.Machine, nil, "/none")
			if d.State != Runs {
				t.Fatalf("Docker does not run behind the script: %+v", d)
			}
			docker := func(args ...string) (string, error) {
				c := exec.Command(d.Program, args...)
				c.Dir, c.Env = w.Dir, []string{"PATH=" + strings.Join(append(d.path(), "/usr/bin", "/bin"), ":"), "HOME=" + home}
				out, err := c.CombinedOutput()
				return strings.TrimSpace(string(out)), err
			}
			must := func(args ...string) string {
				t.Helper()
				out, err := docker(args...)
				if err != nil {
					t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
				}
				return out
			}
			if out := must("container", "ls", "-aq"); out != "" { // before anybody asks about one of them
				t.Fatal("the list has containers that are not of this test")
			}
			volumes := map[string]bool{name + "_data": true}
			look := func() []Container { // and remembers their volumes: an image can make one without a name
				t.Helper()
				here, err := d.Containers(context.WithoutCancel(t.Context()), w.Machine)
				if err != nil {
					t.Errorf("the containers: %v", err)
				}
				here = slices.DeleteFunc(here, func(c Container) bool { return c.Project != name })
				for _, c := range here {
					for _, volume := range c.Volumes {
						volumes[volume] = true
					}
				}
				return here
			}
			var bring []string
			for _, image := range []string{pg, rd} {
				if out, err := docker("image", "inspect", image); err == nil {
					continue
				} else if !strings.Contains(strings.ToLower(out), "no such image") { // else his own would go at the end
					t.Fatalf("docker image inspect %s: %s", image, out)
				}
				bring = append(bring, image)
			}
			t.Cleanup(func() { // by name, whatever happened
				look()
				for _, service := range []string{"db", "cache", "app"} {
					_, _ = docker("container", "rm", "-f", name+"-"+service+"-1")
				}
				for volume := range volumes {
					if out, err := docker("volume", "rm", volume); err != nil && !strings.Contains(out, "no such volume") {
						t.Errorf("a volume is left: %s", out)
					}
				}
				_, _ = docker("network", "rm", name+"_back", name+"_default")
				for _, image := range bring {
					_, _ = docker("image", "rm", image)
				}
				for _, kind := range []string{"container", "volume", "network"} {
					if out, _ := docker(kind, "ls", "-q", "--filter", "label=com.docker.compose.project="+name); out != "" {
						t.Errorf("a %s is left: %s", kind, out)
					}
				}
			})

			const password = `ma$rked "p\w é<&> #x`
			pgPort, rdPort := freePort(t), freePort(t)
			w.File(filepath.Join(dir, ".env"), 0o600, fmt.Sprintf("DB_PASSWORD='%s'\nDB_PORT=%d\nAPP_KEY=marked-app-key\nCOMPOSE_PROJECT_NAME=%s\n", password, pgPort, name))
			file := filepath.Join(dir, "compose.yaml")
			w.File(file, 0o644, fmt.Sprintf(`x-all: &all
  restart: unless-stopped
  networks: [back]
services:
  db:
    <<: *all
    image: %s
    env_file: .env
    environment:
      POSTGRES_USER: shop
      POSTGRES_PASSWORD: ${DB_PASSWORD}
      POSTGRES_DB: shop-dev
    command: postgres -c max_connections=50 --shared-buffers=64MB
    ports: ["${DB_PORT:-5432}:5432"]
    volumes: ["data:/var/lib/postgresql/data"]
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U shop -d shop-dev"]
      interval: 1s
      retries: 60
  cache:
    <<: *all
    image: %s
    command: redis-server --requirepass a$$b --save ""
    ports: ["127.0.0.1:%d:6379"]
  app:
    <<: *all
    image: %[2]s
    command: sleep 600
    depends_on:
      db: {condition: service_healthy}
networks:
  back: {}
volumes:
  data: {driver: local}
`, pg, rd, rdPort))
			his := []string{"compose", "--project-directory", dir, "-f", file, "up", "-d"}
			sql := func(q string) string {
				t.Helper()
				return must("exec", name+"-db-1", "psql", "-U", "shop", "-d", "shop-dev", "-A", "-t", "-c", q)
			}
			id := func(service string) string {
				t.Helper()
				return must("container", "inspect", "--format", "{{.Id}}", name+"-"+service+"-1")
			}

			c, err := d.Read(t.Context(), w.Machine, []string{file})
			if err != nil {
				t.Fatalf("read: %s", why(err))
			}
			if env := c.EnvFiles("db"); !slices.Equal(env, []string{filepath.Join(dir, ".env")}) || c.EnvFiles("cache") != nil {
				t.Errorf("it names %q", env)
			}
			_, err = c.Take("db")
			is(t, "before its .env is read", err, restore.AsksMore)
			if c, err = d.ReadEnv(t.Context(), w.Machine, []string{file}, c); err != nil {
				t.Fatalf("read with its .env: %s", why(err))
			}
			var all []Description
			for _, service := range []string{"db", "cache"} {
				x, err := c.Take(service)
				if err != nil {
					t.Fatalf("take %s: %s", service, why(err))
				}
				if strings.Contains(string(*x.json), "marked-app-key") {
					t.Errorf("%s gets the app's key", service)
				}
				all = append(all, x)
			}
			if hisFirst {
				must(his...)
				before := id("db")
				own, ok := Own(look(), dir, "db")
				if n, noted := Note(own, nil); !ok || !noted || n.Service != "db" || n.Files[0] != file || own.Port != pgPort {
					t.Errorf("the note: %+v %v, of %+v", n, noted, own)
				}
				if err := d.Start(t.Context(), w.Machine, all[0]); err != nil {
					t.Errorf("up beside his own: %s", why(err))
				}
				if id("db") != before {
					t.Error("his container was made anew")
				}
				return
			}
			here := look()
			for _, x := range all {
				if err := d.Free(t.Context(), w.Machine, x, here); err != nil {
					t.Fatalf("free %s: %s", x.Service, why(err))
				}
				if err := d.Fetch(t.Context(), w.Machine, x); err != nil {
					t.Fatalf("fetch %s: %s", x.Service, why(err))
				}
				if err := d.Start(t.Context(), w.Machine, x); err != nil {
					t.Fatalf("start %s: %s", x.Service, why(err))
				}
			}
			here = look()
			for _, x := range all {
				own, ok := Own(here, dir, x.Service)
				n, noted := Note(own, []string{file})
				if !ok || !own.Running || own.Files != nil || own.Port != x.Port || !noted || n.Kind != x.Kind || own.Project != name {
					t.Errorf("%s: %+v, noted %v", x.Service, own, noted)
				}
				if on := must("container", "inspect", "--format", "{{json .HostConfig.PortBindings}}", own.Name); strings.Contains(on, `"HostIp":""`) || strings.Contains(on, "0.0.0.0") || !strings.Contains(on, "127.0.0.1") {
					t.Errorf("%s listens on %s", x.Service, on)
				}
				if e := must("container", "inspect", "--format", "{{json .Config.Env}}", own.Name); strings.Contains(e, "marked-app-key") {
					t.Errorf("%s has the app's key", x.Service)
				}
				if x.Service == "db" { // the free volume is one that is here now
					for project, kind := range map[string]restore.Kind{name: restore.IsHere, "another": restore.NameTaken} {
						is(t, "its volume for "+project, d.Free(t.Context(), w.Machine, Description{Port: freePort(t), Project: project, Service: "x", Volumes: x.Volumes}, nil), kind)
					}
				}
			}
			if got := sql("SHOW max_connections"); got != "50" {
				t.Errorf("max_connections is %s", got)
			}
			// The password came through whole: with another one nobody signs in over the network of the container.
			signIn := func(password string) (string, error) {
				return docker("run", "--rm", "--name", name+"-app-1", "--network", name+"_default", "-e", "PGPASSWORD="+password, pg, "psql", "-w", "-h", "db", "-U", "shop", "-d", "shop-dev", "-A", "-t", "-c", "SELECT 1")
			}
			if out, err := signIn(password); err != nil || out != "1" {
				t.Errorf("the project's password: %v %s", err, out)
			}
			if _, err := signIn("another"); err == nil {
				t.Error("any password signs in, so the question before says nothing")
			}
			sql("CREATE TABLE t (n int); INSERT INTO t VALUES (42)")
			must(his...)
			if got := sql("SELECT n FROM t"); got != "42" {
				t.Errorf("after his own up the row is %q", got)
			}
			look()
			for _, what := range []string{"stop", "rm"} { // the two calls with a number
				if err := w.Machine.Run(t.Context(), d.container(w.Machine, what, id("cache"))); err != nil {
					t.Errorf("%s: %s", what, why(err))
				}
			}
			here = look()
			if _, ok := Own(here, dir, "cache"); ok || len(here) != 2 {
				t.Errorf("after stop and rm: %+v", here)
			}
			logs, _ := filepath.Glob(filepath.Join(w.Data, "logs", "project", "*"))
			for _, name := range logs {
				if b, _ := os.ReadFile(name); strings.Contains(string(b), "ma$") || strings.Contains(string(b), "marked") {
					t.Errorf("%s has a value of the project", filepath.Base(name))
				}
			}
		})
	}
}

// listsOnly is a script that hands everything to docker, the program itself, and lists the containers of project alone.
func listsOnly(w *machinetest.World, docker, project string) string {
	at := filepath.Join(w.Dir, "only", "docker")
	w.File(at, 0o755, fmt.Sprintf(`#!/bin/sh
export PATH='%s':"$PATH"
case "$1 $2" in "container ls") set -- "$@" --filter 'label=com.docker.compose.project=%s' ;; esac
exec '%s' "$@"
`, filepath.Dir(docker), project, docker))
	return at
}
