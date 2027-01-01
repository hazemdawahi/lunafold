package imagetest

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestServerStaysAsItWas: a server is somebody's own machine, with programs and a Docker that were there before. Lunafold runs in
// one container on it, and the server itself stays as it was (contracts/launch.md, contracts/machine.md §6). The test takes a
// picture of the whole server (serverPicture) before `npx lunafold add` and after each thing that a person does with it, and every
// difference is an error unless contracts/machine.md names it (allowedOnServer).
//
// Real here: setup's own `add` and `uninstall`, this computer's lunafold with its list of machines, its yes and its background
// program, ssh, sudo, systemd, apt-get, Docker, install.sh and the server image with its runner.
//
// Played: the server is a container of this computer's Docker (machine/test/serverbox) with Ubuntu, systemd and a Docker of its
// own, whose timers are stopped so that nothing but the add changes it; the hub is the real Worker under `wrangler dev`; the registry and Ubuntu's packages come from the test's own network; and
// the owner is the test at a terminal.
//
// Not shown: a rented server, another Linux than Ubuntu 24.04, a server with a graphics card (servergpu_test.go plays one), kernel
// modules and kernel settings that belong to the computer below the box, and what a download that was cut left inside of Docker's
// own store.
func TestServerStaysAsItWas(t *testing.T) {
	if v := os.Getenv("LUNAFOLD_TEST_OWN_SERVER"); v != "1" && v != "untouched" {
		t.Skip("LUNAFOLD_TEST_OWN_SERVER is not 1 or untouched; LUNAFOLD_TEST_OWN_SERVER=untouched sh machine/test/run.sh --own-server runs this test")
	}
	if allAwake {
		t.Skip("about Lunafold as people get it: what sleeps in this version may change a server")
	}
	began := time.Now()
	w := newAddWorld(t)
	next := w.rel
	w.rel = w.pack(t, firstVersion, w.publish(t, firstVersion, ""))
	w.release(t)
	mac := w.newMac(t, w.r.ServerURL)
	w.firstList(t, mac)
	daemon := w.startDaemon(t, mac)
	const address = "owner@build-box" // as at the big clouds: a user with sudo who is not in the docker group

	w.serverOfSomebody(t)
	before := w.picture(t, w.server)
	if ok := w.step(t, "the picture itself: nothing on the server changes on its own", func(t *testing.T) {
		time.Sleep(3 * time.Second)
		w.wantSame(t, before, w.picture(t, w.server), nil)
	}); !ok {
		t.Fatal("the picture of a server that nobody touches is not the same twice, so it proves nothing")
	}

	if !w.step(t, "add leaves the server's own system as it was", func(t *testing.T) {
		w.addWithYes(t, mac, 0, address)
		w.waitMachine(t, "ready")
		w.wantSame(t, before, w.picture(t, w.server), allowedOnServer)
	}) {
		t.Fatal("the first add did not work, or it changed the server, so the steps after it were not run")
	}

	w.step(t, "a command runs in the container, and the server itself stays as it was", func(t *testing.T) {
		said := w.command(t, mac, "where", `. /etc/os-release; echo "$ID $(id -un)"; hostname; test -e /.dockerenv && echo "in a container"`)
		id := w.mustConsole(t, w.server, "root", "docker inspect -f '{{.Config.Hostname}}' lunafold-machine")
		if want := "debian luna\n" + id + "\nin a container"; said != want {
			t.Errorf("a command runs at %q, want the container's own system: %q", said, want)
		}
		w.wantSame(t, before, w.picture(t, w.server), allowedOnServer)
	})

	// A program that npm puts together, as with `npm install -g`, and a file beside it: both for the command's own user.
	const uses = `greet && cat ~/.config/greet/words`
	const greets = "hello from greet\nkept words"
	w.step(t, "what a command installed for its user is there for the next command", func(t *testing.T) {
		w.command(t, mac, "install", `set -e
at=$(mktemp -d); cd "$at"
echo '{"name":"greet","version":"1.0.0","bin":{"greet":"greet.js"}}' > package.json
printf '%s\n' '#!/usr/bin/env node' 'console.log("hello from greet")' > greet.js
npm() { node /usr/local/lib/node_modules/npm/bin/npm-cli.js --offline --no-audit --no-fund "$@"; }
npm pack; npm install -g --prefix "$HOME/.local" ./greet-1.0.0.tgz
cd; rm -rf "$at"; mkdir -p ~/.config/greet; echo "kept words" > ~/.config/greet/words`)
		if said := w.command(t, mac, "use", uses); said != greets {
			t.Errorf("the next command says %q, want %q", said, greets)
		}
	})
	w.step(t, "it is there after a restart of the container", func(t *testing.T) {
		w.restartMachine(t)
		if said := w.command(t, mac, "use-after-restart", uses); said != greets {
			t.Errorf("a command says %q, want %q", said, greets)
		}
		w.wantSame(t, before, w.picture(t, w.server), allowedOnServer)
	})
	w.step(t, "an update of Lunafold leaves the server's own system as it was, and keeps what was installed", func(t *testing.T) {
		was := w.mustConsole(t, w.server, "root", "docker inspect -f '{{.Id}}' lunafold-machine")
		w.rel = next
		w.release(t)
		w.addWithYes(t, mac, 0, address)
		w.waitMachine(t, "ready")
		if now := w.mustConsole(t, w.server, "root", "docker inspect -f '{{.Id}}' lunafold-machine"); now == was {
			t.Error("the container is the one from before, so nothing was updated")
		}
		if got := w.mustConsole(t, w.server, "root", "docker exec lunafold-machine lunafold version"); got != "lunafold "+nextVersion {
			t.Errorf("after the update the server runs %q, want %s", got, nextVersion)
		}
		if said := w.command(t, mac, "use-after-update", uses); said != greets {
			t.Errorf("a command says %q, want %q", said, greets)
		}
		w.wantSame(t, before, w.picture(t, w.server), allowedOnServer)
	})

	// ---- the way back ----------------------------------------------------------------------------------------------

	gone := func(t *testing.T) {
		t.Helper()
		w.takeOff(t, mac)
		w.wantSame(t, before, w.picture(t, w.server), staysOnServer)
	}
	w.step(t, "removed and cleaned up, the server is as before the add", gone)
	daemon()

	// ---- an add that ended in the middle ---------------------------------------------------------------------------

	const folder = "/home/owner/.lunafold"
	noImage := "docker image ls -q '" + registryHost + "/" + imageRepository + "' | sort -u | xargs -r docker image rm -f"
	for _, k := range []struct {
		name string
		// until is a condition on the server: once it is true, the install there and the add here are killed. Empty: the download
		// fails by itself.
		until string
		// last is what the install's own log ends with then.
		last string
	}{
		{"an add whose download fails leaves the server's own system as it was", "", "outcome=image_failed.*"},
		{"an add that is killed in the download leaves it as it was", "grep -qx step=image " + folder + "/install.log", "step=image"},
		{"an add that is killed before the start leaves it as it was", "[ -e " + folder + "/compose.yaml ]", "step=(files|start)"},
	} {
		w.step(t, k.name, func(t *testing.T) {
			w.mustConsole(t, w.server, "root", noImage)
			if k.until == "" {
				const blobs = "/var/lib/registry/docker/registry/v2/blobs"
				mustDocker(t, "exec", w.hub, "mv", blobs, blobs+".away")
				defer mustDocker(t, "exec", w.hub, "mv", blobs+".away", blobs)
				w.wantSaid(t, w.addWithYes(t, mac, 1, address), "The download of Lunafold stopped")
			} else {
				w.killedAdd(t, mac, address, folder, k.until)
			}
			if got := w.mustConsole(t, w.server, "root", "grep -E '^(step|outcome)=' "+folder+"/install.log | tail -n 1"); !regexp.MustCompile("^(" + k.last + ")$").MatchString(got) {
				t.Fatalf("the install on the server ended at %q, want %s", got, k.last)
			}
			if got := w.mustConsole(t, w.server, "root", "docker ps -aq --filter name=lunafold | wc -l"); got != "0" {
				t.Fatalf("the add came further than the test wants: %s containers of Lunafold", got)
			}
			w.wantSame(t, before, w.picture(t, w.server), allowedOnServer)
		})
	}
	w.step(t, "the same command again goes on to the end, and the server is still as it was", func(t *testing.T) {
		w.addWithYes(t, mac, 0, address)
		w.waitMachine(t, "ready")
		w.wantSame(t, before, w.picture(t, w.server), allowedOnServer)
	})
	w.step(t, "removed and cleaned up once more, the server is as before the first add", gone)

	// ---- a server where Docker does not run, or is not there -------------------------------------------------------
	//
	// Lunafold installs and starts no Docker: it changes nothing at all and shows the one step that the person does there.
	// That the add goes on once he did it is a step of TestAddServer.

	for _, s := range []struct{ name, box, host, prepare, says, step string }{
		{"a server whose Docker is stopped stays exactly as it was", w.server, "build-box", "systemctl disable --now docker.socket docker.service", "Docker is here but does not run.", `systemctl (enable|start)`},
		{"a server without Docker stays exactly as it was", w.bare, "second-box", ":", "Docker is missing.", `docs\.docker\.com|docker\.io`},
	} {
		w.step(t, s.name, func(t *testing.T) {
			w.mustConsole(t, s.box, "root", s.prepare)
			w.calm(t, s.box, s.host)
			empty := w.picture(t, s.box)
			x := w.startAdd(t, mac, "owner@"+s.host)
			step := regexp.MustCompile(s.step)
			poll(t, "the step that the person does", 5*time.Minute, func() (bool, error) {
				select {
				case <-x.done:
					return true, nil
				default:
					out := x.printed()
					return step.MatchString(out) || strings.Contains(out, msgAgree), nil
				}
			})
			if strings.Contains(x.printed(), msgAgree) {
				t.Error("the add asks for a yes to change the server itself")
				x.person(t, w.answers())
			}
			// It waits for the person, and looks again and again: what such a look runs over ssh can be in the picture.
			time.Sleep(10 * time.Second)
			w.wantSame(t, empty, w.picture(t, s.box), []allowed{{"program", `/system\.slice/ssh\.service .*`, "runs", "`wait` looks again every `addLookAgainMs`"}})
			x.typeText("\x03") // Ctrl-C
			out, code := x.wait(time.Minute)
			t.Logf("the add ended with %d and showed:\n%s", code, plain(out))
			if code == 0 {
				t.Error("the add ended with 0, and the server is not connected")
			}
			w.wantSaid(t, plain(out), s.says)
			if !step.MatchString(plain(out)) {
				t.Error("the add shows no step that the person can do")
			}
			w.wantSame(t, empty, w.picture(t, s.box), nil)
		})
	}
	t.Logf("time: the whole test %s", time.Since(began).Round(time.Second))
}

