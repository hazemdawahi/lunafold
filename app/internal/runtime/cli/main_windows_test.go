package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/proc"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/databases"
)

// inATerminal makes this test program a terminal, or the daemon that was started in it: its value is a folder of the test.
const inATerminal = "LUNAFOLD_TEST_IN_A_TERMINAL"

func TestMain(m *testing.M) {
	databases.Apart("") // no test meets the Docker or the databases of the computer that it runs on
	holdSending()
	if os.Getenv(asClaude) != "" {
		fmt.Println("fake claude", strings.Join(os.Args[1:], " "))
		os.Exit(4)
	}
	if dir := os.Getenv(inATerminal); dir != "" {
		started := filepath.Join(dir, "started")
		if os.Args[1] == "terminal" {
			e := &Env{Home: dir, Executable: os.Args[0], Environ: os.Environ()}
			if err := e.spawnDaemon(make(chan int, 1)); err != nil {
				panic(err)
			}
		} else if err := os.WriteFile(started+".tmp", []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
			panic(err)
		} else if err := os.Rename(started+".tmp", started); err != nil {
			panic(err)
		}
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// A daemon that a command had to start itself, without the task, outlives the window of that command.
func TestTheDaemonOutlivesItsTerminal(t *testing.T) {
	dir, err := os.MkdirTemp("", "lfh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	con, err := proc.StartConsole([]string{exe, "terminal"}, dir, append(os.Environ(), inATerminal+"="+dir), 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for b := make([]byte, 1024); ; {
			if _, err := con.Read(b); err != nil {
				return
			}
		}
	}()
	var pid int
	for end := time.Now().Add(30 * time.Second); pid == 0; time.Sleep(20 * time.Millisecond) {
		b, _ := os.ReadFile(filepath.Join(dir, "started"))
		if pid, _ = strconv.Atoi(string(b)); pid == 0 && time.Now().After(end) {
			_ = con.Kill()
			t.Fatal("no daemon started")
		}
	}
	daemon, err := os.FindProcess(pid)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = daemon.Kill(); _, _ = daemon.Wait() }()
	_ = con.Close() // the owner closes the window
	if _, err := con.Wait(); err != nil {
		t.Fatal(err)
	}
	if proc.Alive(con.Pid) {
		t.Fatal("the terminal runs on")
	}
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if !proc.Alive(pid) {
			t.Fatal("the daemon ended with its terminal")
		}
	}
}
