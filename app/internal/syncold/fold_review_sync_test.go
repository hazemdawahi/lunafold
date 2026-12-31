package sync

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A machine's ".GITIGNORE" is not a rule file (state.md §10.1): its re-include does not govern the
// laptop's uploads, though APFS opens it for ".gitignore" when a frame is built without a listing
// (an incremental scan of a new folder, or of any folder after the rules changed).
func TestCaseVariantRuleFileNotRules(t *testing.T) {
	const secret, plist = "secret case variant", "plist secret case variant"
	for _, tc := range aliasCases {
		t.Run(tc.name, func(t *testing.T) {
			c, l := aliasSetup(t, tc)
			e := l.s.engine(testNS)
			dirty := func(p string, reset bool) {
				t.Helper()
				if err := e.call(testCtx(t), func(context.Context) error {
					if reset {
						e.upRules.reset()
					}
					e.markDirty(p)
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				l.settle()
			}
			l.write(".gitignore", "secret.txt\nGoogleService-Info.plist\n")
			l.write("ios/Runner/AppDelegate.swift", "app")
			l.flush()
			c.commitAs("dev_mach", "Mach",
				c.fileChange("newdir/.GITIGNORE", "!secret.txt\n", contract.BaseAbsent()),
				c.fileChange("newdir/sub/readme.md", "readme", contract.BaseAbsent()),
				c.fileChange("ios/.GITIGNORE", "!Runner/GoogleService-Info.plist\n", contract.BaseAbsent()))
			l.apply()
			l.mustRead("newdir/.GITIGNORE", "!secret.txt\n")
			l.write("newdir/sub/secret.txt", secret)
			dirty("newdir/sub/secret.txt", false)
			neverUploaded(c, secret)
			l.write("ios/Runner/GoogleService-Info.plist", plist)
			dirty("ios/Runner/GoogleService-Info.plist", true)
			neverUploaded(c, plist)
			l.flush()
			neverUploaded(c, secret)
			neverUploaded(c, plist)
		})
	}
}

// A held machine change is stale once a newer delete is applied or skipped (the owner's web session
// deletes the file, whether the laptop has no copy or edited its own): its review is dropped.
func TestStaleHeldChangeDroppedByDelete(t *testing.T) {
	asThePage(t, testStaleHeldChangeDroppedByDelete)
}

func testStaleHeldChangeDroppedByDelete(t *testing.T, web string) {
	for _, edited := range []bool{false, true} {
		t.Run(map[bool]string{false: "no copy", true: "edited copy"}[edited], func(t *testing.T) {
			c := newCluster(t)
			l := c.device("Laptop", contract.DeviceLaptop)
			c.device("Mach", contract.DeviceMachine)
			l.flush()
			base := contract.BaseAbsent()
			if edited {
				l.write(".mcp.json", "laptop v0")
				l.flush()
				base = contract.BaseVersion(c.mustEntry(".mcp.json").Version)
			}
			c.commitAs("dev_mach", "Mach", c.fileChange(".mcp.json", "machine v1", base))
			l.apply()
			if got := reviewPaths(l); !slices.Equal(got, []string{".mcp.json"}) {
				t.Fatalf("reviews %+q, want .mcp.json", got)
			}
			if edited {
				l.write(".mcp.json", "laptop v2")
			}
			v1 := c.mustEntry(".mcp.json")
			c.commitAs(web, "Web", contract.Delete(".mcp.json", contract.BaseVersion(v1.Version), false))
			l.apply()
			if got := reviewPaths(l); len(got) > 0 {
				t.Errorf("reviews %+q after the newer web delete, want none", got)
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
			if !edited {
				if l.exists(".mcp.json") {
					t.Errorf("the deleted machine version was written")
				}
				c.noEntry(".mcp.json")
				return
			}
			l.mustRead(".mcp.json", "laptop v2")
			if got := c.remoteContent(".mcp.json"); got != "laptop v2" {
				t.Errorf("remote .mcp.json = %q, want laptop v2", got)
			}
		})
	}
}

// failsToRestore has the network go before the next reject on d puts its version of p back. A device with a Book sends that version itself.
func (d *device) failsToRestore(p string) {
	gone := contract.NewError(contract.CodeUnavailable, "network")
	if d.c.signs == nil {
		d.st.FailNext("Restore", gone)
		return
	}
	d.onCommit(func(req contract.CommitRequest) error {
		if !slices.ContainsFunc(req.Changes, func(c contract.Change) bool { return c.Path == p && c.Op == contract.OpPut }) {
			return nil
		}
		d.onCommit(nil)
		return gone
	})
}

// A failed restore's version survives a newer held change: the next reject deletes that change,
// then restores the shared version, so the other laptops keep their deny rules.
func TestRejectRestoreSurvivesNewerHeldChange(t *testing.T) {
	const p = ".claude/settings.json"
	const deny = `{"permissions":{"deny":["Bash(curl:*)"]}}`
	const keyed = `{"permissions":{"deny":["Bash(curl:*)"]},"env":{"ANTHROPIC_API_KEY":"sk-ant-api03-fakefakefakefakefakefakefake"}}`
	for _, dir := range []bool{false, true} {
		t.Run(map[bool]string{false: "file", true: "folder"}[dir], func(t *testing.T) {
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
			if dir {
				c.commitAs("dev_mach", "Mach", contract.Mkdir(p, contract.BaseAbsent(), time.Now().UnixMilli()))
			} else {
				c.commitAs("dev_mach", "Mach", c.fileChange(p, `{"machine":2}`, contract.BaseAbsent()))
			}
			l.apply()
			if got := reviewPaths(l); !slices.Equal(got, []string{p}) {
				t.Fatalf("reviews after the newer machine change %+q, want %q", got, p)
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
		})
	}
}

// A machine's folder under an alias of the laptop's empty folder ("ioſ" or, in a case-sensitive
// space, "IOS" for "ios" on APFS) is refused like a file there (name_collision): not recorded as the
// laptop's folder, so its delete does not remove the laptop's ios/ or upload a delete of it.
func TestAliasFolderNotRecorded(t *testing.T) {
	for _, tc := range aliasCases {
		t.Run(tc.name, func(t *testing.T) {
			c, l := aliasSetup(t, tc)
			l.mkdir("ios")
			l.flush()
			c.mustEntry("ios")
			c.commitAs("dev_mach", "Mach", contract.Mkdir(tc.alias, contract.BaseAbsent(), time.Now().UnixMilli()))
			applyAndScan(l)
			wantRules(t, l, map[string]string{tc.alias: "name_collision"})
			dir := c.mustEntry(tc.alias)
			c.commitAs("dev_mach", "Mach", contract.Delete(tc.alias, contract.BaseVersion(dir.Version), false))
			applyAndScan(l)
			if !l.exists("ios") {
				t.Fatalf("the machine's delete of %s removed the laptop's ios/", tc.alias)
			}
			c.mustEntry("ios")
		})
	}
}
