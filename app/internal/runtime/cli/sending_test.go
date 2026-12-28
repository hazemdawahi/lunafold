package cli

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/tools"
)

// sendingEnv names the home for which this test program holds a start until it is killed, as `lunafold mcp` of another window does.
const sendingEnv = "LUNAFOLD_TEST_SENDING"

func holdSending() {
	home := os.Getenv(sendingEnv)
	if home == "" {
		return
	}
	if _, err := (&caller{e: &Env{Home: home}}).Sending(sendingStart("job_other", 1)); err != nil {
		panic(err)
	}
	fmt.Println("holds it")
	time.Sleep(time.Hour)
}

func sendingStart(id string, since int64) tools.Sending {
	return tools.Sending{JobID: id, DeviceID: "dev_pc", Machine: "My PC", Name: "python train.py", SpaceID: "spc_work", Since: since}
}

// A start that one window still sends needs this computer, so every other window has to know of it, but not of one whose program is gone.
func TestSendingOfTwoPrograms(t *testing.T) {
	home := t.TempDir()
	c := &caller{e: &Env{Home: home}}
	is := func(when string, want ...tools.Sending) {
		t.Helper()
		if now := c.SendingNow(); !slices.Equal(now, want) {
			t.Errorf("%s: %+v, want %+v", when, now, want)
		}
	}
	is("before anything")
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), sendingEnv+"="+home)
	cmd.Stderr = os.Stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	if line, err := bufio.NewReader(out).ReadString('\n'); err != nil {
		t.Fatalf("the other window: %q %v", line, err)
	}
	other, mine := sendingStart("job_other", 1), sendingStart("job_mine", 2)
	is("another window sends", other)
	done, err := c.Sending(mine)
	if err != nil {
		t.Fatal(err)
	}
	is("both send", other, mine)
	dir := filepath.Join(home, ".lunafold", "state", "sending")
	if runtime.GOOS != "windows" {
		for path, want := range map[string]os.FileMode{dir: 0o700, filepath.Join(dir, "job_mine.json"): 0o600} {
			if st, err := os.Stat(path); err != nil || st.Mode().Perm() != want {
				t.Errorf("%s: %v %v", path, st.Mode(), err)
			}
		}
	}
	done()
	done()
	is("mine is there", other)
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	for end := time.Now().Add(20 * time.Second); len(c.SendingNow()) > 0 && time.Now().Before(end); { // Windows frees a lock a moment later
		time.Sleep(20 * time.Millisecond)
	}
	is("the other window was killed")
	long := time.Now().Add(-time.Hour) // a young file can be one that is just made
	if err := os.Chtimes(filepath.Join(dir, "job_other.json"), long, long); err != nil {
		t.Fatal(err)
	}
	is("later")
	if left, err := os.ReadDir(dir); err != nil || len(left) > 0 {
		t.Errorf("files are left: %v %v", left, err)
	}
}

// Others look at the folder all the time, also between the making of a file and its lock.
func TestSendingWhileOthersLook(t *testing.T) {
	c := &caller{e: &Env{Home: t.TempDir()}}
	ids := func() (ids []string) {
		for _, s := range c.SendingNow() {
			ids = append(ids, s.JobID)
		}
		return ids
	}
	over := make(chan struct{})
	var lookers, senders sync.WaitGroup
	for range 3 {
		lookers.Go(func() {
			for {
				select {
				case <-over:
					return
				default:
					ids()
				}
			}
		})
	}
	for n := range 4 {
		senders.Go(func() {
			for i := range 50 {
				id := fmt.Sprintf("job_%d_%d", n, i)
				done, err := c.Sending(sendingStart(id, int64(i)))
				if err != nil {
					t.Errorf("%s: %v", id, err)
					return
				}
				if now := ids(); !slices.Contains(now, id) {
					t.Errorf("%s needs this computer, and the list is %q", id, now)
				}
				done()
				if now := ids(); slices.Contains(now, id) {
					t.Errorf("%s is still in the list", id)
				}
			}
		})
	}
	senders.Wait()
	close(over)
	lookers.Wait()
}

// Nobody could be told: then nothing may begin.
func TestSendingThatNobodyHears(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".lunafold"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	c := &caller{e: &Env{Home: home}}
	if done, err := c.Sending(sendingStart(contract.NewID(contract.IDPrefixJob, time.Now()), 1)); err == nil {
		done()
		t.Error("it says that it is there")
	}
	if now := c.SendingNow(); len(now) > 0 {
		t.Errorf("%+v", now)
	}
}
