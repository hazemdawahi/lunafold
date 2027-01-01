package deploytest

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The work of an add on the stand-in server of check_test.go (contracts/machine.md §6.1 and §6.4): Docker, the image, the
// files and the start, also when it is cut off, when two come at once, and when a step fails.

// addProgram runs one of the two programs of the stand-in server that no shell can be, when this test was started as it:
// setsid, which no Mac has, and download, which goes on until its file is gone and takes Ctrl-C back as Docker's do.
func addProgram(name string, args []string) {
	switch name {
	case "setsid":
		path, err := exec.LookPath(args[0])
		must(err)
		_, err = syscall.Setsid()
		must(err)
		must(syscall.Exec(path, args, os.Environ()))
	case "download":
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, os.Interrupt)
		for has("", args[0]) {
			select {
			case <-stop:
				fmt.Fprintln(os.Stderr, "context canceled")
				os.Exit(1)
			case <-time.After(10 * time.Millisecond):
			}
		}
		os.Exit(0)
	}
}

// started puts a program of addProgram on the server.
func (s *server) started(name string) {
	s.t.Helper()
	if err := os.Symlink(self(), s.bin(name)); err != nil {
		s.t.Fatal(err)
	}
}

// installed checks a server after an add that worked: one container with this image and these settings, its files with
// their rights, nothing half written, and no secret but in machine.env and in the container.
func (s *server) installed(t *testing.T, env string) {
	t.Helper()
	container := "server/docker/containers/lunafold-machine/"
	if all, _ := os.ReadDir(filepath.Join(s.root, "server/docker/containers")); len(all) != 1 || s.read(container+"status") != "running\n" ||
		s.read(container+"image") != image+"\n" || !strings.HasPrefix(s.read(container+"env"), env) {
		t.Errorf("%d containers; this one is %s, with %s and\n%s", len(all), s.read(container+"status"), s.read(container+"image"), s.read(container+"env"))
	}
	if got := s.read("home/.lunafold/machine.env"); got != env {
		t.Errorf("machine.env has\n%s\ninstead of\n%s", got, env)
	}
	for name, want := range map[string]os.FileMode{"": 0o700, "machine.env": 0o600, "compose.yaml": 0o600, "install.log": 0o600} {
		if got := mode(t, filepath.Join(s.dir(), name)); got != want {
			t.Errorf("%s/%s has the mode %o", s.dir(), name, got)
		}
	}
	files, err := os.ReadDir(s.dir())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range files {
		names = append(names, f.Name())
	}
	if want := []string{"compose.yaml", "install.lock", "install.log", "machine.env"}; !slices.Equal(names, want) {
		t.Errorf("%s has %q", s.dir(), names)
	}
	// Beside what a pasted line made here, until the hub let the server in.
	if left, _ := os.ReadDir(filepath.Join(s.dir(), "install.lock")); len(left) > 1 || len(left) == 1 && left[0].Name() != "made" {
		t.Errorf("the lock still holds %v", left)
	}
	for _, v := range volumes("lunafold-data") {
		if _, err := os.Stat(filepath.Join(s.root, "server/docker/volumes", v)); err != nil {
			t.Errorf("no volume %s", v)
		}
	}
	s.keepsSecrets(t)
}

// keepsSecrets checks that no program that install.sh started had a secret in its arguments or in its environment, and
// that the log has none.
func (s *server) keepsSecrets(t *testing.T) {
	t.Helper()
	for _, file := range []string{"server.calls", "server.environments", "home/.lunafold/install.log"} {
		for _, secret := range append(slices.Clone(secrets), "lfe_") {
			if strings.Contains(s.read(file), secret) {
				t.Errorf("%s has a secret", file)
			}
		}
	}
}

// machineEnv is the machine.env of an add with this hub and this code, and with these lines more.
func machineEnv(more ...string) string {
	return envLines(append([]string{"LUNAFOLD_ROUTER_URL=" + router, "LUNAFOLD_ENROLL_CODE=" + enrollCode}, append(more,
		"LUNAFOLD_PROVIDER=own", "LUNAFOLD_IDLE_EXIT=0", "LUNAFOLD_HOST_NAME="+addHost)...)...)
}

func (s *server) count(name string) int { return strings.Count(s.read(name), "x") }

// aptCalls are the calls of apt-get, without those through sudo, which repeat them.
func (s *server) aptCalls() []string {
	return regexp.MustCompile(`(?m)^apt-get .*$`).FindAllString(s.calls(), -1)
}

func has(dir, name string) bool {
	_, err := os.Lstat(filepath.Join(dir, name))
	return err == nil
}

// Docker comes from the system's own packages, which the contract lists for each release, as root or through sudo. First
// the lists, then a plan, then the install, which asks nothing and restarts no other service. Then Docker starts, now and
// at every boot, and nobody joins the docker group.
func TestAddInstallsDocker(t *testing.T) {
	packages := map[string][]string{
		"Ubuntu 22.04": {"docker.io=29.1.3-0ubuntu3~22.04.2", "docker-compose-v2=2.40.3+ds1-0ubuntu1~22.04.1", "docker-compose=1.29.2-1"},
		"Ubuntu 24.04": {"docker.io=29.1.3-0ubuntu3~24.04.2", "docker-compose-v2=2.40.3+ds1-0ubuntu1~24.04.1", "docker-compose=1.29.2-6ubuntu1"},
		"Ubuntu 26.04": {"docker.io=29.1.3-0ubuntu4", "docker-compose-v2=2.40.3+ds1-0ubuntu1"},
		"Debian 12":    {"docker.io=20.10.24+dfsg1-1+deb12u1+b6", "docker-compose=1.29.2-3"},
		"Debian 13":    {"docker.io=26.1.5+dfsg1-9+deb13u1+b1", "docker-cli=26.1.5+dfsg1-9+deb13u1+b1", "docker-compose=2.26.1-4"},
	}
	want := map[string][]string{}
	for _, row := range contractTable(t, "6.4", "System", "Packages") {
		// "Ubuntu 22.04, 24.04 and 26.04" is three systems.
		name, releases, _ := strings.Cut(row[0], " ")
		for _, release := range regexp.MustCompile(`[0-9.]+`).FindAllString(releases, -1) {
			want[name+" "+release] = inBackticks(row[1])
		}
	}
	if len(want) != len(packages) {
		t.Fatalf("the contract has %d systems and this test %d", len(want), len(packages))
	}
	eachShell(t, func(t *testing.T, sh addShell) {
		each(t, packages, func(t *testing.T, system string, list []string) {
			for _, user := range []string{"root", "sudo"} {
				s := newServer(t, sh)
				s.noDocker()
				s.packages(list...)
				name, version, _ := strings.Cut(system, " ")
				s.slash("etc/os-release", fmt.Sprintf("NAME=%q\nVERSION_ID=%q\nID=%s\n",
					map[string]string{"Debian": "Debian GNU/Linux", "Ubuntu": "Ubuntu"}[name], version, strings.ToLower(name)))
				if user == "root" {
					s.write("uid", "0\n")
					s.without("bin/sudo")
				}
				for _, group := range []string{"usermod", "gpasswd", "adduser"} {
					if err := os.Symlink(filepath.Join(deployDir, "test/testdata/server/nproc"), s.bin(group)); err != nil {
						t.Fatal(err)
					}
				}
				r := s.report()
				if r.code != 0 || r.stderr != "" || !strings.HasPrefix(r.stdout, "step=look\nstep=docker\n> ") || !strings.HasSuffix(r.stdout, "\noutcome=done\n") {
					t.Fatalf("%s, %s: %+v", system, user, r)
				}
				s.installed(t, machineEnv())
				options := "apt-get -o DPkg::Lock::Timeout=900 "
				install := "--no-install-recommends install docker.io ca-certificates " + strings.Join(want[system][1:], " ")
				install = strings.TrimSpace(install)
				if got, want := s.aptCalls(), []string{options + "-o APT::Update::Error-Mode=any update", "apt-get -s " + install,
					options + "-y -o Dpkg::Options::=--force-confold " + install}; !slices.Equal(got, want) {
					t.Errorf("%s, %s: apt-get ran as\n%s\ninstead of\n%s", system, user, strings.Join(got, "\n"), strings.Join(want, "\n"))
				}
				if umask := s.read("server/apt/umask"); umask != "0022\n" {
					t.Errorf("%s, %s: apt-get ran with the umask %s", system, user, umask)
				}
				if !strings.Contains(s.calls(), "\nsystemctl enable --now --no-block docker\n") {
					t.Errorf("%s, %s: Docker was not enabled", system, user)
				}
				for _, group := range []string{"usermod", "gpasswd", "adduser"} {
					if strings.Contains(s.calls(), "\n"+group) {
						t.Errorf("%s, %s: %s ran", system, user, group)
					}
				}
				for _, v := range []string{"DEBIAN_FRONTEND=[\"']?noninteractive", "NEEDRESTART_SUSPEND=[\"']?1"} {
					if n := len(regexp.MustCompile(v).FindAllString(s.read("server.environments"), -1)); n != 2 {
						t.Errorf("%s, %s: apt-get had %s in %d of its 2 calls that change something", system, user, v, n)
					}
				}
			}
		})
	})
}

