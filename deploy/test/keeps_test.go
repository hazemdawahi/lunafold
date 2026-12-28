package deploytest

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// An update deletes nothing of the server's work and ends none of it (contracts/machine.md §6.3): the two stops before
// the container is touched, in an add on the stand-in server of check_test.go and in the run of init on the one of
// pieces_test.go.

const theContainer = "server/docker/containers/lunafold-machine/"

var otherImage = strings.Replace(image, ":0.1.0@", ":0.2.0@", 1)

// aNote is the note of a start (contracts/jobs.md §13.3) in a state. Its command has the words of another one.
func aNote(state string) string {
	return `{"v":1,"jobId":"job_1","command":"echo '\"state\":\"waits\"'","from":{"deviceId":"dev_1"},"askedAt":1,"bootId":"b","state":"` + state + `","movedAt":1}`
}

// jobQuestion is what machine.md §6.3 asks in the container, as Docker hears it.
func jobQuestion(t *testing.T) string {
	t.Helper()
	_, text, _ := strings.Cut(readFile(t, filepath.Join(deployDir, "../contracts/machine.md")), "`sh -c 'pgrep ")
	text, _, found := strings.Cut(text, "'`")
	if !found {
		t.Fatal("machine.md §6.3 has no question for a job")
	}
	return "sh -c pgrep " + text
}

func stopRow(t *testing.T, outcome string) []string {
	t.Helper()
	for _, row := range contractTable(t, "6.3", "Outcome", "When", "Line", "Command") {
		if inBackticks(row[0])[0] == outcome {
			return row
		}
	}
	t.Fatalf("machine.md §6.3 has no %s", outcome)
	return nil
}

// A container without a volume at /work, as the early version made it: nothing changes, and one command saves the folder.
func TestAddLeavesAnEarlyVersionAlone(t *testing.T) {
	row := stopRow(t, "old_work")
	older := strings.Replace(image, ":0.1.0@", ":0.0.9@", 1)
	eachShell(t, func(t *testing.T, sh addShell) {
		each(t, map[string]func(s *server){
			"older":         func(s *server) { s.lunafold("running", older, hub, true) },
			"this version":  func(s *server) { s.lunafold("running", image, hub, true) },
			"stopped":       func(s *server) { s.lunafold("exited", older, hub, true) },
			"root":          func(s *server) { s.lunafold("running", older, hub, true); s.write("uid", "0\n") },
			"with a job":    func(s *server) { s.lunafold("running", older, hub, true); s.file(theContainer+"job", "0\n") },
			"without mount": func(s *server) { s.lunafold("running", older, hub, true); s.file(theContainer+"folders", "") },
		}, func(t *testing.T, name string, prepare func(s *server)) {
			early := func() *server {
				s := newServer(t, sh)
				prepare(s)
				if name != "without mount" {
					s.file(theContainer+"folders", "/data\n/home/luna\n/Users\n")
				}
				s.without("server/docker/volumes/lunafold-work")
				return s
			}
			s := early()
			before := s.snapshot()
			r := s.report()
			if r.code != 1 || r.stderr != "" || !strings.HasSuffix(r.stdout, "\noutcome=old_work\n") || strings.Contains(r.stdout, "step=image") {
				t.Errorf("for a program: %+v", r)
			}
			if s.count("server.pulls")+s.count("server.starts") != 0 || has(s.root, "server/docker/volumes/lunafold-work") {
				t.Errorf("%d downloads, %d starts", s.count("server.pulls"), s.count("server.starts"))
			}
			sameServer(t, lunafoldOf(before), lunafoldOf(s.snapshot()))

			s = early()
			line, command := s.words(row, "")
			r = s.line()
			plain(t, r.stdout, command)
			if want := folded("x", line) + command + "\n"; r.code != 1 || !strings.HasSuffix(r.stdout, "\n"+want) {
				t.Errorf("the console does not end with\n%s\nbut shows\n%s", want, r.stdout)
			}
		})
	})
}

