//go:build !windows

package inuse

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The agent of these tests: in a container that is luna, whom the runner has to look as (TestInAContainer); elsewhere it is
// this user.
var agentUID, agentGID = -1, -1

func TestMain(m *testing.M) {
	if runtime.GOOS == "linux" && os.Getuid() == 0 {
		agentUID, agentGID = 1000, 1000
	}
	os.Exit(m.Run())
}

// agent runs a shell script as the agent does, in a folder, until the test is over. The script says "ready" first. change gives
// it another identity.
func agent(t *testing.T, dir, script string, change ...func(*syscall.SysProcAttr)) *exec.Cmd {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", script+"\necho ready\nwhile :; do sleep 1; done")
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if agentUID >= 0 {
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: uint32(agentUID), Gid: uint32(agentGID)}
	}
	for _, fn := range change {
		fn(cmd.SysProcAttr)
	}
	cmd.Stderr = os.Stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stop(cmd) })
	if l, err := bufio.NewReader(out).ReadString('\n'); l != "ready\n" {
		t.Fatalf("the agent's program said %q, %v", l, err)
	}
	return cmd
}

func stop(cmd *exec.Cmd) {
	if cmd.ProcessState == nil {
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		cmd.Wait()
	}
}

// project is a folder of the agent's, with a file in it, by the name the kernel has for it.
func project(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(dir, "Project")
	for _, d := range []string{"data", "other"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o777); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"data/train.bin", "other/x"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o666); err != nil {
			t.Fatal(err)
		}
	}
	if agentUID >= 0 {
		for p := dir; strings.HasPrefix(p, os.TempDir()+"/"); p = filepath.Dir(p) {
			os.Chmod(p, 0o777)
		}
		filepath.WalkDir(dir, func(p string, _ os.DirEntry, _ error) error { return os.Chmod(p, 0o777) })
	}
	return dir
}

// used is what Look finds, sorted, the folders and files that several processes of one script hold once.
func used(t *testing.T, root string) []contract.DataOpen {
	t.Helper()
	open, err := Look(agentUID, agentGID)(context.Background(), root)
	for range 12 {
		if !errors.Is(err, errLate) {
			break
		}
		open, err = Look(agentUID, agentGID)(context.Background(), root) // a program that hangs holds up every look: ask again, as data does
	}
	if err != nil {
		t.Fatalf("Look: %v", err)
	}
	slices.SortFunc(open, func(a, b contract.DataOpen) int { return strings.Compare(fmt.Sprint(a), fmt.Sprint(b)) })
	return slices.Compact(open)
}

// unused waits until nobody uses root: a program that was killed takes a moment to end.
func unused(t *testing.T, root string) {
	t.Helper()
	for range 200 {
		if len(used(t, root)) == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Errorf("still used: %+v", used(t, root))
}

// data.md §5.7: a working folder, an open file, a file that is open for writing; and nothing once they are gone.
func TestLook(t *testing.T) {
	for _, c := range []struct {
		name, dir, script string
		root              string
		want              []contract.DataOpen // paths below the project
	}{
		{"a folder", "data", "", ".", []contract.DataOpen{{Path: "data", Folder: true}}},
		{"the root itself", "data", "", "data", []contract.DataOpen{{Path: "data", Folder: true}}},
		{"a file to read", "/", "exec 3<'%s/data/train.bin'", "data", []contract.DataOpen{{Path: "data/train.bin"}}},
		{"a file to write", "/", "exec 3>>'%s/data/train.bin'", "data", []contract.DataOpen{{Path: "data/train.bin", Writing: true}}},
		{"a file to read and write", "/", "exec 3<>'%s/data/train.bin'", "data", []contract.DataOpen{{Path: "data/train.bin", Writing: true}}},
		{"the file as the root", "/", "exec 3<'%s/data/train.bin'", "data/train.bin", []contract.DataOpen{{Path: "data/train.bin"}}},
		{"another folder", "other", "exec 3<'%s/other/x'", "data", nil},
		{"a name that starts the same", "/", "mkdir -p '%[1]s/data2'; exec 3>'%[1]s/data2/x'", "data", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := project(t)
			dir, script := c.dir, c.script
			if dir != "/" {
				dir = filepath.Join(p, dir)
			}
			if strings.Contains(script, "%") {
				script = fmt.Sprintf(script, p)
			}
			cmd := agent(t, dir, script)
			var want []contract.DataOpen
			for _, o := range c.want {
				o.Path = filepath.Join(p, o.Path)
				want = append(want, o)
			}
			if got := used(t, filepath.Join(p, c.root)); !slices.Equal(got, want) {
				t.Errorf("got %+v, want %+v", got, want)
			}
			stop(cmd)
			unused(t, filepath.Join(p, c.root))
		})
	}
}