// Where systemd does not run, service starts Docker, and with OpenRC rc-update has it start at every boot. Where the kernel
// uses AppArmor and its tool is missing, the package apparmor comes too, and ca-certificates only where it is missing.
// Where docker compose is missing, the container starts with docker run.
func TestAddOnLeanSystems(t *testing.T) {
	eachShell(t, func(t *testing.T, sh addShell) {
		for _, openRC := range []bool{false, true} {
			s := newServer(t, sh)
			s.stoppedDocker()
			s.without("slash/run", "server/docker/socket")
			start := "\nservice docker start\n"
			if openRC {
				if err := os.Symlink("nproc", s.bin("rc-update")); err != nil {
					t.Fatal(err)
				}
				start = "\nrc-update add docker default\nsudo -n service docker start" + start
			}
			if r := s.report(); r.code != 0 || !strings.Contains(s.calls(), start) || strings.Contains(s.calls(), "systemctl") || len(s.aptCalls()) != 0 {
				t.Errorf("without systemd, OpenRC %v: %+v\n%s", openRC, r, s.calls())
			}
			s.installed(t, machineEnv())
		}

		s := newServer(t, sh)
		s.noDocker()
		s.write("dpkg/ca-certificates", "installed")
		if r := s.report(); r.code != 0 || !strings.HasSuffix(s.aptCalls()[2], " install docker.io docker-compose-v2") {
			t.Errorf("with ca-certificates: %+v\n%s", r, s.calls())
		}

		s = newServer(t, sh)
		s.noDocker()
		s.without("bin/apparmor_parser", "server/docker/compose")
		if r := s.report(); r.code != 0 || !strings.HasSuffix(s.aptCalls()[2], " docker.io ca-certificates docker-compose-v2 apparmor") {
			t.Errorf("without apparmor: %+v\n%s", r, s.calls())
		}
		if !strings.Contains(s.calls(), "\ndocker run -d --name lunafold-machine ") {
			t.Errorf("without docker compose:\n%s", s.calls())
		}
		s.installed(t, machineEnv())

		// The lists that are here do.
		s = newServer(t, sh)
		s.noDocker()
		s.write("apt/update_fails", "E: Failed to fetch http://archive.ubuntu.com/ubuntu/dists/noble/InRelease  Temporary failure resolving 'archive.ubuntu.com'\n")
		if r := s.report(); r.code != 0 {
			t.Errorf("without the packages' server: %+v\n%s", r, s.calls())
		}
		s.installed(t, machineEnv())
	})
}

// Docker that answers is never touched, whoever may use it. Where it stands still it is only started.
func TestAddTouchesNoDockerThatWorks(t *testing.T) {
	eachShell(t, func(t *testing.T, sh addShell) {
		for name, prepare := range map[string]func(s *server){
			"through sudo":        func(s *server) {},
			"in the docker group": func(s *server) { s.write("docker/open", "") },
			"root":                func(s *server) { s.write("uid", "0\n") },
		} {
			s := newServer(t, sh)
			prepare(s)
			r := s.report()
			if r.code != 0 || regexp.MustCompile(`(?m)^(apt-get|dpkg|dpkg-query|systemctl enable|service) `).MatchString(s.calls()) || strings.Contains(r.stdout, "step=docker") {
				t.Errorf("%s: %+v\n%s", name, r, s.calls())
			}
			s.installed(t, machineEnv())
		}
		s := newServer(t, sh)
		s.stoppedDocker()
		if r := s.report(); r.code != 0 || !strings.Contains(r.stdout, "step=docker\n") || len(s.aptCalls()) != 0 {
			t.Errorf("a Docker that stands still: %+v\n%s", r, s.calls())
		}
		s.installed(t, machineEnv())

		// Without the owner's agreement nothing is installed or started.
		for name, prepare := range map[string]func(s *server){"docker_missing": (*server).noDocker, "docker_stopped": (*server).stoppedDocker} {
			s := newServer(t, sh)
			prepare(s)
			before := s.snapshot()
			r := s.run(envLines("LUNAFOLD_ROUTER_URL="+router, "LUNAFOLD_ENROLL_CODE="+enrollCode), "--image", image, "--env-stdin", "--report")
			if r.code != 1 || r.stdout != "step=look\noutcome="+name+"\n" {
				t.Errorf("%s: %+v", name, r)
			}
			sameServer(t, before, s.snapshot())
		}
	})
}

