package imagetest

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/machine/test/routerfixture"
)

// The world of the own-server test (ownserver_test.go): a rented Linux server and the parts of the internet it talks
// to, as containers on one Docker network that has no way out (machine/test/serverbox/Dockerfile).
//
//	server   Ubuntu with an SSH server and a Docker daemon of its own; the machine image runs in there
//	bare     the same server before Docker was installed
//	hub      a registry that answers as ghcr.io with the machine image, and the way in to the two SSH servers
//	router   answers as router.lunafold.test on 443 and hands on to the test router on this computer
//	release  answers as raw.githubusercontent.com and hands on to releaseFiles, which serves install.sh
//
// "This computer" is a home directory of the test. Setup's own code runs there (machine/test/serverbox/setup.ts) and
// reaches the boxes with the system's ssh, a key made for the run, and a configuration and known hosts of its own:
// nothing of the person who runs the test is read or written.
//
// It runs on Docker Desktop and on the Docker engine of a Linux computer (GitHub's runners). The two differ in how a
// container reaches this computer's loopback, where the test router listens: see hostPort.
const (
	registryHost     = "ghcr.io"
	imageRepository  = "hazemdawahi/lunafold-machine"
	releaseFilesHost = "raw.githubusercontent.com"
	serverAlias      = "serverbox"
	otherKeyAlias    = "serverbox-otherkey"
	bareAlias        = "serverbox-bare"
	// The versions of the two releases the test packs, as machine/test/run.sh stamps them: the first into the image
	// under test, the next into the runner it builds for the second release (lunafold-next among the test tools).
	firstVersion = "0.0.0-test"
	nextVersion  = "0.0.1-test"
	// The label on the boxes' network that names the run they belong to: "<host name>:<process id>" (see claim).
	ownerLabel = "dev.lunafold.test.owner"
)

// serverImageDockerfile adds to the image under test what a runner on the server needs for a test: the test router's
// certificate authority among the trusted roots, and for sessions of our own the fake ACP agent with the stand-in claude, so
// that it installs no agent software (machine.md §1.4). Without them it has a npm and a claude that write down each call
// (sessions_test.go), and nothing says that it should fetch no agent. startRunner gives its containers the same with mounts
// and variables; here the product's installer starts the container, and it passes neither. With newRunner the image also
// gets the lunafold binary of its own release in place of the base's, as a real next release has. The certificate comes
// last: it is new with every router fixture, and what is above it stays in the build cache.
func serverImageDockerfile(newRunner bool) string {
	runner := ""
	if newRunner {
		runner = "COPY --chmod=0755 lunafold /usr/local/bin/lunafold\n"
	}
	agent := `COPY --chmod=0755 fake-acp-agent /opt/lunafold-test/fake-acp-agent
COPY --chmod=0755 claude /usr/local/bin/claude
ENV LUNAFOLD_ACP_AGENT_COMMAND='["/opt/lunafold-test/fake-acp-agent"]' LUNAFOLD_SESSIONS=on
`
	if !sessionsOn {
		agent = `RUN rm -f /usr/local/bin/npm
COPY --chmod=0755 stand-in /usr/local/bin/npm
COPY --chmod=0755 stand-in /usr/local/sbin/claude
`
	}
	if bigFilesOn {
		agent += "ENV LUNAFOLD_TEST_HOOKS=1 LUNAFOLD_BIG_FILES=on\n"
	}
	if allAwake {
		agent += "ENV LUNAFOLD_TEST_HOOKS=1 LUNAFOLD_AWAKE=all\n"
	}
	return `ARG BASE=lunafold-machine:test
FROM ${BASE}
ARG RELEASE
LABEL dev.lunafold.test.release="${RELEASE}" org.opencontainers.image.version="${RELEASE}"
` + agent + runner + `COPY --chmod=0644 ca.pem /etc/ssl/certs/lunafold-test-router.pem
`
}

// boxSwitches is sessionsEnv for the shells and the units of a server: ssh takes no environment along.
func boxSwitches() string { return "SERVERBOX_SWITCHES=" + strings.Join(sessionsEnv(), " ") }

type serverWorld struct {
	r    *routerfixture.Router
	repo string
	dir  string

	network, hub, routerEdge, releaseEdge, server, bare, volume string
	more                                                        []string          // containers of one test alone
	images                                                      map[string]string // stage → tag

	desktop     bool   // Docker Desktop: containers reach this computer's loopback as host.docker.internal
	ssh         string // the system's ssh
	sshConfig   string
	binDir      string // holds the test's ssh; first on the PATH setup gets
	lunafoldBin string // the lunafold that setup installs on this computer, as machine/test/run.sh built it
	node        string
	registry    string // the hub's registry as this computer's Docker reaches it
	files       *releaseFiles
	computers   int
	stateLogged bool // a failed step has printed the server's state
	adminToken  string
	// clockSpeed > 1 makes setup's clock go that many times faster: a step whose machine cannot come online sets it,
	// so that setup's wait for it (setupOwnMachineOnlineMs) ends sooner.
	clockSpeed int
	// keepMemory makes each run of setup write what it holds in memory at its end (setupResult.memory).
	keepMemory bool
}

