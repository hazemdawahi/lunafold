package deploytest

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// What several pieces share in install.sh and deploy/host (contracts/machine.md §6.9): the order of their numbers, one
// security option of each kind, and one list of what every docker run of the container has.

// Pieces that have their number and do nothing yet, as their own text says.
func TestPiecesThatDoNothing(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(deployDir, "host", "[0-9][0-9]-*.sh"))
	if err != nil || len(files) == 0 {
		t.Fatalf("the pieces: %q, %v", files, err)
	}
	idle := map[string]string{}
	for _, file := range files {
		if text := readFile(t, file); strings.Contains(text, "does nothing yet") {
			idle[filepath.Base(file)] = text
		}
	}
	if len(idle) == 0 {
		t.Skip("every piece does something")
	}
	for _, shell := range pieceShells() {
		t.Run(shell, func(t *testing.T) {
			t.Parallel()
			s := newPieceServer(t, shell)
			for name, text := range idle {
				for _, verb := range []string{"before", "after", "remove"} {
					if r := s.run(t, text, verb, "--name", "lunafold-machine", "--image", image, "--admin"); r.code != 0 || r.stdout+r.stderr != "" {
						t.Errorf("%s %s: exit %d, stdout %q, stderr %q", name, verb, r.code, r.stdout, r.stderr)
					}
				}
			}

			// With them in the image an install says, writes and makes the same.
			first := s.install(t)
			dirs := []string{"install", "container", "etc", "usr", "var/lib/lunafold/lunafold-machine/again"}
			without := s.tree(t, dirs...)
			s.uninstall(t)
			s.remove(t, "install")
			s.remove(t, "container")
			for name, text := range idle {
				s.piece(t, name, text)
			}
			if second := s.install(t); second != first {
				t.Errorf("the install said %+v; without them %+v", second, first)
			}
			if with := s.tree(t, dirs...); with != without {
				t.Errorf("the install left something else: %s", pieceDiff(with, without))
			}
			for name := range idle {
				if s.read("var/lib/lunafold/lunafold-machine/pieces/"+name) == "" {
					t.Errorf("%s did not come out of the image", name)
				}
			}
		})
	}
}

// Docker takes the last seccomp and the last apparmor option, so install.sh hands on the one of the piece that comes first.
func TestPiecesOneSecurityOfAKind(t *testing.T) {
	for _, shell := range pieceShells() {
		for _, start := range []string{"", "--no-compose"} {
			t.Run(shell+"/"+start, func(t *testing.T) {
				t.Parallel()
				s := newPieceServer(t, shell)
				s.says(t, "")
				says := func(lines string) string { return "if [ \"$1\" = before ]; then printf '" + lines + "'; fi\n" }
				s.piece(t, "50-test.sh", says(`security apparmor=unconfined\nsecurity seccomp=/etc/lunafold/seccomp-lunafold-machine.json\n`))
				s.piece(t, "60-test.sh", says(`security seccomp=unconfined\nsecurity label=disable\nsecurity apparmor=unconfined\ncap SYS_ADMIN\n`))
				var more []string
				if start != "" {
					more = []string{start}
				}
				check := func(when string) {
					t.Helper()
					want := []string{"apparmor=unconfined", "seccomp=/etc/lunafold/seccomp-lunafold-machine.json", "label=disable"}
					var kept, asked []string
					for line := range strings.Lines(s.read("install/host.lines")) {
						if option, ok := strings.CutPrefix(line, "security "); ok {
							kept = append(kept, strings.TrimSpace(option))
						}
					}
					_, list, _ := strings.Cut(s.read("install/compose.yaml"), "    security_opt:\n")
					list, _, _ = strings.Cut(list, "    logging:\n")
					if start != "" {
						list = s.read("container/made")
					}
					for line := range strings.Lines(list) {
						line = strings.TrimSpace(line)
						if option, ok := strings.CutPrefix(line, "--security-opt="); ok {
							asked = append(asked, option)
						} else if option, ok := strings.CutPrefix(line, "- "); ok && start == "" {
							asked = append(asked, option)
						}
					}
					for what, got := range map[string][]string{"host.lines": kept, "the container": asked} {
						if strings.Join(got, "\n") != strings.Join(want, "\n") {
							t.Errorf("%s: %s has %q; want %q", when, what, got, want)
						}
					}
				}
				if r := s.install(t, more...); r.stderr != "" {
					t.Errorf("the install said %q", r.stderr)
				}
				check("an install")

				// Without root the update reads the lines back by the same rule, also from a file that has more of them.
				s.remove(t, "root")
				s.write(t, "install/host.lines", s.read("install/host.lines")+"security seccomp=unconfined\n", 0o600)
				if r := s.run(t, s.script, append([]string{"--image", image, "--dir", s.at("install")}, more...)...); r.code != 0 || r.stderr != "" {
					t.Errorf("the update ended with %d: %s", r.code, r.stderr)
				}
				s.write(t, "install/host.lines", strings.TrimSuffix(s.read("install/host.lines"), "security seccomp=unconfined\n"), 0o600)
				check("an update without root")
			})
		}
	}
}

// What a docker run of the container gets, both compose files say in their own form, and nothing else. A volume that only
// one of them has would lose what is in it when the container is made the other way.
func TestRunOptionsAreThoseOfCompose(t *testing.T) {
	home, dir := workspace(t)
	if r := hostShell(t, home, "", false, "--dry-run", "--image", image, "--dir", dir, "--router-url", router, "--enroll-code", enrollCode); r.code != 0 {
		t.Fatalf("install: %s", r.stderr)
	}
	cmd := exec.Command("sh", "-c", `. "$1"; volume=lunafold-data; lf_run_options`, "sh", installScript)
	cmd.Env = append(cmd.Environ(), "LUNAFOLD_INSTALL_DEFER=1")
	r := execute(t, cmd, "")
	words := strings.Split(strings.TrimSuffix(r.stdout, "\n"), "\n")
	if r.code != 0 || len(words)%2 != 0 {
		t.Fatalf("exit %d, %q, stderr %q", r.code, words, r.stderr)
	}
	var volumes, names, stop, limits, driver, options string
	for i := 0; i < len(words); i += 2 {
		value := words[i+1]
		key, set, _ := strings.Cut(value, "=")
		switch words[i] {
		case "-v":
			name, _, _ := strings.Cut(value, ":")
			volumes += "      - " + value + "\n"
			names += "  " + name + ":\n    name: " + name + "\n"
		case "--stop-timeout":
			stop += "    stop_grace_period: " + value + "s\n"
		case "--ulimit":
			limits += "      " + key + ": " + set + "\n"
		case "--log-driver":
			driver += "      driver: " + value + "\n"
		case "--log-opt":
			if key == "max-file" { // a number, which compose wants as a text
				set = `"` + set + `"`
			}
			options += "        " + key + ": " + set + "\n"
		default:
			t.Fatalf("how does compose.yaml say %s %s?", words[i], value)
		}
	}
	want := "    volumes:\n" + volumes + stop + "    ulimits:\n" + limits + "    logging:\n" + driver + "      options:\n" + options + "volumes:\n" + names
	for _, file := range []string{filepath.Join(deployDir, "compose.yaml"), filepath.Join(dir, "compose.yaml")} {
		if _, got, _ := strings.Cut(readFile(t, file), "    env_file: ./machine.env\n"); got != want {
			t.Errorf("%s has\n%s\nand docker run\n%s", file, got, want)
		}
	}
}
