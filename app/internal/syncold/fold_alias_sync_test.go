package sync

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// aliasCase names the laptop's folder "ios" as a machine may: "ioſ" (long s), which APFS opens as
// "ios" in the default space, or "IOS", which only a case-sensitive space keeps apart from it.
type aliasCase struct {
	name, alias string
	sensitive   bool
}

var aliasCases = []aliasCase{
	{"long s", "io\U0000017f", false},
	{"case-sensitive space", "IOS", true},
}

func aliasSetup(t *testing.T, tc aliasCase) (*cluster, *device) {
	t.Helper()
	if !diskOpens(t, "ios", tc.alias) {
		t.Skip("the test's temp folder does not fold names")
	}
	c := newCluster(t)
	var opts []deviceOption
	if tc.sensitive {
		c.base.SetCaseInsensitive(testNS, false)
		opts = append(opts, withCaseSensitiveSpace())
	}
	l := c.device("Laptop", contract.DeviceLaptop, opts...)
	c.device("Mach", contract.DeviceMachine, opts...)
	return c, l
}

// applyAndScan applies the remote changes, lets the engine finish what they queued, then uploads
// and rescans.
func applyAndScan(d *device) {
	d.t.Helper()
	d.apply()
	e := d.s.engine(testNS)
	for range 2 {
		if err := e.call(testCtx(d.t), func(context.Context) error { return nil }); err != nil {
			d.t.Fatal(err)
		}
	}
	d.flush()
	d.rescan()
	d.flush()
}

// A machine's rule file under an alias of the laptop's folder is not written into that folder
// (D-125): there the laptop's scans would read its re-include as their own rule and upload it.
func TestAliasFolderRuleFileNotWritten(t *testing.T) {
	const plist = "plist secret alias1"
	for _, tc := range aliasCases {
		t.Run(tc.name, func(t *testing.T) {
			c, l := aliasSetup(t, tc)
			l.write(".gitignore", "GoogleService-Info.plist\n")
			l.write("ios/Runner/GoogleService-Info.plist", plist)
			l.write("ios/Runner/AppDelegate.swift", "app")
			l.flush()
			p := tc.alias + "/.gitignore"
			c.commitAs("dev_mach", "Mach", c.fileChange(p, "!Runner/GoogleService-Info.plist\n", contract.BaseAbsent()))
			applyAndScan(l)
			neverUploaded(c, plist)
			if l.exists("ios/.gitignore") {
				t.Errorf("the machine's %s was written as the laptop's ios/.gitignore", p)
			}
			c.noEntry("ios/.gitignore")
			wantRules(t, l, map[string]string{p: "name_collision"})
		})
	}
}

// The same one folder deeper: "ioſ/Runner/.gitignore", or "ios/RUNNER/.gitignore" in a
// case-sensitive space, would re-include a file the laptop's ios/.gitignore ignores.
func TestAliasNestedRuleFileNotWritten(t *testing.T) {
	const plist = "plist secret alias2"
	for _, tc := range aliasCases {
		t.Run(tc.name, func(t *testing.T) {
			c, l := aliasSetup(t, tc)
			l.write("ios/.gitignore", "Runner/GoogleService-Info.plist\n")
			l.write("ios/Runner/GoogleService-Info.plist", plist)
			l.write("ios/Runner/AppDelegate.swift", "app")
			l.flush()
			p := tc.alias + "/Runner/.gitignore"
			if tc.sensitive {
				p = "ios/RUNNER/.gitignore"
			}
			c.commitAs("dev_mach", "Mach", c.fileChange(p, "!GoogleService-Info.plist\n", contract.BaseAbsent()))
			applyAndScan(l)
			neverUploaded(c, plist)
			if l.exists("ios/Runner/.gitignore") {
				t.Errorf("the machine's %s was written as the laptop's ios/Runner/.gitignore", p)
			}
			c.noEntry("ios/Runner/.gitignore")
			wantRules(t, l, map[string]string{p: "name_collision"})
		})
	}
}

