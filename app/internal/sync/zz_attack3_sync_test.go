//go:build linux

package sync

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// zzSent are the changes that d sent for paths that have part in their name.
func zzSent(d *device, part string) string {
	d.st.mu.Lock()
	defer d.st.mu.Unlock()
	var b strings.Builder
	for i, req := range d.st.commits {
		for _, c := range req.Changes {
			if strings.Contains(c.Path, part) {
				base := "none"
				if c.Base != nil {
					base = fmt.Sprintf("%+v", *c.Base)
				}
				fmt.Fprintf(&b, "    %s #%d %s %s base %s from %q\n", d.name, i, c.Op, c.Path, base, c.From)
			}
		}
	}
	return b.String()
}

// Newer versions wait for room on the server while somebody there moves or deletes the folder around them.
func TestZZNewerWaits(t *testing.T) {
	zzFree(t)
	var ran, lost atomic.Int64
	t.Cleanup(func() { fmt.Printf("RESULT newer waits: %d played, %d lost\n", ran.Load(), lost.Load()) })
	for _, what := range []string{"texts", "branch", "submodule"} {
		for _, op := range []string{"move", "delete"} {
			for _, mode := range []string{"plain", "restart", "restart first", "kill"} {
				for _, k := range []int64{0, 1, 3, 5, 7, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 22, 25, 30} {
					for n := range 2 {
						if what == "texts" && (k > 5 || n > 0) {
							continue
						}
						t.Run(fmt.Sprintf("%s/%s/%s/%d/%d", what, op, mode, k, n), func(t *testing.T) {
							t.Parallel()
							z := newZZ(t)
							a, s := z.dev("Ada", contract.DeviceLaptop), z.dev("Srv", contract.DeviceMachine)
							a.write("readme.txt", z.mark())
							for i := range 4 {
								a.write(fmt.Sprintf("solo/docs/d%d.txt", i), z.mark())
							}
							if what != "texts" {
								z.repoAt(a, "solo")
								if what == "submodule" {
									z.repoAt(a, "lib")
									a.gitIn("solo", "-c", "protocol.file.allow=always", "submodule", "add", "-q", a.abs("lib"), "vendor/lib")
									a.gitIn("solo", "commit", "-q", "-m", "a submodule")
								}
							}
							if errs := z.settle(); len(errs) > 0 {
								t.Fatal(errs)
							}
							ids, marks := map[string]string{}, map[string]string{}
							for i := range 4 {
								p := fmt.Sprintf("solo/docs/d%d.txt", i)
								marks[p] = z.mark()
								a.write(p, marks[p])
							}
							at := "refs/heads/main"
							if what != "texts" {
								ids["the project"] = z.commitAt(a, "solo", "one.txt")
							}
							if what == "submodule" {
								ids["the submodule"] = z.commitAt(a, "solo/vendor/lib", "sub.txt")
								at = "modules/vendor/lib/refs/heads/main"
							}
							for range 2 {
								z.round(a)
							}
							z.disk[s].left.Store(k)
							_, _ = s.s.Apply(testCtx(t), testNS)
							if mode == "restart first" {
								s.restart()
							}
							saved := filepath.Join(t.TempDir(), "saved")
							if mode == "kill" {
								if err := zzCopyState(s, saved); err != nil {
									t.Fatal(err)
								}
							}
							x, _ := s.read("solo/.git/" + at)
							before := strings.TrimSpace(x)
							if op == "delete" { // what had arrived is deleted rightly
								for who, id := range ids {
									if _, named := zzWhere(s, id); len(named) > 0 {
										delete(ids, who)
									}
								}
								for p, m := range marks {
									if have, _ := s.read(p); have == m {
										delete(marks, p)
									}
								}
							}
							if op == "move" {
								s.mv("solo", "work")
							} else {
								s.remove("solo")
							}
							if mode != "restart first" {
								z.round(s)
							}
							switch mode {
							case "restart":
								s.restart()
							case "kill":
								z.kill(s, saved)
							}
							z.round(s)
							if errs := z.settle(); len(errs) > 0 {
								t.Errorf("NOT AT REST: %q", errs)
							}
							ran.Add(1)
							bad := false
							for who, id := range ids {
								for _, d := range z.devs {
									if object, named := zzWhere(d, id); len(named) == 0 {
										bad = true
										t.Errorf("LOST: the commit %s of %s is in no branch on %s, its object is in %q", id[:8], who, d.name, object)
									}
								}
							}
							now := z.texts()
							for p, m := range marks {
								if on := now[strings.TrimSpace(m)]; len(on) < 2 {
									bad = true
									t.Errorf("LOST: Ada's newest text of %s is at %q only", p, on)
								}
							}
							if bad {
								lost.Add(1)
								t.Logf("the server's branch before it moved: %s\n%s%s", before, zzSent(a, at), zzSent(s, at))
								for who, id := range ids {
									for p := range z.world().hub() {
										if strings.HasSuffix(p, "/objects/"+id[:2]+"/"+id[2:]) {
											t.Logf("   hub has the object of %s at %s", who, p)
										}
									}
								}
								for _, d := range z.devs {
									for _, w := range d.report().Warnings {
										t.Logf("   %s says %s %v", d.name, w.Code, w.Details)
									}
								}
								if hub := z.world().hub(); what != "texts" {
									for p, e := range hub {
										if strings.Contains(p, at) {
											t.Logf("   hub has %s v%d by %s: %q", p, e.Version, e.DeviceID, z.world().text(e))
										}
									}
								}
							}
						})
					}
				}
			}
		}
	}
}
