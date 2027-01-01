package deploytest

import (
	"os"
	"strings"
	"testing"
)

// The piece 10-power.sh (contracts/power.md §6.4) on the server of pieces_test.go: run through install.sh, as on a real
// server.

const pieceDefaultLink = `#  SPDX-License-Identifier: LGPL-2.1-or-later
[Match]
OriginalName=*

[Link]
NamePolicy=keep kernel database onboard slot path
AlternativeNamesPolicy=database onboard slot path mac
MACAddressPolicy=persistent
WakeOnLan=off
`

// pieceHomeFacts are the facts of a computer at home whose network card can wake it as wake says.
func pieceHomeFacts(wake string) string {
	return `{"provider":"home","comesBack":true,"localDisks":"no","model":"ACME \"card\":{\"name\":\"evil\"} Tower","card":{"name":"enp5s0","mac":"02:00:5e:10:00:01",` +
		`"ip":"192.168.1.20/24","wired":true,"wake":"` + wake + `"},"at":1797431405000}`
}

func TestPowerPieceHelper(t *testing.T) {
	for _, shell := range pieceShells() {
		t.Run(shell, func(t *testing.T) {
			t.Parallel()
			s := newPieceServer(t, shell)
			s.write(t, "units/docker.service", "disabled\n", 0o644)
			s.write(t, "units/containerd.service", "masked\n", 0o644)
			s.install(t)
			calls := s.read("calls")
			for _, want := range []string{
				"root docker run --rm --label lunafold.piece=lunafold-machine --entrypoint lunafold --network host --cap-add NET_ADMIN " + image + " runner facts --env --docker-at-boot\n",
				"systemctl enable --quiet docker.service\n",
				"systemctl daemon-reload\nsystemctl enable --quiet lunafold-host-lunafold-machine.path\nsystemctl restart lunafold-host-lunafold-machine.path\nsystemctl is-active --quiet lunafold-host-lunafold-machine.path\n",
			} {
				if !strings.Contains(calls, want) {
					t.Errorf("no call\n%s\nin\n%s", want, calls)
				}
			}
			if s.read("units/containerd.service") != "masked\n" || s.read("units/docker.service") != "enabled\n" {
				t.Error("Docker's services at the next boot are wrong")
			}
			for name, want := range map[string]struct {
				text string
				mode os.FileMode
			}{
				"usr/local/sbin/lunafold-host-lunafold-machine":             {"script", 0o755},
				"etc/systemd/system/lunafold-host-lunafold-machine.path":    {"path", 0o644},
				"etc/systemd/system/lunafold-host-lunafold-machine.service": {"service", 0o644},
			} {
				if got := s.read(name); got != "# "+want.text+" --name lunafold-machine --poweroff yes --restart yes\n" || mode(t, s.at(name)) != want.mode {
					t.Errorf("%s (%o): %q", name, mode(t, s.at(name)), got)
				}
			}
			if got := mode(t, s.at("var/lib/lunafold/lunafold-machine/control")); got != 0o700 {
				t.Errorf("the control folder has the mode %o", got)
			}

			// An update asks for the helper once more, and leaves the folder that the container has mounted.
			s.write(t, "var/lib/lunafold/lunafold-machine/control/mine", "", 0o600)
			s.facts(t, `{"provider":"other","localDisks":"unknown","at":1797431405000}`, "no")
			s.install(t)
			if got := s.read("usr/local/sbin/lunafold-host-lunafold-machine"); !strings.HasSuffix(got, " --poweroff no --restart no\n") {
				t.Errorf("the script after the update: %q", got)
			}
			if _, err := os.Stat(s.at("var/lib/lunafold/lunafold-machine/control/mine")); err != nil {
				t.Error("the update made a new control folder")
			}
			if env := s.read("install/machine.env"); strings.Contains(env, "RESTART") || !strings.Contains(env, "LUNAFOLD_HOST_POWEROFF=no\n") {
				t.Errorf("machine.env:\n%s", env)
			}

			// Docker's start at a boot stays, and the uninstall says so.
			if r := s.uninstall(t); r.stdout != "Docker still starts with this server, as Lunafold set it up.\n" || s.read("units/docker.service") != "enabled\n" {
				t.Errorf("the uninstall said %q, and Docker is %s", r.stdout, s.read("units/docker.service"))
			}
		})
	}
}