// ---- what may differ ---------------------------------------------------------------------------------------------------

// allowed is one thing of Lunafold's that may be on a server, and the words of contracts/machine.md that put it there. Only
// something new is ever allowed: what was there before must be there with the same value.
type allowed struct {
	what, name, value string // the kind of the picture's row, and what its name and its value have to match as a whole
	says              string // word for word in contracts/machine.md
}

var allowedOnServer = []allowed{
	{"file", `/home/owner/\.lunafold`, `d 700 owner:owner`, "Then it writes into `--dir` (default `$HOME/.lunafold`, made 0700) atomically, mode 0600: `machine.env` and `compose.yaml`"},
	{"file", `/home/owner/\.lunafold/(machine\.env|compose\.yaml)`, `f \d+ 600 owner:owner .*`, "mode 0600: `machine.env` and `compose.yaml`"},
	{"file", `/home/owner/\.lunafold/host\.lines`, `f \d+ 600 owner:owner .*`, "**What is kept.** `<dir>/host.lines`, 0600, beside `machine.env`"},
	{"file", `/home/owner/\.lunafold/install\.log`, `f \d+ 600 owner:owner .*`, "The process writes the same lines to `<dir>/install.log` (0600, no secret in it)"},
	{"file", `/home/owner/\.lunafold/install\.lock(/(process|log))?`, `(d 700|f \d+ 600) owner:owner.*`, "In the folder `<dir>/install.lock` the file `process` holds the id and the start of the process that works, and `log` says"},
	{"file", `/var/lib/lunafold(/lunafold-machine(/pieces(/[A-Za-z0-9._-]+)?)?)?`, `(d|f \d+) [0-7]+ root:root.*`, "`/var/lib/lunafold/<name>/pieces`, root 0700, with `<name>` the container's"},
	{"file", `/var/lib/lunafold/lunafold-machine/options`, `f \d+ [0-7]00 root:root .*`, "root keeps them in `/var/lib/lunafold/<name>/options`, where only root can write"},
	{"file", `/var/lib/lunafold/lunafold-machine/again`, `f \d+ 700 root:root .*`, "Root then runs its own `/var/lib/lunafold/<name>/again` (root 0700)"},
	{"container", `lunafold-machine`, `.*`, "project and service `lunafold-machine`, `container_name: lunafold-machine`"},
	{"network", `lunafold-machine_default`, `.*`, "Its container is a compose project of its own: `-p {container}` wins"},
	{"volume", `lunafold-(data|home|users|work)`, `.*`, "volumes `lunafold-data:/data`, `lunafold-home:/home/luna`, `lunafold-users:/Users` and `lunafold-work:/work` (each named so)"},
	{"image", regexp.QuoteMeta(registryHost+"/"+imageRepository) + `:.*`, `.*`, "It pulls the image first."},
}

