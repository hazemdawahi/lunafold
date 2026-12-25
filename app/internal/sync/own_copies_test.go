package sync

import (
	"slices"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A folder of own copies leaves itself out of the sync (copies.md §2): its .gitignore names everything in it, itself and
// the names that are included in spite of a .gitignore (state.md §10.1) too. Deleting a copy uploads nothing either.
func TestSyncLeavesOwnCopiesAlone(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	const copies = "shop.copies/"
	a.write("shop/main.go", "package main")
	a.write(copies+".gitignore", contract.CopiesFolderIgnore)
	for _, p := range []string{"fix-login-96h9j4/", "check-fix-login-96h9j4/", ".saved-dark-mode-cw80b5/"} {
		a.write(copies+p+"main.go", "package main // changed")
		a.write(copies+p+"CLAUDE.md", "# rules")
		a.write(copies+p+".claude/settings.json", "{}")
		a.write(copies+p+".mcp.json", "{}")
	}
	a.write(copies+"fix-login-96h9j4/.git", "gitdir: "+a.root+"/shop/.git/worktrees/fix-login-96h9j4\n")
	a.write(copies+"check-fix-login-96h9j4/.git/HEAD", "306a967f976ebd7de25d9e0aa1cf499e8b6d4928\n")
	a.flush()
	c.mustEntry("shop/main.go")
	if got := c.remotePaths("shop.copies"); !slices.Equal(got, []string{"shop.copies"}) { // the empty folder alone
		t.Fatalf("uploaded from the copies folder: %v", got)
	}

	head := c.base.Head(testNS)
	a.remove(copies + "fix-login-96h9j4")
	a.write(copies+"dark-mode-cw80b5/main.go", "package main // new")
	a.flush()
	if got := c.base.Head(testNS); got != head {
		t.Fatalf("work in the copies folder made a commit: head %d, was %d", got, head)
	}
}