// Where the helper cannot stand there is none, nothing half made stays, and the server still says what it is.
func TestPowerPieceWithoutAHelper(t *testing.T) {
	for _, shell := range pieceShells() {
		for how, breakIt := range map[string]func(t *testing.T, s *pieceServer){
			"no systemd": func(t *testing.T, s *pieceServer) { s.remove(t, "run/systemd") },
			"etc cannot be written": func(t *testing.T, s *pieceServer) {
				s.remove(t, "etc/systemd/system")
				s.write(t, "etc/systemd/system", "", 0o444)
			},
			"units cannot be enabled": func(t *testing.T, s *pieceServer) { s.write(t, "etc-read-only", "", 0o644) },
			"the image has no helper": func(t *testing.T, s *pieceServer) { s.write(t, "helper-fail", "", 0o644) },
		} {
			t.Run(shell+"/"+how, func(t *testing.T) {
				t.Parallel()
				s := newPieceServer(t, shell)
				s.install(t)
				breakIt(t, s) // also what stood there before goes
				r := s.install(t)
				if r.stderr != "" {
					t.Errorf("stderr %q", r.stderr)
				}
				env := s.read("install/machine.env")
				if !strings.Contains(env, "LUNAFOLD_HOST_FACTS=") || !strings.Contains(env, "LUNAFOLD_HOST_POWEROFF=no\n") || strings.Contains(env, "RESTART") {
					t.Errorf("machine.env:\n%s", env)
				}
				if strings.Contains(s.read("install/compose.yaml"), "lunafold-host") {
					t.Error("the container has the control folder")
				}
				for _, dir := range []string{"usr/local/sbin", "etc/systemd/system", "var/lib/lunafold/lunafold-machine/control"} {
					if left := s.tree(t, dir); strings.Contains(left, "lunafold-host-") || strings.Contains(left, "control") {
						t.Errorf("there is still\n%s", left)
					}
				}
				if at := strings.Contains(s.read("calls"), "--docker-at-boot"); !at {
					t.Error("the first install did not say that Docker starts at a boot")
				}
				if facts := strings.Split(s.read("calls"), "runner facts --env"); how == "no systemd" && !strings.HasPrefix(facts[len(facts)-1], "\n") {
					t.Errorf("without systemd the piece says that Docker starts at a boot")
				}
			})
		}
		t.Run(shell+"/no facts", func(t *testing.T) {
			t.Parallel()
			s := newPieceServer(t, shell)
			s.write(t, "facts-fail", "", 0o644)
			if r := s.install(t); r.stderr != "install.sh: the step 10-power.sh did not work on this server, so it is left out\n" || strings.Contains(s.read("install/machine.env"), "HOST") {
				t.Errorf("stderr %q, machine.env\n%s", r.stderr, s.read("install/machine.env"))
			}
		})
	}
}

// atHome makes it a computer at home whose network card can wake it as wake says, and does so once it is armed.
func (s *pieceServer) atHome(t *testing.T, wake string) {
	t.Helper()
	s.facts(t, pieceHomeFacts(wake), "wakes:enp5s0")
	armed := s.read("image/facts")
	if wake == "off" {
		s.facts(t, pieceHomeFacts("on"), "wakes:enp5s0")
		armed = s.read("image/facts")
		s.facts(t, pieceHomeFacts("off"), "wakes:enp5s0")
	}
	s.write(t, "image/facts-armed", armed, 0o644)
	s.write(t, "link/99-default.link", pieceDefaultLink, 0o644)
}