// While another package job holds a lock, apt-get is run again: a new server has such a job at its first start.
func TestAddWaitsForAnotherPackageJob(t *testing.T) {
	eachShell(t, func(t *testing.T, sh addShell) {
		s := newServer(t, sh)
		s.noDocker()
		s.write("apt/busy", "3\n")
		if r := s.report(); r.code != 0 || len(s.aptCalls()) != 6 || strings.Count(s.calls(), "\nsleep 5\n") != 3 {
			t.Errorf("%+v\n%s", r, s.calls())
		}
		s.installed(t, machineEnv())
	})
	t.Run("not for ever", func(t *testing.T) {
		t.Parallel()
		s := newServer(t, addShells(t)[0])
		s.noDocker()
		s.write("apt/busy", "9999\n")
		s.number("aptWaitS", "20")
		r := s.report()
		if want := "reason=Could not get lock /var/lib/apt/lists/lock. It is held by process 243 (apt-get)\noutcome=docker_failed\n"; r.code != 1 ||
			!strings.HasSuffix(r.stdout, want) {
			t.Errorf("%s", r.stdout[max(0, len(r.stdout)-400):])
		}
	})
}

// A run that started to work ends with one of the contract's outcomes, with the reason in the words of the program that
// failed. What an older Lunafold has stays as it was: the image comes before the files (contracts/machine.md §6.1).
func TestAddSaysWhatFailed(t *testing.T) {
	const reason = "no space left on device"
	failures := map[string][]struct {
		prepare func(s *server)
		reason  string
	}{
		"docker_conflict": {
			{func(s *server) { s.noDocker(); s.write("dpkg/docker-ce", "installed") }, ""},
			{func(s *server) { s.noDocker(); s.write("dpkg/docker-ce-cli", "installed") }, ""},
			{func(s *server) { s.noDocker(); s.write("dpkg/containerd.io", "installed") }, ""},
			{func(s *server) { s.noDocker(); s.write("dpkg/moby-engine", "installed") }, ""},
			{func(s *server) { s.noDocker(); s.write("apt/removes", "containerd.io") }, ""},
		},
		"docker_failed": {
			{func(s *server) {
				s.noDocker()
				s.write("apt/install_fails", "dpkg: error processing package docker.io (--configure):\n installed docker.io package post-installation script subprocess returned error exit status 1\n"+
					"dpkg: error processing package docker-compose-v2 (--configure):\n dependency problems - leaving unconfigured\n")
			}, "dpkg: error processing package docker.io (--configure): installed docker.io package post-installation script subprocess returned error exit status 1"},
			{func(s *server) {
				s.noDocker()
				s.write("apt/install_fails", "dpkg: error processing archive /var/cache/apt/archives/containerd_2.2.1-0ubuntu1_amd64.deb (--unpack):\n cannot copy extracted data for './usr/bin/containerd' to '/usr/bin/containerd.dpkg-new': failed to write (No space left on device)\n")
			}, "dpkg: error processing archive /var/cache/apt/archives/containerd_2.2.1-0ubun ... rd to /usr/bin/containerd.dpkg-new: failed to write (No space left on device)"},
			{func(s *server) { s.noDocker(); s.packages() }, "Unable to locate package docker.io"},
			{func(s *server) {
				s.noDocker()
				s.packages()
				s.write("apt/update_fails", "E: The repository 'http://archive.ubuntu.com/ubuntu noble Release' does not have a Release file.\n")
			}, "The repository http://archive.ubuntu.com/ubuntu noble Release does not have a Release file"},
		},
		"docker_dead": {
			{func(s *server) { s.stoppedDocker(); s.write("docker/dead", "") }, ""},
			{func(s *server) { s.noDocker(); s.write("docker/dead", "") }, ""},
		},
		"image_failed": {
			{func(s *server) {
				s.write("docker/pull_fails", "failed to register layer: write /usr/lib/x: "+reason+"\n")
			}, "failed to register layer: write /usr/lib/x: " + reason},
			// Docker 29 on a full disk. A line that is too long loses its middle, since the cause stands at its end.
			{func(s *server) {
				s.write("docker/pull_fails", "failed to copy: failed to send write: write /var/lib/containerd/io.containerd.content.v1.content/ingest/"+
					strings.Repeat("0123456789abcdef", 4)+"/data: "+reason+"\n")
			}, "failed to copy: failed to send write: write /var/lib/containerd/io.containerd ... 123456789abcdef0123456789abcdef0123456789abcdef/data: " + reason},
			{func(s *server) {
				s.write("docker/pull_fails", "Error response from daemon: Get \"https://ghcr.io/v2/\": dial tcp: lookup ghcr.io: no such host\n")
			}, "Get https://ghcr.io/v2/: dial tcp: lookup ghcr.io: no such host"},
			{func(s *server) { s.write("docker/pull_fails", "\n") }, "ghcr.io/hazemdawahi/lunafold-machine:0.1.0@sha256:" + strings.Repeat("0123456789abcdef", 4) +
				": Pulling from hazemdawahi/lunafold-machine"},
		},
		"files_failed": {
			{func(s *server) { s.write("full", "mv\n") }, "mv: No space left on device"},
			// Found before anything else, so there is no log either. The reason is the one of this system's mkdir.
			{func(s *server) { s.file("home/.lunafold", "a file") }, "mkdir: "},
		},
		"start_failed": {
			{func(s *server) {
				s.write("docker/start_fails", "Error response from daemon: AppArmor enabled on system but the docker-default profile could not be loaded.\n")
			}, "AppArmor enabled on system but the docker-default profile could not be loaded"},
			{func(s *server) {
				s.without("server/docker/compose")
				s.write("docker/start_fails", "Error response from daemon: failed to create task\n")
			}, "failed to create task"},
			{func(s *server) { s.write("docker/start_status", "restarting\n") }, "lunafold runner: the hub does not answer"},
			// The runner's own log: its last error, and never a line that is none.
			{func(s *server) {
				s.write("docker/start_status", "restarting\n")
				s.write("docker/last_words", `{"time":"2026-12-24T09:24:46Z","level":"ERROR","msg":"mirror paths not created","error":"mkdir /Users: read-only file system"}
{"time":"2026-12-24T09:24:47Z","level":"INFO","msg":"presence.sleeping not acked","code":"unavailable"}
`)
			}, "mkdir /Users: read-only file system"},
			{func(s *server) {
				s.write("docker/start_status", "restarting\n")
				s.write("docker/last_words", `{"time":"2026-12-24T09:24:46Z","level":"ERROR","msg":"file sync did not start","code":"internal"}`+"\n")
			}, "file sync did not start"},
			{func(s *server) {
				s.write("docker/start_status", "restarting\n")
				s.write("docker/last_words", `{"time":"2026-12-24T09:24:47Z","level":"INFO","msg":"presence.sleeping not acked","code":"unavailable"}`+"\n")
			}, "it did not say why"},
			// A reason with a secret in it is none.
			{func(s *server) { s.write("docker/start_fails", "unexpected character in "+enrollCode+"\n") }, "it did not say why"},
		},
	}
	rows := map[string][]string{}
	for _, row := range contractTable(t, "6.3", "Outcome", "When", "Line", "Command") {
		rows[inBackticks(row[0])[0]] = row
	}
	for _, elsewhere := range []string{"done", "sudo_again", "line_over", "refused", "expired", "job_runs", "old_work"} {
		delete(rows, elsewhere)
	}
	eachShell(t, func(t *testing.T, sh addShell) {
		each(t, rows, func(t *testing.T, name string, row []string) {
			if failures[name] == nil {
				t.Error("no server for this outcome")
			}
			for i, f := range failures[name] {
				for _, older := range []bool{false, true} {
					s := newServer(t, sh)
					f.prepare(s)
					noLog := has(s.home, ".lunafold")
					if older && s.read("server/docker/daemon") == "running\n" && !noLog {
						s.lunafold("running", strings.Replace(image, ":0.1.0@", ":0.0.9@", 1), hub, true)
					} else if older {
						continue
					}
					before := s.snapshot()
					r := s.report()
					want := "outcome=" + name + "\n"
					why := f.reason
					if noLog {
						if _, why, _ = strings.Cut(strings.TrimSuffix(r.stdout, "\n"+want), "reason="); !strings.HasPrefix(why, f.reason) {
							t.Errorf("%s: %+v", name, r)
						}
					}
					if why != "" {
						want = "reason=" + why + "\n" + want
					}
					if r.code != 1 || !strings.HasSuffix(r.stdout, "\n"+want) || r.stderr != "" {
						t.Errorf("%s %d for a program: %+v, instead of\n%s", name, i, r, want)
					}
					if why == "" && strings.Contains(r.stdout, "reason=") {
						t.Errorf("%s %d: %s", name, i, r.stdout)
					}
					noSecrets(t, r)
					s.keepsSecrets(t)
					if log := s.read("home/.lunafold/install.log"); !noLog && log != strings.TrimPrefix(r.stdout, "step=look\n") {
						t.Errorf("%s %d: install.log has\n%s\ninstead of\n%s", name, i, log, r.stdout)
					}
					if name == "docker_conflict" && len(s.aptCalls()) > 2 {
						t.Errorf("%s %d: apt-get installed something:\n%s", name, i, s.calls())
					}
					if name != "start_failed" {
						sameServer(t, lunafoldOf(before), lunafoldOf(s.snapshot()))
					}

					// The same on the console.
					reported := s.root
					s = newServer(t, sh)
					f.prepare(s)
					why = strings.ReplaceAll(why, reported, s.root)
					line, command := s.words(row, why)
					r = s.line()
					plain(t, r.stdout, command)
					block := folded("x", line)
					if command != "" {
						block += command + "\n"
					}
					if r.code != 1 || !strings.HasSuffix(r.stdout, "\n"+block) {
						t.Errorf("%s %d: the console does not end with\n%s\nbut shows\n%s", name, i, block, r.stdout)
					}
				}
			}
		})
	})
}