// A program can map a file and close it, as a loader of weights does, and work on in its memory.
func TestLookAtAMap(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for how, writing := range map[string]bool{"shared": true, "shared to read": false, "a copy of its own": false} {
		t.Run(how, func(t *testing.T) {
			p := project(t)
			file := filepath.Join(p, "data", "a file.bin")
			if err := errors.Join(os.WriteFile(file, make([]byte, 1<<16), 0o666), os.Chmod(file, 0o666)); err != nil {
				t.Fatal(err)
			}
			cmd := agent(t, "/", mapEnv+"='"+how+"' exec '"+self+"' '"+file+"'")
			if got, want := used(t, filepath.Join(p, "data")), []contract.DataOpen{{Path: file, Writing: writing}}; !slices.Equal(got, want) {
				t.Errorf("got %+v, want %+v", got, want)
			}
			if got := used(t, filepath.Join(p, "other")); len(got) != 0 {
				t.Errorf("another folder: %+v", got)
			}
			stop(cmd)
			unused(t, p)
		})
	}
}

const mapEnv = "LUNAFOLD_TEST_INUSE_MAP"

func init() {
	how := os.Getenv(mapEnv)
	if how == "" {
		return
	}
	rights, kind := unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED
	switch how {
	case "shared to read":
		rights = unix.PROT_READ
	case "a copy of its own":
		kind = unix.MAP_PRIVATE
	}
	f, err := os.OpenFile(os.Args[1], os.O_RDWR, 0)
	if err != nil {
		panic(err)
	}
	m, err := unix.Mmap(int(f.Fd()), 0, 1<<16, rights, kind)
	if err != nil {
		panic(err)
	}
	f.Close()
	if rights&unix.PROT_WRITE != 0 {
		m[0] = 1
	}
	fmt.Println("ready")
	time.Sleep(time.Hour)
}

// The root may be spelled another way than the kernel does: through a link, or on a Mac in other letters.
func TestLookByAnotherName(t *testing.T) {
	p := project(t)
	agent(t, "/", "exec 3<'"+p+"/data/train.bin'")
	want := []contract.DataOpen{{Path: filepath.Join(p, "data/train.bin")}}
	link := filepath.Join(filepath.Dir(p), "link")
	if err := os.Symlink(p, link); err != nil {
		t.Fatal(err)
	}
	names := []string{link + "/data", p + "/other/../data/"}
	if other := filepath.Join(filepath.Dir(p), "pROJECT", "DATA"); runtime.GOOS == "darwin" {
		if _, err := os.Stat(other); err == nil { // a disk that folds names
			names = append(names, other)
		}
	}
	for _, name := range names {
		if got := used(t, name); !slices.Equal(got, want) {
			t.Errorf("%s: %+v, want %+v", name, got, want)
		}
	}
}

// Lunafold's own files do not count, what is not there is used by nobody, and a look that is called off says so.
func TestLookLeavesOut(t *testing.T) {
	p := project(t)
	f, err := os.OpenFile(filepath.Join(p, "data/train.bin"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if got := used(t, p); len(got) != 0 {
		t.Errorf("its own file: %+v", got)
	}
	if got := used(t, filepath.Join(p, "not", "there")); len(got) != 0 {
		t.Errorf("not there: %+v", got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got, err := Look(agentUID, agentGID)(ctx, p); err == nil {
		t.Errorf("called off: %+v", got)
	}
}

// A program that ended and that its parent has not noticed (a zombie) holds nothing and does not spoil the look.
func TestLookPastAZombie(t *testing.T) {
	p := project(t)
	cmd := agent(t, filepath.Join(p, "data"), "")
	syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	unused(t, p)
	cmd.Wait() // only now
}

// This package's tests again, in a container with Docker's default rights as the runner has them: root without CAP_SYS_PTRACE,
// beside processes of luna. LUNAFOLD_TEST_DOCKER=1 asks for it.
func TestInAContainer(t *testing.T) {
	if os.Getenv("LUNAFOLD_TEST_DOCKER") != "1" {
		t.Skip("set LUNAFOLD_TEST_DOCKER=1: it needs Docker")
	}
	arch, err := exec.Command("docker", "version", "--format", "{{.Server.Arch}}").Output()
	if err != nil {
		t.Fatal("docker: ", err)
	}
	bin := filepath.Join(t.TempDir(), "inuse.test")
	build := exec.Command("go", "test", "-c", "-o", bin, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+strings.TrimSpace(string(arch)))
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go test -c: %v\n%s", err, out)
	}
	prefix := os.Getenv("LUNAFOLD_TEST_PREFIX")
	if prefix == "" {
		prefix = "lunafold-test-"
	}
	f, err := os.Open(bin)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	run := exec.Command("docker", "run", "--rm", "-i", "--name", prefix+"inuse", "debian:trixie-slim", "/bin/sh", "-c",
		"cat > /inuse.test && chmod +x /inuse.test && exec /inuse.test -test.v -test.count=1")
	run.Stdin = io.Reader(f)
	out, err := run.CombinedOutput()
	t.Logf("%s", out)
	if err != nil || !strings.Contains(string(out), "--- PASS: TestLookAsTheAgent") {
		t.Fatalf("in the container: %v", err)
	}
}