// staysOnServer is what the commands that `npx lunafold uninstall` prints leave: they name the container, its volumes and the files,
// and neither the downloaded image nor the two empty folders. The person can delete these by hand, and no program reads them.
var staysOnServer = []allowed{
	{"file", `/home/owner/\.lunafold`, `d 700 owner:owner`, "then the container's removal and its four volumes"},
	{"file", `/var/lib/lunafold`, `d [0-7]+ root:root`, "then what takes the pieces of §6.9 off the host"},
	{"image", regexp.QuoteMeta(registryHost+"/"+imageRepository) + `:.*`, `.*`, "then the container's removal and its four volumes"},
}

// reachesServer says what a container, as serverPicture has it, may use of the server itself: rights over it, its folders, its devices or its
// ports. Lunafold's has only its own four volumes and its own network (contracts/machine.md §6). "": there is no container.
func reachesServer(container string) (may []string) {
	if container == "" {
		return nil
	}
	var host map[string]any
	var mounts []struct{ Type, Name, Source, Destination string }
	_, rest, _ := strings.Cut(container, " ") // its ID
	d := json.NewDecoder(strings.NewReader(rest))
	var state, config any
	for _, part := range []any{&state, &host, &config, &mounts} {
		if err := d.Decode(part); err != nil {
			return []string{fmt.Sprintf("nobody can tell what it may: %v", err)}
		}
	}
	// What these say in a container that Docker makes without any wish. Every other field has to be empty, or is a limit.
	usual := map[string]string{"NetworkMode": "lunafold-machine_default", "IpcMode": "private", "CgroupnsMode": "private", "Runtime": "runc"}
	for _, field := range []string{"Privileged", "PidMode", "IpcMode", "UTSMode", "UsernsMode", "CgroupnsMode", "NetworkMode", "CgroupParent", "Runtime", "CapAdd", "SecurityOpt",
		"Devices", "DeviceRequests", "DeviceCgroupRules", "VolumesFrom", "Links", "GroupAdd", "Sysctls", "PortBindings", "PublishAllPorts", "Mounts"} {
		switch v := host[field].(type) {
		case nil:
		case bool:
			if v {
				may = append(may, field)
			}
		case string:
			if v != "" && v != usual[field] {
				may = append(may, field+" "+v)
			}
		case []any:
			if len(v) > 0 && field != "Mounts" { // those are all below, however they were asked for
				may = append(may, fmt.Sprint(field, " ", v))
			}
		case map[string]any:
			if len(v) > 0 {
				may = append(may, fmt.Sprint(field, " ", v))
			}
		}
	}
	own := regexp.MustCompile(`^lunafold-(data|home|users|work)$`)
	for _, m := range mounts {
		if m.Type != "volume" || !own.MatchString(m.Name) {
			may = append(may, fmt.Sprintf("%s %s at %s", m.Type, m.Source, m.Destination))
		}
	}
	if len(mounts) != 4 {
		may = append(may, fmt.Sprintf("%d mounts, want its four volumes", len(mounts)))
	}
	return may
}

