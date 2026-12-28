package deploytest

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A server from the release 0.1.3 (testdata/install-0.1.3.sh is that file, byte for byte), whose container keeps /work in
// itself: this version leaves it alone, until the command that it says has taken that container away. Then this version as
// root, then an update by a user without root: each leaves a server that works, with its key and its code, and the last one
// keeps what root's update set up.
func TestPiecesOverTheLastRelease(t *testing.T) {
	for _, shell := range pieceShells() {
		t.Run(shell, func(t *testing.T) {
			t.Parallel()
			s := newPieceServer(t, shell)
			release := readFile(t, "testdata/install-0.1.3.sh")
			c := s.command(release, "--env-stdin", "--image", image, "--dir", s.at("install"))
			first := execute(t, c, envLines("LUNAFOLD_ROUTER_URL="+router, "LUNAFOLD_ENROLL_CODE="+enrollCode, "ANTHROPIC_API_KEY="+apiKey))
			if first.code != 0 {
				t.Fatalf("the release ended with %d: %s", first.code, first.stderr)
			}
			env := s.read("install/machine.env")
			wantLines(t, "the release's machine.env", env, "ANTHROPIC_API_KEY="+apiKey, "LUNAFOLD_ENROLL_CODE="+enrollCode)
			if s.read("install/host.lines") != "" || s.read("container/image") == "" {
				t.Fatalf("the release left\n%s", s.tree(t, "install", "container"))
			}

			update := []string{"--image", image, "--dir", s.at("install")}
			before := s.tree(t, "install", "container", "var", "etc", "usr")
			if r := s.run(t, s.script, update...); r.code != 1 || r.stdout != "" || !strings.Contains(r.stderr, " would delete its folder /work. ") {
				t.Errorf("over the container of the release: %+v", r)
			}
			// All that it leaves is the empty folder of its lock.
			if after := s.tree(t, "install", "container", "var", "etc", "usr"); strings.Replace(after, "/install/install.lock drwx------\n", "", 1) != before {
				t.Errorf("that changed something: %s", pieceDiff(after, before))
			}
			s.remove(t, "container")
			if r := s.run(t, s.script, update...); r.code != 0 || r.stderr != "" {
				t.Fatalf("the update as root ended with %d: %s", r.code, r.stderr)
			}
			full, lines, yaml := s.read("install/machine.env"), s.read("install/host.lines"), s.read("install/compose.yaml")
			if !strings.HasPrefix(full, env) {
				t.Errorf("the update changed the settings: %s", pieceDiff(full, env))
			}
			wantLines(t, "machine.env", full, "LUNAFOLD_HOST_POWEROFF=yes", "LUNAFOLD_HOST_RESTART=yes")
			control := s.at("var/lib/lunafold/lunafold-machine/control") + ":/run/lunafold-host"
			if !strings.Contains(yaml, "      - "+control+"\n") {
				t.Errorf("compose.yaml has no %s:\n%s", control, yaml)
			}

			root := s.tree(t, "var", "etc", "usr")
			s.remove(t, "root")
			r := s.run(t, s.script, update...)
			if r.code != 0 || r.stderr != "" {
				t.Fatalf("the update without root ended with %d: %s", r.code, r.stderr)
			}
			if got := s.read("install/machine.env"); got != full {
				t.Errorf("the update without root changed the settings: %s", pieceDiff(got, full))
			}
			if got := s.read("install/host.lines") + s.read("install/compose.yaml"); got != lines+yaml {
				t.Errorf("the update without root changed the files: %s", pieceDiff(got, lines+yaml))
			}
			if got := s.tree(t, "var", "etc", "usr"); got != root {
				t.Errorf("the update without root changed root's files: %s", pieceDiff(got, root))
			}
		})
	}
}

// Docker itself takes a compose.yaml with every line that a piece can add, and the container it would make has them.
func TestPiecesComposeConfig(t *testing.T) {
	needCompose(t)
	s := newPieceServer(t, "sh")
	s.says(t, pieceEveryLine+"device /dev/kfd\nsecurity label=disable\nvolume "+s.at("var/lib/lunafold/lunafold-machine/control")+":/run/lunafold-host\n")
	s.install(t)
	out, err := exec.Command("docker", "compose", "-f", s.at("install/compose.yaml"), "config", "--format", "json").CombinedOutput()
	if err != nil {
		t.Fatalf("docker compose config: %v\n%s\n%s", err, out, s.read("install/compose.yaml"))
	}
	for _, part := range []string{`"runtime": "nvidia"`, `"SYS_ADMIN"`, `"apparmor=unconfined"`, `"label=disable"`, `/dev/kfd`, `/dev/dri`, `nvidia.com/gpu=all`, `"/run/lunafold-host"`, `"LUNAFOLD_GPU": "nvidia"`} {
		if !strings.Contains(string(out), part) {
			t.Errorf("docker compose config has no %s:\n%s", part, out)
		}
	}
}