// lunafoldOf is the part of a snapshot that is Lunafold's: its files, without the lock and the log, and its container.
func lunafoldOf(all map[string]string) map[string]string {
	maps.DeleteFunc(all, func(path, _ string) bool {
		return strings.HasPrefix(path, "home/.lunafold/install.") ||
			!strings.HasPrefix(path, "home/.lunafold/") && !strings.HasPrefix(path, "server/docker/containers/")
	})
	return all
}

// Docker's own unit has no limit for its start, so one that hangs there must not hold the add for longer than the
// contract says. Each question that it leaves open counts with its 10 seconds.
func TestAddWaitsForDocker(t *testing.T) {
	eachShell(t, func(t *testing.T, sh addShell) {
		s := newServer(t, sh)
		s.stoppedDocker()
		s.write("docker/start_hangs", "")
		r := s.report()
		if r.code != 1 || r.stdout != "step=look\nstep=docker\noutcome=docker_dead\n" || strings.Count(s.calls(), "\nsleep 2\n") != 5 {
			t.Errorf("%+v\n%s", r, s.calls())
		}
	})
}

// A home that this user cannot write is found before Docker is installed for nothing.
func TestAddWithoutAPlaceForItsFiles(t *testing.T) {
	eachShell(t, func(t *testing.T, sh addShell) {
		for name, prepare := range map[string]func(s *server){
			"a home that is read only": func(s *server) {
				if err := os.Chmod(s.home, 0o500); err != nil {
					t.Fatal(err)
				}
			},
			"no HOME, and nobody knows this user": func(s *server) { s.env = append(s.env, "HOME=") },
		} {
			s := newServer(t, sh)
			s.noDocker()
			prepare(s)
			r := s.report()
			if r.code != 1 || !regexp.MustCompile(`(?s)^step=look\nreason=[^\n]+\noutcome=files_failed\n$`).MatchString(r.stdout) || len(s.aptCalls()) != 0 {
				t.Errorf("%s: %+v", name, r)
			}
		}
	})
}

// An add to a server that is done changes nothing: the container runs on, and no image is downloaded again. The one of
// another code is started anew with it, and an older one with the new image; settings that this add does not give stay.
func TestAddAgain(t *testing.T) {
	eachShell(t, func(t *testing.T, sh addShell) {
		for _, compose := range []bool{true, false} {
			s := newServer(t, sh)
			if !compose {
				s.without("server/docker/compose")
			}
			for i := range 2 {
				if r := s.report(); r.code != 0 || !strings.HasSuffix(r.stdout, "\noutcome=done\n") || s.count("server.starts") != 1 || s.count("server.pulls") != 1 ||
					(i == 1) == strings.Contains(r.stdout, "step=start") {
					t.Errorf("compose %v, add %d: %+v, %d starts, %d downloads", compose, i, r, s.count("server.starts"), s.count("server.pulls"))
				}
			}
			s.installed(t, machineEnv())
			// Another code.
			other := "lfe_" + strings.Repeat("Other", 8) + "_-2"
			if r := s.run(envLines("LUNAFOLD_ROUTER_URL="+router, "LUNAFOLD_ENROLL_CODE="+other), "--image", image, "--env-stdin", "--report"); r.code != 0 ||
				s.count("server.starts") != 2 || s.count("server.pulls") != 1 {
				t.Errorf("another code: %+v, %d starts", r, s.count("server.starts"))
			}
			s.installed(t, strings.Replace(machineEnv(), enrollCode, other, 1))
		}

		s := newServer(t, sh)
		s.lunafold("running", strings.Replace(image, ":0.1.0@", ":0.0.9@", 1), hub, true)
		s.file("home/.lunafold/machine.env", envLines("LUNAFOLD_ROUTER_URL="+router, "LUNAFOLD_ENROLL_CODE="+enrollCode, "ANTHROPIC_API_KEY="+apiKey,
			"LUNAFOLD_AGENT_CREDENTIAL_SET_AT=1797431405000", "LUNAFOLD_PATH_MODE=mirror"))
		if r := s.run("", "--image", image, "--report"); r.code != 0 || !strings.HasSuffix(r.stdout, "\noutcome=done\n") {
			t.Errorf("an older one: %+v", r)
		}
		s.installed(t, envLines("LUNAFOLD_ROUTER_URL="+router, "LUNAFOLD_ENROLL_CODE="+enrollCode, "ANTHROPIC_API_KEY="+apiKey,
			"LUNAFOLD_AGENT_CREDENTIAL_SET_AT=1797431405000", "LUNAFOLD_PROVIDER=own", "LUNAFOLD_IDLE_EXIT=0", "LUNAFOLD_PATH_MODE=mirror", "LUNAFOLD_HOST_NAME="+addHost))

		// A newer one keeps its image, also when it has to start with another code.
		newer := strings.Replace(image, ":0.1.0@", ":0.12.0@", 1)
		s = newServer(t, sh)
		s.lunafold("running", newer, hub, true)
		if r := s.report(); r.code != 0 || s.read("server/docker/containers/lunafold-machine/image") != newer+"\n" || s.count("server.pulls") != 0 ||
			!strings.Contains(s.read("home/.lunafold/compose.yaml"), "    image: "+newer+"\n") {
			t.Errorf("a newer one: %+v\n%s", r, s.read("home/.lunafold/compose.yaml"))
		}

		// One that is connected has nothing to do.
		s = newServer(t, sh)
		looks["connected"](s)
		before := s.snapshot()
		if r := s.report(); r.code != 0 || r.stdout != "step=look\noutcome=connected\n" {
			t.Errorf("a connected one: %+v", r)
		}
		sameServer(t, before, s.snapshot())

		// But another code, or an API key, is for a server that says so too: only a new start hands it over.
		for name, env := range map[string]string{
			"another code": strings.Replace(machineEnv(), enrollCode, "lfe_"+strings.Repeat("Other", 8)+"_-2", 1),
			"an API key":   machineEnv("ANTHROPIC_API_KEY="+apiKey, "LUNAFOLD_AGENT_CREDENTIAL_SET_AT=1797431405000"),
		} {
			for _, stopped := range []bool{false, true} {
				s = newServer(t, sh)
				looks["connected"](s)
				if stopped {
					s.stoppedDocker()
				}
				given, _, _ := strings.Cut(env, "LUNAFOLD_PROVIDER=")
				if r := s.run(given, "--image", image, "--env-stdin", "--report", "--install-docker"); r.code != 0 || !strings.HasSuffix(r.stdout, "\noutcome=done\n") || s.count("server.starts") != 1 {
					t.Errorf("a connected one and %s, Docker stopped %v: %+v", name, stopped, r)
				}
				s.installed(t, env)
			}
		}
	})
}