// The look at the container finds each right over the server, and none in one as compose.yaml makes it. It needs no Docker.
func TestReachesServer(t *testing.T) {
	const volumes = `{"Type":"volume","Name":"lunafold-data","Destination":"/data"},{"Type":"volume","Name":"lunafold-home","Destination":"/home/luna"},` +
		`{"Type":"volume","Name":"lunafold-users","Destination":"/Users"},{"Type":"volume","Name":"lunafold-work","Destination":"/work"}`
	container := func(host, mounts string) string {
		return `abc {"Running":true} {"NetworkMode":"lunafold-machine_default","IpcMode":"private","CgroupnsMode":"private","Runtime":"runc","Privileged":false,"CapAdd":null,` +
			`"PortBindings":{},"Devices":[],"PidMode":""` + host + `} {"Image":"x"} [` + mounts + `] {"lunafold-machine_default":{}}`
	}
	if may := reachesServer(container("", volumes)); len(may) != 0 {
		t.Errorf("the usual container: %q", may)
	}
	if may := reachesServer("abc not JSON"); len(may) != 1 {
		t.Errorf("a container that nobody can read: %q", may)
	}
	for _, host := range []string{`"Privileged":true`, `"PidMode":"host"`, `"IpcMode":"host"`, `"NetworkMode":"host"`, `"CgroupnsMode":"host"`, `"UsernsMode":"host"`, `"UTSMode":"host"`,
		`"CapAdd":["SYS_ADMIN"]`, `"SecurityOpt":["apparmor=unconfined"]`, `"Devices":[{"PathOnHost":"/dev/sda"}]`, `"PortBindings":{"80/tcp":[{"HostPort":"80"}]}`, `"Sysctls":{"a":"1"}`} {
		if may := reachesServer(container(","+host, volumes)); len(may) != 1 {
			t.Errorf("%s: %q, want one line", host, may)
		}
	}
	for _, mount := range []string{`{"Type":"bind","Source":"/","Destination":"/host"}`, `{"Type":"bind","Source":"/var/run/docker.sock","Destination":"/var/run/docker.sock"}`,
		`{"Type":"volume","Name":"neighbour-data","Destination":"/keep"}`} {
		if may := reachesServer(container("", volumes+","+mount)); len(may) != 2 {
			t.Errorf("%s: %q, want the mount and the number", mount, may)
		}
	}
}

// wantSame wants every row of the picture as it was, but for new ones that may names.
func (w *addWorld) wantSame(t *testing.T, before, after map[row]string, may []allowed) {
	t.Helper()
	text, err := os.ReadFile(filepath.Join(w.repo, "contracts", "machine.md"))
	if err != nil {
		t.Fatal(err)
	}
	contract := strings.Join(strings.Fields(string(text)), " ")
	for _, a := range may {
		if !strings.Contains(contract, a.says) {
			t.Errorf("contracts/machine.md does not say any more: %s\nSo %s %s may not be on a server.", a.says, a.what, a.name)
		}
	}
	var wrong []string
	for _, may := range reachesServer(after[row{"container", "lunafold-machine"}]) {
		wrong = append(wrong, "the container can reach the server: "+may)
	}
	for r, now := range after {
		was, there := before[r]
		if there && was == now || !there && slices.ContainsFunc(may, func(a allowed) bool {
			return a.what == r.what && regexp.MustCompile(`^(?:`+a.name+`)$`).MatchString(r.name) && regexp.MustCompile(`(?s)^(?:`+a.value+`)$`).MatchString(now)
		}) {
			continue
		}
		if there {
			wrong = append(wrong, fmt.Sprintf("changed: %s %s\n    was %.300s\n    is  %.300s", r.what, r.name, was, now))
		} else {
			wrong = append(wrong, fmt.Sprintf("new: %s %s\n    is  %.300s", r.what, r.name, now))
		}
	}
	for r, was := range before {
		if _, there := after[r]; !there {
			wrong = append(wrong, fmt.Sprintf("gone: %s %s\n    was %.300s", r.what, r.name, was))
		}
	}
	if len(wrong) == 0 {
		return
	}
	slices.Sort(wrong)
	const most = 60
	more := ""
	if len(wrong) > most {
		more = fmt.Sprintf("\nand %d more", len(wrong)-most)
		wrong = wrong[:most]
	}
	t.Errorf("the server's own system is not as it was:\n%s%s", strings.Join(wrong, "\n"), more)
}

// ---- the picture -------------------------------------------------------------------------------------------------------

// row is one thing on a server: what it is, and its name among these.
type row struct{ what, name string }