// release is one version of the npm package as the release job packs it, with the machine image it names.
type release struct {
	version string
	image   string // ghcr.io/hazemdawahi/lunafold-machine:<version>@sha256:<digest>
	pkg     string // the package root: package.json, assets/deploy/install.sh, release-digests.json
}

// needBoxes skips a test whose boxes this Docker cannot hold, and tells whether it is Docker Desktop.
func needBoxes(t *testing.T) (desktop bool) {
	t.Helper()
	testImage(t)
	desktop = routerfixture.DockerDesktop()
	if !desktop && runtime.GOOS != "linux" {
		t.Skip("needs Docker Desktop, or the Docker engine of a Linux computer: with another Docker in a virtual machine the boxes have no known way to this computer's loopback, where the test router listens")
	}
	// The releases' images are pushed to the test's own registry, whose certificate is not for the address the push
	// goes to. Only the containerd image store lets a build say so (registry.insecure); the classic one refuses.
	if store, _ := docker("info", "--format", "{{json .DriverStatus}}"); !strings.Contains(store, "io.containerd.snapshotter") {
		t.Skip("needs Docker's containerd image store, which Docker Desktop has and ci.yml's machine job turns on: the classic store cannot push the test's releases to the test's registry")
	}
	return desktop
}

func newServerWorld(t *testing.T) *serverWorld {
	t.Helper()
	desktop := needBoxes(t)
	repo, err := routerfixture.RepoRoot()
	if err != nil {
		t.Fatal(err)
	}
	p := testPrefix() + "sbx-"
	w := &serverWorld{repo: repo, dir: t.TempDir(), desktop: desktop, network: p + "net", hub: p + "hub", routerEdge: p + "router",
		releaseEdge: p + "release", server: p + "server", bare: p + "bare", volume: p + "server-docker", images: map[string]string{}}
	for name, bin := range map[string]*string{"ssh": &w.ssh, "node": &w.node, filepath.Join(testTools(t), "lunafold-computer"): &w.lunafoldBin} {
		if *bin, err = exec.LookPath(name); err != nil {
			t.Fatalf("%v (machine/test/run.sh builds lunafold-computer: this computer's lunafold)", err)
		}
	}
	for _, stage := range []string{"bare", "docker", "net"} {
		w.images[stage] = testPrefix() + "serverbox:" + stage
	}
	w.claim(t)
	t.Cleanup(func() {
		if t.Failed() && !w.stateLogged {
			w.logState(t)
		}
		w.remove()
	})
	w.r = hubOfItsOwn(t)
	for stage, tag := range w.images {
		mustDocker(t, "buildx", "build", "--quiet", "--target", stage, "-t", tag, filepath.Join(repo, "machine", "test", "serverbox"))
	}

	ca := newAuthority(t)
	w.files = serveReleaseFiles(t, ca, releaseFilesHost)
	routerURL, err := url.Parse(w.r.URL)
	if err != nil {
		t.Fatal(err)
	}
	cert, key := ca.issue(t, registryHost)
	mustDockerEnv(t, []string{"SERVERBOX_TLS_CERT=" + cert, "SERVERBOX_TLS_KEY=" + key}, "run", "-d", "--name", w.hub,
		"-p", "127.0.0.1::443", "-p", "127.0.0.1::2201", "-p", "127.0.0.1::2202", "-e", "SERVERBOX_TLS_CERT", "-e", "SERVERBOX_TLS_KEY",
		"--entrypoint", "serverbox-hub", w.images["net"], "2201="+w.server, "2202="+w.bare)
	mustDocker(t, "network", "connect", "--alias", registryHost, w.network, w.hub)
	w.forward(t, w.routerEdge, routerURL.Port(), w.routerHost(t))
	w.forward(t, w.releaseEdge, w.files.port, releaseFilesHost)
	w.registry = w.registryAddress(t)

	sshDir := filepath.Join(w.dir, "ssh")
	if err := os.Mkdir(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"key", "otherkey"} {
		if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "lunafold-own-server-test", "-f", filepath.Join(sshDir, name)).CombinedOutput(); err != nil {
			t.Fatalf("ssh-keygen: %v\n%s", err, out)
		}
	}
	pub, err := os.ReadFile(filepath.Join(sshDir, "key.pub"))
	if err != nil {
		t.Fatal(err)
	}
	boxEnv := []string{"SERVERBOX_AUTHORIZED_KEY=" + strings.TrimSpace(string(pub)), "SERVERBOX_TRUSTED_CA=" + ca.pem, boxSwitches()}
	mustDocker(t, "volume", "create", w.volume)
	mustDockerEnv(t, boxEnv, "run", "-d", "--privileged", "--init", "--name", w.server, "--hostname", serverAlias, "--network", w.network,
		"-v", w.volume+":/var/lib/docker", "-e", "SERVERBOX_AUTHORIZED_KEY", "-e", "SERVERBOX_TRUSTED_CA", "-e", "SERVERBOX_SWITCHES", w.images["docker"])
	mustDockerEnv(t, boxEnv, "run", "-d", "--init", "--name", w.bare, "--hostname", bareAlias, "--network", w.network,
		"-e", "SERVERBOX_AUTHORIZED_KEY", "-e", "SERVERBOX_TRUSTED_CA", "-e", "SERVERBOX_SWITCHES", w.images["bare"])

	// Each box's host key, read on its console: what the owner would check before the first login.
	known := ""
	for alias, box := range map[string]string{serverAlias: w.server, bareAlias: w.bare} {
		poll(t, "the SSH server of "+box, 60*time.Second, func() (bool, error) {
			logs, _ := docker("logs", box)
			return strings.Contains(logs, "Server listening on"), nil
		})
		fields := strings.Fields(mustDocker(t, "exec", box, "cat", "/etc/ssh/ssh_host_ed25519_key.pub"))
		if len(fields) < 2 {
			t.Fatalf("host key of %s: %q", box, fields)
		}
		known += alias + " " + fields[0] + " " + fields[1] + "\n"
	}
	w.sshConfig = filepath.Join(sshDir, "config")
	host := func(alias, port, hostKey, identity string) string {
		return fmt.Sprintf("Host %s\n  HostName 127.0.0.1\n  Port %s\n  HostKeyAlias %s\n  IdentityFile %s\n", alias, port, hostKey, filepath.Join(sshDir, identity))
	}
	config := host(serverAlias, w.publishedPort(t, "2201"), serverAlias, "key") +
		host(otherKeyAlias, w.publishedPort(t, "2201"), serverAlias, "otherkey") +
		host(bareAlias, w.publishedPort(t, "2202"), bareAlias, "key") +
		"Host *\n  IdentitiesOnly yes\n  IdentityAgent none\n  UserKnownHostsFile " + filepath.Join(sshDir, "known_hosts") +
		"\n  GlobalKnownHostsFile /dev/null\n  StrictHostKeyChecking yes\n  BatchMode yes\n  PreferredAuthentications publickey\n  ControlPath none\n"
	w.binDir = filepath.Join(w.dir, "bin")
	if err := os.Mkdir(w.binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	wrapper := "#!/bin/sh\n# The own-server test's ssh: the system's, with the test's own configuration, key and known hosts, and no agent.\n" +
		"SSH_AUTH_SOCK= exec '" + w.ssh + "' -F '" + w.sshConfig + "' \"$@\"\n"
	for path, text := range map[string]string{filepath.Join(sshDir, "known_hosts"): known, w.sshConfig: config} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(w.binDir, "ssh"), []byte(wrapper), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, login := range []string{"owner@" + serverAlias, "root@" + serverAlias, "owner@" + bareAlias} {
		poll(t, "an SSH login as "+login, 30*time.Second, func() (bool, error) {
			_, err := w.sshRun(login, "true")
			return err == nil, nil
		})
	}
	poll(t, "the server's Docker daemon", 60*time.Second, func() (bool, error) {
		_, err := w.console(w.server, "owner", "docker info")
		return err == nil, nil
	})
	// The boxes' packages are Ubuntu's of the day they were built, as on a server a provider hands over; this says
	// which ones a run met.
	here, _ := exec.Command(w.ssh, "-V").CombinedOutput()
	t.Logf("the server box: %s; this computer: %s", strings.Join(strings.Split(w.mustConsole(t, w.server, "root",
		`. /etc/os-release && echo "$PRETTY_NAME"; docker version --format 'Docker {{.Server.Version}}'; echo "compose $(docker compose version --short)"; ssh -V 2>&1`), "\n"), ", "),
		strings.TrimSpace(string(here)))
	return w
}

