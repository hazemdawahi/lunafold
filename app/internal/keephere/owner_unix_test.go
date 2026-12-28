//go:build !windows

package keephere

import (
	"os"
	"syscall"
	"testing"
)

// On a server Lunafold is root, and the project belongs to the agent's user: so does the mark, or he could not delete the folder.
func TestTheMarkBelongsToTheOwnerOfTheFolder(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("only root can give a file away")
	}
	const uid, gid = 1234, 2345
	h := newHome(t, "notes/a.txt", "repo/.git/HEAD")
	for _, dir := range []string{"notes", "repo"} {
		if err := os.Lchown(h.abs(dir), uid, gid); err != nil {
			t.Fatal(err)
		}
		h.keep(Folder{Path: dir})
	}
	for _, name := range []string{"notes/" + Mark, "notes/" + MarkID, "notes/" + Mark + "/.gitignore", "repo/.git/" + GitMark} {
		info, err := os.Lstat(h.abs(name))
		if err != nil {
			t.Fatal(err)
		}
		if at := info.Sys().(*syscall.Stat_t); at.Uid != uid || at.Gid != gid {
			t.Errorf("%s belongs to %d:%d", name, at.Uid, at.Gid)
		}
	}
}