// serverPicture writes the whole state of a server, one line for each thing: what, name and value with a tab between them. A file has
// its size, mode, owner, the time of its last change of any kind (ctime, which nobody can set back) and where a link leads; a folder
// only its mode and owner, and so has a file where the system writes by itself: the logs, /dev and /run. Left out: /proc, /sys, the journal,
// systemd's notes of its timers, and what systemd, udev, Docker and the login of a user keep in /run, but for the units and what names
// Lunafold. Docker's own store is asked through Docker.
const serverPicture = `
rows() { sed "s/^/$1	/"; }
dpkg-query -W -f '${Package}:${Architecture}\t${Version} ${db:Status-Status}\n' | rows package
apt-mark showmanual | sed 's/$/	by hand/' | rows 'package asked for'
getent passwd | sed 's/:/	/' | rows user
getent group | sed 's/:/	/' | rows group
systemctl list-unit-files --no-legend --no-pager --plain | awk '{ print $1 "\t" $2 }' | rows 'unit file'
systemctl show --no-pager -p Id -p ActiveState -p SubState -p MainPID -p NRestarts '*.service' '*.socket' '*.timer' '*.path' |
  awk 'BEGIN { RS = ""; FS = "\n" } { split("", v); for (i = 1; i <= NF; i++) { at = index($i, "="); v[substr($i, 1, at - 1)] = substr($i, at + 1) }
    if (v["ActiveState"] != "inactive") print v["Id"] "\t" v["ActiveState"] " " v["SubState"] " pid " v["MainPID"] " restarts " v["NRestarts"] }' | rows unit
find / -xdev \( -path /proc -o -path /sys -o -path /run -o -path /dev -o -path /var/log -o -path /var/lib/systemd/timers -o -path /var/lib/systemd/random-seed \
  -o -path /var/lib/docker -o -path /var/lib/containerd \) -prune -o -type d -printf 'file\t%p\t%y %m %u:%g\n' -o -printf 'file\t%p\t%y %s %m %u:%g %C@ %l\n'
find /run -xdev \( -name '*lunafold*' -o -path '/run/systemd/system/*' -o -path '/run/systemd/transient/*' \) -printf 'file\t%p\t%y %m %u:%g\n'
find /run /var/log /dev /dev/shm -xdev \( -path /run/systemd -o -path /run/udev -o -path /run/docker -o -path /run/containerd -o -path /run/user -o -path /var/log/journal \) -prune \
  -o \( -type f -o -type d -o -type l \) -printf 'file\t%p\t%y %m %u:%g\n'
grep -rnH '' /proc/sys 2> /dev/null | sed 's/^\([^:]*\):\([0-9]*\):/\1:\2	/' | rows 'kernel setting'
awk '{ print $2 "\t" $1 " " $3 " " $4 }' /proc/mounts | rows mount
awk 'FNR > 1 && $4 == "0A" { print FILENAME " " $2 "\tlistens" }' /proc/net/tcp /proc/net/tcp6 | rows port
awk 'FNR > 1 { print FILENAME " " $2 "\tlistens" }' /proc/net/udp /proc/net/udp6 | rows port
for tool in iptables-save ip6tables-save; do
  command -v $tool > /dev/null || continue
  $tool 2> /dev/null | sed 's/ \[[0-9:]*\]$//' | awk -v tool=$tool '/^#/ || /^COMMIT/ { next } /^\*/ { table = $0; next } { n[table $0]++; print tool " " table " " $0 " " n[table $0] "\tstands" }' | rows 'firewall rule'
done
for p in /proc/[0-9]*; do
  group=$(cut -d: -f3 "$p/cgroup" 2> /dev/null) || continue
  case $group in *docker-*.scope* | */docker/*) continue ;; *.service*) ;; *session-*.scope) group="a login of $(echo "$group" | sed 's|.*/user-\([0-9]*\)\.slice.*|\1|')" ;; *) continue ;; esac
  line=$(tr '\0' ' ' < "$p/cmdline" 2> /dev/null | cut -c1-200)
  [ -z "$line" ] || printf '%s %s\truns\n' "$group" "$line"
done | sort -u | rows program
systemctl is-active --quiet docker.service || exit 0
docker ps -aq | xargs -r docker inspect -f '{{.Name}}{{"\t"}}{{.Id}} {{json .State}} {{json .HostConfig}} {{json .Config}} {{json .Mounts}} {{json .NetworkSettings.Networks}}' | sed 's|^/||' | rows container
docker image ls -a --no-trunc --format '{{.Repository}}:{{.Tag}}@{{.Digest}}\t{{.ID}}' | rows image
docker volume ls -q | xargs -r docker volume inspect -f '{{.Name}}{{"\t"}}{{json .}}' | rows volume
docker network ls -q | xargs -r docker network inspect -f '{{.Name}}{{"\t"}}{{json .}}' | rows network
docker info -f 'settings{{"\t"}}{{.ServerVersion}} {{.Driver}} {{json .Runtimes}} {{.DefaultRuntime}} {{json .SecurityOptions}} {{json .RegistryConfig}} {{json .Labels}} {{.LiveRestoreEnabled}} {{.LoggingDriver}} {{.CgroupDriver}} {{.DockerRootDir}} {{json .Swarm}}' | rows Docker
`

// Counters of the kernel, and settings that it changes by itself: no program set them.
var kernelCounts = regexp.MustCompile(`^/proc/sys/(fs/(dentry-state|inode-nr|inode-state|file-nr|aio-nr|quota/.*)|kernel/(random/.*|ns_last_pid|pty/nr|perf_event_max_sample_rate|perf_cpu_time_max_percent)|net/netfilter/nf_conntrack_count):`)

