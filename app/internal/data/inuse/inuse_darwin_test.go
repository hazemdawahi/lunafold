//go:build darwin && cgo

package inuse

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// A Finder window on a folder, and a program that watches a file, hold a descriptor that reads nothing. They must not keep a
// new version waiting for as long as they are open.
func TestLookPastAWatcher(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p := project(t)
	agent(t, "/", "exec 3<'"+p+"/data'")
	agent(t, "/", watchEnv+"='"+p+"/data' exec '"+self+"'")
	agent(t, "/", watchEnv+"='"+filepath.Join(p, "data/train.bin")+"' exec '"+self+"'")
	if got := used(t, p); len(got) != 0 {
		t.Errorf("%+v", got)
	}
}

// A process that starts a program of root's (ps, sudo) is root's from then on, and nobody else may look into it. That is no failure
// of the look, or one ps at the wrong moment would make a new version wait.
func TestLookPastAProgramOfRoots(t *testing.T) {
	if st, err := os.Stat("/bin/ps"); err != nil || st.Mode()&os.ModeSetuid == 0 {
		t.Skip("ps is not root's here")
	}
	p := project(t)
	for range 4 {
		agent(t, "/", "(while :; do /bin/ps -p 1 >/dev/null; done) &")
	}
	for range 10 {
		if got := used(t, p); len(got) != 0 {
			t.Errorf("%+v", got)
		}
	}
}

const watchEnv = "LUNAFOLD_TEST_INUSE_WATCH"

func init() {
	if path := os.Getenv(watchEnv); path != "" {
		if _, err := unix.Open(path, unix.O_EVTONLY, 0); err != nil {
			panic(err)
		}
		fmt.Println("ready")
		time.Sleep(time.Hour)
	}
}