func TestPowerPieceAtHome(t *testing.T) {
	const link = "etc/systemd/network/00-lunafold-lunafold-machine.link"
	const want = "[Match]\nMACAddress=02:00:5e:10:00:01\nType=ether\n\n[Link]\nWakeOnLan=magic\nNamePolicy=keep kernel database onboard slot path\n" +
		"AlternativeNamesPolicy=database onboard slot path mac\nMACAddressPolicy=persistent\n"
	home := func(t *testing.T, shell, wake string) *pieceServer {
		s := newPieceServer(t, shell)
		s.atHome(t, wake)
		return s
	}
	for _, shell := range pieceShells() {
		t.Run(shell+"/armed for good", func(t *testing.T) {
			t.Parallel()
			s := home(t, shell, "off")
			s.install(t)
			if strings.Contains(s.read("calls"), "ethtool") || s.read(link) != "" {
				t.Error("without --at-home the card is changed")
			}
			s.install(t, "--at-home")
			_, got, _ := strings.Cut(s.read(link), "\n") // after the line that says who wrote it
			if got != want || mode(t, s.at(link)) != 0o644 {
				t.Errorf("the .link file:\n%s", got)
			}
			if calls := s.read("calls"); strings.LastIndex(calls, "ethtool -s enp5s0 wol g\n") < strings.LastIndex(calls, "udevadm test-builtin") || !strings.Contains(calls, " runner facts --env --docker-at-boot --at-home\n") {
				t.Errorf("the calls:\n%s", calls)
			}
			// What the server says is what it is after that.
			if armed := strings.Split(s.read("image/facts-armed"), "\n")[0]; !strings.Contains(s.read("install/machine.env"), armed+"\n") {
				t.Error("machine.env has the facts from before the card was armed")
			}
			first := s.read(link)
			s.install(t) // the option counts for the updates too
			if s.read(link) != first {
				t.Errorf("an update made\n%s", s.read(link))
			}
			s.uninstall(t)
			if left := s.tree(t, "etc/systemd/network"); strings.Count(left, "\n") != 1 {
				t.Errorf("after the uninstall there is still\n%s", left)
			}
		})
		for how, setup := range map[string]func(t *testing.T, s *pieceServer){
			"no udev": func(t *testing.T, s *pieceServer) {
				s.write(t, "bin/udevadm", "#!/bin/sh\nexit 1\n", 0o755)
			},
			"no file applies": func(t *testing.T, s *pieceServer) { s.remove(t, "link/99-default.link") },
			"an older udev":   func(t *testing.T, s *pieceServer) { s.write(t, "no-type", "", 0o644) },
			"a password in the file": func(t *testing.T, s *pieceServer) {
				s.write(t, "link/10-own.link", "[Link]\nWakeOnLanPassword=x\n", 0o600)
			},
			"more settings beside it": func(t *testing.T, s *pieceServer) {
				if err := os.MkdirAll(s.at("etc/systemd/network/99-default.link.d"), 0o755); err != nil {
					t.Fatal(err)
				}
			},
		} {
			t.Run(shell+"/"+how, func(t *testing.T) {
				t.Parallel()
				s := home(t, shell, "off")
				setup(t, s)
				if r := s.install(t, "--at-home"); r.stderr != "" {
					t.Errorf("stderr %q", r.stderr)
				}
				if s.read(link) != "" || s.read(link+".new") != "" {
					t.Errorf("there is a .link file:\n%s", s.read(link))
				}
				if !strings.Contains(s.read("calls"), "ethtool -s enp5s0 wol g\n") || !strings.Contains(s.read("install/machine.env"), "LUNAFOLD_HOST_POWEROFF=wakes:enp5s0\n") {
					t.Error("the card is not armed until the next boot")
				}
			})
		}
		t.Run(shell+"/a card that cannot", func(t *testing.T) {
			t.Parallel()
			s := home(t, shell, "no")
			const words = "The network card of this server cannot wake it"
			if r := s.install(t, "--at-home"); strings.Count(r.stdout, words) != 1 {
				t.Errorf("the first install said %q", r.stdout)
			}
			if r := s.install(t); strings.Contains(r.stdout, words) {
				t.Errorf("the update said it once more: %q", r.stdout)
			}
			if strings.Contains(s.read("calls"), "ethtool") || s.read(link) != "" {
				t.Error("the card is changed")
			}
		})
	}
}