// picture is serverPicture of a box, without what only shows that a container of Docker runs: its own network card, its mounts, the
// program that holds it, systemd's note of it, and the rules by which its own network reaches the internet.
func (w *addWorld) picture(t *testing.T, box string) map[row]string {
	t.Helper()
	cards := regexp.MustCompile(`\bveth[0-9a-f]+\b`)
	if out, err := w.console(box, "root", `docker network inspect -f '{{.Id}} {{range .IPAM.Config}}{{.Subnet}} {{end}}' lunafold-machine_default 2> /dev/null`); err == nil {
		if f := strings.Fields(out); len(f) > 1 {
			own := []string{cards.String(), `\bbr-` + f[0][:12] + `\b`}
			for _, subnet := range f[1:] {
				own = append(own, regexp.QuoteMeta(subnet))
			}
			cards = regexp.MustCompile(strings.Join(own, "|"))
		}
	}
	// systemd's note that Lunafold's own container runs, for as long as it runs. One of any other container is told.
	scope := "no container"
	if id, err := w.console(box, "root", "docker inspect -f '{{.Id}}' lunafold-machine 2> /dev/null"); err == nil {
		scope = "docker-" + strings.TrimSpace(id) + ".scope"
	}
	seen := map[row]string{}
	for _, l := range strings.Split(w.mustConsole(t, box, "root", serverPicture), "\n") {
		f := strings.SplitN(l, "\t", 3)
		if len(f) != 3 {
			continue // the second line of a file's name with a line end in it, or a warning
		}
		r := row{f[0], f[1]}
		switch {
		case r.what == "kernel setting" && (kernelCounts.MatchString(r.name) || cards.MatchString(r.name)),
			r.what == "firewall rule" && cards.MatchString(r.name),
			r.what == "unit file" && r.name == scope,
			r.what == "file" && strings.HasPrefix(r.name, "/run/systemd/transient/"+scope),
			r.what == "mount" && regexp.MustCompile(`^(/var/lib/docker|/var/lib/containerd|/run/docker|/run/containerd)/`).MatchString(r.name),
			r.what == "program" && regexp.MustCompile(`containerd-shim|docker-proxy|sshd: .*(\[priv\]|@)`).MatchString(r.name):
			continue
		}
		seen[r] = f[2]
	}
	count := map[string]int{}
	for r := range seen {
		count[r.what]++
	}
	kinds := []string{"package", "user", "group", "unit file", "unit", "file", "kernel setting", "mount", "port", "program"}
	if _, err := w.console(box, "root", "systemctl is-active --quiet docker.service"); err == nil {
		kinds = append(kinds, "firewall rule", "image", "network", "Docker")
	}
	for _, kind := range kinds {
		if count[kind] == 0 {
			t.Fatalf("the picture of %s has no %s, so it proves nothing: %v", box, kind, count)
		}
	}
	if count["file"] < 1000 {
		t.Fatalf("only %d files on %s", count["file"], box)
	}
	t.Logf("the picture of the server: %v", slices.Sorted(maps.Keys(count)))
	return seen
}

// ---- the server ----------------------------------------------------------------------------------------------------------

// serverOfSomebody makes build-box a server that somebody uses: Docker from Ubuntu's own packages, with a container, an image, a
// volume and a network of his, and a service, a user, a crontab, a kernel setting and a rule of the firewall.
func (w *addWorld) serverOfSomebody(t *testing.T) {
	t.Helper()
	w.mustConsole(t, w.server, "root", `set -e
export DEBIAN_FRONTEND=noninteractive
{ apt-get update; apt-get install -y --no-install-recommends docker.io docker-compose-v2 apparmor; } > /root/apt.log 2>&1 || { tail -n 20 /root/apt.log; exit 1; }
systemctl enable --now docker
n=0; until docker info > /dev/null 2>&1; do n=$((n + 1)); [ $n -lt 60 ]; sleep 1; done
useradd --create-home --groups docker neighbour
mkdir -p /opt/neighbour /var/spool/cron/crontabs
echo 'his program' > /opt/neighbour/program
echo '0 3 * * * /opt/neighbour/program' > /var/spool/cron/crontabs/neighbour
echo '0 4 * * * neighbour /opt/neighbour/program' > /etc/cron.d/neighbour
echo 'neighbour ALL=(ALL) NOPASSWD: /usr/bin/id' > /etc/sudoers.d/50-neighbour
chmod 0440 /etc/sudoers.d/50-neighbour
echo 'net.ipv4.ip_local_port_range = 40000 50000' > /etc/sysctl.d/90-neighbour.conf
echo '40000 50000' > /proc/sys/net/ipv4/ip_local_port_range
iptables -I INPUT -p tcp --dport 8080 -s 203.0.113.0/24 -j ACCEPT
printf '%s\n' '[Service]' 'ExecStart=/usr/bin/sleep infinity' '[Install]' 'WantedBy=multi-user.target' > /etc/systemd/system/neighbour.service
systemctl enable --now neighbour.service
# An image without a registry: a few programs of this very system, with what they need.
tar -chf - /usr/bin/sleep /usr/bin/cat $(ldd /usr/bin/sleep /usr/bin/cat | grep -o '/[^ :]*' | grep '\.so' | sort -u) 2> /dev/null | docker import - neighbour:1
docker network create neighbour-net
docker volume create neighbour-data
docker run -d --name neighbour --restart unless-stopped --network neighbour-net -v neighbour-data:/keep -p 127.0.0.1:8080:80 neighbour:1 /usr/bin/sleep infinity
docker create --name neighbour-stopped neighbour:1 /usr/bin/sleep 1
echo 'his data' > /root/data && docker cp /root/data neighbour:/keep/data && rm /root/data`)
	w.calm(t, w.server, "build-box")
}

