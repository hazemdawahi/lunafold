package deploytest

import (
	"encoding/base64"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// The hook for the pieces that run on the host (deploy/host/hook.sh, contracts/machine.md §6.9), in a copy of install.sh
// that calls it as the hook's comment says. The server is a folder: every path that root writes to leads into it, and
// docker, sudo, systemctl and their like are the stand-ins of testdata/pieces. So nothing here is root, and nothing
// outside the folder changes.

// pieceEdits put the calls of the hook into install.sh, as text and what takes its place.
var pieceEdits = [][2]string{
	{"      --dry-run) dry_run=1 && shift ;;\n", "      --dry-run) dry_run=1 && shift ;;\n" +
		"      --at-home | --gpu | --no-gpu | --admin | --no-admin) lf_options=\"$lf_options $1\" && shift ;;\n"},
	{"'LUNAFOLD_LOG_LEVEL=%s\\n' \"$log_level\"; fi\n", "'LUNAFOLD_LOG_LEVEL=%s\\n' \"$log_level\"; fi\n" +
		"  if [ -n \"$lf_env\" ]; then printf '%s\\n' \"$lf_env\"; fi\n"},
	{"      - ${volume%-data}-users:/Users\n", "      - ${volume%-data}-users:/Users$lf_yaml_volumes\n"},
	{"      core: 0\n", "      core: 0$lf_yaml\n"},
	{"max-file=5 \"$image\"\n", "max-file=5 $(lf_piece_options) \"$image\"\n"},
	{"\nlunafold_install() {\n", "\n@HOOK@\nlunafold_install() {\n  lf_options='' lf_env='' lf_lines='' lf_yaml='' lf_yaml_volumes='' lf_root_way=''\n"},
}

// pieceCalls are the rest for install.sh in one function, pieceStepCalls for one that has a function for each step.
var pieceCalls = [][2]string{
	{"  mkdir -p \"$dir\"\n  chmod 700 \"$dir\"\n  lf_write \"$dir/machine.env\" lf_env_file\n  lf_write \"$dir/compose.yaml\" lf_compose_file\n\n" +
		"  if [ \"$pull\" = 1 ]; then lf_run docker pull \"$image\"; fi\n  lf_remove_existing\n",
		"  if [ \"$pull\" = 1 ]; then lf_run docker pull \"$image\"; fi\n  lf_pieces before\n  test_files\n" +
			"  test_start || { lf_pieces_bare && test_files && test_start; } || exit 1\n  lf_pieces after\n" +
			"  if [ \"$lf_again\" = 1 ]; then\n    test_files\n    test_start || { lf_pieces_bare && test_files && test_start; } || exit 1\n  fi\n" +
			"  if [ \"$dry_run\" = 0 ]; then\n@SAID@}\n\ntest_files() {\n  mkdir -p \"$dir\"\n  chmod 700 \"$dir\"\n" +
			"  lf_write \"$dir/machine.env\" lf_env_file\n  lf_write \"$dir/compose.yaml\" lf_compose_file\n}\n\ntest_start() {\n  lf_remove_existing\n"},
}

var pieceStepCalls = [][2]string{
	{"  lf_step_files\n  # The host's own pieces: their place before the start.\n  lf_step_start\n  # The host's own pieces: their place after the start.\n",
		"  lf_pieces before\n  lf_step_files\n  lf_step_start\n  lf_pieces after\n  if [ \"$lf_again\" = 1 ]; then\n    lf_step_files\n    lf_step_start\n  fi\n"},
	{"  fi || lf_fail start_failed \"$?\"\n",
		"  fi || {\n    lf_pieces_bare || lf_fail start_failed\n    lf_step_files\n    lf_step_start\n    return 0\n  }\n"},
}

// withHook is install.sh with the hook in it.
func withHook(t *testing.T) string {
	t.Helper()
	read := func(file string) string {
		b, err := os.ReadFile(filepath.Join(deployDir, file))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	text, hook := read("install.sh"), read("host/hook.sh")
	if strings.Contains(text, "lf_pieces before") {
		t.Fatal("install.sh calls the hook itself now: run it as it is, without pieceEdits")
	}
	steps := strings.Contains(text, "\nlf_step_start() {\n")
	calls := pieceCalls
	if steps {
		calls = pieceStepCalls
	}
	for _, e := range slices.Concat(pieceEdits, calls) {
		if strings.Count(text, e[0]) != 1 {
			t.Fatalf("install.sh has another form now; the calls of the hook go where this stood:\n%s", e[0])
		}
		text = strings.Replace(text, e[0], e[1], 1)
	}
	if steps {
		return strings.Replace(text, "@HOOK@", hook, 1)
	}
	// What install.sh does after the start stays behind it.
	const said = "  if [ \"$dry_run\" = 0 ]; then\n    logs="
	start, rest, ok := strings.Cut(text, said)
	if !ok {
		t.Fatal("install.sh has no words after the start")
	}
	text = strings.Replace(start+"}\n\ntest_said() {\n"+said+rest, "  if [ \"$dry_run\" = 0 ]; then\n@SAID@}\n", "  test_said\n}\n", 1)
	return strings.Replace(text, "@HOOK@", hook, 1)
}

// A pieceServer is the folder root that stands for a server.
type pieceServer struct {
	root, shell string
	hooked      string // install.sh with the hook
	env         []string
}

// pieceShells are the shells of these tests: this computer's, dash where it has one, and those of the Docker images
// in DEPLOY_TEST_PIECE_IMAGES (alpine for busybox).
func pieceShells() []string {
	list := []string{"sh"}
	if _, err := exec.LookPath("dash"); err == nil {
		list = append(list, "dash")
	}
	return append(list, strings.Fields(os.Getenv("DEPLOY_TEST_PIECE_IMAGES"))...)
}

// newPieceServer makes a server with systemd, Docker, an image that has the piece 10-power.sh, and a user who is root.
func newPieceServer(t *testing.T, shell string) *pieceServer {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &pieceServer{root: root, shell: shell}
	for _, dir := range []string{"bin", "home", "image/host", "containers", "units", "var/lib", "etc/systemd/system", "run/systemd/system", "usr/local/sbin", "link", "sys/class/net/enp5s0"} {
		if err := os.MkdirAll(s.at(dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	stands, err := os.ReadDir("testdata/pieces")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range stands {
		if f.IsDir() || f.Name() == "step" {
			continue
		}
		b, err := os.ReadFile(filepath.Join("testdata/pieces", f.Name()))
		if err != nil {
			t.Fatal(err)
		}
		s.write(t, "bin/"+f.Name(), string(b), 0o755)
	}
	if shell == "dash" {
		dash, _ := exec.LookPath("dash")
		if err := os.Symlink(dash, s.at("bin/sh")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := exec.LookPath("timeout"); err == nil || strings.Contains(shell, ":") {
		s.remove(t, "bin/timeout") // the system's own
	}
	power, err := os.ReadFile(filepath.Join(deployDir, "host/10-power.sh"))
	if err != nil {
		t.Fatal(err)
	}
	s.hooked = s.here(withHook(t))
	s.piece(t, "10-power.sh", s.here(string(power)))
	s.write(t, "root", "", 0o644)
	s.write(t, "sudo-mode", "none\n", 0o644)
	s.write(t, "units/docker.service", "enabled\n", 0o644)
	s.write(t, "units/containerd.service", "enabled\n", 0o644)
	s.facts(t, `{"provider":"gcp","id":"build-box","zone":"us-central1-a","project":"my-project","comesBack":true,"localDisks":"no","at":1797431405000}`, "yes")
	return s
}

func (s *pieceServer) at(name string) string { return filepath.Join(s.root, name) }

// here leads the paths of a script into the server's folder.
func (s *pieceServer) here(script string) string {
	return strings.NewReplacer(
		"/var/lib/lunafold", s.at("var/lib/lunafold"),
		"/etc/systemd/", s.at("etc/systemd")+"/",
		"/run/systemd/system", s.at("run/systemd/system"),
		"/usr/local/sbin/$unit", s.at("usr/local/sbin")+"/$unit",
		"/sys/class/net/", s.at("sys/class/net")+"/",
		"for part in /etc /run /usr/local/lib /usr/lib /lib", "for part in "+s.at("etc")+" "+s.at("run"),
		"PATH=/usr/local/sbin", "PATH="+s.at("bin")+":/opt/homebrew/bin:/usr/local/sbin",
	).Replace(script)
}

func (s *pieceServer) write(t *testing.T, name, text string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(s.at(name), []byte(text), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(s.at(name), mode); err != nil {
		t.Fatal(err)
	}
}

func (s *pieceServer) remove(t *testing.T, name string) {
	t.Helper()
	if err := os.RemoveAll(s.at(name)); err != nil {
		t.Fatal(err)
	}
}

func (s *pieceServer) read(name string) string {
	b, _ := os.ReadFile(s.at(name))
	return string(b)
}

// piece puts a file into the image's folder of pieces.
func (s *pieceServer) piece(t *testing.T, name, text string) {
	t.Helper()
	s.write(t, "image/host/"+name, text, 0o777)
}

// says makes the only piece one that prints these lines at `before`.
func (s *pieceServer) says(t *testing.T, lines string) {
	t.Helper()
	s.remove(t, "image/host")
	if err := os.Mkdir(s.at("image/host"), 0o777); err != nil {
		t.Fatal(err)
	}
	s.write(t, "lines", lines, 0o644)
	s.piece(t, "50-test.sh", "if [ \"$1\" = before ]; then cat '"+s.at("lines")+"'; fi\n")
}

// facts sets what the image's `runner facts --env` says about this server.
func (s *pieceServer) facts(t *testing.T, json, poweroff string) {
	t.Helper()
	s.write(t, "image/facts", "LUNAFOLD_HOST_FACTS="+base64.RawURLEncoding.EncodeToString([]byte(json))+"\nLUNAFOLD_HOST_POWEROFF="+poweroff+"\n", 0o644)
}

// command runs a script of this server with its shell.
func (s *pieceServer) command(script string, args ...string) *exec.Cmd {
	file := s.at("run-this.sh")
	if err := os.WriteFile(file, []byte(script), 0o644); err != nil {
		panic(err)
	}
	var cmd *exec.Cmd
	if strings.Contains(s.shell, ":") {
		argv := []string{"run", "--rm", "--name", fmt.Sprintf("%spiece-%d-%d", namePrefix(), os.Getpid(), dashRuns.Add(1)),
			"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()), "--network", "none", "-v", s.root + ":" + s.root,
			"-e", "HOME=" + s.at("home"), "-e", "PATH=" + s.at("bin") + ":/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"}
		for _, e := range s.env {
			argv = append(argv, "-e", e)
		}
		cmd = exec.Command("docker", append(append(argv, "--entrypoint", "sh", s.shell, file), args...)...)
	} else {
		cmd = exec.Command(s.shell, append([]string{file}, args...)...)
		cmd.Env = append([]string{"PATH=" + s.at("bin") + ":" + os.Getenv("PATH"), "HOME=" + s.at("home")}, s.env...)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // no terminal, and a process group of its own
	return cmd
}

func (s *pieceServer) run(t *testing.T, script string, args ...string) result {
	t.Helper()
	r := execute(t, s.command(script, args...), "")
	noSecrets(t, r)
	return r
}

// installArgs are those of a first install; an update needs only the first four.
func (s *pieceServer) installArgs(more ...string) []string {
	return append([]string{"--image", image, "--dir", s.at("install"), "--router-url", router, "--enroll-code", enrollCode}, more...)
}

func (s *pieceServer) install(t *testing.T, more ...string) result {
	t.Helper()
	r := s.run(t, s.hooked, s.installArgs(more...)...)
	if r.code != 0 {
		t.Fatalf("the install ended with %d: %s", r.code, r.stderr)
	}
	if open := s.read("open"); open != "" {
		t.Errorf("Lunafold's folder stood open to others:\n%s", open)
	}
	if left, _ := os.ReadDir(s.at("containers")); len(left) != 0 {
		t.Errorf("%d containers are left", len(left))
	}
	return r
}

// uninstall runs the hook's third call.
func (s *pieceServer) uninstall(t *testing.T) result {
	t.Helper()
	script := strings.Replace(s.hooked, "if [ \"${LUNAFOLD_INSTALL_DEFER:-}\" != 1 ]; then", "dir='"+s.at("install")+"' name=lunafold-machine dry_run=0 docker_sudo='' lf_root_way=''\nlf_pieces remove\nif false; then", 1)
	r := s.run(t, script)
	if r.code != 0 {
		t.Fatalf("the uninstall ended with %d: %s", r.code, r.stderr)
	}
	return r
}

// tree is every file below the given folders, with its mode and what is in it.
func (s *pieceServer) tree(t *testing.T, dirs ...string) string {
	t.Helper()
	var all strings.Builder
	for _, dir := range dirs {
		err := filepath.WalkDir(s.at(dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				if os.IsNotExist(err) {
					return nil
				}
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			fmt.Fprintf(&all, "%s %s\n", strings.TrimPrefix(path, s.root), info.Mode())
			if info.Mode().IsRegular() {
				b, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				fmt.Fprintf(&all, "%s\n", b)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return all.String()
}

// pieceDiff is the lines that only one of two trees has.
func pieceDiff(got, want string) string {
	var all strings.Builder
	for _, side := range [][3]string{{"+", got, want}, {"-", want, got}} {
		other := strings.Split(side[2], "\n")
		for _, line := range strings.Split(side[1], "\n") {
			if !slices.Contains(other, line) {
				all.WriteString("\n" + side[0] + " " + line)
			}
		}
	}
	return all.String()
}

func wantLines(t *testing.T, what, text string, want ...string) {
	t.Helper()
	lines := strings.Split(text, "\n")
	for _, w := range want {
		if !slices.Contains(lines, w) {
			t.Errorf("%s has no line %q:\n%s", what, w, text)
		}
	}
}

const pieceEveryLine = `env LUNAFOLD_GPU=nvidia
env NVIDIA_VISIBLE_DEVICES=all
env NVIDIA_DRIVER_CAPABILITIES=compute,utility
device nvidia.com/gpu=all
device /dev/dri
runtime nvidia
cap SYS_ADMIN
security apparmor=unconfined
security seccomp=/etc/lunafold/seccomp-lunafold-machine.json
`

func TestPiecesOfAnInstall(t *testing.T) {
	for _, shell := range pieceShells() {
		for _, how := range []string{"root", "sudo for Docker", "Docker and a silent sudo"} {
			t.Run(shell+"/"+how, func(t *testing.T) {
				t.Parallel()
				s := newPieceServer(t, shell)
				if how != "root" {
					s.remove(t, "root")
					s.write(t, "sudo-mode", "free\n", 0o644)
				}
				if how == "sudo for Docker" {
					s.write(t, "docker-denied", "", 0o644)
				}
				s.env = []string{"LUNAFOLD_TEST_SECRET=1"}
				s.piece(t, "20-more.sh", "if [ \"$1\" = before ]; then cat '"+s.at("lines")+"'; fi\n"+
					"echo \"$*; secret ${LUNAFOLD_TEST_SECRET:-none}; $(cat | wc -c | tr -d ' ') bytes to read\" >> '"+s.at("ran")+"'\n")
				s.write(t, "lines", pieceEveryLine+"say The card is ready.", 0o644)
				s.piece(t, "ran.sh", "echo ran >> '"+s.at("ran")+"'\n")
				s.piece(t, "data.json", "{}\n")

				r := s.install(t, "--gpu", "--at-home", "--no-gpu")
				if !strings.Contains(r.stdout, "The card is ready.\n") {
					t.Errorf("the piece's words are not in %q", r.stdout)
				}
				args := " --name lunafold-machine --image " + image + " --at-home --no-gpu; secret none; 0 bytes to read\n"
				if got := s.read("ran"); got != "before"+args+"after"+args {
					t.Errorf("the pieces ran so:\n%s", got)
				}
				env := s.read("install/machine.env")
				wantLines(t, "machine.env", env, "LUNAFOLD_HOST_POWEROFF=yes", "LUNAFOLD_HOST_RESTART=yes", "LUNAFOLD_GPU=nvidia", "NVIDIA_DRIVER_CAPABILITIES=compute,utility")
				control := s.at("var/lib/lunafold/lunafold-machine/control") + ":/run/lunafold-host"
				yaml := s.read("install/compose.yaml")
				for _, part := range []string{
					"      - lunafold-users:/Users\n      - " + control + "\n    stop_grace_period: 30s\n",
					"      core: 0\n    devices:\n      - nvidia.com/gpu=all\n      - /dev/dri\n    runtime: nvidia\n    cap_add:\n      - SYS_ADMIN\n" +
						"    security_opt:\n      - apparmor=unconfined\n      - seccomp=/etc/lunafold/seccomp-lunafold-machine.json\n    logging:\n",
				} {
					if !strings.Contains(yaml, part) {
						t.Errorf("compose.yaml has not\n%s\nbut\n%s", part, yaml)
					}
				}
				kept := s.read("install/host.lines")
				wantLines(t, "host.lines", kept, "env LUNAFOLD_GPU=nvidia", "volume "+control, "device /dev/dri")
				if strings.Contains(kept, "option ") || strings.Contains(kept, "say ") || mode(t, s.at("install/host.lines")) != 0o600 {
					t.Errorf("host.lines (%o):\n%s", mode(t, s.at("install/host.lines")), kept)
				}

				// An update has the options from root's own folder: a file that the user can write adds none.
				first := s.tree(t, "var", "install", "etc", "usr", "container")
				s.write(t, "install/host.lines", kept+"option --admin\n--admin\n", 0o600)
				s.remove(t, "ran")
				s.run(t, s.hooked, "--image", image, "--dir", s.at("install"))
				if got := s.read("ran"); got != "before"+args+"after"+args {
					t.Errorf("at an update the pieces ran so:\n%s", got)
				}
				if again := s.tree(t, "var", "install", "etc", "usr", "container"); again != first {
					t.Errorf("an update: %s", pieceDiff(again, first))
				}

				s.uninstall(t)
				if left := s.tree(t, "var/lib/lunafold", "etc/systemd/system", "usr", "install/host.lines", "active"); strings.Count(left, "\n") != 6 {
					t.Errorf("after the uninstall there is still\n%s", left)
				}
				s.install(t, "--at-home", "--no-gpu")
				if again := s.tree(t, "var", "install", "etc", "usr", "container"); again != first {
					t.Errorf("a second install: %s", pieceDiff(again, first))
				}
			})
		}
	}
}

// A user without root gets the install of today, byte for byte, and one line. So does everybody with an older image,
// without the line.
func TestPiecesWithoutRoot(t *testing.T) {
	for _, shell := range pieceShells() {
		for how, setup := range map[string]func(t *testing.T, s *pieceServer){
			"no sudo":          func(t *testing.T, s *pieceServer) { s.remove(t, "root") },
			"sudo, a password": func(t *testing.T, s *pieceServer) { s.remove(t, "root"); s.write(t, "sudo-mode", "password\n", 0o644) },
			"an older image":   func(t *testing.T, s *pieceServer) { s.remove(t, "image/host") },
			"a dry run":        func(t *testing.T, s *pieceServer) { s.env = []string{"DRY=1"} },
			"another Docker":   func(t *testing.T, s *pieceServer) { s.write(t, "other-docker", "", 0o644) },
			"no var":           func(t *testing.T, s *pieceServer) { s.remove(t, "var") },
		} {
			for _, start := range []string{"", "--no-compose"} {
				t.Run(shell+"/"+how+start, func(t *testing.T) {
					t.Parallel()
					var trees, says, calls [2]string
					for i := range trees {
						s := newPieceServer(t, shell)
						setup(t, s)
						args := s.installArgs()
						if start != "" {
							args = append(args, start)
						}
						if s.env != nil {
							args = append(args, "--dry-run")
						}
						script := s.hooked
						if i == 0 {
							b, err := os.ReadFile(installScript)
							if err != nil {
								t.Fatal(err)
							}
							script = string(b)
						}
						r := s.run(t, script, args...)
						if r.code != 0 {
							t.Fatalf("the install ended with %d: %s", r.code, r.stderr)
						}
						same := func(text string) string { return strings.ReplaceAll(text, s.root, "") }
						trees[i], says[i] = same(s.tree(t, "install", "container", "var/lib/lunafold", "etc", "usr")), same(r.stdout+r.stderr)
						for line := range strings.Lines(same(s.read("calls"))) {
							if !strings.HasPrefix(line, "root ") && line != "docker info --format {{.ID}}\n" {
								calls[i] += line
							}
						}
						if i == 1 && (how == "no sudo" || strings.HasPrefix(how, "sudo")) && strings.Contains(s.read("calls"), "--format {{.ID}}") {
							t.Error("without root there is one more call of Docker")
						}
					}
					if how == "an older image" || how == "another Docker" {
						trees[1] = regexp.MustCompile(`(?m)^/var/lib/lunafold.*\n`).ReplaceAllString(trees[1], "") // empty folders of root's
					}
					if trees[0] != trees[1] {
						t.Errorf("the files with the hook: %s", pieceDiff(trees[1], trees[0]))
					}
					want := map[string]string{"no sudo": "without root", "sudo, a password": "without root", "another Docker": "with a Docker that is not this server's own",
						"no var": "the step pieces did not work"}[how]
					lines := 0
					for line := range strings.Lines(says[1]) {
						if want != "" && strings.Contains(line, want) {
							says[1] = strings.Replace(says[1], line, "", 1)
							lines++
						}
					}
					if (want != "") != (lines == 1) || says[0] != says[1] {
						t.Errorf("%d lines say %q; besides them the install said\n%s\ninstead of\n%s", lines, want, says[1], says[0])
					}
					// Today's install.sh pulls after it wrote the files; that is not a call.
					if calls[0] != calls[1] {
						t.Errorf("Docker's calls:\n%s\ninstead of\n%s", calls[1], calls[0])
					}
				})
			}
		}
	}
}

// sudo that found Docker at the terminal runs the pieces the same way.
func TestPiecesWithSudoAtATerminal(t *testing.T) {
	t.Parallel()
	s := newPieceServer(t, "sh")
	s.remove(t, "root")
	s.write(t, "docker-denied", "", 0o644)
	s.write(t, "sudo-mode", "password\n", 0o644)
	cmd := s.command(s.hooked, s.installArgs()...)
	screen, code := onTerminal(t, cmd, signInQuestion, "\n")
	if code != 0 || !strings.Contains(s.read("install/machine.env"), "LUNAFOLD_HOST_POWEROFF=yes\n") || strings.Contains(screen, "without root") {
		t.Errorf("exit %d, machine.env\n%s\nand the terminal showed\n%s", code, s.read("install/machine.env"), screen)
	}
}

func TestPiecesOnlyKnownLines(t *testing.T) {
	bad := []string{
		"volume /:/host", "volume /var/lib/lunafold/other/control:/run/lunafold-host", "volume  /x:/run/lunafold-host", "device /dev/sda", "device nvidia.com/gpu=0",
		"runtime runc", "cap SYS_PTRACE", "cap SYS_ADMIN ", " cap SYS_ADMIN", "security seccomp=/etc/passwd", "security seccomp=/etc/lunafold/seccomp-other.json",
		"env LD_PRELOAD=/x", "env LUNAFOLD_ROUTER_URL=https://other.invalid", "env LUNAFOLD_ENROLL_CODE=lfe_x", "env ANTHROPIC_API_KEY=x", "env LUNAFOLD_GPU=intel", "env LUNAFOLD_GPU=nvidia\r",
		"env LUNAFOLD_HOST_FACTS=", "env LUNAFOLD_HOST_FACTS=a b", "env LUNAFOLD_HOST_FACTS=" + strings.Repeat("a", 8193), "env LUNAFOLD_HOST_POWEROFF=wakes:", "env LUNAFOLD_HOST_POWEROFF=wakes:-x",
		"env LUNAFOLD_HOST_POWEROFF=wakes:a234567890123456", "env LUNAFOLD_HOST_POWEROFF=wakes:a$(id)", "env LUNAFOLD_HOST_RESTART=no", "env NVIDIA_DRIVER_CAPABILITIES=compute,,utility",
		"env NVIDIA_DRIVER_CAPABILITIES=Compute", "env NVIDIA_VISIBLE_DEVICES=0", "env LUNAFOLD_ADMIN=maybe",
		"env NVIDIA_DRIVER_CAPABILITIES=compute\nLUNAFOLD_ADMIN=yes", // a line break in a value
		"say " + strings.Repeat("a", 201), "say \x1b[2J", "say caf\xc3\xa9", "again", "option --admin", "$(touch x)", "`touch x`",
	}
	for _, shell := range pieceShells() {
		t.Run(shell, func(t *testing.T) {
			t.Parallel()
			s := newPieceServer(t, shell)
			s.says(t, strings.Join(bad, "\n")+"\nenv LUNAFOLD_HOST_POWEROFF=wakes:a23456789012345\nenv LUNAFOLD_ADMIN=no\nenv LUNAFOLD_ADMIN=yes\nenv LUNAFOLD_HOST_FACTS="+
				strings.Repeat("a", 8192)+"\nenv NVIDIA_VISIBLE_DEVICES=void\nsay "+strings.Repeat("b", 200)+"\n")
			r := s.install(t)
			// The value with a line break has one good line; the second value of a key is one bad line more.
			if want := fmt.Sprintf("install.sh: %d lines of the steps on this server are not known here, so they are left out\n", len(bad)+1); !strings.Contains(r.stderr, want) {
				t.Errorf("stderr %q; want %q", r.stderr, want)
			}
			env := readEnv(t, s.at("install/machine.env"))
			want := map[string]string{"LUNAFOLD_HOST_POWEROFF": "wakes:a23456789012345", "LUNAFOLD_ADMIN": "no", "LUNAFOLD_HOST_FACTS": strings.Repeat("a", 8192),
				"NVIDIA_VISIBLE_DEVICES": "void", "NVIDIA_DRIVER_CAPABILITIES": "compute"}
			for k, v := range want {
				if env[k] != v {
					t.Errorf("%s is %q", k, env[k])
				}
			}
			if len(env) != 4+len(want) {
				t.Errorf("machine.env has %d settings: %v", len(env), env)
			}
			if yaml := s.read("install/compose.yaml"); strings.Contains(yaml, "devices:") || strings.Contains(yaml, "cap_add:") || strings.Contains(yaml, "security_opt:") || strings.Contains(yaml, "/host") {
				t.Errorf("compose.yaml:\n%s", yaml)
			}
			if !strings.Contains(r.stdout, "\n"+strings.Repeat("b", 200)+"\n") && !strings.HasPrefix(r.stdout, strings.Repeat("b", 200)+"\n") || strings.Contains(r.stdout, "\x1b") {
				t.Errorf("stdout %q", r.stdout)
			}
			if got := s.read("install/host.lines"); strings.Count(got, "\n") != len(want) {
				t.Errorf("host.lines:\n%s", got)
			}

			// Without root an update keeps what the server had, and checks it once more.
			before := s.read("install/machine.env")
			s.remove(t, "root")
			s.write(t, "install/host.lines", s.read("install/host.lines")+"option --admin\noption --evil\n"+strings.Join(bad, "\n")+"\nsay hello\nagain", 0o600)
			r = s.run(t, s.hooked, "--image", image, "--dir", s.at("install"))
			if r.code != 0 || r.stderr != "" || strings.Contains(r.stdout, "hello") || s.read("install/machine.env") != before {
				t.Errorf("exit %d, stdout %q, stderr %q, machine.env\n%s", r.code, r.stdout, r.stderr, s.read("install/machine.env"))
			}
		})
	}
}

func TestPiecesThatFail(t *testing.T) {
	const good = "if [ \"$1\" = before ]; then echo 'env LUNAFOLD_ADMIN=no'; fi\n"
	for _, shell := range pieceShells() {
		for how, piece := range map[string]string{
			"fails":         "echo 'env LUNAFOLD_GPU=nvidia'; exit 3\n",
			"hangs":         "echo 'env LUNAFOLD_GPU=nvidia'; sleep 600; echo late\n",
			"hangs hard":    "trap '' TERM\necho 'env LUNAFOLD_GPU=nvidia'\nwhile :; do sleep 1; done\n",
			"talks":         "echo 'env LUNAFOLD_GPU=nvidia'; head -c 1000000 /dev/zero | tr '\\0' 'a'\n",
			"is no script":  "((\n",
			"ends its sh":   "kill -9 $$\n",
			"needs a value": "set -u; echo \"$NOTHING\"\n",
		} {
			t.Run(shell+"/"+how, func(t *testing.T) {
				t.Parallel()
				s := newPieceServer(t, shell)
				if strings.HasPrefix(how, "hangs") {
					if s.read("bin/timeout") != "" {
						t.Skip("this computer has no timeout")
					}
					// Long enough for the good piece on a busy computer.
					s.hooked = strings.Replace(strings.Replace(s.hooked, "hostPieceTimeoutS=900", "hostPieceTimeoutS=5", 1), "timeout -k 10 ", "timeout -k 1 ", 1)
				}
				s.says(t, "")
				s.piece(t, "10-bad.sh", piece)
				s.piece(t, "50-test.sh", good)
				r := s.install(t)
				if want := "install.sh: the step 10-bad.sh did not work on this server, so it is left out\n"; r.stderr != want+want { // before and after
					t.Errorf("stderr %q", r.stderr)
				}
				if env := s.read("install/machine.env"); strings.Contains(env, "GPU") || !strings.Contains(env, "LUNAFOLD_ADMIN=no\n") {
					t.Errorf("machine.env:\n%s", env)
				}
				if s.read("container/image") != image+"\n" {
					t.Error("the container does not run")
				}
			})
		}
	}
}

// Only plain files with plain names come out of the image, and no more than 100.
func TestPiecesTakenOutOfTheImage(t *testing.T) {
	for _, shell := range pieceShells() {
		t.Run(shell, func(t *testing.T) {
			t.Parallel()
			s := newPieceServer(t, shell)
			s.says(t, "")
			mark := "echo \"$0\" >> '" + s.at("ran") + "'\n"
			s.write(t, "outside.sh", mark, 0o755)
			s.piece(t, "10-with space.sh", mark)
			s.piece(t, "11-$(id).sh", mark)
			s.piece(t, "1-one.sh", mark)
			s.piece(t, "12-good.sh", mark)
			s.piece(t, ".13-hidden.sh", mark)
			if err := os.Symlink(s.at("outside.sh"), s.at("image/host/14-link.sh")); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(s.at("image/host/15-folder.sh"), 0o777); err != nil {
				t.Fatal(err)
			}
			s.install(t)
			pieces := s.at("var/lib/lunafold/lunafold-machine/pieces")
			if got := s.read("ran"); got != strings.Repeat(pieces+"/12-good.sh\n", 2) {
				t.Errorf("these ran:\n%s", got)
			}
			files, err := os.ReadDir(pieces)
			if err != nil || len(files) != 3 {
				t.Errorf("%d files came out of the image: %v, %v", len(files), files, err)
			}
			for _, f := range files {
				if got := mode(t, filepath.Join(pieces, f.Name())); got != 0o600 {
					t.Errorf("%s has the mode %o", f.Name(), got)
				}
			}
			for i := range 120 {
				s.piece(t, fmt.Sprintf("data-%d", i), "")
			}
			s.install(t)
			if files, _ := os.ReadDir(pieces); len(files) != 100 {
				t.Errorf("%d files came out of the image", len(files))
			}

			// A link in the place of root's folder is not followed.
			s.remove(t, "var/lib/lunafold")
			s.remove(t, "ran")
			if err := os.Mkdir(s.at("elsewhere"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(s.at("elsewhere"), s.at("var/lib/lunafold")); err != nil {
				t.Fatal(err)
			}
			s.write(t, "open", "", 0o644)
			s.run(t, s.hooked, s.installArgs()...)
			if files, _ := os.ReadDir(s.at("elsewhere")); len(files) != 0 || s.read("ran") != "" {
				t.Errorf("behind the link: %v; ran %q", files, s.read("ran"))
			}
		})
	}
}

// An older image or an older install.sh over a new install gives what it gives today.
func TestPiecesThenAnOlderVersion(t *testing.T) {
	for _, shell := range pieceShells() {
		t.Run(shell, func(t *testing.T) {
			t.Parallel()
			old, err := os.ReadFile(installScript)
			if err != nil {
				t.Fatal(err)
			}
			plain := newPieceServer(t, shell)
			plain.run(t, string(old), plain.installArgs()...)
			want := strings.ReplaceAll(plain.read("install/machine.env")+plain.read("install/compose.yaml"), plain.root, "")

			s := newPieceServer(t, shell)
			same := func(what string) {
				t.Helper()
				if got := strings.ReplaceAll(s.read("install/machine.env")+s.read("install/compose.yaml"), s.root, ""); got != want {
					t.Errorf("%s wrote\n%s\ninstead of\n%s", what, got, want)
				}
			}
			s.install(t)
			full := s.read("install/machine.env")
			if r := s.run(t, string(old), "--image", image, "--dir", s.at("install")); r.code != 0 || r.stderr != "" {
				t.Errorf("the older install.sh ended with %d: %s", r.code, r.stderr)
			}
			same("the older install.sh")
			s.install(t)
			if s.read("install/machine.env") != full {
				t.Errorf("the newer install.sh after it wrote\n%s", s.read("install/machine.env"))
			}

			again := "var/lib/lunafold/lunafold-machine/again"
			if s.read(again) == "" {
				t.Errorf("there is no %s", again)
			}
			if err := os.Rename(s.at("image/host"), s.at("image/later")); err != nil {
				t.Fatal(err)
			}
			if r := s.install(t); r.stderr != "" {
				t.Errorf("with the older image: %s", r.stderr)
			}
			same("the older image")
			if s.read(again) != "" {
				t.Errorf("%s still makes the newer image's container", again)
			}
			s.uninstall(t)
			if left := s.tree(t, "var/lib/lunafold", "etc/systemd/system", "usr/local/sbin", "active"); strings.Count(left, "\n") != 4 {
				t.Errorf("after the uninstall there is still\n%s", left)
			}
		})
	}
}

// A piece that asks for it gets one more round, and the container is made again only when a line changed.
func TestPiecesAskForAnotherRound(t *testing.T) {
	for _, shell := range pieceShells() {
		for _, changes := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/%v", shell, changes), func(t *testing.T) {
				t.Parallel()
				s := newPieceServer(t, shell)
				s.says(t, "")
				s.piece(t, "50-test.sh", "echo $1 >> '"+s.at("ran")+"'\nif [ $1 = after ]; then echo again; "+
					map[bool]string{true: "touch '" + s.at("ready") + "'", false: ":"}[changes]+"; fi\n"+
					"if [ $1 = before ] && [ -e '"+s.at("ready")+"' ]; then echo device /dev/dri; fi\n")
				s.install(t)
				if got := s.read("ran"); got != "before\nafter\nbefore\n" {
					t.Errorf("the piece ran so:\n%s", got)
				}
				starts := strings.Count(s.read("calls"), "/compose.yaml up -d\n")
				has := strings.Contains(s.read("container/made"), "      - /dev/dri\n") && strings.Contains(s.read("var/lib/lunafold/lunafold-machine/again"), "\n--device=/dev/dri\n")
				if changes && (starts != 2 || !has) || !changes && (starts != 1 || has) {
					t.Errorf("%d starts, and the container:\n%s", starts, s.read("container/made"))
				}
			})
		}
	}
}

// A start that fails for another reason ends the install, as without the hook.
func TestPiecesAndAStartThatFails(t *testing.T) {
	for _, start := range []string{"--no-pull", "--no-compose"} {
		for _, card := range []string{"", "device /dev/dri\n"} {
			t.Run(start+"/"+card, func(t *testing.T) {
				t.Parallel()
				s := newPieceServer(t, "sh")
				s.says(t, card)
				s.write(t, "refuse", "always", 0o644)
				if r := s.run(t, s.hooked, s.installArgs(start)...); r.code == 0 || strings.Contains(r.stdout, "is starting") || !strings.Contains(r.stderr, "could not select device driver") {
					t.Errorf("exit %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
				}
			})
		}
	}
}

// A container that does not start with a card starts without it, now and when a piece makes it again later. The script
// for later makes the same container as `install.sh --no-compose`, and none in the place of another install's.
func TestPiecesMakeTheContainerAgain(t *testing.T) {
	const home = "var/lib/lunafold/lunafold-machine/"
	for _, shell := range pieceShells() {
		for _, start := range []string{"", "--no-compose"} {
			t.Run(shell+"/"+start, func(t *testing.T) {
				t.Parallel()
				s := newPieceServer(t, shell)
				s.says(t, pieceEveryLine)
				var more []string
				if start != "" {
					more = []string{start}
				}
				s.write(t, "refuse", "", 0o644)
				r := s.install(t, more...)
				if !strings.Contains(r.stderr, "so it starts without them\n") || s.read("container/image") != image+"\n" || strings.Contains(s.read("container/made"), "/dev/dri") {
					t.Errorf("stderr %q, the container:\n%s", r.stderr, s.read("container/made"))
				}
				wantLines(t, "host.lines", s.read("install/host.lines"), "device /dev/dri")
				made := func() string { // without the files of the settings
					return regexp.MustCompile(`(?m)^--(env|label)-file\n.*\n`).ReplaceAllString(s.read("container/made"), "")
				}
				bare := made()

				// The same server later, first still without its card, then with it.
				again := func() result { return s.run(t, s.read(home+"again")) }
				if r := again(); r.code != 0 || strings.Contains(made(), "--device") || start != "" && made() != bare {
					t.Errorf("made again without the card (%d, %q):\n%s\ninstead of\n%s", r.code, r.stderr, made(), bare)
				}
				s.remove(t, "refuse")
				s.install(t, more...)
				full, settings := made(), s.tree(t, "container/env", "container/labels")
				// What the user writes into his own file since then has no say in what root makes.
				own := s.read("install/machine.env")
				s.write(t, "install/machine.env", own+"LD_PRELOAD=/x\n", 0o600)
				if r := again(); r.code != 0 || !strings.Contains(made(), "\n--device=/dev/dri\n") || start != "" && made() != full {
					t.Errorf("made again with the card (%d, %q):\n%s\ninstead of\n%s", r.code, r.stderr, made(), full)
				}
				if got := s.tree(t, "container/env", "container/labels"); got != settings || !strings.Contains(got, "LUNAFOLD_ROUTER_URL=") || (start == "") != strings.Contains(got, "com.docker.compose.project=lunafold-machine\n") {
					t.Errorf("its settings are\n%s\ninstead of\n%s", got, settings)
				}
				if got := mode(t, s.at(home+"again")); got != 0o700 || s.read(home+"env")+s.read(home+"labels") != "" {
					t.Errorf("again has the mode %o; the settings that it kept:\n%s", got, s.read(home+"env"))
				}

				// Cut off between the old container and the new one, it goes on; another install's container stays.
				s.write(t, home+"env", s.read("container/env"), 0o600)
				s.write(t, home+"labels", s.read("container/labels"), 0o600)
				s.write(t, home+"again.on", "", 0o600)
				s.remove(t, "container")
				if r := again(); r.code != 0 || s.read("container/image") != image+"\n" || s.tree(t, "container/env", "container/labels") != settings {
					t.Errorf("after a cut it ended with %d: %s", r.code, r.stderr)
				}
				s.write(t, "container/image", "another\n", 0o644)
				if r := again(); r.code == 0 || s.read("container/image") != "another\n" {
					t.Errorf("it took the container of another install away")
				}
				s.remove(t, "container")
				if r := again(); r.code == 0 || s.read("container/image") != "" {
					t.Errorf("it made a container that somebody took away")
				}
			})
		}
	}
}

// An uninstall that lost the container's name takes nothing away: the folder of all installs is one name shorter.
func TestPiecesOfNoName(t *testing.T) {
	for _, shell := range pieceShells() {
		t.Run(shell, func(t *testing.T) {
			t.Parallel()
			s := newPieceServer(t, shell)
			s.install(t)
			before := s.tree(t, "var", "etc", "usr", "container")
			for _, name := range []string{"''", ".", "..", "-x", "a/b"} {
				script := strings.Replace(s.hooked, "if [ \"${LUNAFOLD_INSTALL_DEFER:-}\" != 1 ]; then", "dir='"+s.at("install")+"' name="+name+" dry_run=0 docker_sudo='' lf_root_way=''\nlf_pieces remove\nif false; then", 1)
				s.run(t, script)
				if after := s.tree(t, "var", "etc", "usr", "container"); after != before {
					t.Errorf("the name %s: %s", name, pieceDiff(after, before))
				}
			}
		})
	}
}

// Killed at any command of root's and run again, an install, an update and an uninstall end like one that was not.
func TestPiecesCutOffAnywhere(t *testing.T) {
	parts := []string{"var", "etc", "usr", "install", "active"}
	wrapped := func(t *testing.T) *pieceServer {
		s := newPieceServer(t, "sh")
		s.facts(t, pieceHomeFacts("off"), "wakes:enp5s0")
		s.write(t, "image/facts-armed", s.read("image/facts"), 0o644)
		s.write(t, "link/99-default.link", pieceDefaultLink, 0o644)
		for name, file := range map[string]string{"timeout": "timeout", "mv": "step", "mkdir": "step", "rm": "step", "rmdir": "step", "chmod": "step", "cat": "step"} {
			b, err := os.ReadFile("testdata/pieces/" + file)
			if err != nil {
				t.Fatal(err)
			}
			s.write(t, "bin/"+name, strings.Replace(string(b), "\"$t/bin/count\"", "\"$t/bin/count\" 2> /dev/null", 1), 0o755)
		}
		return s
	}
	run := func(t *testing.T, s *pieceServer, last int, remove bool) (count int) {
		s.write(t, "count", "0\n", 0o644)
		s.write(t, "die-at", strconv.Itoa(last)+"\n", 0o644)
		if remove {
			script := strings.Replace(s.hooked, "if [ \"${LUNAFOLD_INSTALL_DEFER:-}\" != 1 ]; then", "dir='"+s.at("install")+"' name=lunafold-machine dry_run=0 docker_sudo='' lf_root_way=''\nlf_pieces remove\nif false; then", 1)
			_ = s.command(script).Run()
		} else {
			_ = s.command(s.hooked, s.installArgs("--at-home")...).Run()
		}
		count, err := strconv.Atoi(strings.TrimSpace(s.read("count")))
		if err != nil {
			t.Fatal(err)
		}
		return count
	}
	whole := wrapped(t)
	steps := run(t, whole, -1, false)
	updateSteps := run(t, whole, -1, false)
	want := strings.ReplaceAll(whole.tree(t, parts...), whole.root, "")
	if !strings.Contains(want, "MACAddress=") || !strings.Contains(want, "/active/lunafold-host-lunafold-machine.path") {
		t.Fatalf("the whole install left\n%s", want)
	}
	removeSteps := run(t, whole, -1, true)
	gone := strings.ReplaceAll(whole.tree(t, parts...), whole.root, "")
	t.Logf("%d commands of root's in an install, %d in an update, %d in an uninstall", steps, updateSteps, removeSteps)
	for last := 1; last <= steps; last++ {
		t.Run(fmt.Sprintf("install %d", last), func(t *testing.T) {
			t.Parallel()
			s := wrapped(t)
			for _, all := range []int{steps, updateSteps} {
				if last > all {
					break
				}
				if got := run(t, s, last, false); got != last {
					t.Fatalf("it was not cut off at %d but went to %d", last, got)
				}
				s.remove(t, "die-at")
				s.install(t, "--at-home")
				if got := strings.ReplaceAll(s.tree(t, parts...), s.root, ""); got != want {
					t.Fatalf("after a cut at %d: %s", last, pieceDiff(got, want))
				}
			}
			if last > removeSteps {
				return
			}
			run(t, s, last, true)
			s.remove(t, "die-at")
			s.uninstall(t)
			if got := strings.ReplaceAll(s.tree(t, parts...), s.root, ""); got != gone {
				t.Fatalf("after an uninstall that was cut off at %d: %s", last, pieceDiff(got, gone))
			}
		})
	}
}

// The hook's numbers are those of the contract, and what it says is POSIX sh.
func TestPiecesNumbersAndShell(t *testing.T) {
	config, err := os.ReadFile(filepath.Join(deployDir, "../contracts/config.md"))
	if err != nil {
		t.Fatal(err)
	}
	hook, err := os.ReadFile(filepath.Join(deployDir, "host/hook.sh"))
	if err != nil {
		t.Fatal(err)
	}
	power, err := os.ReadFile(filepath.Join(deployDir, "host/10-power.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for text, names := range map[string][]string{
		string(hook):  {"hostPieceTimeoutS", "hostPieceOutputMaxBytes", "hostPieceDockerTimeoutS", "hostPiecesMax"},
		string(power): {"hostPieceDockerTimeoutS"},
	} {
		for _, name := range names {
			row := regexp.MustCompile("\\| `" + name + "` \\| ([0-9]+) \\|").FindSubmatch(config)
			if row == nil || !regexp.MustCompile(`\b`+name+"="+string(row[1])+`\b`).MatchString(text) {
				t.Errorf("%s: the contract has %q", name, row)
			}
		}
	}
	_, inner, _ := strings.Cut(string(hook), "  cat << 'EOF'\n")
	inner, _, ok := strings.Cut(inner, "\nEOF\n")
	if !ok {
		t.Fatal("the hook has no part for root")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "root.sh"), []byte(inner+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var cmd *exec.Cmd
	if _, err := exec.LookPath("shellcheck"); err == nil {
		cmd = exec.Command("shellcheck", "-s", "sh", filepath.Join(deployDir, "host/hook.sh"), filepath.Join(deployDir, "host/10-power.sh"), filepath.Join(dir, "root.sh"))
	} else if img := os.Getenv("DEPLOY_TEST_SHELLCHECK_IMAGE"); img != "" {
		cmd = exec.Command("docker", "run", "--rm", "-v", filepath.Join(deployDir, "host")+":/host:ro", "-v", dir+":/root-part:ro", img, "-s", "sh", "/host/hook.sh", "/host/10-power.sh", "/root-part/root.sh")
	} else {
		t.Skip("no shellcheck here, and DEPLOY_TEST_SHELLCHECK_IMAGE is empty")
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("shellcheck: %v\n%s", err, out)
	}
}