// A job's keeper runs in the container, or the start of one waits there: the image and the files are new, and the container
// goes on until the job ended.
func TestAddLetsAJobEnd(t *testing.T) {
	row := stopRow(t, "job_runs")
	older := strings.Replace(image, ":0.1.0@", ":0.0.9@", 1)
	eachShell(t, func(t *testing.T, sh addShell) {
		type work struct {
			compose bool
			file    string // below the container's folder: job has the status of pgrep, or what Docker says when it could not ask
			text    string
		}
		each(t, map[string]work{
			"compose":                   {true, "job", "0\n"},
			"docker run":                {false, "job", "0\n"},
			"no answer":                 {true, "job", "126\n"},
			"a start waits, compose":    {true, "starts/job_1.json", aNote("waits")},
			"a start waits, docker run": {false, "starts/job_1.json", aNote("waits")},
		}, func(t *testing.T, name string, one work) {
			working := func() *server {
				s := newServer(t, sh)
				if !one.compose {
					s.without("server/docker/compose")
				}
				s.lunafold("running", older, hub, true)
				s.file(theContainer+"starts/job_0.json", aNote("ended"))
				s.file(theContainer+one.file, one.text)
				return s
			}
			s := working()
			container := s.read(theContainer+"status") + s.read(theContainer+"image") + s.read(theContainer+"env")
			for range 2 {
				r := s.report()
				if r.code != 1 || r.stderr != "" || !strings.HasSuffix(r.stdout, "\nstep=start\noutcome=job_runs\n") {
					t.Errorf("for a program: %+v", r)
				}
				if got := s.read(theContainer+"status") + s.read(theContainer+"image") + s.read(theContainer+"env"); got != container || s.count("server.starts") != 0 {
					t.Errorf("%d starts, and the container is\n%s", s.count("server.starts"), got)
				}
			}
			if s.count("server.pulls") != 1 || s.read("home/.lunafold/machine.env") != machineEnv() {
				t.Errorf("%d downloads, and machine.env has\n%s", s.count("server.pulls"), s.read("home/.lunafold/machine.env"))
			}
			// The job has ended: only the start was left.
			s.without(theContainer + one.file)
			if r := s.report(); r.code != 0 || !strings.HasSuffix(r.stdout, "\noutcome=done\n") || s.count("server.pulls") != 1 || s.count("server.starts") != 1 {
				t.Errorf("after the job: %+v, %d downloads, %d starts", r, s.count("server.pulls"), s.count("server.starts"))
			}
			s.installed(t, machineEnv())
			// The next job starts in the new container, and the same add has nothing to do there.
			s.file(theContainer+one.file, one.text)
			if r := s.report(); r.code != 0 || !strings.HasSuffix(r.stdout, "\noutcome=done\n") || s.count("server.starts") != 1 {
				t.Errorf("the same add once more: %+v, %d starts", r, s.count("server.starts"))
			}

			s = working()
			line, command := s.words(row, "")
			r := s.line()
			plain(t, r.stdout, command)
			if want := folded("x", line) + command + "\n"; r.code != 1 || !strings.HasSuffix(r.stdout, "\n"+want) {
				t.Errorf("the console does not end with\n%s\nbut shows\n%s", want, r.stdout)
			}
		})
	})
}

// What stands still has no job, whatever its notes say, and what is paused goes on with its own later. A start that is over
// does not count.
func TestAddKnowsWhatStillRuns(t *testing.T) {
	older := strings.Replace(image, ":0.1.0@", ":0.0.9@", 1)
	eachShell(t, func(t *testing.T, sh addShell) {
		each(t, map[string]struct {
			status, job, note string
			runs              bool
		}{
			"paused":     {"paused", "", "", true},
			"exited":     {"exited", "0\n", "waits", false},
			"created":    {"created", "0\n", "waits", false},
			"restarting": {"restarting", "0\n", "waits", false},
			"dead":       {"dead", "0\n", "waits", false},
			"launching":  {"running", "", "launching", false},
			"started":    {"running", "", "started", false},
			"ended":      {"running", "", "ended", false},
			"nothing":    {"running", "", "", false},
		}, func(t *testing.T, _ string, one struct {
			status, job, note string
			runs              bool
		}) {
			s := newServer(t, sh)
			s.lunafold(one.status, older, hub, true)
			if one.job != "" {
				s.file(theContainer+"job", one.job)
			}
			if one.note != "" {
				s.file(theContainer+"starts/job_1.json", aNote(one.note))
			}
			r := s.report()
			if end, starts := map[bool]string{true: "job_runs", false: "done"}[one.runs], s.count("server.starts"); !strings.HasSuffix(r.stdout, "\noutcome="+end+"\n") ||
				(r.code != 0) != one.runs || (starts == 0) != one.runs || one.runs && s.read(theContainer+"status") != one.status+"\n" {
				t.Errorf("%+v, %d starts, and the container is %s", r, starts, s.read(theContainer+"status"))
			}
		})
	})
}