// calm ends what a server does by itself at some hour, such as the update of its lists of packages, and logs in once: a first login
// starts the SSH server.
func (w *addWorld) calm(t *testing.T, box, host string) {
	t.Helper()
	w.mustConsole(t, box, "root", "systemctl list-units --type=timer --no-legend --plain | awk '{ print $1 }' | xargs -r systemctl stop")
	login := exec.Command(filepath.Join(w.binDir, "ssh"), "-T", "-o", "StrictHostKeyChecking=accept-new", "--", "owner@"+host, "sudo -n true")
	if out, err := login.CombinedOutput(); err != nil {
		t.Fatalf("a login on %s: %v\n%s", host, err, out)
	}
}

// killedAdd starts an add and kills it here and on the server, once until is true there. The process that works is the one that the
// lock names (machine.md §6.1), and all that it started goes with it. Before it has written into its own log, what stands there is of
// the add before.
func (w *addWorld) killedAdd(t *testing.T, mac computer, address, folder, until string) {
	t.Helper()
	mustDocker(t, "exec", "-d", w.server, "sh", "-c", "end() { kill -STOP $1; for child in $(pgrep -P $1); do end $child; done; kill -KILL $1; }; "+
		"until [ -e "+folder+"/install.lock/log ] && read -r pid _ < "+folder+"/install.lock/process && kill -0 $pid && "+until+"; do sleep 0.01; done 2> /dev/null; end $pid; touch /run/killed")
	x := w.startAdd(t, mac, address)
	poll(t, "the install to be killed", 5*time.Minute, func() (bool, error) {
		_, err := w.console(w.server, "root", "rm /run/killed")
		return err == nil, nil
	})
	_ = syscall.Kill(-x.cmd.Process.Pid, syscall.SIGKILL)
	<-x.done
	// The add's ssh keeps its connection for a while, for the next look: with the computer it is gone.
	poll(t, "the end of the add's connection", time.Minute, func() (bool, error) {
		_, err := w.console(w.server, "root", "for p in $(pgrep -f '[s]shd: owner'); do kill $p; done; ! pgrep -f '[s]shd: owner'")
		return err == nil, nil
	})
}

// ---- the computer --------------------------------------------------------------------------------------------------------

const yesPassword = "four words are good" // the owner's password for his yes (trust.md §13)

func (w *addWorld) addWithYes(t *testing.T, mac computer, status int, address string) string {
	t.Helper()
	x := w.startAdd(t, mac, address)
	x.person(t, w.answers())
	return w.ended(t, x, status)
}

// owned is the installed lunafold of a computer with these arguments, in its linked folder. SSH_CONNECTION: it asks in the terminal,
// and opens no browser on the computer that runs the test.
func (w *addWorld) owned(t *testing.T, mac computer, script string, args ...string) *exec.Cmd {
	t.Helper()
	folder := filepath.Join(mac.home, "Demo")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", append([]string{"-c", script, "sh", filepath.Join(mac.home, ".lunafold", "bin", "lunafold")}, args...)...)
	cmd.Dir = folder
	cmd.Env = append(w.computerEnv(mac), "HTTPS_PROXY="+w.proxy, "TERM=xterm", "SSH_CONNECTION=127.0.0.1 1 127.0.0.1 22")
	return cmd
}

// firstList makes the first list of machines with this computer in it, as `npx lunafold init` does (trust.md §14). From then on the
// owner of this hub sits at that computer.
func (w *addWorld) firstList(t *testing.T, mac computer) {
	t.Helper()
	w.owner = &mac
	x := startAtTerminal(t, "lunafold trust first", w.owned(t, mac, `echo '{}' | "$@"`, "trust", "first"))
	x.person(t, []typed{{"A new password for your yes (not shown): ", yesPassword + "\n"}, {"The same once more (not shown): ", yesPassword + "\n"}, {"I saved it: press Enter ", "\n"}})
	if out, code := x.wait(time.Minute); code != 0 {
		// The recovery code of this throwaway hub may stand in it.
		t.Fatalf("lunafold trust first ended with %d:\n%s", code, plain(out))
	}
}

// startDaemon starts Lunafold in the background of a computer, and gives what ends it.
func (w *addWorld) startDaemon(t *testing.T, mac computer) (stop func()) {
	t.Helper()
	cmd := w.owned(t, mac, `exec "$@"`, "daemon")
	log, err := os.Create(filepath.Join(mac.home, "daemon.log"))
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		_ = log.Close()
		close(ended)
	}()
	stop = func() {
		w.daemon = nil
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-ended:
		case <-time.After(30 * time.Second):
			_ = cmd.Process.Kill()
			<-ended
		}
	}
	t.Cleanup(func() {
		stop()
		if t.Failed() {
			said, _ := os.ReadFile(log.Name())
			text, _ := os.ReadFile(filepath.Join(mac.home, ".lunafold", "logs", "daemon.log"))
			t.Logf("the end of the daemon's log:\n%s\n%s", said, lastLines(string(text), 30))
		}
	})
	w.daemon = stop
	return stop
}

