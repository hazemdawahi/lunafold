package sync

import (
	"os"
	"slices"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// heldTwinSetup: the laptop's ios/.gitignore ignores Runner/x.plist, a machine's edit of it to
// "secret.txt\n" waits for review, and the owner then writes web/.gitignore with that same content
// and web/secret.txt, which it ignores. Only ios/.gitignore has an own copy (state.md §10.1).
func heldTwinSetup(t *testing.T, secret string) (*cluster, *device) {
	t.Helper()
	c := newCluster(t)
	l := c.device("Laptop", contract.DeviceLaptop)
	c.device("Mach", contract.DeviceMachine)
	l.write("ios/.gitignore", "Runner/x.plist\n")
	l.flush()
	rules := c.mustEntry("ios/.gitignore")
	c.commitAs("dev_mach", "Mach", c.fileChange("ios/.gitignore", "secret.txt\n", contract.BaseVersion(rules.Version)))
	l.apply()
	l.settle()
	if got := reviewPaths(l); !slices.Equal(got, []string{"ios/.gitignore"}) {
		t.Fatalf("reviews %+q, want ios/.gitignore", got)
	}
	l.write("web/.gitignore", "secret.txt\n")
	l.write("web/secret.txt", secret)
	l.rescan()
	l.flush()
	return c, l
}

// The own copy of a rule file under review governs that path only: the owner's web/.gitignore
// holding the held version byte for byte is the owner's rule file, so web/secret.txt stays local.
func TestOwnRuleNotMatchedByContent(t *testing.T) {
	const secret = "web secret held content"
	c, _ := heldTwinSetup(t, secret)
	neverUploaded(c, secret)
}

// Reject puts the own copy back at the reviewed path only: the owner's web/.gitignore with the held
// version's content keeps its content, on the disk and in the space.
func TestRejectLeavesRuleFileWithHeldContent(t *testing.T) {
	const own, twin = "Runner/x.plist\n", "secret.txt\n"
	c, l := heldTwinSetup(t, "web secret reject")
	if err := l.s.RejectReview(testCtx(t), testNS, "ios/.gitignore"); err != nil {
		t.Fatal(err)
	}
	l.rescan()
	l.flush()
	l.mustRead("web/.gitignore", twin)
	if got := c.remoteContent("web/.gitignore"); got != twin {
		t.Errorf("remote web/.gitignore = %q, want the owner's %q", got, twin)
	}
	l.mustRead("ios/.gitignore", own)
	if got := c.remoteContent("ios/.gitignore"); got != own {
		t.Errorf("remote ios/.gitignore = %q, want the laptop's own %q", got, own)
	}
}

// Reject of a machine's new ios/.gitignore (the own copy is absent) removes that file only: the
// owner's web/.gitignore with the same content stays, on the disk and in the space.
func TestRejectOfHeldNewRuleFileLeavesOthers(t *testing.T) {
	const rules = "node_modules/\n"
	c := newCluster(t)
	l := c.device("Laptop", contract.DeviceLaptop)
	c.device("Mach", contract.DeviceMachine)
	l.write("keep.txt", "keep")
	l.flush()
	c.commitAs("dev_mach", "Mach", c.fileChange("ios/.gitignore", rules, contract.BaseAbsent()))
	l.apply()
	if got := reviewPaths(l); !slices.Equal(got, []string{"ios/.gitignore"}) {
		t.Fatalf("reviews %+q, want ios/.gitignore", got)
	}
	l.write("web/.gitignore", rules)
	l.rescan()
	l.flush()
	if err := l.s.RejectReview(testCtx(t), testNS, "ios/.gitignore"); err != nil {
		t.Fatal(err)
	}
	l.rescan()
	l.flush()
	l.mustRead("web/.gitignore", rules)
	if got := c.remoteContent("web/.gitignore"); got != rules {
		t.Errorf("remote web/.gitignore = %q, want the owner's %q", got, rules)
	}
	if l.exists("ios/.gitignore") {
		t.Error("reject kept the machine's ios/.gitignore")
	}
	c.noEntry("ios/.gitignore")
}

// The owner deletes a folder whose rule file has a held machine edit, and the rule file's own delete
// is committed when the folder is gone already (a round saw the file gone first): that delete ends
// the review and the own copy, so a rule file the owner writes there later governs its folder.
func TestDeletedFolderEndsRulesReview(t *testing.T) {
	const secret = "secret in a folder made again"
	c := newCluster(t)
	l := c.device("Laptop", contract.DeviceLaptop)
	c.device("Mach", contract.DeviceMachine)
	l.write("ios/.gitignore", "Runner/x.plist\n")
	l.write("keep.txt", "keep")
	l.write("other/k.txt", "k")
	l.flush()
	rules := c.mustEntry("ios/.gitignore")
	c.commitAs("dev_mach", "Mach", c.fileChange("ios/.gitignore", "# machine\n", contract.BaseVersion(rules.Version)))
	l.apply()
	l.settle()
	if got := reviewPaths(l); !slices.Equal(got, []string{"ios/.gitignore"}) {
		t.Fatalf("reviews %+q, want ios/.gitignore", got)
	}
	l.remove("ios/.gitignore")
	gone := false
	l.st.onCommit = func(req contract.CommitRequest) error {
		if !gone && slices.ContainsFunc(req.Changes, func(ch contract.Change) bool { return ch.Path == "ios/.gitignore" }) {
			gone = true
			return os.Remove(l.abs("ios"))
		}
		return nil
	}
	l.rescan()
	l.flush()
	if l.exists("ios") {
		t.Fatal("ios/ is still there: the rule file's delete was not committed on its own")
	}
	if got := reviewPaths(l); len(got) > 0 {
		t.Errorf("reviews %+q after the rule file's delete, want none", got)
	}
	l.write("ios/.gitignore", "secret.txt\n")
	l.write("ios/secret.txt", secret)
	l.rescan()
	l.flush()
	neverUploaded(c, secret)
}