// asInit runs install.sh on the stand-in server as an install or an update by init does.
func (s *server) asInit(img string) result {
	s.t.Helper()
	return s.run("", "--router-url", router, "--enroll-code", enrollCode, "--image", img)
}

// An update that was cut while compose made the new container leaves that one as <id>_lunafold-machine. The next run gives it
// its name back, so that it starts there, and a job in it is seen by the update after that.
func TestAddGivesTheNameBack(t *testing.T) {
	older := strings.Replace(image, ":0.1.0@", ":0.0.9@", 1)
	const containers, cut = "server/docker/containers", "1f2e3d4c5b6a_lunafold-machine"
	eachShell(t, func(t *testing.T, sh addShell) {
		for mode, update := range map[string]func(s *server, img string) (r result, waits bool){
			"add": func(s *server, img string) (result, bool) {
				r := s.report("--image", img)
				return r, r.code == 1 && strings.HasSuffix(r.stdout, "\noutcome=job_runs\n")
			},
			"init": func(s *server, img string) (result, bool) {
				r := s.asInit(img)
				return r, r.code == 3
			},
		} {
			each(t, map[string][2]string{ // the state of the new container, and of the old one
				mode + ", made and alone":            {"created", ""},
				mode + ", runs and is alone":         {"running", ""},
				mode + ", made beside the old one":   {"created", "running"},
				mode + ", made, the old one stopped": {"created", "exited"},
			}, func(t *testing.T, _ string, states [2]string) {
				s := newServer(t, sh)
				s.lunafold(states[0], image, hub, true)
				if err := os.Rename(filepath.Join(s.root, containers, "lunafold-machine"), filepath.Join(s.root, containers, cut)); err != nil {
					t.Fatal(err)
				}
				if states[1] != "" {
					s.lunafold(states[1], older, hub, true)
				}
				keeps := func(when string) {
					t.Helper()
					all, before := []string{}, s.read(theContainer+"env")
					s.file(theContainer+"job", "0\n")
					r, waits := update(s, otherImage)
					list, _ := os.ReadDir(filepath.Join(s.root, containers))
					for _, one := range list {
						all = append(all, one.Name())
					}
					if !waits || !slices.Equal(all, []string{"lunafold-machine"}) || s.read(theContainer+"env") != before || s.read(theContainer+"image") != image+"\n" {
						t.Errorf("%s: an update while a job runs: %+v\nthe containers are %q", when, r, all)
					}
					s.without(theContainer + "job")
				}
				if states[0] == "running" {
					s.file(containers+"/"+cut+"/job", "0\n")
					if r, waits := update(s, otherImage); !waits || s.count("server.starts") != 0 || s.read(theContainer+"job") == "" {
						t.Errorf("a job runs in it: %+v, %d starts", r, s.count("server.starts"))
					}
					s.without(theContainer + "job")
				}
				if r, _ := update(s, image); r.code != 0 || s.read(theContainer+"status") != "running\n" {
					t.Errorf("the next run: %+v\n%s", r, s.calls())
				}
				keeps("after the next run")
			})
		}
	})
}

