package sync

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A small file that is renamed and gets more text than it had, at a full router: the others keep it under the old name until the new one comes.
func TestAttackRenamedAndGrownWithoutRoom(t *testing.T) {
	for _, tc := range []struct{ was, more int }{{5000, 100}, {5000, 6000}, {200, 3000}, {5_000_000, 100}, {9_000_000, 100}, {20_000_000, 100}} {
		t.Run(fmt.Sprintf("%d bytes and %d more", tc.was, tc.more), func(t *testing.T) {
			r, h := newFullRig(t, 50*gb, func(d *device) {
				aProject(d)
				d.write("p1/notes.md", text("the notes", tc.was))
			})
			r.until("all", 100*time.Millisecond, 40*time.Second, r.allUp)
			b := r.c.device("Beta", contract.DeviceLaptop, withClock(r.clk))
			b.apply()
			h.change(func() { h.budget = 1; h.tell() })
			if err := os.Rename(r.d.abs("p1/notes.md"), r.d.abs("p1/plan.md")); err != nil {
				t.Fatal(err)
			}
			f, err := os.OpenFile(r.d.abs("p1/plan.md"), os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = f.WriteString(text("more", tc.more))
			_ = f.Close()
			_ = r.e.call(r.ctx, func(context.Context) error { r.e.fullDue = true; return nil })
			r.d.rescan()
			r.advance(20*time.Second, time.Second)
			b.apply()
			has := b.textsOf()
			if has["p1/notes.md"] == "" && has["p1/plan.md"] == "" {
				t.Errorf("MISSING on Beta: it has %v and says %q; Alpha says %q", has, b.sayings(), r.d.sayings())
			}
		})
	}
}

// A renamed and changed file waits for room and its delete with it. Meanwhile Beta does something to the old place or to the new one.
func TestAttackAnotherAtTheOldPlace(t *testing.T) {
	for name, does := range map[string]func(b *device){
		"edits the old":            func(b *device) { b.write("p1/notes.md", "an edit on Beta") },
		"deletes the old":          func(b *device) { b.remove("p1/notes.md") },
		"renames the old":          func(b *device) { _ = os.Rename(b.abs("p1/notes.md"), b.abs("p1/third.md")) },
		"makes the old a folder":   func(b *device) { b.remove("p1/notes.md"); b.write("p1/notes.md/in.txt", "in Beta's folder") },
		"writes at the new":        func(b *device) { b.write("p1/plan.md", "Beta's plan") },
		"moves the old to the new": func(b *device) { _ = os.Rename(b.abs("p1/notes.md"), b.abs("p1/plan.md")) },
		"makes the new a folder":   func(b *device) { b.write("p1/plan.md/in.txt", "in Beta's folder") },
		"moves the project":        func(b *device) { _ = os.Rename(b.abs("p1"), b.abs("p7")) },
	} {
		for _, restart := range []bool{false, true} {
			for _, applied := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s, restart %v, applied while full %v", name, restart, applied), func(t *testing.T) {
					r, h := newFullRig(t, 50*gb, func(d *device) {
						aProject(d)
						d.write("p1/notes.md", text("the notes", 5000))
						d.write("z/keep.txt", "keep")
					})
					r.until("all", 100*time.Millisecond, 40*time.Second, r.allUp)
					b := r.c.device("Beta", contract.DeviceLaptop, withClock(r.clk))
					b.apply()
					h.change(func() { h.budget = h.used + 2500; h.tell() })
					if err := os.Rename(r.d.abs("p1/notes.md"), r.d.abs("p1/plan.md")); err != nil {
						t.Fatal(err)
					}
					f, err := os.OpenFile(r.d.abs("p1/plan.md"), os.O_APPEND|os.O_WRONLY, 0)
					if err != nil {
						t.Fatal(err)
					}
					_, _ = f.WriteString("and Alpha's line")
					_ = f.Close()
					r.d.rescan()
					r.advance(5*time.Second, time.Second)
					if len(r.d.stays()) != 1 {
						t.Fatalf("it does not wait: %v", r.d.sayings())
					}
					if applied {
						b.apply()
					}
					does(b)
					b.rescan()
					b.flush()
					texts := map[string]bool{}
					for _, s := range b.textsOf() {
						texts[s] = true
					}
					alpha := r.d.textsOf()["p1/plan.md"]
					if restart {
						r.d.restart()
						r.e = r.d.s.engine(testNS)
					}
					r.d.apply()
					r.advance(5*time.Second, time.Second)
					has := map[string]bool{}
					for _, s := range r.d.textsOf() {
						has[s] = true
					}
					if !has[alpha] {
						t.Errorf("LOST on Alpha while it waits: %q, it has %v", alpha, r.d.textsOf())
					}
					h.change(func() { h.budget = 1000 * gb; h.tell() })
					r.until("the rest", 10*time.Second, 40*time.Minute, r.allUp)
					for range 3 {
						b.apply()
						b.flush()
						r.d.apply()
						r.d.flush()
					}
					mine, theirs := r.d.textsOf(), b.textsOf()
					if fmt.Sprint(mine) != fmt.Sprint(theirs) {
						t.Errorf("Alpha has %v\nBeta has %v", mine, theirs)
					}
					got := map[string]bool{}
					for _, s := range mine {
						got[s] = true
					}
					if !got[alpha] {
						t.Errorf("LOST: Alpha's text %q; there is %v", alpha, mine)
					}
					for s := range texts {
						if !got[s] {
							t.Logf("not there any more: %q (right for a text that Alpha deleted: the old notes)", s)
							if s != fmt.Sprintf("%.24s…%d", text("the notes", 5000), 5000) {
								t.Errorf("LOST: Beta's text %q; there is %v", s, mine)
							}
						}
					}
				})
			}
		}
	}
}