// claim takes the world's Docker names for this run and removes what a run that was killed left under them. The
// boxes' network is the lock: Docker makes a name once, so of two runs with the same LUNAFOLD_TEST_PREFIX the second
// stops here and says why, instead of both removing each other's boxes. A network is left over, and not another
// run's, when the process that made it is gone, or when it is older than any run lasts.
func (w *serverWorld) claim(t *testing.T) {
	t.Helper()
	host, _ := os.Hostname()
	me := host + ":" + strconv.Itoa(os.Getpid())
	for attempt := 1; ; attempt++ {
		out, err := docker("network", "create", "--internal", "--label", ownerLabel+"="+me, w.network)
		if err == nil {
			return
		}
		held, inspectErr := docker("network", "inspect", "--format", `{{index .Labels "`+ownerLabel+`"}}|{{json .Created}}`, w.network)
		if inspectErr != nil {
			t.Fatalf("docker network create %s: %v\n%s", w.network, err, out)
		}
		owner, created, _ := strings.Cut(strings.TrimSpace(held), "|")
		at, timeErr := time.Parse(time.RFC3339Nano, strings.Trim(created, `"`))
		ownerHost, ownerPid, _ := cutLast(owner, ":")
		pid, pidErr := strconv.Atoi(ownerPid)
		// The processes of another computer or container on the same Docker cannot be seen from here: its run counts
		// as running until its network is an hour old (go test stops a run after 30 minutes).
		alive := owner != me && pidErr == nil && (ownerHost != host || processAlive(pid))
		if alive && (timeErr != nil || time.Since(at) < time.Hour) {
			t.Fatalf("another run of the own-server test (%s, its network %s was made at %s) holds the Docker names beside %s: wait for it to end, or give this run another LUNAFOLD_TEST_PREFIX",
				owner, w.network, strings.Trim(created, `"`), w.network)
		}
		if attempt > 1 {
			t.Fatalf("docker network create %s, after removing what an earlier run left: %v\n%s", w.network, err, out)
		}
		w.remove()
	}
}