// A run of init waits for its turn, and an add for it: two at the same moment would take each other's container away.
func TestAddAndInitWaitForEachOther(t *testing.T) {
	const waits = "install.sh: another setup is at work on this server, so this one waits for it\n"
	add, byInit := func(s *server) result { return s.report() }, func(s *server) result { return s.asInit(image) }
	eachShell(t, func(t *testing.T, sh addShell) {
		each(t, map[string]struct {
			first, second func(s *server) result
			said          int
		}{"init behind an add": {add, byInit, 1}, "an add behind init": {byInit, add, 0}, "init behind init": {byInit, byInit, 1}},
			func(t *testing.T, name string, one struct {
				first, second func(s *server) result
				said          int
			}) {
				s := newServer(t, sh)
				s.write("docker/pull_waits", "")
				first, second := make(chan result, 1), make(chan result, 1)
				go func() { first <- one.first(s) }()
				s.waitFor(t, "server.calls", "docker pull ")
				go func() { second <- one.second(s) }()
				s.waitFor(t, "server.calls", "sleep 1\n")
				if n := s.count("server.starts"); n != 0 || strings.Count(s.calls(), "\ndocker pull ") != 1 {
					t.Errorf("both are at work: %d starts\n%s", n, s.calls())
				}
				s.without("server/docker/pull_waits")
				if r := <-first; r.code != 0 || strings.Contains(r.stderr, waits) {
					t.Errorf("the first: %+v", r)
				}
				if r := <-second; r.code != 0 || strings.Count(r.stderr, waits) != one.said || one.said == 0 && !strings.HasSuffix(r.stdout, "\noutcome=done\n") {
					t.Errorf("the second: %+v", r)
				}
				if all, _ := os.ReadDir(filepath.Join(s.root, "server/docker/containers")); len(all) != 1 || s.read(theContainer+"status") != "running\n" || has(s.dir(), "install.lock/process") {
					t.Errorf("%d containers, and the lock is %q", len(all), s.read("home/.lunafold/install.lock/process"))
				}
			})
	})
}

// Init takes a lock whose process has ended, and leaves the log of the last add alone, which says how far that one came.
func TestAddLeavesInitALockThatIsOver(t *testing.T) {
	const log = "step=docker\n> Setting up docker.io\n"
	eachShell(t, func(t *testing.T, sh addShell) {
		s := newServer(t, sh)
		s.file("home/.lunafold/install.lock/process", "999999 123456\n")
		s.file("home/.lunafold/install.lock/log", "")
		s.file("home/.lunafold/install.log", log)
		if r := s.asInit(image); r.code != 0 || strings.Contains(r.stderr, "waits for it") || s.read("home/.lunafold/install.log") != log || has(s.dir(), "install.lock/process") {
			t.Errorf("%+v, and install.log is %q", r, s.read("home/.lunafold/install.log"))
		}

		s = newServer(t, sh)
		s.write("docker/open", "")
		s.file("home/.lunafold", "")
		if r := s.asInit(image); r.code != 1 || !strings.HasPrefix(r.stderr, "install.sh: cannot write "+s.dir()+": ") || strings.Contains(s.calls(), "docker pull") {
			t.Errorf("a folder that cannot be made: %+v", r)
		}
	})
}