// This user's docker leads to another machine, by a context or by DOCKER_HOST. Lunafold comes to the server that the owner
// named all the same, and the other one hears nothing.
func TestAddStaysOnThisServer(t *testing.T) {
	eachShell(t, func(t *testing.T, sh addShell) {
		for name, prepare := range map[string]func(s *server){
			"a context":          func(s *server) { s.write("docker/open", ""); s.write("docker/context", "ssh://sam@build.invalid\n") },
			"a context, by sudo": func(s *server) { s.write("docker/context", "tcp://build.invalid:2376\n") },
			"without compose": func(s *server) {
				s.write("docker/context", "tcp://build.invalid:2376\n")
				s.without("server/docker/compose")
			},
			"DOCKER_HOST and TLS": func(s *server) {
				s.write("docker/open", "")
				s.env = []string{"DOCKER_HOST=tcp://build.invalid:2376", "DOCKER_TLS_VERIFY=1"}
			},
			"no Docker of this one": func(s *server) { s.noDocker(); s.write("docker/context", "ssh://sam@build.invalid\n") },
		} {
			s := newServer(t, sh)
			prepare(s)
			if r := s.report(); r.code != 0 || !strings.HasSuffix(r.stdout, "\noutcome=done\n") || has(s.root, "server/elsewhere") {
				t.Errorf("%s: %+v\nand the other machine heard %s", name, r, s.read("server/elsewhere"))
			}
			s.installed(t, machineEnv())
		}
	})
}

// COMPOSE_PROJECT_NAME is there for a stack of the owner's own: in this user's shell, or in /etc/environment, from where
// sudo takes it. Lunafold's container stays a project of its own, so nobody's clean-up takes the other's container.
func TestAddIsAProjectOfItsOwn(t *testing.T) {
	eachShell(t, func(t *testing.T, sh addShell) {
		for _, open := range []bool{true, false} {
			s := newServer(t, sh)
			s.env = []string{"COMPOSE_PROJECT_NAME=shop", "COMPOSE_REMOVE_ORPHANS=1"}
			s.write("environment", "COMPOSE_PROJECT_NAME=shop\n")
			if open {
				s.write("docker/open", "")
			}
			r := s.report()
			if project := s.read("server/docker/containers/lunafold-machine/project"); r.code != 0 || project != "lunafold-machine\n" {
				t.Errorf("for every user %v: %+v, in the project %s", open, r, project)
			}
			if open && strings.Contains(s.read("server.environments"), "COMPOSE_") {
				t.Error("the owner's settings for compose reached a program")
			}
			s.installed(t, machineEnv())
		}
	})
}

// A sign-in at the registry that has ended, or whose helper is not on this server, blocks an image that everybody may
// have: then the image comes without the sign-in.
func TestAddPullsWithoutASignIn(t *testing.T) {
	eachShell(t, func(t *testing.T, sh addShell) {
		for _, says := range []string{
			"error from registry: denied",
			"Error response from daemon: Head \"https://ghcr.io/v2/hazemdawahi/lunafold-machine/manifests/0.1.0\": denied: denied",
			"failed to resolve reference: failed to authorize: failed to fetch oauth token: unexpected status: 403 Forbidden",
			"error getting credentials - err: exec: \"docker-credential-desktop\": executable file not found in $PATH, out: ``",
		} {
			s := newServer(t, sh)
			s.write("docker/login", says+"\n")
			if r := s.report(); r.code != 0 || s.count("server.pulls") != 1 {
				t.Errorf("%s: %+v", says, r)
			}
			s.installed(t, machineEnv())
		}
		// Any other failure is no reason for a second download.
		s := newServer(t, sh)
		s.write("docker/pull_fails", "write /var/lib/docker/tmp/x: no space left on device\n")
		if r := s.report(); r.code != 1 || strings.Count(r.stdout, "Pulling from") != 1 {
			t.Errorf("a full disk: %+v", r)
		}
	})
}

// Only a Docker that answers shows what is on a server. So once Docker was started, an add looks again and stops by the
// same table.
func TestAddLooksAgainAfterDocker(t *testing.T) {
	eachShell(t, func(t *testing.T, sh addShell) {
		each(t, map[string]func(s *server){
			"other_hub":  func(s *server) { s.lunafold("running", image, otherHub, false) },
			"other_user": func(s *server) { s.lunafold("running", image, hub, false) },
			"leftover":   func(s *server) { s.volumes() },
			"connected":  looks["connected"],
		}, func(t *testing.T, outcome string, prepare func(s *server)) {
			s := newServer(t, sh)
			prepare(s)
			s.stoppedDocker()
			containers := s.snapshot()
			r, want := s.report(), "step=look\nstep=docker\n"
			if outcome == "connected" {
				want += "device=dev_0a1b2c3d4e5f6071\n"
			}
			if want += "outcome=" + outcome + "\n"; r.stdout != want || (r.code == 0) != (outcome == "connected") {
				t.Errorf("%s: %+v, want %q", outcome, r, want)
			}
			for path, was := range containers {
				if strings.HasPrefix(path, "server/docker/containers") && s.snapshot()[path] != was {
					t.Errorf("%s: %s changed", outcome, path)
				}
			}
		})
	})
}

