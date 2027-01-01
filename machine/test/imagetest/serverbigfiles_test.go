package imagetest

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	bigSize = 2 << 30
	// bigMove is for a look (dataLookAfterEventMs), a try that failed (dataRetryMs) and the bytes, on a slow computer.
	bigMove = 12 * time.Minute
)

// TestOwnServerBigFiles sends big files between this computer's daemon and a server with a real SSH server and a real
// Docker, through the key that setup's own code puts there while it installs the server: 2 GiB there and 2 GiB back, and
// 1 GiB while the server's container is replaced. The files of 2 GiB have holes.
func TestOwnServerBigFiles(t *testing.T) {
	if os.Getenv("LUNAFOLD_TEST_OWN_SERVER") != "1" {
		t.Skip("LUNAFOLD_TEST_OWN_SERVER is not 1; sh machine/test/run.sh --own-server runs this test")
	}
	if !bigFilesOn {
		t.Skip("the separate way for very large files is asleep; LUNAFOLD_TEST_BIG_FILES=on runs this test")
	}
	w := newServerWorld(t)
	rel := w.pack(t, firstVersion, w.publish(t, firstVersion, ""))
	// Not in t.TempDir(): below it the path of the daemon's socket would be too long on a Mac.
	dir, err := os.MkdirTemp("/tmp", "lunafold-big-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	long := w.dir
	w.dir = dir
	mac := w.newMac(t, w.r.URL)
	w.dir = long
	project := filepath.Join(mac.home, "Demo", "train")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	// What git ignores in a data folder goes straight between the two; any other file of this size goes through the router while that has
	// room for it (data.md §2.1).
	if err := os.WriteFile(filepath.Join(project, ".gitignore"), []byte("data/\nresults/\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.startDaemon(t, mac)
	owner := "owner@" + serverAlias
	const keys = "cat ~/.ssh/authorized_keys"
	before := w.mustConsole(t, w.server, "owner", keys)
	var server, session string

	if !w.step(t, "setup installs the server and puts the key for big files there", func(t *testing.T) {
		s := w.startSetup(t, mac, rel, w.enrollmentCode(t), "init", "--machine", "own", "--own-host", owner)
		s.plan()
		s.signIn()
		res := s.finish(t)
		wantOK(t, res, msgInstalled)
		if strings.Contains(res.Out, "big files") {
			t.Errorf("setup speaks of big files:\n%s", res.Out)
		}
		server = w.machineDevice(t).DeviceID
		added, ok := strings.CutPrefix(w.mustConsole(t, w.server, "owner", keys), before+"\n")
		if !ok || strings.Contains(added, "\n") || !strings.HasPrefix(added, `restrict,command="docker exec -i lunafold-machine lunafold runner data-pipe" ssh-ed25519 `) ||
			!strings.HasSuffix(added, " lunafold-data:"+w.r.LaptopDeviceID) {
			t.Errorf("what setup added to authorized_keys: %q", added)
		}
		if _, err := os.Stat(filepath.Join(mac.home, ".lunafold", "secrets", "data", server, "config")); err != nil {
			t.Error(err)
		}
		// The server is picked for the project: only then do its big files go there.
		if !sessionsOn {
			runs(t, w.r, "cd train && echo ready")
			return
		}
		w.waitClaude(t, "claude.ai")
		var req sessionRequest
		if err := w.r.Call("createSession", map[string]any{"prompt": "fake:echo ready", "cwd": "train", "deviceId": server}, &req); err != nil {
			t.Fatal(err)
		}
		session = waitTurnDone(t, w.r, waitCreated(t, w.r, req.RequestID)).SessionID
	}) {
		t.Fatal("there is no way to the server, so nothing else was run")
	}

	w.step(t, "2 GiB go to the server", func(t *testing.T) {
		path := filepath.Join(project, "data", "there.bin")
		want := writeSparse(t, path, bigSize)
		w.look(t, mac)
		w.waitOnServer(t, "data/there.bin", want)
	})

	w.step(t, "1 GiB goes on after the container was replaced in the middle of it", func(t *testing.T) {
		path := filepath.Join(project, "data", "replaced.bin")
		want := writeNoise(t, path, 1<<30)
		old := w.container(t, "{{.Id}}")
		// The box itself removes the container as soon as the first part of the file is there. Between two computers in one machine 1 GiB
		// takes a second or two, so the look is a loop inside the container that starts no program, and then the line is held still
		// at once. The whole file ends the look too, and the test says so.
		cut := exec.Command("docker", "exec", "-u", "owner", w.server, "sh", "-c", `docker exec lunafold-machine sh -c '
while :; do
  for f in /work/.lunafold-data/*/partial/*/* /Users/.lunafold-data/*/partial/*/* /work/*/train/data/replaced.bin /Users/*/*/train/data/replaced.bin; do
    if [ -s "$f" ]; then break 2; fi
  done
done
for p in $(grep -la "data[-]pipe" /proc/[0-9]*/cmdline 2> /dev/null); do p=${p#/proc/}; kill -STOP "${p%/cmdline}"; done
du -k "$f"'
docker rm -f lunafold-machine > /dev/null && docker compose --project-directory ~/.lunafold -f ~/.lunafold/compose.yaml up -d`)
		out := startTerminal(t, "the replacement of the container", cut)
		w.look(t, mac)
		said, code := out.wait(bigMove)
		if code != 0 {
			t.Fatalf("the container was not replaced:\n%s", said)
		}
		if now := w.container(t, "{{.Id}}"); now == old {
			t.Fatal("the container is the old one")
		}
		if at := w.onServer("data/replaced.bin"); at != "" {
			t.Fatalf("%s was there before the container went: make the file larger. The look saw:\n%s", at, said)
		}
		w.waitMachine(t, "ready")
		w.waitOnServer(t, "data/replaced.bin", want)
	})

	w.step(t, "2 GiB come home", func(t *testing.T) {
		const write = "mkdir -p results && dd if=/dev/urandom of=results/.lunafold-tmp-back bs=1M count=16 2> /dev/null && truncate -s 2G results/.lunafold-tmp-back && " +
			"mv results/.lunafold-tmp-back results/back.bin && touch -d 2026-01-02 results/back.bin"
		if !sessionsOn {
			begins(t, w.r, "cd train && "+write)
		} else if err := w.r.Call("prompt", map[string]any{"sessionId": session, "text": "fake:run " + write}, nil); err != nil {
			t.Fatal(err)
		}
		at := ""
		poll(t, "the job to write its result", 2*time.Minute, func() (bool, error) {
			at = w.onServer("results/back.bin")
			return at != "", nil
		})
		want := w.runnerFile(t, "sha256sum '"+at+"' | cut -d' ' -f1")
		home := filepath.Join(project, "results", "back.bin")
		poll(t, "the result to be on this computer", bigMove, func() (bool, error) {
			_, err := os.Stat(home)
			return err == nil, nil
		})
		if got := digest(t, home); got != want {
			t.Errorf("the first look at the result finds %s, want %s", got, want)
		}
	})

	w.step(t, "uninstall takes the key away", func(t *testing.T) {
		res := w.setup(t, mac, rel, nil, "y\n", "uninstall")
		wantOK(t, res)
		if strings.Contains(res.Out, "lunafold-data:") {
			t.Errorf("uninstall names a line that stays:\n%s", res.Out)
		}
		if now := w.mustConsole(t, w.server, "owner", keys); now != before {
			t.Errorf("authorized_keys after uninstall:\n%s\nwant:\n%s", now, before)
		}
		if left, _ := os.ReadDir(filepath.Join(mac.home, ".lunafold", "secrets", "data")); len(left) > 0 {
			t.Errorf("this computer keeps %v", left)
		}
	})
}

// startDaemon runs `lunafold daemon` on a computer until the test ends. No agent works there.
func (w *serverWorld) startDaemon(t *testing.T, mac computer) {
	t.Helper()
	log, err := os.Create(filepath.Join(mac.home, "daemon.log"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(w.lunafoldBin, "daemon")
	cmd.Dir, cmd.Stdout, cmd.Stderr = mac.home, log, log
	cmd.Env = append(w.computerEnv(mac), `LUNAFOLD_ACP_AGENT_COMMAND=["/usr/bin/false"]`)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
		log.Close()
		if t.Failed() {
			said, _ := os.ReadFile(log.Name())
			wrote, _ := os.ReadFile(filepath.Join(mac.home, ".lunafold", "logs", "daemon.log"))
			t.Logf("the daemon said:\n%s\nand its log ends with:\n%s", lastLines(string(said), 20), lastLines(string(wrote), 60))
		}
	})
	poll(t, "the daemon to be connected", time.Minute, func() (bool, error) {
		out, _ := w.lunafold(mac, "", "status")
		return strings.HasPrefix(out, "Connected."), nil
	})
}

// look makes the daemon look at its files now, and not two minutes after something changed.
func (w *serverWorld) look(t *testing.T, mac computer) {
	t.Helper()
	if out, err := w.lunafold(mac, "", "sync", "rescan"); err != nil {
		t.Fatalf("lunafold sync rescan: %v\n%s", err, out)
	}
}

// onServer is where the project's file is in the machine's container, "" before it is there.
func (w *serverWorld) onServer(path string) string {
	out, _ := w.console(w.server, "owner", "docker exec lunafold-machine find /Users /work -name .lunafold-data -prune -o -path '*/train/"+path+"' -type f -print 2> /dev/null")
	return strings.TrimSpace(out)
}

// waitOnServer waits until the project's file is on the server. It appears whole.
func (w *serverWorld) waitOnServer(t *testing.T, path, want string) {
	t.Helper()
	at, start := "", time.Now()
	poll(t, path+" to be on the server", bigMove, func() (bool, error) {
		at = w.onServer(path)
		return at != "", nil
	})
	t.Logf("time: %s was there after %s", path, time.Since(start).Round(time.Second))
	if got := w.runnerFile(t, "sha256sum '"+at+"' | cut -d' ' -f1"); got != want {
		t.Errorf("the first look at %s finds %s, want %s", path, got, want)
	}
	if owner := w.runnerFile(t, "stat -c %U '"+at+"'"); owner != "luna" {
		t.Errorf("%s belongs to %s, want the agents' user", path, owner)
	}
}

// writeSparse makes a file with noise at its start and in its middle and holes everywhere else, and returns its SHA-256.
func writeSparse(t *testing.T, path string, size int64) string {
	t.Helper()
	return writeOld(t, path, func(f *os.File) error {
		if err := f.Truncate(size); err != nil {
			return err
		}
		for i, at := range []int64{0, size / 2} {
			if _, err := io.CopyN(io.NewOffsetWriter(f, at), noise(byte(i)), 8<<20); err != nil {
				return err
			}
		}
		return nil
	})
}

// writeNoise makes a file that has no holes.
func writeNoise(t *testing.T, path string, size int64) string {
	t.Helper()
	return writeOld(t, path, func(f *os.File) error {
		_, err := io.CopyN(f, noise(9), size)
		return err
	})
}

func noise(seed byte) io.Reader { return rand.NewChaCha8([32]byte{seed}) }

// writeOld makes a file that nobody has changed for a while, which appears whole.
func writeOld(t *testing.T, path string, write func(f *os.File) error) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	fresh := filepath.Join(filepath.Dir(path), ".lunafold-tmp-"+filepath.Base(path))
	f, err := os.Create(fresh)
	if err != nil {
		t.Fatal(err)
	}
	err = write(f)
	f.Close()
	if err == nil {
		err = os.Rename(fresh, path)
	}
	if err == nil { // last: the daemon takes an old file of the first name for one that a crash left
		old := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		err = os.Chtimes(path, old, old)
	}
	if err != nil {
		t.Fatal(err)
	}
	return digest(t, path)
}

func digest(t *testing.T, path string) string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(h.Sum(nil))
}