// The run of init says the same on stderr. Its status tells setup whether it can go on: 3 for a job, 1 for an early version.
func TestInitStopsBeforeWorkIsLost(t *testing.T) {
	for _, shell := range pieceShells() {
		for _, start := range []string{"compose", "docker run"} {
			t.Run(shell+"/"+start, func(t *testing.T) {
				t.Parallel()
				s := newPieceServer(t, shell)
				var more []string
				if start == "docker run" {
					more = []string{"--no-compose"}
				}
				s.install(t, more...)
				run := func(img string) result {
					return s.run(t, s.script, append([]string{"--image", img, "--dir", s.at("install")}, more...)...)
				}
				before := s.tree(t, "container")

				if err := os.MkdirAll(s.at("state/starts"), 0o755); err != nil {
					t.Fatal(err)
				}
				s.write(t, "state/starts/job_0.json", aNote("ended"), 0o600)
				row := stopRow(t, "job_runs")
				for file, one := range map[string]struct {
					text string
					same int // the status of the same install once more: one that is paused does not run
				}{"job": {"", 0}, "state/starts/job_1.json": {aNote("waits"), 0}, "status": {"paused\n", 3}} {
					s.write(t, file, one.text, 0o644)
					if r := run(image); r.code != one.same || (r.stderr == "") != (one.same == 0) || s.tree(t, "container") != before {
						t.Errorf("%s: the same install: %+v", file, r)
					}
					if r := run(otherImage); r.code != 3 || r.stderr != row[2]+"\n"+inBackticks(row[3])[0]+"\n" || r.stdout != "" {
						t.Errorf("%s: an update: %+v", file, r)
					}
					if s.tree(t, "container") != before || !strings.Contains(s.read("install/compose.yaml"), "image: "+otherImage+"\n") {
						t.Errorf("%s: the container or the files are wrong:\n%s", file, s.tree(t, "container", "install"))
					}
					s.remove(t, file)
				}
				if r := run(otherImage); r.code != 0 || s.read("container/image") != otherImage+"\n" {
					t.Errorf("the update after the job: %+v", r)
				}

				made := strings.NewReplacer("      - lunafold-work:/work\n", "", "-v\nlunafold-work:/work\n", "").Replace(s.read("container/made"))
				s.write(t, "container/made", made, 0o600)
				before = s.tree(t, "container", "install", "var", "etc")
				row = stopRow(t, "old_work")
				command := strings.NewReplacer("sudo ", "", "{container}", "lunafold-machine", "`", "").Replace(row[3])
				if r := run(image); r.code != 1 || r.stderr != row[2]+"\n"+command+"\n" || r.stdout != "" {
					t.Errorf("an early version: %+v", r)
				}
				if after := s.tree(t, "container", "install", "var", "etc"); after != before {
					t.Errorf("that changed something: %s", pieceDiff(after, before))
				}
				if r := s.run(t, s.script, append([]string{"--dry-run", "--image", image, "--dir", s.at("install")}, more...)...); r.code != 0 {
					t.Errorf("a dry run: %+v", r)
				}
			})
		}
	}
}

