//go:build linux

package runner

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestNotDumpable(t *testing.T) {
	if err := setNotDumpable(); err != nil {
		t.Fatal(err)
	}
	if v, err := dumpable(); err != nil || v != 0 {
		t.Fatalf("PR_GET_DUMPABLE = %d, %v", v, err)
	}
}

// Run as root in a Linux container: HOME, the config dir and the space roots belong to luna
// (uid/gid 1000); the parents the runner creates and the existing parent stay root's.
func TestMirrorDirsBelongToLuna(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root: run the test binary in a Linux container")
	}
	root := t.TempDir()
	l := computeLayout(contract.PathModeMirror, &contract.PathProfile{Home: "/Users/sam", Spaces: map[string]string{"spc_1": "/Users/sam/p"}},
		[]contract.Space{{SpaceID: "spc_1", DavName: "p"}}, machineBase())
	if err := makeDirs(l, root, os.Lchown); err != nil {
		t.Fatal(err)
	}
	for d, uid := range map[string]uint32{"Users": 0, "Users/sam": LunaUID, "Users/sam/.claude": LunaUID, "Users/sam/p": LunaUID} {
		st, err := os.Stat(filepath.Join(root, d))
		if err != nil {
			t.Fatal(err)
		}
		sys := st.Sys().(*syscall.Stat_t)
		if sys.Uid != uid || sys.Gid != uid {
			t.Fatalf("%s owned by %d:%d", d, sys.Uid, sys.Gid)
		}
	}
	st, _ := os.Stat(root)
	if st.Sys().(*syscall.Stat_t).Uid != 0 {
		t.Fatal("the existing parent was chowned")
	}
}