// command runs a command on the server with `lunafold run` and gives what it printed. It is read on the server itself: the way of a
// file to the computer is the sync's, and other tests are about that.
func (w *addWorld) command(t *testing.T, mac computer, name, script string) string {
	t.Helper()
	file := "/home/luna/said-" + name
	line := "( " + script + "\n) > " + file + ".part 2>&1; echo \"ended with $?\" >> " + file + ".part; mv " + file + ".part " + file
	out, err := w.owned(t, mac, `exec "$@"`, "run", "build-box", "--", line).CombinedOutput()
	if err != nil {
		t.Fatalf("lunafold run build-box: %v\n%s", err, out)
	}
	var said string
	poll(t, "the end of the command "+name, 2*time.Minute, func() (bool, error) {
		text, err := w.console(w.server, "root", "docker exec lunafold-machine cat "+file)
		said = strings.TrimSpace(text)
		return err == nil, nil
	})
	said, well := strings.CutSuffix(said, "ended with 0")
	if !well {
		t.Fatalf("the command %s: %s\nlunafold run said:\n%s", name, said, out)
	}
	w.noCommand(t, w.server)
	return strings.TrimSpace(said)
}

// noCommand waits until a server is done with its commands: an update waits for one that has not quite ended (machine.md §6.3, job_runs).
func (w *addWorld) noCommand(t *testing.T, box string) {
	t.Helper()
	poll(t, "the server to be done with its commands", time.Minute, func() (bool, error) {
		_, err := w.console(box, "root", `docker exec lunafold-machine sh -c '! pgrep -f " [_]_keep "'`)
		return err == nil, nil
	})
}

// takeFromList is `lunafold remove` with the owner's yes, and gives what it showed.
func (w *addWorld) takeFromList(t *testing.T, name string) string {
	t.Helper()
	x := startAtTerminal(t, "lunafold remove "+name, w.owned(t, *w.owner, `exec "$@"`, "remove", name))
	asked := x.person(t, w.answers())
	out, code := x.wait(time.Minute)
	if code != 0 || !maps.Equal(asked, map[string]int{askYes: 1, askYesPassword: 1}) {
		t.Fatalf("lunafold remove %s ended with %d and asked %v:\n%s", name, code, asked, plain(out))
	}
	t.Logf("lunafold remove %s showed:\n%s", name, plain(out))
	return plain(out)
}

// takeOff removes the server with `lunafold remove` and then runs there, one after the other, the commands that `npx lunafold
// uninstall` prints for a server.
func (w *addWorld) takeOff(t *testing.T, mac computer) {
	t.Helper()
	w.takeFromList(t, "build-box")
	docker := regexp.MustCompile(`(^|&& )docker `) // "where docker says permission denied there, put sudo in front of it"
	for _, c := range w.uninstallCommands(t, mac) {
		if out, err := w.sshRun("owner@build-box", docker.ReplaceAllString(c, "${1}sudo docker ")); err != nil {
			t.Fatalf("on the server: %s: %v\n%s", c, err, out)
		}
	}
}

// uninstallCommands are the commands for the server that `npx lunafold uninstall` prints on this computer, in their order. A
// copy of the computer's home is uninstalled, so this computer stays one.
func (w *addWorld) uninstallCommands(t *testing.T, mac computer) []string {
	t.Helper()
	copied := w.newComputer(t)
	if err := os.MkdirAll(filepath.Join(copied.home, ".lunafold"), 0o700); err != nil {
		t.Fatal(err)
	}
	// The record of this computer, as the add left it, with what `npx lunafold join` writes there: no setup ran on it (newMac).
	record := map[string]any{}
	text, err := os.ReadFile(filepath.Join(mac.home, ".lunafold", "setup-state.json"))
	if err == nil {
		err = json.Unmarshal(text, &record)
	}
	if err != nil {
		t.Fatal(err)
	}
	record["setupVersion"], record["joined"] = firstVersion, map[string]any{"plan": "paid", "place": nil}
	if text, err = json.Marshal(record); err == nil {
		err = os.WriteFile(filepath.Join(copied.home, ".lunafold", "setup-state.json"), text, 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	res := w.setup(t, copied, w.rel, nil, "y\n", "uninstall")
	t.Logf("uninstall printed:\n%s", res.Out)
	if !slices.Equal(res.Calls, []string{"launchd bootout com.github.hazemdawahi.lunafold"}) {
		t.Errorf("uninstall asked for %v, want only the daemon's launchd job stopped", res.Calls)
	}
	if _, err := os.Stat(filepath.Join(copied.home, ".lunafold", "setup-state.json")); err != nil { // uninstall --purge removes it
		t.Errorf("setup's state after uninstall: %v", err)
	}
	_, lines, found := strings.Cut(res.Out, "on the Linux machine, stop and remove the container:")
	if res.Exit != 0 || !found {
		t.Fatalf("uninstall ended with %d and names no commands for the server", res.Exit)
	}
	var commands []string
	for _, l := range strings.Split(lines, "\n") {
		if _, last, ok := strings.Cut(l, "delete its data and settings: "); ok {
			commands = append(commands, last)
			break
		}
		if c := strings.TrimSpace(l); regexp.MustCompile(`^(docker|sudo) `).MatchString(c) {
			commands = append(commands, c)
		}
	}
	if len(commands) < 3 {
		t.Fatalf("uninstall names %d commands for the server, want the container, what is on the server itself, and the data: %q", len(commands), commands)
	}
	return commands
}