// With DEPLOY_TEST_LIVE_IMAGE and the real Docker, with docker compose and with docker run: an update waits for a job, and
// then the new container has what only the server had in /work, with its owner. And the command that install.sh says for an
// early version saves its /work and makes room for this one.
func TestLiveUpdateKeepsWork(t *testing.T) {
	img := os.Getenv("DEPLOY_TEST_LIVE_IMAGE")
	if img == "" {
		t.Skip("DEPLOY_TEST_LIVE_IMAGE is not set")
	}
	needCompose(t)
	docker := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("docker", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	// Two releases of the same image that stay up, since the real runner ends without a hub.
	commit := namePrefix() + "keeps-commit"
	releases := map[string]string{"one": "", "two": ""}
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "-f", commit).Run()
		for release := range releases {
			_ = exec.Command("docker", "image", "rm", "-f", namePrefix()+"keeps-image:"+release).Run()
		}
	})
	docker("create", "--name", commit, img)
	for release := range releases {
		tag := namePrefix() + "keeps-image:" + release
		docker("commit", "--change", "LABEL dev.lunafold.test="+release, "--change", `ENTRYPOINT ["tini", "--", "sleep", "3600"]`, commit, tag)
		releases[release] = tag + "@" + docker("image", "inspect", "--format", "{{.Id}}", tag)
	}

	for start, more := range map[string][]string{"compose": nil, "run": {"--no-compose"}} {
		t.Run(start, func(t *testing.T) {
			home, dir := workspace(t)
			name := namePrefix() + "keeps-" + start
			all := volumes(name + "-data")
			t.Cleanup(func() {
				_ = exec.Command("docker", "rm", "-f", "-v", name).Run()
				_ = exec.Command("docker", append([]string{"volume", "rm", "-f"}, all...)...).Run()
				_ = exec.Command("docker", "network", "rm", name+"_default").Run()
			})
			install := func(release string) result {
				return hostShell(t, home, envLines("LUNAFOLD_ROUTER_URL="+router, "LUNAFOLD_ENROLL_CODE="+enrollCode), false,
					append([]string{"--env-stdin", "--no-pull", "--image", releases[release], "--dir", dir, "--name", name, "--volume", all[0]}, more...)...)
			}
			container := func() string { return docker("container", "inspect", "--format", "{{.Id}} {{.State.Status}}", name) }
			const look = "cd /work/shop && stat -c '%n %U %G %a' . result.bin && cat .gitignore result.bin"
			const want = ". luna luna 700\nresult.bin luna luna 600\n*.bin\nonly on this server"

			if r := install("one"); r.code != 0 {
				t.Fatalf("the install: %+v", r)
			}
			if got := docker("exec", name, "stat", "-c", "%U %a", "/work"); got != "root 755" {
				t.Errorf("the new /work is %q, not as the image has it", got)
			}
			docker("exec", name, "install", "-d", "-o", "luna", "-g", "luna", "-m", "700", "/work/shop")
			docker("exec", "--user", "luna", name, "sh", "-c", "umask 077; cd /work/shop; echo '*.bin' > .gitignore; echo only on this server > result.bin")

			// A process with the words of a keeper, which is beside the container's first one as a real one is.
			job := func() {
				t.Helper()
				docker("exec", "-d", name, "sh", "-c", "sleep 3600; :", "job-keeper", "__keep", "/data/jobs/luna", "job_1")
			}
			note := func(state string) {
				t.Helper()
				docker("exec", name, "sh", "-c", `mkdir -p /data/state/starts && printf '%s\n' "$1" > /data/state/starts/job_1.json`, "sh", aNote(state))
			}
			job()
			before, row := container(), stopRow(t, "job_runs")
			waits := func(release, why string) {
				t.Helper()
				if r := install(release); r.code != 3 || !strings.HasSuffix(r.stderr, "\n"+row[2]+"\n"+inBackticks(row[3])[0]+"\n") || container() != before {
					t.Fatalf("an update while %s: %+v\n%s, and before\n%s", why, r, container(), before)
				}
			}
			waits("two", "a job runs")
			if r := install("one"); r.code != 0 || container() != before {
				t.Errorf("the same install while a job runs: %+v", r)
			}
			docker("exec", name, "pkill", "-f", " __keep ")
			note("waits")
			waits("two", "a start waits")
			note("started")
			if r := install("two"); r.code != 0 || container() == before {
				t.Fatalf("the update after the job: %+v", r)
			}
			if got := docker("container", "inspect", "--format", "{{.Config.Image}}", name); got != releases["two"] {
				t.Errorf("the container has the image %s", got)
			}
			if got := docker("exec", name, "sh", "-c", look); got != want {
				t.Errorf("/work after the update:\n%s\nwant\n%s", got, want)
			}

			// Compose makes a new container under another name first. After a cut there it runs so, or it is only made.
			if cut := "1f2e3d4c5b6a_" + name; start == "compose" {
				job()
				before = container()
				docker("rename", name, cut)
				waits("one", "a job runs in a container without its name")
				docker("rm", "-f", name)
				docker("compose", "--project-directory", dir, "-f", filepath.Join(dir, "compose.yaml"), "create")
				before = strings.Replace(container(), " created", " running", 1)
				docker("rename", name, cut)
				if r := install("one"); r.code != 0 || container() != before {
					t.Errorf("over a container that was only made: %+v\n%s, and before\n%s", r, container(), before)
				}
			}

			// The early version: the same container without a volume there. Its last line comes when it is stopped.
			docker("rm", "-f", name)
			docker("volume", "rm", all[3])
			docker("run", "-d", "--name", name, "-v", all[0]+":/data", "--entrypoint", "sh", releases["one"], "-c",
				"mkdir /work/shop; trap 'echo last line > /work/shop/early; exit' TERM; while :; do sleep 0.1; done")
			docker("exec", name, "sh", "-c", "until [ -d /work/shop ]; do sleep 0.1; done")
			before = container()
			r := install("two")
			line, command, _ := strings.Cut(strings.TrimSuffix(r.stderr, "\n"), "\n")
			if r.code != 1 || line != stopRow(t, "old_work")[2] || container() != before {
				t.Fatalf("over an early version: %+v", r)
			}
			c := exec.Command("sh", "-c", command)
			c.Dir = home
			if out, err := c.CombinedOutput(); err != nil {
				t.Fatalf("%s: %v\n%s", command, err, out)
			}
			if got := readFile(t, filepath.Join(home, "old-work/shop/early")); got != "last line\n" {
				t.Errorf("the saved folder has %q", got)
			}
			if r := install("two"); r.code != 0 {
				t.Errorf("the add after it: %+v", r)
			}
			if got := docker("exec", name, "ls", "-A", "/work"); got != "" {
				t.Errorf("the new /work has %q", got)
			}
		})
	}
}
