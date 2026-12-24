//go:build !windows

package datapipe

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The whole straight path with nothing stood in for but the two stores: this computer's ssh, the SSH server of a Linux
// server in Docker (machine/test/serverbox) with a Docker daemon of its own, the restricted line, `docker exec -i` with and
// without sudo, and the real `lunafold runner data-pipe` in a container there. LUNAFOLD_TEST_DOCKER=1 asks for it.
func TestInAContainerOverSSH(t *testing.T) {
	if os.Getenv("LUNAFOLD_TEST_DOCKER") != "1" {
		t.Skip("set LUNAFOLD_TEST_DOCKER=1: it needs Docker")
	}
	prefix := os.Getenv("LUNAFOLD_TEST_PREFIX")
	if prefix == "" {
		prefix = "lunafold-test-"
	}
	run := func(stdin []byte, name string, args ...string) (string, error) {
		cmd := exec.Command(name, args...)
		cmd.Stdin = bytes.NewReader(stdin)
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux")
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	must := func(stdin []byte, name string, args ...string) string {
		t.Helper()
		out, err := run(stdin, name, args...)
		if err != nil {
			t.Fatalf("%s %s: %v\n%s", name, strings.Join(args[:min(4, len(args))], " "), err, out)
		}
		return out
	}

	box, volume, image := prefix+"pipe", prefix+"pipe-docker", prefix+"serverbox:docker"
	must(nil, "docker", "buildx", "build", "--quiet", "--target", "docker", "-t", image, "../../../../machine/test/serverbox")
	clean := func() {
		run(nil, "docker", "rm", "-f", "-v", box)
		run(nil, "docker", "volume", "rm", "-f", volume)
	}
	clean()
	t.Cleanup(clean)
	must(nil, "docker", "run", "-d", "--privileged", "--init", "--name", box, "-p", "127.0.0.1::22", "-v", volume+":/var/lib/docker", "-e", "SERVERBOX_AUTHORIZED_KEY=none", image)
	inBox := func(stdin []byte, args ...string) string {
		t.Helper()
		return must(stdin, "docker", append([]string{"exec", "-i", box}, args...)...)
	}
	for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(500 * time.Millisecond) {
		out, err := run(nil, "docker", "exec", box, "docker", "info")
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the server's own Docker does not start: %s", out)
		}
	}

	// The machine: an image with the real program and, in place of the runner, this test's own (standIn, "runner").
	dir := t.TempDir()
	t.Setenv("GOARCH", must(nil, "docker", "version", "--format", "{{.Server.Arch}}"))
	must(nil, "go", "build", "-trimpath", "-o", dir+"/lunafold", "../../../cmd/lunafold")
	must(nil, "go", "test", "-c", "-o", dir+"/test", ".")
	var files bytes.Buffer
	tw := tar.NewWriter(&files)
	for _, d := range []string{"tmp/", "data/", "data/state/"} {
		tw.WriteHeader(&tar.Header{Name: d, Typeflag: tar.TypeDir, Mode: 0o755})
	}
	for name, from := range map[string]string{"usr/local/bin/lunafold": "lunafold", "runner": "test"} {
		b := []byte(readFile(t, dir, from))
		tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(b))})
		tw.Write(b)
	}
	tw.Close()
	inBox(files.Bytes(), "docker", "import", "--change", "ENV PATH=/usr/local/bin", "-", "machine")

	big, many := alike("data/train.bin", 1, 1<<30), alike("runs", 50000, 50000*4000)
	small := alike("data/a.bin", 1, 5)
	transfer := func(set contract.DataSet, from, to string) contract.DataTransfer {
		return contract.DataTransfer{TransferID: contract.NewID(contract.IDPrefixDataTransfer, time.Now()), Set: set, From: from, To: to, Secret: newChallenge()}
	}
	first := transfer(small, laptopID, machineID)
	known := []contract.DataTransfer{first, transfer(big, laptopID, machineID), transfer(big, machineID, laptopID),
		transfer(many, laptopID, machineID), transfer(many, machineID, laptopID)}
	start := func(known []contract.DataTransfer) {
		told, err := json.Marshal(known)
		if err != nil {
			t.Fatal(err)
		}
		inBox(nil, "docker", "run", "-d", "--name", "lunafold-machine", "-e", standInEnv+"=runner", "-e", standInDir+"=/data/state", "-e", standInTransfers+"="+string(told), "machine", "/runner")
	}
	start(known)

	port, err := strconv.Atoi(strings.TrimPrefix(must(nil, "docker", "port", box, "22/tcp"), "127.0.0.1:"))
	if err != nil {
		t.Fatal(err)
	}
	hostKey := inBox(nil, "cat", "/etc/ssh/ssh_host_ed25519_key.pub")
	for _, c := range []struct {
		user string
		sudo bool
	}{{"owner", false}, {"plain", true}} { // owner may use Docker; plain only through sudo, which does not ask it
		t.Run(c.user, func(t *testing.T) {
			h, err := NewHost(context.Background(), filepath.Join(t.TempDir(), machineID), machineID, Address{Host: "127.0.0.1", Port: port, User: c.user}, []string{hostKey})
			if err != nil {
				t.Fatal(err)
			}
			line, err := h.KeyLine(laptopID, "lunafold-machine", c.sudo)
			if err != nil {
				t.Fatal(err)
			}
			inBox([]byte(line+"\n"), "sh", "-c", "cat > /home/"+c.user+"/.ssh/authorized_keys")
			p := NewPipe(PipeOptions{Host: h, Self: laptopID, Store: new(stamp)})
			defer p.Close()
			for _, tr := range known {
				began := time.Now()
				if err := p.Run(ctxFor(t, 5*time.Minute), tr); err != nil {
					t.Fatalf("%s: %v\n%s", tr.Set.Path, err, inBox(nil, "docker", "logs", "lunafold-machine"))
				}
				way, took := "to the server", time.Since(began)
				if tr.To == laptopID {
					way = "from the server"
				}
				t.Logf("%d files, %d MB %s: %s, %.0f MB/s", tr.Set.Files, tr.Set.Size/1e6, way, took.Round(time.Millisecond), float64(tr.Set.Size)/1e6/took.Seconds())
			}

			// Whoever has the key cannot get anything else out of it.
			for _, args := range [][]string{{"data", "id"}, {"-s", "data", "sftp"}, {"-tt", "data"}} {
				cmd := exec.CommandContext(ctxFor(t, 30*time.Second), "ssh", append([]string{"-F", filepath.Join(h.Dir, "config")}, args...)...)
				if out, _ := cmd.CombinedOutput(); strings.Contains(string(out), "uid=") {
					t.Errorf("ssh %v: %s", args, out)
				}
			}
		})
	}

	// The container is made anew, by another Lunafold: it answers at the same address with the same host key, and is not
	// taken for the machine. A stopped one ends the path at once.
	h, err := NewHost(context.Background(), filepath.Join(t.TempDir(), machineID), machineID, Address{Host: "127.0.0.1", Port: port, User: "owner"}, []string{hostKey})
	if err != nil {
		t.Fatal(err)
	}
	line, err := h.KeyLine(laptopID, "lunafold-machine", false)
	if err != nil {
		t.Fatal(err)
	}
	inBox([]byte(line+"\n"), "sh", "-c", "cat > /home/owner/.ssh/authorized_keys")
	p := NewPipe(PipeOptions{Host: h, Self: laptopID, Store: new(stamp)})
	defer p.Close()
	inBox(nil, "docker", "rm", "-f", "lunafold-machine")
	began := time.Now()
	if err := p.Run(ctxFor(t, time.Minute), first); !isLost(err) || time.Since(began) > openMax {
		t.Errorf("no container: after %s: %v", time.Since(began), err)
	}
	other := first
	other.Secret = newChallenge()
	start([]contract.DataTransfer{other})
	if err := p.Run(ctxFor(t, time.Minute), first); !contract.IsCode(err, contract.CodeUnauthorized) {
		t.Errorf("another Lunafold: %v", err)
	}
	if err := p.Run(ctxFor(t, time.Minute), known[1]); !contract.IsCode(err, contract.CodeNotFound) {
		t.Errorf("a transfer it does not know: %v", err)
	}
}