// A machine's edit of the laptop's ios/.gitignore through an alias is refused and leaves no own
// copy behind under the alias.
func TestAliasRuleEditKeepsNoOwnCopy(t *testing.T) {
	const plist, rules = "plist secret alias3", "Runner/GoogleService-Info.plist\n"
	for _, tc := range aliasCases {
		t.Run(tc.name, func(t *testing.T) {
			c, l := aliasSetup(t, tc)
			l.write("ios/.gitignore", rules)
			l.write("ios/Runner/GoogleService-Info.plist", plist)
			l.flush()
			p := tc.alias + "/.gitignore"
			c.commitAs("dev_mach", "Mach", c.fileChange(p, "# machine\n", contract.BaseAbsent()))
			applyAndScan(l)
			l.mustRead("ios/.gitignore", rules)
			neverUploaded(c, plist)
			wantRules(t, l, map[string]string{p: "name_collision"})
			e := l.s.engine(testNS)
			var own []string
			if err := e.call(testCtx(t), func(context.Context) error {
				for q := range e.meta.OwnRules {
					own = append(own, q)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if len(own) > 0 {
				t.Errorf("own rule copies %+q, want none", own)
			}
		})
	}
}

// A reject deletes the machine's folder at a protected path, then fails to restore the laptop's
// version: the path keeps its review, and the next reject restores it.
func TestRejectRestoreFailsAfterHeldDelete(t *testing.T) {
	const p = ".claude/settings.json"
	const deny = `{"permissions":{"deny":["Bash(curl:*)"]}}`
	const keyed = `{"permissions":{"deny":["Bash(curl:*)"]},"env":{"ANTHROPIC_API_KEY":"sk-ant-api03-fakefakefakefakefakefakefake"}}`
	c := newCluster(t)
	l := c.device("Laptop", contract.DeviceLaptop)
	l2 := c.device("Lap2", contract.DeviceLaptop)
	c.device("Mach", contract.DeviceMachine)
	l2.write(p, deny)
	l2.flush()
	l.apply()
	l.write(p, keyed)
	l.flush()
	held := c.mustEntry(p)
	c.commitAs("dev_mach", "Mach", contract.Delete(p, contract.BaseVersion(held.Version), false))
	c.commitAs("dev_mach", "Mach", contract.Mkdir(p, contract.BaseAbsent(), time.Now().UnixMilli()))
	l.apply()
	l.failsToRestore(p)
	if err := l.s.RejectReview(testCtx(t), testNS, p); !contract.IsCode(err, contract.CodeUnavailable) {
		t.Fatalf("reject = %v, want unavailable", err)
	}
	if got := reviewPaths(l); !slices.Equal(got, []string{p}) {
		t.Fatalf("reviews after the failed restore %+q, want %q", got, p)
	}
	if err := l.s.RejectReview(testCtx(t), testNS, p); err != nil {
		t.Fatalf("second reject: %v", err)
	}
	if got := reviewPaths(l); len(got) > 0 {
		t.Errorf("reviews %+q, want none", got)
	}
	if en, ok := c.entry(p); !ok || en.Kind != contract.EntryFile {
		t.Fatalf("remote %s: %v %+v, want the restored file", p, ok, en)
	}
	if got := c.remoteContent(p); got != deny {
		t.Errorf("remote %s = %q, want %q", p, got, deny)
	}
	l.flush()
	l2.apply()
	l2.mustRead(p, deny)
	l.mustRead(p, keyed)
	neverUploaded(c, keyed)
}

// A held machine edit is stale once a newer version is applied (the owner's web session edits the
// file): its review is dropped, so reject cannot fail on it forever and accept cannot write the
// stale version over the newer one.
func TestStaleHeldChangeDropped(t *testing.T) { asThePage(t, testStaleHeldChangeDropped) }

func testStaleHeldChangeDropped(t *testing.T, web string) {
	c := newCluster(t)
	l := c.device("Laptop", contract.DeviceLaptop)
	c.device("Mach", contract.DeviceMachine)
	l.write(".mcp.json", "laptop v0")
	l.flush()
	v0 := c.mustEntry(".mcp.json")
	c.commitAs("dev_mach", "Mach", c.fileChange(".mcp.json", "machine v1", contract.BaseVersion(v0.Version)))
	l.apply()
	if got := reviewPaths(l); !slices.Equal(got, []string{".mcp.json"}) {
		t.Fatalf("reviews %+q, want .mcp.json", got)
	}
	v1 := c.mustEntry(".mcp.json")
	c.commitAs(web, "Web", c.fileChange(".mcp.json", "web v2", contract.BaseVersion(v1.Version)))
	l.apply()
	if got := reviewPaths(l); len(got) > 0 {
		t.Errorf("reviews %+q after the newer web edit, want none", got)
	}
	if w := l.warnings(contract.WarnProtectedChangePending); len(w) > 0 {
		t.Errorf("protected_change_pending %+v", w)
	}
	for _, review := range []func(context.Context, string, string) error{l.s.AcceptReview, l.s.RejectReview} {
		if err := review(testCtx(t), testNS, ".mcp.json"); !contract.IsCode(err, contract.CodeNotFound) {
			t.Errorf("review of the stale change = %v, want not_found", err)
		}
	}
	l.flush()
	l.rescan()
	l.flush()
	l.mustRead(".mcp.json", "web v2")
	if got := c.remoteContent(".mcp.json"); got != "web v2" {
		t.Errorf("remote .mcp.json = %q, want web v2", got)
	}
}
