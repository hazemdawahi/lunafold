package sync

import (
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A git that was killed leaves its lock behind for good. What waits behind it holds up its own project and no other one.
func TestAppliedInCountsOnlyTheProject(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	b := c.device("Beta", contract.DeviceMachine)
	for _, p := range []string{"old", "new"} {
		a.write(p+"/.git/HEAD", "ref: refs/heads/main\n")
		a.write(p+"/main.py", "one")
	}
	a.flush()
	b.apply()
	b.write("old/.git/index.lock", "")
	a.write("old/.git/HEAD", "ref: refs/heads/dev\n")
	a.flush()
	a.write("new/main.py", "two")
	seq := a.flush()
	b.apply()
	b.mustRead("new/main.py", "two")

	if applied := b.s.AppliedSeq(testNS); applied >= seq {
		t.Fatalf("applied %d of %d: the lock holds nothing, so this test shows nothing", applied, seq)
	}
	for _, folder := range []string{"new", "new/src"} {
		if got, holds := b.s.AppliedIn(testNS, folder); got < seq || holds != "" {
			t.Errorf("%s: %d of %d, held by %q", folder, got, seq, holds)
		}
	}
	for _, folder := range []string{"old", ""} {
		if got, holds := b.s.AppliedIn(testNS, folder); got >= seq || !strings.HasPrefix(holds, "old/.git/") {
			t.Errorf("%q: %d of %d, held by %q", folder, got, seq, holds)
		}
	}
	if got, holds := b.s.AppliedIn("spc_other", ""); got != 0 || holds != "" {
		t.Errorf("a space that is not here: %d, %q", got, holds)
	}
	b.remove("old/.git/index.lock")
	eventually(t, 20*time.Second, "git's file is here", func() bool {
		got, holds := b.s.AppliedIn(testNS, "old")
		return got >= seq && holds == ""
	})
}

// What could not be written here is not waited for, so a command would run with the older version. The file is named until it is
// here, and only for its own project.
func TestRefusedInNamesAFileThatIsOldHere(t *testing.T) {
	const file = "shop/common/lib.py"
	start := func(t *testing.T) (a, b *device) {
		c := newCluster(t)
		a, b = c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
		for _, p := range []string{"shop", "blog"} {
			a.write(p+"/.git/HEAD", "ref: refs/heads/main\n")
			a.write(p+"/common/lib.py", "one")
		}
		a.flush()
		b.apply()
		return a, b
	}
	// send writes a new version on the one computer; the other one is through with it, whether it could write it or not.
	send := func(t *testing.T, a, b *device, path, content string) {
		t.Helper()
		a.write(path, content)
		a.write("blog/common/lib.py", "two")
		seq := a.flush()
		b.apply()
		b.mustRead("blog/common/lib.py", "two")
		if got, holds := b.s.AppliedIn(testNS, "shop"); got < seq || holds != "" {
			t.Fatalf("%d of %d, held by %q: it is waited for, so this test shows nothing", got, seq, holds)
		}
	}
	want := func(t *testing.T, d *device, folder, path, rule string) {
		t.Helper()
		if p, r := d.s.RefusedIn(testNS, folder); p != path || r != rule {
			t.Errorf("%q: %q, %q, want %q, %q", folder, p, r, path, rule)
		}
	}
	t.Run("nobody may write in its folder", func(t *testing.T) {
		a, b := start(t)
		b.readOnly("shop/common")
		send(t, a, b, file, "two")
		b.mustRead(file, "one")
		for _, folder := range []string{"", "shop", "shop/common"} {
			want(t, b, folder, file, "no_permission")
		}
		want(t, b, "blog", "", "")
		want(t, a, "shop", "", "")
		if p, r := b.s.RefusedIn("spc_other", ""); p != "" || r != "" {
			t.Errorf("a space that is not here: %q, %q", p, r)
		}
		if err := setWritable(b.abs("shop/common"), true); err != nil {
			t.Fatal(err)
		}
		b.flush() // it tries again what was refused
		eventually(t, 20*time.Second, "the file is written", func() bool {
			p, _ := b.s.RefusedIn(testNS, "shop")
			return p == ""
		})
		b.mustRead(file, "two")
	})
	t.Run("a file that git ignores here has its name", func(t *testing.T) {
		a, b := start(t)
		b.write("shop/.gitignore", "config\n")
		b.write("shop/config", "its own")
		send(t, a, b, "shop/config", "two")
		b.mustRead("shop/config", "its own")
		want(t, b, "shop", "shop/config", "kept_local")
	})
	t.Run("the settings with a key stay here by a rule", func(t *testing.T) {
		a, b := start(t)
		b.write("shop/.claude/settings.json", `{"env": {"ANTHROPIC_API_KEY": "sk-ant-test-0000000000"}}`)
		b.flush()
		send(t, a, b, "shop/.claude/settings.json", "{}")
		unsafeWarning(t, b, "shop/.claude/settings.json", "kept_local")
		want(t, b, "shop", "", "")
	})
	t.Run("the disk can never hold its name", func(t *testing.T) {
		const name = "shop/bad\U0001faff.txt"
		if !diskRefuses(t, "bad\U0001faff.txt") {
			t.Skip("the test's temp folder holds every name")
		}
		_, b := start(t)
		res := b.c.commitAs("dev_mach", "Mach", b.c.fileChange(name, "a file", contract.BaseAbsent()))
		b.apply()
		if err := b.s.WaitApplied(testCtx(t), testNS, res.Seq); err != nil {
			t.Fatal(err)
		}
		unsafeWarning(t, b, name, "disk_refused")
		want(t, b, "shop", "", "")
	})
}