// The same facts read at another time are no change, so the update leaves the container alone.
func TestPiecesSameFactsLater(t *testing.T) {
	s := newPieceServer(t, "sh")
	fact := func(at, zone string) {
		s.facts(t, `{"provider":"gcp","id":"build-box","zone":"`+zone+`","project":"my-project","comesBack":true,"localDisks":"no","at":`+at+`}`, "yes")
	}
	s.install(t)
	first, env := s.tree(t, "var", "install", "etc", "usr", "container"), s.read("install/machine.env")
	fact("1797431999000", "us-central1-a")
	s.run(t, s.script, "--image", image, "--dir", s.at("install"))
	if again := s.tree(t, "var", "install", "etc", "usr", "container"); again != first {
		t.Errorf("the time alone changed something: %s", pieceDiff(again, first))
	}
	fact("1797432000000", "us-central1-b")
	s.run(t, s.script, "--image", image, "--dir", s.at("install"))
	if s.read("install/machine.env") == env {
		t.Error("another zone changed nothing")
	}
}

// With DEPLOY_TEST_LIVE_IMAGE, the pieces come out of the real image and its runner says the facts, with the real Docker.
// Only root's folders and systemd are the test's.
func TestLivePieces(t *testing.T) {
	img := os.Getenv("DEPLOY_TEST_LIVE_IMAGE")
	if img == "" {
		t.Skip("DEPLOY_TEST_LIVE_IMAGE is not set")
	}
	needCompose(t)
	s := newPieceServer(t, "sh")
	s.remove(t, "bin/docker")
	name, volume := namePrefix()+"pieces", namePrefix()+"pieces-data"
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "-f", "-v", name).Run()
		_ = exec.Command("docker", append([]string{"volume", "rm", "-f"}, volumes(volume)...)...).Run()
		_ = exec.Command("docker", "network", "rm", name+"_default").Run()
	})
	docker, err := exec.LookPath("docker")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(docker, s.at("bin/docker")); err != nil {
		t.Fatal(err)
	}
	// The pieces of the image are led into the test's folder as they are taken.
	const taken = `cat < "$file" > "$home/pieces.new/`
	if strings.Count(s.script, taken) != 1 {
		t.Fatal("install.sh takes the pieces out in another way")
	}
	paths := []string{"/var/lib/lunafold", "/etc/systemd", "/run/systemd/system", "/usr/local/sbin", "/sys/class/net"}
	sed := "sed"
	for _, p := range paths {
		sed += " -e 's|" + p + "|" + s.at(strings.TrimPrefix(p, "/")) + "|g'"
	}
	script := strings.Replace(s.script, taken, sed+` < "$file" > "$home/pieces.new/`, 1)
	s.env = []string{"HOME=" + os.Getenv("HOME")}
	args := []string{"--no-pull", "--image", img, "--dir", s.at("install"), "--name", name, "--volume", volume}
	r := s.run(t, script, append(args, "--router-url", router, "--enroll-code", enrollCode)...)
	if r.code != 0 || strings.Contains(r.stderr, "did not work") {
		t.Fatalf("the install ended with %d: %s", r.code, r.stderr)
	}
	inspect := func(format string) string {
		t.Helper()
		out, err := exec.Command("docker", "container", "inspect", "--format", format, name).CombinedOutput()
		if err != nil {
			t.Fatalf("docker container inspect: %v\n%s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	// The runner cannot enroll at the test's router, so Docker starts it again and again.
	if state := inspect("{{.State.Status}}"); state != "running" && state != "restarting" {
		t.Errorf("the container is %s", state)
	}
	if want := s.at("var/lib/lunafold/"+name+"/control") + ">/run/lunafold-host"; !strings.Contains(inspect("{{range .Mounts}}{{.Source}}>{{.Destination}} {{end}}"), want) {
		t.Errorf("the container has no mount %s", want)
	}

	kept, err := os.ReadDir(filepath.Join(deployDir, "host"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range kept {
		if s.read("var/lib/lunafold/"+name+"/pieces/"+f.Name()) == "" {
			t.Errorf("the image has no piece %s", f.Name())
		}
	}
	env := strings.Split(s.read("install/machine.env"), "\n")
	for _, key := range []string{"LUNAFOLD_HOST_FACTS=", "LUNAFOLD_HOST_POWEROFF="} {
		if !slices.ContainsFunc(env, func(l string) bool { return strings.HasPrefix(l, key) && l != key }) {
			t.Errorf("machine.env has no %s:\n%s", key, s.read("install/machine.env"))
		}
	}
	// A second run finds the same and leaves the container alone.
	first := inspect("{{.Id}}")
	if r := s.run(t, script, args...); r.code != 0 {
		t.Fatalf("the second run ended with %d: %s", r.code, r.stderr)
	}
	if inspect("{{.Id}}") != first {
		t.Error("a second run with nothing new made the container again")
	}
	if left, _ := exec.Command("docker", "ps", "-aq", "--filter", "label=lunafold.piece="+name).Output(); len(left) != 0 {
		t.Errorf("containers of the pieces are left: %s", left)
	}
}
