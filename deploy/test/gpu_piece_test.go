package deploytest

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// The host piece 20-gpu.sh (contracts/machine.md §7.9) through the real install.sh, on the server of gpu_luna_test.go.

// mine reports whether case i of a long list runs here. The three containers of TestGPUOnUbuntu share the list, so each
// case runs on one release; any other computer runs one of every `few`.
func mine(i, few int) bool {
	if n := slices.Index([]string{"22.04", "24.04", "26.04"}, os.Getenv("GPU_TEST_INSIDE")); n >= 0 {
		return i%3 == n
	}
	return i%few == 0
}

// Every server of gpu_test.go from its install to its uninstall: Lunafold runs at once, the unit says what gpu.sh says,
// there is one restart at most, an update keeps the card from its first start, and Lunafold runs at each step.
func TestGPUPieceOutcomes(t *testing.T) {
	for i, c := range gpuCases() {
		if !mine(i, 6) {
			continue
		}
		t.Run(strings.ReplaceAll(c.name, "/", " "), func(t *testing.T) {
			t.Parallel()
			var kind string
			s := newLunaServer(t, c.plans, func(s *gpuServer) {
				if c.edit != nil {
					c.edit(s)
				}
				if kind = s.Docker.Kind; kind == "down" || kind == "hangs" {
					s.Docker.Kind = "" // Lunafold's install needs a Docker that answers; it goes away after it
				}
				s.Docker.Running = slices.DeleteFunc(s.Docker.Running, func(name string) bool { return name == "lunafold-machine" })
			})
			if kind == "none" || kind == "podman" {
				t.Skip("no Docker, no Lunafold")
			}
			s.installs(t, "--gpu")
			if c.look.state == "none" {
				if b := s.Luna.Box; b.State.Status != "running" || len(b.Mounts) > 0 {
					t.Errorf("the container is %+v", b)
				}
				if s.report(t) != nil || s.Luna.Enabled || s.kept("gpu.hold") || s.kept("control") {
					t.Error("the piece did something on a server without a GPU")
				}
				return
			}
			s.up(t, false, 1)
			away := kind == "down" || kind == "hangs"
			if away {
				s.change(func(s *gpuServer) { s.Docker.Kind = kind })
			}
			s.unitRuns(t)
			want := c.setup
			got := s.report(t)
			if got["state"] != want.state || got["reason"] != want.reason || got["restart"] != want.restart && want.state == "restart" {
				t.Fatalf("the state is %v, want %+v", got, want)
			}
			if want.state == "restart" {
				if want.restart == "now" && !s.helperAsks(t) {
					t.Error("the helper may not restart it")
				}
				s.runs(t, false, 1)
				s.restart()
				s.unitRuns(t)
				if got = s.report(t); got["state"] == "restart" {
					t.Fatalf("a second restart: %v", got)
				}
			}
			if away { // the start of Docker runs the unit again
				s.change(func(s *gpuServer) { s.Docker.Kind = "" })
				s.unitRuns(t)
				got = s.says(t, "ready")
			}
			card, made := got["state"] == "ready", s.Luna.Made
			s.runs(t, card, made)
			if card && made != 2 {
				t.Errorf("the container was made %d times", made)
			}

			// An update without a word of the owner's.
			s.change(func(s *gpuServer) { s.Did = nil })
			s.updates(t, lunaImage2)
			s.up(t, card, made+1)
			s.unitRuns(t)
			made++
			s.runs(t, card, made)
			if s.Luna.Box.Config.Image != lunaImage2 {
				t.Errorf("the container has the image %s", s.Luna.Box.Config.Image)
			}
			line, reason := got["line"], got["reason"]
			if reason == "in_use" { // nobody looked for that again
				line, reason = strings.TrimSuffix(line, " Other programs use it now."), ""
			}
			if now := s.report(t); now["state"] != got["state"] || now["reason"] != reason || card && (now["line"] != line || len(s.Did) > 0) {
				t.Errorf("after the update it says %v and changed %q; before %v", now, s.Did, got)
			}

			r := s.removes(t)
			if _, err := os.Stat(s.root(lunaHome)); err == nil || s.Luna.Enabled {
				t.Error("the unit or its files are left")
			}
			if left, _ := filepath.Glob(s.root("etc/systemd/system/lunafold*")); len(left) > 0 {
				t.Errorf("left: %v", left)
			}
			_, err := os.Stat(s.root("var/lib/lunafold/gpu/changes.txt"))
			if said := strings.Contains(r.stdout, "/lunafold/gpu/changes.txt\n"); said != (err == nil) {
				t.Errorf("changes.txt is there: %v; it says %q", err == nil, r.stdout)
			}
		})
	}
}

