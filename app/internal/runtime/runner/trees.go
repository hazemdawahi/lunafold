package runner

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/logsafe"
)

// treePaths are the trees of a Fly machine (machine.md §1.3, D-132): each is a directory below <LUNAFOLD_DATA>/trees
// and the path below the root it is bind-mounted on. They hold the agent's HOME (mirror: under /Users; rewrite:
// /home/luna), its Claude config dir and the space roots (mirror: under /Users; rewrite: under /work).
var treePaths = []string{"Users", "work", filepath.Join("home", "luna")}

// oldTrees starts the name of trees a start moved aside (trees.old-<unix ms>).
const oldTrees = "trees.old-"

// mountTrees puts the trees of a Fly machine on its volume: Fly resets the root filesystem at every start, the volume
// stays, and a bind mount keeps every path the agent sees (a symlink would not: getcwd returns its target). It runs
// after the /data layout and before anything below the trees is created or read. A target that already is its tree is
// left alone.
//
// When a mount fails the ones made are undone and the runner works on the root filesystem as before, with warning
// trees_not_persistent. The volume's trees are then moved aside: a later start must never mount trees that missed a
// run's changes, or every file changed meanwhile would come back as a conflict copy. Trees moved aside are deleted in
// the background, which no stop waits for, unless a mount could not be undone: that tree is still in use.
func (r *runner) mountTrees() {
	if r.env.Provider != "fly" || !r.chown() {
		return
	}
	mount, unmount := r.o.Mount, r.o.Unmount
	if mount == nil {
		mount = bindMount
	}
	if unmount == nil {
		unmount = unbindMount
	}
	trees := filepath.Join(r.data, "trees")
	var made []string
	var err error
	for _, rel := range treePaths {
		src, dst := filepath.Join(trees, rel), filepath.Join(r.pathRoot(), rel)
		if err = os.MkdirAll(dst, 0o755); err != nil {
			break
		}
		if sameDir(src, dst) {
			continue
		}
		if err = mount(src, dst); err != nil {
			break
		}
		made = append(made, dst)
	}
	undone := true
	if err != nil {
		for _, dst := range slices.Backward(made) {
			if uerr := unmount(dst); uerr != nil {
				undone = false
				r.log.Error("a tree mount could not be undone", "error", logsafe.Err(uerr))
			}
		}
		if rerr := os.Rename(trees, filepath.Join(r.data, oldTrees+strconv.FormatInt(r.clock.Now().UnixMilli(), 10))); rerr != nil {
			r.log.Error("the volume's trees could not be moved aside", "error", logsafe.Err(rerr))
		}
		reason := logsafe.Err(err)
		r.log.Warn("trees are not on the data volume; the next start copies them again", "reason", reason)
		r.log.Debug("trees are not on the data volume", "error", err.Error())
		r.mu.Lock()
		r.treeWarns = []contract.Warning{{Code: contract.WarnTreesNotPersistent,
			Message: "this machine could not keep its files on its data volume; its next start copies them again",
			Details: map[string]any{"reason": reason}}}
		r.mu.Unlock()
	}
	if undone {
		go removeOldTrees(r.data)
	}
}

// sameDir reports whether a and b are one directory (device and inode), as a tree and the path it is mounted on.
func sameDir(a, b string) bool {
	sa, err := os.Stat(a)
	if err != nil || !sa.IsDir() {
		return false
	}
	sb, err := os.Stat(b)
	return err == nil && os.SameFile(sa, sb)
}

// removeOldTrees deletes the trees that this start or an earlier one moved aside.
func removeOldTrees(data string) {
	entries, err := os.ReadDir(data)
	if err != nil {
		return
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), oldTrees) {
			_ = os.RemoveAll(filepath.Join(data, e.Name()))
		}
	}
}