// At its end an add tells a program what the runner says of its way into the hub: once this server is connected, once it is
// clear that it will not be, or when the time is over. Only that says whether the hub's server is this one.
func TestAddTellsWhichServerThisIs(t *testing.T) {
	const id = "dev_0a1b2c3d4e5f6071"
	eachShell(t, func(t *testing.T, sh addShell) {
		each(t, map[string][2]string{ // what the runner says, and what the add tells
			"connected":            {"connected - " + id, "who=connected\ndevice=" + id},
			"after a while":        {"nothing\nconnecting - -\nconnecting - -\nconnected - " + id, "who=connected\ndevice=" + id},
			"not online yet":       {"connected - " + id + " no\nconnected - " + id + " no\nconnected - " + id, "who=connected\ndevice=" + id},
			"never online":         {"connected - " + id + " no", "who=connected\ndevice=" + id},
			"refused":              {"connecting - -\nrefused - -", "who=refused\ndevice="},
			"refused, with an id":  {"refused - " + id, "who=refused\ndevice=" + id},
			"over":                 {"expired - -", "who=expired\ndevice="},
			"asks":                 {"asks K7QM -", "who=asks\ndevice="},
			"never":                {"connecting - -", "who=connecting\ndevice="},
			"nothing":              {"nothing", "who=\ndevice="},
			"an image from before": {"old", "who=\ndevice="},
		}, func(t *testing.T, name string, one [2]string) {
			s := newServer(t, sh)
			s.number("serverJoinWaitS", "4")
			s.write("who", one[0]+"\n")
			if r := s.report(); r.code != 0 || !strings.HasSuffix(r.stdout, "\nstep=start\n>  Container lunafold-machine  Started\n"+one[1]+"\noutcome=done\n") {
				t.Errorf("%+v, instead of\n%s", r, one[1])
			}
			if !strings.Contains(s.read("home/.lunafold/install.log"), "\n"+one[1]+"\noutcome=done\n") {
				t.Errorf("install.log has\n%s", s.read("home/.lunafold/install.log"))
			}
		})
	})
}

// The power goes after any change that an add makes, and the next add goes on from what is there: one container in the
// end, whole files and no lock. That also finishes an install of Docker that stopped in the middle.
func TestAddCutOffAnywhere(t *testing.T) {
	eachShell(t, func(t *testing.T, sh addShell) {
		cut := func(t *testing.T, after int) (*server, result) {
			s := newServer(t, sh)
			s.noDocker()
			s.env = []string{fmt.Sprintf("CUT_AFTER=%d", after)}
			r := s.report()
			s.env = nil
			return s, r
		}
		whole, r := cut(t, 1000)
		changes := atoi(t, whole.read("server.changes"))
		if r.code != 0 || changes < 20 {
			t.Fatalf("%d changes without a cut: %+v", changes, r)
		}
		all := map[string]int{}
		for i := range changes {
			all[fmt.Sprint(i+1)] = i + 1
		}
		each(t, all, func(t *testing.T, _ string, after int) {
			s, r := cut(t, after)
			// The last changes are those of the lock, after the outcome.
			if r.code == 0 && !strings.HasSuffix(r.stdout, "\noutcome=done\n") {
				t.Errorf("the add that was cut off: %+v", r)
			}
			s.keepsSecrets(t)
			if r = s.report(); r.code != 0 || !strings.HasSuffix(r.stdout, "\noutcome=done\n") {
				t.Errorf("the next add: %+v\n%s", r, s.calls())
			}
			s.installed(t, machineEnv())
			if n := s.count("server.starts"); n > 2 {
				t.Errorf("%d starts", n)
			}
		})
	})
}

func atoi(t *testing.T, text string) int {
	t.Helper()
	n := 0
	if _, err := fmt.Sscan(text, &n); err != nil {
		t.Fatalf("%q is no number", text)
	}
	return n
}

// Two adds at once are one install. The second starts nothing, tells the lines of the first from its first one, and ends
// as that one does. When the first is killed, the second goes on with the work.
func TestAddTwiceAtOnce(t *testing.T) {
	eachShell(t, func(t *testing.T, sh addShell) {
		s := newServer(t, sh)
		s.noDocker()
		s.write("docker/pull_waits", "")
		results := make(chan result, 3)
		for range cap(results) {
			go func() { results <- s.report() }()
		}
		s.waitFor(t, "home/.lunafold/install.log", "Pulling from")
		s.waitFor(t, "server.calls", "sleep 1\n")
		s.without("server/docker/pull_waits")
		for range cap(results) {
			if r := <-results; r.code != 0 || !strings.HasPrefix(r.stdout, "step=look\nstep=docker\n") || strings.Count(r.stdout, "step=image\n") != 1 ||
				!strings.HasSuffix(r.stdout, "\noutcome=done\n") {
				t.Errorf("%+v", r)
			}
		}
		if s.count("server.starts") != 1 || s.count("server.pulls") != 1 {
			t.Errorf("%d starts and %d downloads", s.count("server.starts"), s.count("server.pulls"))
		}
		s.installed(t, machineEnv())
	})
}