// Who said yes to NVIDIA's license, and for how long it counts (machine.md §7.9).
func TestGPUPieceAsksForTheDriver(t *testing.T) {
	const line = "Found on build-box: NVIDIA L4. Lunafold installs NVIDIA's driver from Ubuntu"
	terminal := func(s *gpuServer) { must(os.WriteFile(s.file("terminal"), nil, 0o644)) }
	for _, c := range []struct {
		name     string
		edit     func(*gpuServer)
		at       func(*gpuServer)
		options  []string
		state    string
		says     string // in the install's words
		card     bool
		packages string // the package that is there then
	}{
		{"--gpu", nil, nil, []string{"--gpu"}, "ready", line, true, "nvidia-utils-580-server"},
		{"a terminal", nil, terminal, nil, "ready", line, true, "nvidia-utils-580-server"},
		{"nobody", nil, nil, nil, "off not_agreed", "Nothing is installed for it without your yes: --gpu says it.", false, ""},
		{"--no-gpu", nil, nil, []string{"--no-gpu"}, "off turned_off", "", false, ""},
		{"--no-gpu at a terminal", nil, terminal, []string{"--no-gpu"}, "off turned_off", "", false, ""},
		{"nobody, and only the toolkit is missing", withDriver, nil, nil, "ready", "Its driver works. Lunafold adds NVIDIA's Container Toolkit", true, "nvidia-container-toolkit"},
		{"nobody, and nothing is missing", func(s *gpuServer) { withDriver(s); withToolkit(s) }, nil, nil, "ready", "Its driver works. Lunafold tries it in a container.", true, ""},
		{"--no-gpu, and nothing is missing", func(s *gpuServer) { withDriver(s); withToolkit(s) }, nil, []string{"--no-gpu"}, "off turned_off", "", false, ""},
		{"nobody, and somebody's driver does not answer", func(s *gpuServer) { withDriver(s); s.SMI = smiNotLoaded }, nil, nil, "unavailable driver_broken", "that is there", false, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newLunaServer(t, "noble-virtual-new", c.edit)
			if c.at != nil {
				c.at(s)
			}
			packages := len(s.Packages)
			check := func(r result, says string) {
				t.Helper()
				said := strings.Join(strings.Fields(strings.SplitN(r.stdout, "Logs: ", 2)[1]), " ")
				if says == "" && strings.Contains(said, "build-box") || !strings.Contains(said, says) {
					t.Errorf("the install says %q, want %q", said, says)
				}
				s.unitRuns(t)
				s.runs(t, c.card, -1)
				s.says(t, c.state)
				if _, there := s.Packages[c.packages]; c.packages == "" && len(s.Packages) != packages || c.packages != "" && !there {
					t.Errorf("%d packages were there, and now %d", packages, len(s.Packages))
				}
			}
			check(s.installs(t, c.options...), c.says)
			// It counts for the next update, without the terminal and without the option.
			_ = os.Remove(s.file("terminal"))
			says := c.says
			if c.card {
				says = "" // the card is there from the first start
			}
			check(s.installs(t), says)
		})
	}

	t.Run("no, later yes, later no", func(t *testing.T) {
		t.Parallel()
		s := newLunaServer(t, "noble-virtual-new", nil)
		for i, c := range []struct{ option, state string }{{"--no-gpu", "off turned_off"}, {"--gpu", "ready"}, {"--no-gpu", "off turned_off"}, {"", "off turned_off"}, {"--gpu", "ready"}} {
			var options []string
			if c.option != "" {
				options = []string{c.option}
			}
			s.installs(t, options...)
			s.unitRuns(t)
			got := s.says(t, c.state)
			s.runs(t, c.state == "ready", -1)
			if c.state != "ready" && got["line"] != "Found on build-box: NVIDIA L4. Lunafold leaves it alone, as you asked." {
				t.Errorf("%d: it says %s", i, got["line"])
			}
		}
	})
}