func cutLast(s, sep string) (before, after string, found bool) {
	if i := strings.LastIndex(s, sep); i >= 0 {
		return s[:i], s[i+len(sep):], true
	}
	return s, "", false
}

// processAlive tells whether a process of this computer still runs.
func processAlive(pid int) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = p.Signal(syscall.Signal(0))
	return err == nil || errors.Is(err, syscall.EPERM)
}

// hostPort is the address at which a container on Docker's default network reaches a port of this computer's
// loopback. Docker Desktop hands host.docker.internal on to it. A Linux engine has no such way, so there the test
// listens on the address this computer has on Docker's bridge, which nothing outside this computer reaches, and
// relays.
func (w *serverWorld) hostPort(t *testing.T, port string) string {
	t.Helper()
	if w.desktop {
		return "host.docker.internal:" + port
	}
	bridge := ""
	for _, a := range strings.Fields(mustDocker(t, "network", "inspect", "bridge", "--format", "{{range .IPAM.Config}}{{.Gateway}} {{end}}")) {
		if ip := net.ParseIP(a); ip != nil && ip.To4() != nil {
			bridge = a
			break
		}
	}
	err := errors.New("Docker's default network names no IPv4 gateway")
	var ln net.Listener
	if bridge != "" {
		ln, err = net.Listen("tcp", net.JoinHostPort(bridge, "0"))
	}
	if err != nil {
		t.Fatalf("cannot listen on this computer's address on Docker's bridge (%q), where the boxes look for the test router: %v. This test needs Docker Desktop or the Docker engine of this Linux computer; LUNAFOLD_TEST_OWN_SERVER=0 leaves it out",
			bridge, err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			in, err := ln.Accept()
			if err != nil {
				return
			}
			go relay(in, net.JoinHostPort("localhost", port))
		}
	}()
	return ln.Addr().String()
}

// relay hands a connection on to addr and copies both ways until both sides have ended.
func relay(in net.Conn, addr string) {
	defer in.Close()
	out, err := net.Dial("tcp", addr)
	if err != nil {
		return
	}
	defer out.Close()
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(out, in)
		_ = out.(*net.TCPConn).CloseWrite()
		close(done)
	}()
	_, _ = io.Copy(in, out)
	_ = in.(*net.TCPConn).CloseWrite()
	<-done
}

// step runs one part of the test as a subtest. When it fails, the server's state is printed right there, before the
// step's own cleanups and the steps after it change it.
func (w *serverWorld) step(t *testing.T, name string, part func(t *testing.T)) bool {
	t.Helper()
	return t.Run(name, func(t *testing.T) {
		defer func() {
			if t.Failed() {
				w.logState(t)
			}
		}()
		part(t)
	})
}

func (w *serverWorld) routerHost(t *testing.T) string {
	t.Helper()
	u, err := url.Parse(w.r.ServerURL)
	if err != nil || u.Scheme != "https" || u.Port() != "" || u.Hostname() == "" {
		t.Fatalf("the router fixture's server URL %q: %v", w.r.ServerURL, err)
	}
	return u.Hostname()
}

// registryAddress is where this computer's Docker pushes the releases' images: on Docker Desktop the build runs in its
// virtual machine and reaches the hub's published port through this computer; on a Linux engine it reaches the hub's own
// address.
func (w *serverWorld) registryAddress(t *testing.T) string {
	t.Helper()
	if w.desktop {
		return "host.docker.internal:" + w.publishedPort(t, "443")
	}
	return strings.TrimSpace(mustDocker(t, "inspect", "-f", "{{.NetworkSettings.Networks.bridge.IPAddress}}", w.hub)) + ":443"
}

// forward puts a container on the boxes' network that answers on 443 under each alias and hands every connection to a
// port of this computer.
func (w *serverWorld) forward(t *testing.T, name, port string, aliases ...string) {
	t.Helper()
	mustDocker(t, "run", "-d", "--name", name, "--entrypoint", "socat", w.images["net"], "TCP-LISTEN:443,fork,reuseaddr", "TCP:"+w.hostPort(t, port))
	connect := []string{"network", "connect"}
	for _, alias := range aliases {
		connect = append(connect, "--alias", alias)
	}
	mustDocker(t, append(connect, w.network, name)...)
}