func TestAddTakesOverFromOneThatWasKilled(t *testing.T) {
	eachShell(t, func(t *testing.T, sh addShell) {
		s := newServer(t, sh)
		s.write("docker/pull_waits", "")
		first, second := make(chan result, 1), make(chan result, 1)
		go func() { first <- s.report() }()
		s.waitFor(t, "home/.lunafold/install.log", "Pulling from")
		go func() { second <- s.report() }()
		s.waitFor(t, "server.calls", "sleep 1\n")
		worker, _, _ := strings.Cut(s.read("home/.lunafold/install.lock/process"), " ")
		if err := syscall.Kill(atoi(t, worker), syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		s.without("server/docker/pull_waits")
		if r := <-second; r.code != 0 || !strings.HasPrefix(r.stdout, "step=look\nstep=image\n") || !strings.HasSuffix(r.stdout, "\noutcome=done\n") {
			t.Errorf("the second: %+v", r)
		}
		if r := <-first; r.code != 1 || strings.Contains(r.stdout, "outcome=") {
			t.Errorf("the first: %+v", r)
		}
		s.installed(t, machineEnv())
	})
}

// An add with an API key waits behind one without it. The end of that one is not its end: it goes on with a start of its
// own, which hands the key over.
func TestAddBehindOneWithoutItsKey(t *testing.T) {
	eachShell(t, func(t *testing.T, sh addShell) {
		s := newServer(t, sh)
		s.write("docker/pull_waits", "")
		first, second := make(chan result, 1), make(chan result, 1)
		go func() { first <- s.report() }()
		s.waitFor(t, "home/.lunafold/install.log", "Pulling from")
		given := envLines("LUNAFOLD_ROUTER_URL="+router, "LUNAFOLD_ENROLL_CODE="+enrollCode, "ANTHROPIC_API_KEY="+apiKey, "LUNAFOLD_AGENT_CREDENTIAL_SET_AT=1797431405000")
		go func() { second <- s.run(given, "--image", image, "--env-stdin", "--report", "--install-docker") }()
		s.waitFor(t, "server.calls", "sleep 1\n")
		s.without("server/docker/pull_waits")
		if r := <-first; r.code != 0 || !strings.HasSuffix(r.stdout, "\noutcome=done\n") {
			t.Errorf("the first: %+v", r)
		}
		if r := <-second; r.code != 0 || strings.Count(r.stdout, "outcome=") != 1 || !strings.HasSuffix(r.stdout, "\noutcome=done\n") ||
			s.count("server.starts") != 2 || s.count("server.pulls") != 1 {
			t.Errorf("the second: %+v, %d starts", r, s.count("server.starts"))
		}
		s.installed(t, machineEnv("ANTHROPIC_API_KEY="+apiKey, "LUNAFOLD_AGENT_CREDENTIAL_SET_AT=1797431405000"))
	})
}

// The end of another hub's add is not the end of the one that waited for it.
func TestAddBehindOneOfAnotherHub(t *testing.T) {
	eachShell(t, func(t *testing.T, sh addShell) {
		s := newServer(t, sh)
		s.write("net/https-"+otherHub, "200\n")
		s.write("docker/pull_waits", "")
		first, second := make(chan result, 1), make(chan result, 1)
		go func() {
			first <- s.run(envLines("LUNAFOLD_ROUTER_URL=https://"+otherHub, "LUNAFOLD_ENROLL_CODE="+enrollCode), "--image", image, "--env-stdin", "--report")
		}()
		s.waitFor(t, "home/.lunafold/install.log", "Pulling from")
		go func() { second <- s.report() }()
		s.waitFor(t, "server.calls", "sleep 1\n")
		s.without("server/docker/pull_waits")
		if r := <-first; r.code != 0 || !strings.HasSuffix(r.stdout, "\noutcome=done\n") {
			t.Errorf("the first: %+v", r)
		}
		if r := <-second; r.code != 1 || !strings.HasSuffix(r.stdout, "\noutcome=other_hub\n") || s.count("server.starts") != 1 {
			t.Errorf("the second: %+v", r)
		}
	})
}

// sudo knows its password on that terminal alone. So the sign-in that the add asks for opens there too, once the server is
// in the hub: sudo asks once in all. It is the last thing of the run, and its status is the one of the run.
func TestAddOpensTheSignInWhereSudoAsked(t *testing.T) {
	const password = "opensesame"
	eachShell(t, func(t *testing.T, sh addShell) {
		// As the add from a computer runs it (contracts/machine.md §6.7).
		add := func(s *server) (string, int) {
			s.write("sudo", password+"\n")
			return onTerminal(t, s.command("-c", `sh "$1" --image "$2" --env-stdin --report --install-docker --sign-in claude < "$3"`, "sh", s.script, image, s.settings()),
				"password for sam: ", password+"\n")
		}
		for login, status := range map[string]int{"0": 0, "1": 1, "3": 0} {
			for name, prepare := range map[string]func(s *server){"docker is missing": (*server).noDocker, "docker is there": func(s *server) {}, "connected": looks["connected"]} {
				s := newServer(t, sh)
				s.sessions()
				prepare(s)
				s.write("who", "connected - dev_0a1b2c3d4e5f6071\n")
				s.write("login", login+"\n")
				screen, code := add(s)
				if code != status || strings.Count(screen, "password for sam") != 1 ||
					!regexp.MustCompile(`\r\n(who=connected\r\n)?device=dev_0a1b2c3d4e5f6071\r\noutcome=(done|connected)\r\nsign_in=claude\r\nSIGN-IN SCREEN\r\n$`).MatchString(screen) {
					t.Errorf("%s, sign-in %s: status %d\n%s", name, login, code, screen)
				}
				// What keeps the answer of sudo alive runs beside it, at any moment.
				calls := regexp.MustCompile(`(?m)^(sudo -n -v|sleep 60)\n`).ReplaceAllString(s.calls(), "")
				if !strings.HasSuffix(calls, "\ndocker exec -it lunafold-machine lunafold agent login claude --if-needed\n") {
					t.Errorf("%s: the last calls are not the sign-in:\n%s", name, s.calls())
				}
			}
		}

		for name, prepare := range map[string]func(s *server){
			"not in the hub": func(s *server) { s.write("who", "refused - -\n") },
			"an API key": func(s *server) {
				s.write("who", "connected - dev_0a1b2c3d4e5f6071\n")
				s.file("home/.lunafold/machine.env", envLines("LUNAFOLD_ROUTER_URL="+router, "ANTHROPIC_API_KEY="+apiKey, "LUNAFOLD_AGENT_CREDENTIAL_SET_AT=1797431405000"))
			},
		} {
			s := newServer(t, sh)
			s.sessions()
			prepare(s)
			if screen, code := add(s); code != 0 || !strings.HasSuffix(screen, "\r\noutcome=done\r\n") {
				t.Errorf("%s: status %d\n%s", name, code, screen)
			}
		}

		// Where sudo asked for nothing the add opens the sign-in itself.
		s := newServer(t, sh)
		s.sessions()
		s.write("who", "connected - dev_0a1b2c3d4e5f6071\n")
		if r := s.run("", "--router-url", router, "--enroll-code", enrollCode, "--image", image, "--report", "--sign-in", "claude"); r.code != 0 || !strings.HasSuffix(r.stdout, "\noutcome=done\n") {
			t.Errorf("no password: %+v", r)
		}
	})
}

// settings is a file with the hub and the code, for an install.sh that a line of shell starts.
func (s *server) settings() string {
	s.t.Helper()
	s.file("settings", envLines("LUNAFOLD_ROUTER_URL="+router, "LUNAFOLD_ENROLL_CODE="+enrollCode))
	return filepath.Join(s.root, "settings")
}

// waitFor waits until a file of the server has a text.
func (s *server) waitFor(t *testing.T, file, text string) {
	t.Helper()
	waitUntil(t, func() bool { return strings.Contains(s.read(file), text) }, "%s never had %q", file, text)
}

// finished waits for the end of an add that nobody reads along with. Its lock goes right after the last line of its log.
func (s *server) finished(t *testing.T) {
	t.Helper()
	s.waitFor(t, "home/.lunafold/install.log", "outcome=done\n")
	waitUntil(t, func() bool { return !has(s.dir(), "install.lock/process") }, "the lock stays")
}

func waitUntil(t *testing.T, so func() bool, format string, args ...any) {
	t.Helper()
	for limit := time.Now().Add(30 * time.Second); !so(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(limit) {
			t.Fatalf(format, args...)
		}
	}
}

// A lock whose process has ended counts for nothing, also when another process has its number now, or when it holds
// nothing that makes sense.
func TestAddLocks(t *testing.T) {
	eachShell(t, func(t *testing.T, sh addShell) {
		each(t, map[string]string{"no such process": "999999 123456", "another process": fmt.Sprintf("%d Mon Dec 14 07:00:00 2026", os.Getpid()),
			"nothing": "", "a word": "x", "a blank": " ", "a number": "1", "a path": "../../etc/passwd 1"}, func(t *testing.T, _, lock string) {
			s := newServer(t, sh)
			s.file("home/.lunafold/install.lock/process", lock+"\n")
			s.file("home/.lunafold/install.lock/log", "")
			s.file("home/.lunafold/install.log", "step=image\nreason=an older one\noutcome=image_failed\n")
			if _, values := facts(t, s.check().stdout); values["busy"] != "no" {
				t.Errorf("%q: busy=%s", lock, values["busy"])
			}
			if r := s.report(); r.code != 0 || strings.Contains(r.stdout, "an older one") {
				t.Errorf("%q: %+v", lock, r)
			}
			s.installed(t, machineEnv())
		})
	})
}

// The connection goes while an add works, and the add goes on: it holds nothing of the connection, writes its log to the
// end, and the next add finds everything done.
func TestAddGoesOnWithoutItsCaller(t *testing.T) {
	// What sshd does when the connection ends: the programs get SIGHUP, and its end of the pipe goes.
	const caller = `sh "$1" --image "$2" --env-stdin --report --install-docker < "$3" | {
  while IFS= read -r line; do case $line in *"Pulling from"*) break ;; esac; done
  trap "" HUP
  kill -HUP 0
}`
	eachShell(t, func(t *testing.T, sh addShell) {
		s := newServer(t, sh)
		s.noDocker()
		s.write("docker/pull_waits", "")
		if r := execute(t, s.command("-c", caller, "sh", s.script, image, s.settings()), ""); r.code == 0 || r.stdout != "" {
			t.Fatalf("the add's caller did not go: %+v", r)
		}
		s.without("server/docker/pull_waits")
		s.finished(t)
		if r := s.report(); r.code != 0 || !strings.HasSuffix(r.stdout, "\noutcome=done\n") || s.count("server.starts") != 1 || s.count("server.pulls") != 1 {
			t.Errorf("the next add: %+v, %d starts", r, s.count("server.starts"))
		}
		s.installed(t, machineEnv())
	})
}

// Where sudo wants a password, it asks for it itself, on the terminal and once, and the program that reads along hears
// so right before. install.sh never sees it. When sudo says no, nothing has changed.
func TestAddWithAPasswordForSudo(t *testing.T) {
	const password = "opensesame"
	eachShell(t, func(t *testing.T, sh addShell) {
		each(t, map[string]func(s *server){
			"docker is missing": (*server).noDocker,
			"docker is stopped": (*server).stoppedDocker,
			"docker is there":   func(s *server) {},
		}, func(t *testing.T, name string, prepare func(s *server)) {
			s := newServer(t, sh)
			prepare(s)
			s.write("sudo", password+"\n")
			// As the add from a computer runs it (contracts/machine.md §6.7).
			args := []string{"-c", `sh "$1" --image "$2" --env-stdin --report --install-docker < "$3"`, "sh", s.script, image}
			screen, code := onTerminal(t, s.command(append(args, s.settings())...), "password for sam: ", password+"\n")
			if code != 0 || strings.Count(screen, "password for sam") != 1 || !strings.Contains(screen, "step=look\r\nstep=password\r\n[sudo] password") ||
				!strings.HasSuffix(screen, "\r\noutcome=done\r\n") {
				t.Errorf("%s: status %d\n%s", name, code, screen)
			}
			s.installed(t, machineEnv())
			for _, file := range []string{"server.calls", "server.environments", "home/.lunafold/install.log"} {
				if strings.Contains(s.read(file), password) {
					t.Errorf("%s: %s has the password", name, file)
				}
			}

			s = newServer(t, sh)
			prepare(s)
			s.write("sudo", password+"\n")
			before := s.snapshot()
			screen, code = onTerminal(t, s.command(append(args, s.settings())...), "password for sam: ", "wrong\n")
			if code != 1 || !strings.HasSuffix(screen, "\r\noutcome=no_root\r\n") {
				t.Errorf("%s, a wrong password: status %d\n%s", name, code, screen)
			}
			sameServer(t, before, s.snapshot())

			// Without a terminal sudo cannot ask.
			if r := s.report(); r.code != 1 || r.stdout != "step=look\nstep=password\noutcome=no_root\n" {
				t.Errorf("%s, no terminal: %+v", name, r)
			}
			sameServer(t, before, s.snapshot())

			// A sudo that remembers no answer (timestamp_timeout=0) would ask for each command.
			s.write("sudo.forgets", "")
			before = s.snapshot()
			screen, code = onTerminal(t, s.command(append(args, s.settings())...), "password for sam: ", password+"\n")
			if code != 1 || strings.Count(screen, "password for sam") != 1 || !strings.HasSuffix(screen, "\r\noutcome=sudo_again\r\n") {
				t.Errorf("%s, a sudo that forgets: status %d\n%s", name, code, screen)
			}
			sameServer(t, before, s.snapshot())
		})

		// Which server of the hub this is a look cannot tell there, but the add behind the password does.
		s := newServer(t, sh)
		looks["connected"](s)
		s.write("sudo", password+"\n")
		if _, values := facts(t, s.check().stdout); values["outcome"] != "docker_password" || values["device"] != "" || values["hub_there"] != hub {
			t.Errorf("a look at a connected one: %v", values)
		}
		screen, code := onTerminal(t, s.command("-c", `sh "$1" --image "$2" --report`, "sh", s.script, image), "password for sam: ", password+"\n")
		if code != 0 || !strings.HasSuffix(screen, "\r\ndevice=dev_0a1b2c3d4e5f6071\r\noutcome=connected\r\n") {
			t.Errorf("a connected one: status %d\n%s", code, screen)
		}
	})
}

// The add from a computer sends install.sh and one line after it through ssh (contracts/machine.md §6), where a login may
// print a text of its own before that.
func TestAddOverSSH(t *testing.T) {
	eachShell(t, func(t *testing.T, sh addShell) {
		script := "echo 'Welcome to build-box'\nLUNAFOLD_INSTALL_DEFER=1\n" + readFile(t, installScript) + "\n"
		s := newServer(t, sh)
		s.noDocker()
		r := execute(t, s.command("-s"), script+"lunafold_install --check --router-url '"+router+"' --image '"+image+"'\n")
		_, answer, _ := strings.Cut(r.stdout, "Welcome to build-box\n")
		if keys, values := facts(t, answer); r.code != 0 || keys[0] != "check" || values["outcome"] != "docker_missing" || r.stderr != "" {
			t.Errorf("the look: %+v", r)
		}
		r = execute(t, s.command("-s"), script+"printf '%s\\n' 'LUNAFOLD_ROUTER_URL="+router+"' 'LUNAFOLD_ENROLL_CODE="+enrollCode+
			"' | lunafold_install --image '"+image+"' --env-stdin --report --install-docker\n")
		if r.code != 0 || !strings.HasSuffix(r.stdout, "\noutcome=done\n") || r.stderr != "" {
			t.Errorf("the install: %+v", r)
		}
		noSecrets(t, r)
		s.installed(t, machineEnv())
	})
}