// Where the piece has nothing to do, it leaves nothing.
func TestGPUPieceStaysAway(t *testing.T) {
	t.Run("without systemd", func(t *testing.T) {
		t.Parallel()
		s := newLunaServer(t, "noble-virtual-new", nil)
		must(os.RemoveAll(s.root("run/systemd")))
		s.installs(t, "--gpu")
		if b := s.Luna.Box; b == nil || b.State.Status != "running" || len(b.Mounts) > 0 || s.kept("gpu.hold") || s.kept("control") {
			t.Errorf("the container is %+v", b)
		}
	})
	t.Run("a container called gpu", func(t *testing.T) {
		t.Parallel()
		s := newLunaServer(t, "noble-virtual-new", nil)
		must(os.MkdirAll(s.root("var/lib/lunafold/gpu/pieces"), 0o700))
		for _, name := range []string{"20-gpu.sh", "gpu-unit.sh", "gpu.sh"} {
			must(os.Link(s.file("image/"+name), s.root("var/lib/lunafold/gpu/pieces/"+name)))
		}
		before := s.snapshot()
		for _, verb := range []string{"before", "after", "remove"} {
			if r := execute(t, s.command("sh", s.root("var/lib/lunafold/gpu/pieces/20-gpu.sh"), verb, "--name", "gpu", "--gpu"), ""); r.code != 0 || r.stdout+r.stderr != "" {
				t.Errorf("%s: %+v", verb, r)
			}
		}
		if changed := changedFiles(before, s.snapshot()); len(changed) > 0 {
			t.Errorf("it changed %v", changed)
		}
	})
	t.Run("no name", func(t *testing.T) {
		t.Parallel()
		s := newLunaServer(t, "noble-virtual-new", nil)
		s.installs(t, "--gpu")
		s.unitRuns(t)
		before := s.snapshot()
		for _, name := range []string{"", ".", "..", "-x", "a/b", "A"} {
			for script, verbs := range map[string][]string{"20-gpu.sh": {"before", "after", "remove", "else"}, "gpu-unit.sh": {"run", "restarts"}} {
				for _, verb := range verbs {
					if r := execute(t, s.command("sh", s.root(lunaHome+"/pieces/"+script), verb, "--name", name), ""); r.code != 2 {
						t.Errorf("%s %s %q ended with %d", script, verb, name, r.code)
					}
				}
			}
		}
		if changed := changedFiles(before, s.snapshot()); len(changed) > 0 {
			t.Errorf("it changed %v", changed)
		}
	})
	// A card that somebody took out: the unit is there, and takes back what it said.
	t.Run("the card is gone at an update", func(t *testing.T) {
		t.Parallel()
		s := ready(t, "noble-virtual-new")
		s.change((*gpuServer).withoutCard)
		s.installs(t)
		s.unitRuns(t)
		s.runs(t, false, 3)
		if got := s.report(t); got != nil {
			t.Errorf("it says %v", got)
		}
	})
}

// An install looks at the card once. One that is dead costs it the time limit of that look, and then the container goes on
// without the card.
func TestGPUPieceLooksOnce(t *testing.T) {
	for smi, says := range map[string]string{"": "", "dead": "nvidia-smi did not answer within 60 seconds."} {
		t.Run("nvidia-smi "+smi, func(t *testing.T) {
			t.Parallel()
			s := ready(t, "noble-virtual-new")
			s.change(func(s *gpuServer) { s.SMI = smi })
			before := len(readFile(t, s.file("calls.log")))
			r := s.installs(t)
			if n := strings.Count(readFile(t, s.file("calls.log"))[before:], "\nnvidia-smi "); n != 1 {
				t.Errorf("the install asked nvidia-smi %d times", n)
			}
			if said := strings.Join(strings.Fields(r.stdout), " "); !strings.Contains(said, says) {
				t.Errorf("the install says %s", said)
			}
			s.up(t, smi == "", 3)
		})
	}
}

// While an install is at work on the container the unit leaves it alone, also when that install was cut off: for
// hostPieceTimeoutS, or until the server starts again.
func TestGPUPieceHoldsTheUnit(t *testing.T) {
	for name, c := range map[string]struct {
		boot  string
		after int
	}{"this start of the server": {currentBoot, 900}, "another one": {"0-0", 0}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := installed(t, "noble-virtual-new", nil, nil)
			now := strings.TrimSpace(execute(t, s.command("sh", "-c", "date +%s"), "").stdout)
			s.write(lunaHome+"/gpu.hold", now+" "+c.boot+"\n")
			s.quickenUnit(t, "gpuQuietEveryS=100")
			s.unitRuns(t)
			s.up(t, true, 2)
			s.says(t, "ready")
			if s.Clock < c.after || s.Clock > c.after+100 {
				t.Errorf("the container was made again after %d s, want %d", s.Clock, c.after)
			}
		})
	}
}

// quickenUnit gives the unit that is on the server other numbers.
func (s *gpuServer) quickenUnit(t *testing.T, numbers ...string) {
	t.Helper()
	s.quicken(t, "gpu-unit.sh", numbers...)
	must(os.WriteFile(s.root(lunaHome+"/pieces/gpu-unit.sh"), []byte(readFile(t, s.file("image/gpu-unit.sh"))), 0o600))
}