// publishedPort is the port of this computer's loopback that leads to a port of the hub.
func (w *serverWorld) publishedPort(t *testing.T, port string) string {
	t.Helper()
	_, p, err := net.SplitHostPort(strings.TrimSpace(strings.Split(mustDocker(t, "port", w.hub, port+"/tcp"), "\n")[0]))
	if err != nil {
		t.Fatalf("published port %s of %s: %v", port, w.hub, err)
	}
	return p
}

// remove takes away everything the world made in this computer's Docker; what is not there is skipped.
func (w *serverWorld) remove() {
	_, _ = docker(append([]string{"rm", "-f", "-v", w.server, w.bare, w.hub, w.routerEdge, w.releaseEdge}, w.more...)...)
	_, _ = docker("volume", "rm", "-f", w.volume)
	_, _ = docker("network", "rm", w.network)
	for _, tag := range w.images {
		_, _ = docker("image", "rm", "-f", tag)
	}
}

// logState prints what helps after a failure: the server's containers, the machine container's state, the runner's
// log, the daemon's, and what the router says of the machine. Without a server box it says what its container did.
func (w *serverWorld) logState(t *testing.T) {
	w.stateLogged = true
	out, err := w.console(w.server, "root", "docker ps -a; echo; docker inspect -f 'lunafold-machine: {{.State.Status}}, {{.RestartCount}} restarts, last exit {{.State.ExitCode}}' lunafold-machine 2>&1; "+
		"docker logs --tail 60 lunafold-machine 2>&1; echo; tail -n 20 /var/log/dockerd.log")
	if err != nil {
		box, _ := docker("logs", "--tail", "30", w.server)
		out += "\nthe server box itself (" + err.Error() + "):\n" + box
	}
	router := "not started"
	if w.r != nil {
		var m machineView
		if err := w.r.Call("machine", nil, &m); err != nil {
			router = err.Error()
		} else {
			router = fmt.Sprintf("%+v", m)
		}
	}
	t.Logf("the server at the failure:\n%s\nthe router's machine: %s", out, router)
}

// nextRunner is the lunafold binary of the test's second release: the same code stamped with nextVersion, which
// machine/test/run.sh builds beside the other test tools.
func nextRunner(t *testing.T) string {
	t.Helper()
	p := filepath.Join(testTools(t), "lunafold-next")
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("LUNAFOLD_TEST_TOOLS: %v (machine/test/run.sh builds it: the runner of the second release)", err)
	}
	return p
}