// An install and the unit at once, again and again: whoever comes first, the container is there and has the card at the
// end, and nobody takes it away under the other's hands.
func TestGPUPieceAndUnitAtOnce(t *testing.T) {
	t.Parallel()
	s := ready(t, "noble-virtual-new")
	for i := range 6 {
		s.change(func(s *gpuServer) { s.Clock += 7200 })
		if i%2 == 0 { // the unit has to make the container again
			s.write(lunaHome+"/gpu.asked", "")
			s.change(func(s *gpuServer) { s.Luna.Box.HostConfig.DeviceRequests = nil })
		}
		var both sync.WaitGroup
		unit := s.unitCommand(t)
		both.Go(func() { must(unit.Run()) })
		s.installs2(t)
		both.Wait()
		s.unitRuns(t) // the start that `after` asked for
		s.runs(t, true, -1)
		s.says(t, "ready")
	}
}

// installs2 is an install beside something else that uses the server's memory.
func (s *gpuServer) installs2(t *testing.T) {
	t.Helper()
	if r := execute(t, s.installCommand(gpuImage), ""); r.code != 0 {
		t.Errorf("the install ended with %d: %s%s", r.code, r.stdout, r.stderr)
	}
}

// The power goes, or only the program, before or after each different call of an install and of the unit. The next start
// of the server, or the same install once more, puts it right: the container is up, with the card, and nobody restarts
// the server a second time.
func TestGPUPieceCutAnywhere(t *testing.T) {
	for _, plans := range []string{"noble-virtual-new", "noble-virtual-old"} {
		t.Run(plans, func(t *testing.T) {
			whole := newLunaServer(t, plans, nil)
			whole.installs(t, "--gpu")
			half := whole.Calls
			whole.unitRuns(t)
			calls := strings.Split(strings.TrimSpace(readFile(t, whole.file("calls.log"))), "\n")
			different, n := map[string]bool{}, 0
			for i, line := range calls {
				key := line + strconv.FormatBool(i < half)
				if different[key] {
					continue
				}
				different[key] = true
				if n++; !mine(n, 18) {
					continue
				}
				power := n%2 == 0
				cuts := []int{i + 1, -i - 1}
				if strings.HasPrefix(line, "flock ") { // the real one takes the stand-in's place, which so has no end
					cuts = cuts[:1]
				}
				for _, cut := range cuts {
					t.Run(strconv.Itoa(cut), func(t *testing.T) {
						t.Parallel()
						s := newLunaServer(t, plans, func(s *gpuServer) { s.CutAt = cut })
						_ = s.installCommand(gpuImage, "--gpu").Run()
						if i >= half {
							_ = s.unitCommand(t).Run()
						}
						s.read()
						if s.CutAt != 0 {
							t.Fatalf("nothing was cut at %q (%d calls of %d)", line, s.Calls, len(calls))
						}
						if power {
							s.restart()
							if s.Luna.Enabled {
								s.unitRuns(t)
							}
						}
						if i < half || !s.Luna.Enabled { // whoever installs does it again
							s.installs(t, "--gpu")
						}
						s.unitRuns(t)
						for range 2 {
							if got := s.report(t); got["state"] == "restart" {
								s.up(t, false, -1)
								s.restart()
								s.unitRuns(t)
							}
						}
						s.says(t, "ready")
						s.runs(t, true, -1)
						if t.Failed() {
							t.Logf("cut at %s\n%s", line, readFile(t, s.file("calls.log")))
						}
					})
				}
			}
		})
	}
}

// The text of the unit is what the contract says, and it is written once.
func TestGPUPieceUnitFile(t *testing.T) {
	t.Parallel()
	s := ready(t, "noble-virtual-new")
	file := s.root("etc/systemd/system/" + lunaUnit)
	text := readFile(t, file)
	wantLines(t, "the unit", text, "After=docker.service", "Type=simple", "KillMode=process", "TimeoutStopSec=930", "WantedBy=multi-user.target docker.service",
		"ExecStart=/bin/sh "+s.root(lunaHome)+"/pieces/gpu-unit.sh run --name lunafold-machine")
	info, err := os.Stat(file)
	must(err)
	s.installs(t)
	if again, err := os.Stat(file); err != nil || !os.SameFile(info, again) || mode(t, file) != 0o644 {
		t.Errorf("the unit was written again (%v)", err)
	}
	for name, want := range map[string]os.FileMode{"": 0o700, "gpu.mode": 0o600, "gpu.state": 0o600, "control/gpu": 0o600} {
		if got := mode(t, filepath.Join(s.root(lunaHome), name)); got != want {
			t.Errorf("%s has the mode %o", name, got)
		}
	}
}