// publish builds the machine image for a release (serverImageDockerfile on the image under test; with runner, that
// lunafold binary in place of the base's) and pushes it to the hub's registry as the release job pushes to ghcr.io,
// without keeping a copy in this computer's Docker. It returns the reference setup deploys.
func (w *serverWorld) publish(t *testing.T, version, runner string) string {
	t.Helper()
	ctx := filepath.Join(w.dir, "image")
	if _, err := os.Stat(ctx); err != nil {
		if err := os.Mkdir(ctx, 0o700); err != nil {
			t.Fatal(err)
		}
		for name, from := range map[string]string{"ca.pem": w.r.CAFile, "fake-acp-agent": filepath.Join(testTools(t), "fake-acp-agent"), "claude": claudeStandIn(t)} {
			copyFile(t, from, filepath.Join(ctx, name), 0o755)
		}
		if err := os.WriteFile(filepath.Join(ctx, "stand-in"), []byte(standIn), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if runner != "" {
		copyFile(t, runner, filepath.Join(ctx, "lunafold"), 0o755)
	}
	dockerfile := filepath.Join(w.dir, "Dockerfile."+version)
	if err := os.WriteFile(dockerfile, []byte(serverImageDockerfile(runner != "")), 0o600); err != nil {
		t.Fatal(err)
	}
	meta := filepath.Join(w.dir, "image-"+version+".json")
	mustDocker(t, "buildx", "build", "--quiet", "--platform", platform(t), "--provenance=false", "--build-arg", "BASE="+testImage(t), "--build-arg", "RELEASE="+version,
		"--output", "type=image,name="+w.registry+"/"+imageRepository+":"+version+",push=true,store=false,registry.insecure=true", "--metadata-file", meta,
		"-f", dockerfile, ctx)
	var m struct {
		Digest string `json:"containerimage.digest"`
	}
	readJSON(t, meta, &m)
	if !strings.HasPrefix(m.Digest, "sha256:") {
		t.Fatalf("the pushed image has no digest: %+v", m)
	}
	return registryHost + "/" + imageRepository + ":" + version + "@" + m.Digest
}

// pack writes the npm package of a release as setup reads it (setup/scripts/package-assets.mjs and
// write-release-digests.mjs): package.json, the two scripts and release-digests.json with the image. The release's
// install.sh is also what raw.githubusercontent.com serves for its tag.
func (w *serverWorld) pack(t *testing.T, version, image string) release {
	t.Helper()
	root := filepath.Join(w.dir, "npm", version)
	if err := os.MkdirAll(filepath.Join(root, "assets", "deploy"), 0o700); err != nil {
		t.Fatal(err)
	}
	installer, err := os.ReadFile(filepath.Join(w.repo, "deploy", "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	dataKey, err := os.ReadFile(filepath.Join(w.repo, "deploy", "data-key.sh"))
	if err != nil {
		t.Fatal(err)
	}
	_, digest, _ := strings.Cut(image, "@")
	archives := map[string]string{}
	for _, target := range []string{"darwin-arm64", "darwin-amd64", "linux-amd64", "linux-arm64"} {
		archives["lunafold-"+version+"-"+target+".tar.gz"] = strings.Repeat("0", 64) // setup downloads none of them here
	}
	digests, err := json.Marshal(map[string]any{"schemaVersion": 1, "version": version, "repository": "hazemdawahi/lunafold", "archives": archives,
		"image": map[string]string{"repository": registryHost + "/" + imageRepository, "tag": version, "digest": digest, "reference": image}})
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"package.json": []byte(`{"name":"lunafold","version":"` + version + `"}`),
		"release-digests.json": digests, filepath.Join("assets", "deploy", "install.sh"): installer, filepath.Join("assets", "deploy", "data-key.sh"): dataKey} {
		if err := os.WriteFile(filepath.Join(root, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w.files.put("/hazemdawahi/lunafold/v"+version+"/deploy/install.sh", installer)
	return release{version: version, image: image, pkg: root}
}

func copyFile(t *testing.T, from, to string, mode os.FileMode) {
	t.Helper()
	b, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, b, mode); err != nil {
		t.Fatal(err)
	}
}

func mustDockerEnv(t *testing.T, env []string, args ...string) string {
	t.Helper()
	cmd := exec.Command("docker", args...)
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

// console runs a script in a box as one of its users, the way a provider's web console does: not through SSH.
func (w *serverWorld) console(box, user, script string) (string, error) {
	return docker("exec", "-u", user, box, "sh", "-c", script)
}

func (w *serverWorld) mustConsole(t *testing.T, box, user, script string) string {
	t.Helper()
	out, err := w.console(box, user, script)
	if err != nil {
		t.Fatalf("on %s as %s: %s: %v\n%s", box, user, script, err, out)
	}
	return strings.TrimSpace(out)
}

// sshRun runs one command on a box as a person at this computer would: `ssh user@host command`.
func (w *serverWorld) sshRun(login, command string) (string, error) {
	cmd := exec.Command(filepath.Join(w.binDir, "ssh"), "-T", "--", login, command)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + w.dir}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// login opens a terminal on a box: `ssh user@host` with a terminal on the other side, for what a person types there.
func (w *serverWorld) login(t *testing.T, login string) *terminal {
	t.Helper()
	cmd := exec.Command(filepath.Join(w.binDir, "ssh"), "-tt", "--", login)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + w.dir}
	return startTerminal(t, "the terminal of "+login, cmd)
}

// wipeServer puts the server back to the day it was handed over, except for the images its Docker has pulled: no
// Lunafold container, volume, network or directory of any user.
func (w *serverWorld) wipeServer(t *testing.T) {
	t.Helper()
	w.mustConsole(t, w.server, "root", "docker rm -f lunafold-machine > /dev/null 2>&1; docker volume rm -f lunafold-data lunafold-home lunafold-users lunafold-work > /dev/null; "+
		"docker network rm lunafold-machine_default > /dev/null 2>&1; rm -rf /root/.lunafold /home/owner/.lunafold /home/plain/.lunafold")
}

// ---- this computer ---------------------------------------------------------------------------------------------

// computer is a home directory in which setup keeps its state, as on the owner's Mac.
type computer struct{ home string }

func (w *serverWorld) newComputer(t *testing.T) computer {
	t.Helper()
	w.computers++
	home := filepath.Join(w.dir, fmt.Sprintf("mac%d", w.computers))
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	return computer{home: home}
}

// pastedToken makes setup's state on the computer that of a setup from before D-355, which took a claude setup-token
// token and recorded the kind and the time.
func (c computer) pastedToken(t *testing.T) {
	t.Helper()
	path := filepath.Join(c.home, ".lunafold", "setup-state.json")
	state := map[string]any{}
	readJSON(t, path, &state)
	state["credential"] = map[string]any{"kind": "oauth", "setAt": time.Now().UnixMilli()}
	b, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// lunafold runs a command of the lunafold that setup installed on a computer. With the test hooks it keeps no secret in
// a Keychain, and this one's home is the test's.
func (w *serverWorld) lunafold(mac computer, stdin string, args ...string) (string, error) {
	cmd := exec.Command(w.lunafoldBin, args...)
	cmd.Env = w.computerEnv(mac)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (w *serverWorld) computerEnv(mac computer) []string {
	return append(sessionsEnv(), "PATH="+w.binDir+":/usr/bin:/bin:/usr/sbin", "HOME="+mac.home, "LUNAFOLD_TEST_HOOKS=1", "LUNAFOLD_TEST_SECRETS_DIR="+filepath.Join(mac.home, "secrets"),
		"LUNAFOLD_TEST_CA_FILE="+w.r.CAFile)
}

type enrollment struct {
	Code      string `json:"code"`
	ExpiresAt int64  `json:"expiresAt"`
}

func (w *serverWorld) enrollmentCode(t *testing.T) *enrollment {
	t.Helper()
	var e enrollment
	if err := w.r.Call("enrollmentCode", nil, &e); err != nil {
		t.Fatal(err)
	}
	return &e
}

// setupResult is how a run of setup ended: what it printed (with what ssh relayed from the server), its exit status
// and, for a failure, setup's own error.
type setupResult struct {
	Out   string
	Exit  int
	OK    bool `json:"ok"`
	Error *struct {
		Code    string  `json:"code"`
		Message string  `json:"message"`
		Hint    *string `json:"hint"`
	} `json:"error"`
	// Calls are what setup asked of the parts the test never runs (launchd).
	Calls []string `json:"calls"`
	// memory is the file with what the run held in memory at its end (serverWorld.keepMemory).
	memory string
}

type setupRun struct {
	*terminal
	result, memory string
}

// fastSetupClock makes setup's clock go 8 times faster for the rest of the step: its wait for a machine that cannot
// come online (setupOwnMachineOnlineMs, 2 minutes) ends after 15 seconds.
func (w *serverWorld) fastSetupClock(t *testing.T) {
	w.clockSpeed = 8
	t.Cleanup(func() { w.clockSpeed = 0 })
}

// startSetup starts `npx lunafold@<release> <argv>` on a computer (machine/test/serverbox/setup.ts runs setup's own
// code). enrollment is the code a first install gets from the router's bootstrap.
func (w *serverWorld) startSetup(t *testing.T, mac computer, rel release, code *enrollment, argv ...string) *setupRun {
	t.Helper()
	w.computers++
	result := filepath.Join(w.dir, fmt.Sprintf("setup%d.json", w.computers))
	if w.adminToken == "" {
		var tok struct {
			Token string `json:"token"`
		}
		if err := w.r.Call("adminToken", nil, &tok); err != nil || tok.Token == "" {
			t.Fatalf("the router fixture's admin token: %v", err)
		}
		w.adminToken = tok.Token
	}
	env := map[string]string{"PATH": w.binDir + ":/usr/bin:/bin", "HOME": mac.home}
	for _, kv := range sessionsEnv() {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	if bigFilesOn {
		env["LUNAFOLD_BIG_FILES"] = "on"
	}
	request := map[string]any{"home": mac.home, "pkgRoot": rel.pkg, "argv": argv, "routerHost": w.routerHost(t), "routerUrl": w.r.URL,
		"adminToken": w.adminToken, "env": env, "lunafold": w.lunafoldBin, "result": result}
	if code != nil {
		request["enrollment"] = code
	}
	if w.clockSpeed > 1 {
		request["clockSpeed"] = w.clockSpeed
	}
	memory := ""
	if w.keepMemory {
		memory = strings.TrimSuffix(result, ".json") + ".heapsnapshot"
		request["memory"] = memory
	}
	req, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(result+".request", req, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(w.node, "--experimental-transform-types", "--disable-warning=ExperimentalWarning",
		filepath.Join(w.repo, "machine", "test", "serverbox", "setup.ts"), result+".request")
	cmd.Dir = mac.home
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + mac.home, "TMPDIR=" + os.TempDir(), "NO_COLOR=1", "NODE_EXTRA_CA_CERTS=" + w.r.CAFile}
	return &setupRun{terminal: startTerminal(t, "lunafold "+strings.Join(argv, " "), cmd), result: result, memory: memory}
}

// plan is the owner's Enter for his Claude plan, which setup asks about for sessions of our own only.
func (s *setupRun) plan() {
	if sessionsOn {
		s.typeText(answerPlan)
	}
}

// signIn is the owner at Claude's own sign-in on the server, which setup opens on this terminal for sessions of our own: he
// pastes the code of Claude's page.
func (s *setupRun) signIn() {
	s.t.Helper()
	if !sessionsOn {
		return
	}
	s.expect(msgPasteCode, 5*time.Minute)
	s.typeText(fakeCode + "\n")
}

func (s *setupRun) finish(t *testing.T) setupResult {
	t.Helper()
	res := setupResult{memory: s.memory}
	res.Out, res.Exit = s.wait(5 * time.Minute)
	b, err := os.ReadFile(s.result)
	if err == nil {
		err = json.Unmarshal(b, &res)
	}
	if err != nil {
		t.Fatalf("%s ended with %d and no result (%v):\n%s", s.what, res.Exit, err, res.Out)
	}
	return res
}

// setup runs setup to its end with answers typed ahead for its questions.
func (w *serverWorld) setup(t *testing.T, mac computer, rel release, code *enrollment, answers string, argv ...string) setupResult {
	t.Helper()
	s := w.startSetup(t, mac, rel, code, argv...)
	s.typeText(answers)
	s.closeInput()
	return s.finish(t)
}

// ---- a command with a person at its keyboard -------------------------------------------------------------------

// terminal is a running command: what it prints is kept, and the test types into it.
type terminal struct {
	t    *testing.T
	what string
	cmd  *exec.Cmd
	in   io.WriteCloser
	mu   sync.Mutex
	out  bytes.Buffer
	done chan struct{}
	// Of a program at a real terminal (startAtTerminal): when it started, and up to where person has read.
	began time.Time
	heard int
}

func (x *terminal) Write(p []byte) (int, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.out.Write(p)
}

func startTerminal(t *testing.T, what string, cmd *exec.Cmd) *terminal {
	t.Helper()
	x := &terminal{t: t, what: what, cmd: cmd, done: make(chan struct{})}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	x.in = in
	cmd.Stdout = x
	cmd.Stderr = x
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // what it starts ends with it, a sign-in that waits for its code too
	if err := cmd.Start(); err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	go func() {
		_ = cmd.Wait()
		close(x.done)
	}()
	t.Cleanup(func() {
		select {
		case <-x.done:
		default:
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-x.done
		}
	})
	return x
}

func (x *terminal) printed() string {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.out.String()
}

// expect waits until the command has printed text.
func (x *terminal) expect(text string, timeout time.Duration) {
	x.t.Helper()
	deadline := time.Now().Add(timeout)
	for !strings.Contains(x.printed(), text) {
		select {
		case <-x.done:
			if !strings.Contains(x.printed(), text) {
				x.t.Fatalf("%s ended without printing %q:\n%s", x.what, text, x.printed())
			}
		case <-time.After(20 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			x.t.Fatalf("%s did not print %q within %s:\n%s", x.what, text, timeout, x.printed())
		}
	}
}

func (x *terminal) typeText(s string) {
	x.t.Helper()
	if _, err := io.WriteString(x.in, s); err != nil {
		x.t.Fatalf("%s: typing: %v\n%s", x.what, err, x.printed())
	}
}

func (x *terminal) closeInput() { _ = x.in.Close() }

// wait returns everything the command printed and its exit status once it has ended.
func (x *terminal) wait(timeout time.Duration) (string, int) {
	x.t.Helper()
	select {
	case <-x.done:
	case <-time.After(timeout):
		x.t.Fatalf("%s did not end within %s:\n%s", x.what, timeout, x.printed())
	}
	return x.printed(), x.cmd.ProcessState.ExitCode()
}

// ---- the stand-in internet's certificate authority and release files --------------------------------------------

// authority signs for the names of the stand-in internet (ghcr.io, raw.githubusercontent.com); the boxes trust it.
type authority struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  string
}

func newAuthority(t *testing.T) *authority {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Lunafold own-server test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(48 * time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return &authority{cert: cert, key: key, pem: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))}
}

// issue returns a server certificate and its key for host, as PEM.
func (a *authority) issue(t *testing.T, host string) (certPEM, keyPEM string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, err := rand.Int(rand.Reader, big.NewInt(1<<62))
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: host}, DNSNames: []string{host},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(48 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, a.cert, &key.PublicKey, a.key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}))
}

// releaseFiles serves, over https on this computer's loopback, the files a server downloads from the repository's
// release tags; the release container makes it raw.githubusercontent.com for the boxes.
type releaseFiles struct {
	port     string
	mu       sync.Mutex
	files    map[string][]byte
	requests []string
}

func serveReleaseFiles(t *testing.T, ca *authority, host string) *releaseFiles {
	t.Helper()
	certPEM, keyPEM := ca.issue(t, host)
	cert, err := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM))
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &releaseFiles{files: map[string][]byte{}}
	_, f.port, _ = net.SplitHostPort(ln.Addr().String())
	srv := &http.Server{TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}, ReadHeaderTimeout: 10 * time.Second,
		Handler: http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
			f.mu.Lock()
			f.requests = append(f.requests, req.Method+" "+req.Host+req.URL.Path)
			body, ok := f.files[req.URL.Path]
			f.mu.Unlock()
			if !ok || req.Method != http.MethodGet {
				http.NotFound(rw, req)
				return
			}
			rw.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = rw.Write(body)
		})}
	go func() { _ = srv.ServeTLS(ln, "", "") }()
	t.Cleanup(func() { _ = srv.Close() })
	return f
}

func (f *releaseFiles) put(path string, body []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files[path] = body
}

// asked returns the requests since the last call.
func (f *releaseFiles) asked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.requests
	f.requests = nil
	return r
}
