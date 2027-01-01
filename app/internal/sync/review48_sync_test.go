package sync

import (
	"context"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const r48Newest = "a day of work"

func r48BadLine(contract.CommitRequest) error {
	return contract.NewError(contract.CodeUnavailable, "the line is bad")
}

// r48Files are the files of d without the conflict copies.
func r48Files(d *device) map[string]string {
	all := d.files("")
	maps.DeleteFunc(all, func(p, _ string) bool { return strings.Contains(p, "(conflict from ") })
	return all
}

// r48Rests fails when the devices go on sending, or wait for something.
func r48Rests(t *testing.T, ds ...*device) {
	t.Helper()
	before := ds[0].apply()
	rounds(2, ds...)
	if after := ds[0].apply(); after != before {
		t.Errorf("it does not come to rest: %d commits follow", after-before)
	}
	for _, d := range ds {
		eventually(t, 20*time.Second, d.name+" waits with nothing", func() bool { return len(d.s.PendingPaths(testNS)) == 0 })
	}
}

// r48Tell logs how p stands: at the hub and on each device.
func r48Tell(t *testing.T, when string, c *cluster, p string, ds ...*device) {
	t.Helper()
	line := when + ": hub "
	if at := c.nowAt(p); at.entry != nil {
		line += fmt.Sprintf("V%d %q", at.entry.Version, c.textOf(at.entry))
		if g := at.entry.Signed; g != nil {
			line += fmt.Sprintf(" by %s S..%d saw ..%d", g.By, g.Stamp%1e12, g.Before%1e12)
		}
	} else {
		line += fmt.Sprintf("nothing, gone %v", at.gone != nil)
	}
	for _, d := range ds {
		if d.stopped {
			continue
		}
		text, there := d.read(p)
		k := d.knows(p)
		line += fmt.Sprintf("; %s %q %v K{..%d saw ..%d gone %v}", d.name, text, there, k.Stamp%1e12, k.Saw%1e12, k.Gone)
		d.inEngine(func(e *engine) {
			if r := e.recs[p]; r != nil {
				line += fmt.Sprintf(" rec{V%d id %.6s kind %v ctime %v mounted %v}", r.Version, r.ContentID, r.Local.Kind, r.Local.CtimeNs != 0, r.Local.Mounted)
			}
			if o, ok := e.owed[p]; ok {
				line += fmt.Sprintf(" owed %+v", o)
			}
		})
	}
	t.Log(line)
}

// X1. The hub went back and shows a deleted file again. Before the delete goes up again the person puts the same text back.
func TestReview48TheSameTextAfterAForgottenDelete(t *testing.T) {
	for _, text := range []string{"one", "another text"} {
		for _, restart := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, restart %v", text, restart), func(t *testing.T) {
				c, a, b := withPlan(t)
				save := c.base.Copy()
				a.remove(plan)
				a.flush()
				b.apply()
				b.wantNone(plan)
				c.base = save
				b.onCommit(r48BadLine)
				b.reconnects(c.base)
				b.apply()
				b.wantNone(plan)
				b.write(plan, text)
				_, _ = b.s.Flush(testCtx(t), testNS)
				if restart {
					b.restart()
				}
				b.onCommit(nil)
				a.reconnects(c.base)
				c.round(a, b)
				for _, d := range []*device{a, b} {
					if got, _ := d.read(plan); got != text {
						t.Errorf("%s has %q, want %q; its folder: %v; kept: %v", d.name, got, text, textsIn(t, d.root), d.keptTexts())
					}
				}
				r48Rests(t, a, b)
			})
		}
	}
}

// X1 with a hub that did not go back: for a moment it shows the file that was deleted.
func TestReview48TheSameTextWhileADeletedFileIsShown(t *testing.T) {
	for _, text := range []string{"one", "another text"} {
		t.Run(text, func(t *testing.T) {
			c, a, b := withPlan(t)
			was := c.nowAt(plan)
			a.remove(plan)
			a.flush()
			b.apply()
			b.wantNone(plan)
			b.onCommit(r48BadLine)
			b.shows(plan, was)
			b.wantNone(plan)
			b.write(plan, text)
			_, _ = b.s.Flush(testCtx(t), testNS)
			r48Tell(t, "put back", c, plan, a, b)
			b.truth()
			b.onCommit(nil)
			b.flush()
			b.apply()
			a.apply()
			r48Tell(t, "one flush later", c, plan, a, b)
			c.round(b, a)
			r48Tell(t, "after four rounds", c, plan, a, b)
			if p := b.s.PendingPaths(testNS); a.exists(plan) == false {
				t.Errorf("Alpha has not got the file; Beta says %s and waits with %q", b.report().State, p)
			}
			b.relists()
			c.round(b, a)
			r48Tell(t, "after a listing", c, plan, a, b)
			for _, d := range []*device{a, b} {
				if got, _ := d.read(plan); got != text {
					t.Errorf("%s has %q, want %q; its folder: %v; kept: %v", d.name, got, text, textsIn(t, d.root), d.keptTexts())
				}
			}
			r48Rests(t, a, b)
		})
	}
}

// X1 on one computer: its person deleted the file and puts the same text back while the program is off. Meanwhile the hub went back.
func TestReview48TheSameTextWhileOff(t *testing.T) {
	for _, text := range []string{"one", "another text"} {
		t.Run(text, func(t *testing.T) {
			c, a, b := withPlan(t)
			save := c.base.Copy()
			a.remove(plan)
			a.flush()
			b.apply()
			b.wantNone(plan)
			a.stop()
			a.write(plan, text)
			c.base = save
			a.on(c.base)
			_, _ = a.s.Flush(testCtx(t), testNS)
			b.reconnects(c.base)
			c.round(b, a)
			for _, d := range []*device{a, b} {
				if got, _ := d.read(plan); got != text {
					t.Errorf("%s has %q, want %q; its folder: %v; kept: %v", d.name, got, text, textsIn(t, d.root), d.keptTexts())
				}
			}
			r48Rests(t, a, b)
		})
	}
}

// X2. Alpha put the same text back after the delete, and the hub forgot both. Beta knows only of the delete, and its delete meets the file
// that Alpha sent again.
func TestReview48TheDeleteMeetsTheSameTextAgain(t *testing.T) {
	for _, text := range []string{"one", "another text"} {
		t.Run(text, func(t *testing.T) {
			c, a, b := withPlan(t)
			save := c.base.Copy()
			a.remove(plan)
			a.flush()
			b.apply()
			b.wantNone(plan)
			b.stop()
			a.puts(plan, text)
			c.base = save
			met := false
			b.onCommit(func(req contract.CommitRequest) error {
				for _, ch := range req.Changes {
					if ch.Path == plan && ch.Op == contract.OpDelete && !met {
						met = true
						a.reconnects(c.base)
						a.flush()
					}
				}
				return nil
			})
			b.on(c.base)
			_, _ = b.s.Flush(testCtx(t), testNS)
			b.onCommit(nil)
			if !met {
				t.Fatal("no delete of Beta came: the test says nothing")
			}
			c.round(a, b)
			for _, d := range []*device{a, b} {
				if got, _ := d.read(plan); got != text {
					t.Errorf("%s has %q, want %q; its folder: %v; kept: %v", d.name, got, text, textsIn(t, d.root), d.keptTexts())
				}
			}
			r48Rests(t, a, b)
		})
	}
}

// F2. A file is to go up again, and the drive that it lies on is unplugged before it went: nobody deleted it.
func TestReview48ADriveGoesBeforeTheFileWentAgain(t *testing.T) {
	const p = "drive/plan.txt"
	for _, way := range []string{"the hub went back", "a lie of a moment", "no lie", "a lie, and the drive goes at once", "a lie with the old text, and the drive goes at once"} {
		t.Run(way, func(t *testing.T) {
			c := newCluster(t)
			a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
			a.write("notes.md", "notes")
			a.write("drive/other.txt", "other")
			a.puts(p, "zero")
			drive := newInsideDrive(b, "drive", true)
			b.apply()
			b.mustRead(p, "zero")
			save := c.base.Copy()
			want := "one"
			if way == "the hub went back" {
				a.puts(p, want)
				b.apply()
				b.mustRead(p, want)
				c.base = save
				b.onCommit(r48BadLine)
				b.reconnects(c.base)
				b.apply()
			} else if strings.HasPrefix(way, "a lie") {
				old := c.mustEntry(p)
				a.puts(p, want)
				b.onCommit(r48BadLine)
				b.lie(func(l *lies) {
					l.say[p] = func(e *contract.Entry) {
						if strings.Contains(way, "old text") {
							v := e.Version
							*e = old
							e.Version = v
						}
						e.Signed = nil
					}
				})
				b.apply()
				b.mustRead(p, "zero")
				b.truth()
			} else { // the newest text comes when the drive is gone
				a.puts(p, want)
			}
			if !strings.Contains(way, "at once") {
				r48Tell(t, "before the drive goes", c, p, a, b)
			}
			drive.now(func(*engine) { drive.swap() })
			sent := countDeletes(b.st.requests())
			b.onCommit(nil)
			b.rescan()
			_, _ = b.s.Flush(testCtx(t), testNS)
			if n := countDeletes(b.st.requests()); n != sent {
				t.Errorf("Beta sent %d deletes of a file that is on a drive", n-sent)
			}
			r48Tell(t, "the drive is gone", c, p, a, b)
			a.reconnects(c.base)
			c.round(a, b)
			r48Tell(t, "after rounds without the drive", c, p, a, b)
			if got, _ := a.read(p); got != want {
				t.Errorf("Alpha has %q, want %q; its folder: %v; kept: %v", got, want, textsIn(t, a.root), a.keptTexts())
			}
			if got, _ := a.read("drive/other.txt"); got != "other" {
				t.Errorf("Alpha has lost the other file of the drive, too: %q", got)
			}
			drive.now(func(*engine) { drive.swap() })
			for range 4 {
				b.rescan()
				r48Tell(t, "the drive is back", c, p, a, b)
				b.flush()
				b.apply()
				a.apply()
				a.flush()
				r48Tell(t, "a round later", c, p, a, b)
			}
			for _, d := range []*device{a, b} {
				if texts := textsIn(t, d.root); texts[want] == 0 {
					t.Errorf("with the drive back %s has lost the newest text: %v", d.name, texts)
				}
			}
			same(t, "", a, b)
			r48Rests(t, a, b)
		})
	}
}

// F9. The hub lies of a file on a drive, the drive goes, the truth comes and lands in the folder that the drive covers, and the drive comes
// back with the older text: nobody knows that it comes after the newest one.
func TestReview48TheDriveComesBackAfterTheTruth(t *testing.T) {
	const p = "drive/plan.txt"
	for _, way := range []string{"no lie", "unsigned", "unsigned, with the old text"} {
		t.Run(way, func(t *testing.T) {
			c := newCluster(t)
			a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
			a.write("notes.md", "notes")
			a.write("drive/other.txt", "other")
			a.puts(p, "zero")
			drive := newInsideDrive(b, "drive", true)
			b.apply()
			b.mustRead(p, "zero")
			old := c.mustEntry(p)
			b.onCommit(r48BadLine)
			if way != "no lie" {
				a.puts(p, "one")
				b.lie(func(l *lies) {
					l.say[p] = func(e *contract.Entry) {
						if v := e.Version; strings.Contains(way, "old text") {
							*e = old
							e.Version = v
						}
						e.Signed = nil
					}
				})
				b.apply()
				b.mustRead(p, "zero")
			}
			drive.now(func(*engine) { drive.swap() })
			if way == "no lie" {
				a.puts(p, "one")
			}
			r48Tell(t, "the drive is gone", c, p, a, b)
			b.truth()
			b.relists()
			b.apply()
			r48Tell(t, "the truth", c, p, a, b)
			drive.now(func(*engine) { drive.swap() })
			b.onCommit(nil)
			b.rescan()
			b.flush()
			r48Tell(t, "the drive is back", c, p, a, b)
			c.round(a, b)
			r48Tell(t, "the end", c, p, a, b)
			for _, d := range []*device{a, b} {
				if texts := textsIn(t, d.root); texts["one"] == 0 {
					t.Errorf("%s has lost the newest text: %v; kept: %v", d.name, texts, d.keptTexts())
				}
			}
			same(t, "", a, b)
		})
	}
}

// F9 without a drive: the person leaves the file out for a while, and the truth comes meanwhile.
func TestReview48AnIgnoreRuleGoesAfterTheTruth(t *testing.T) {
	for _, lied := range []bool{false, true} {
		t.Run(fmt.Sprintf("the hub lied %v", lied), func(t *testing.T) {
			c, a, b := withPlan(t)
			a.puts(plan, r48Newest)
			b.onCommit(r48BadLine)
			if lied {
				b.lie(func(l *lies) { l.say[plan] = func(e *contract.Entry) { e.Signed = nil } })
				b.apply()
				b.mustRead(plan, "one")
			}
			b.write(".gitignore", "plan.txt\n")
			_, _ = b.s.Flush(testCtx(t), testNS)
			r48Tell(t, "left out", c, plan, a, b)
			b.truth()
			b.relists()
			_, _ = b.s.Apply(testCtx(t), testNS)
			r48Tell(t, "the truth", c, plan, a, b)
			b.remove(".gitignore")
			b.onCommit(nil)
			b.rescan()
			b.flush()
			r48Tell(t, "no rule any more", c, plan, a, b)
			c.round(a, b)
			r48Tell(t, "the end", c, plan, a, b)
			for _, d := range []*device{a, b} {
				if texts := textsIn(t, d.root); texts[r48Newest] == 0 {
					t.Errorf("%s has lost the newest text: %v; kept: %v", d.name, texts, d.keptTexts())
				}
			}
			same(t, "", a, b)
		})
	}
}

type r48Act struct {
	do   func(b *device)
	own  []string          // the person's own texts that have to be somewhere after a lie
	want map[string]string // all files in the end when the hub went back for good, without notes.md
}

func r48Acts() map[string]r48Act {
	return map[string]r48Act{
		"nothing":                 {do: func(*device) {}, want: map[string]string{plan: r48Newest}},
		"edited":                  {do: func(b *device) { b.write(plan, "mine") }, own: []string{"mine"}, want: map[string]string{plan: "mine"}},
		"saved again":             {do: func(b *device) { text, _ := b.read(plan); b.remove(plan); b.write(plan, text) }, want: map[string]string{plan: r48Newest}},
		"deleted":                 {do: func(b *device) { b.remove(plan) }, want: map[string]string{}},
		"renamed":                 {do: func(b *device) { b.mv(plan, "work/moved.txt") }, want: map[string]string{"work/moved.txt": r48Newest}},
		"its folder renamed":      {do: func(b *device) { b.mv("work", "play") }, want: map[string]string{"play/plan.txt": r48Newest}},
		"a folder in its place":   {do: func(b *device) { b.remove(plan); b.write(plan+"/in.txt", "in the folder") }, own: []string{"in the folder"}, want: map[string]string{plan + "/in.txt": "in the folder"}},
		"made empty":              {do: func(b *device) { b.write(plan, "") }, want: map[string]string{plan: ""}},
		"the newest text by hand": {do: func(b *device) { b.write(plan, r48Newest) }, want: map[string]string{plan: r48Newest}},
		"the old text by hand":    {do: func(b *device) { b.remove(plan); b.write(plan, "one") }, want: map[string]string{plan: "one"}},
	}
}

// What the person does with the file while the hub lies of the newest version: the newest text and the person's own stay.
func TestReview48AfterALie(t *testing.T) {
	for lie, say := range map[string]func(e *contract.Entry){
		"unsigned":       func(e *contract.Entry) { e.Signed = nil },
		"unknown writer": func(e *contract.Entry) { s := *e.Signed; s.By = "dev_nobody"; e.Signed = &s },
		"a result":       func(e *contract.Entry) { e.Result = true },
	} {
		for act, what := range r48Acts() {
			for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
				for _, restart := range []bool{false, true} {
					for _, late := range []bool{false, true} {
						t.Run(fmt.Sprintf("%s/%s/%s/restart %v/it goes up during the lie %v", lie, act, kind, restart, late), func(t *testing.T) {
							t.Parallel()
							c := newCluster(t)
							a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", kind)
							a.write("notes.md", "notes")
							a.puts(plan, "one")
							b.apply()
							b.mustRead(plan, "one")
							a.puts(plan, r48Newest)
							b.onCommit(r48BadLine)
							b.lie(func(l *lies) { l.say[plan] = say })
							b.apply()
							b.mustRead(plan, "one")
							what.do(b)
							if restart {
								b.restart()
							}
							if late {
								b.onCommit(nil)
								_, _ = b.s.Flush(testCtx(t), testNS)
							}
							b.truth()
							b.onCommit(nil)
							b.relists()
							rounds(3, b, a)
							for _, d := range []*device{a, b} {
								if texts := textsIn(t, d.root); texts[r48Newest] == 0 {
									t.Errorf("%s has lost the newest text: %v; kept: %v", d.name, texts, d.keptTexts())
								}
								for _, text := range what.own {
									if texts := textsIn(t, d.root); texts[text] == 0 && b.keptTexts()[text] == 0 {
										t.Errorf("%s has not the person's own text %q: %v; kept of Beta: %v", d.name, text, texts, b.keptTexts())
									}
								}
							}
							same(t, "", a, b)
							c.round(b, a)
							r48Rests(t, a, b)
							if t.Failed() {
								r48Tell(t, "the end", c, plan, a, b)
								r48Tell(t, "the end", c, plan+"/in.txt", a, b)
								t.Logf("Beta: %s %v; %+v; the hub: %v", b.report().State, b.files(""), b.report().Warnings, c.inHub())
								in, asked := plan+"/in.txt", len(b.st.requests())
								b.rescan()
								b.flush()
								b.inEngine(func(e *engine) {
									var waits []string
									for _, c := range e.pending {
										waits = append(waits, c.path)
									}
									t.Logf("pending %q, urgent %v, urgentLater %v, later %v, left %v, busy %v, refetch %v, rec %+v; %d commits asked in one more round", waits,
										e.urgent[in], e.urgentLater[in], e.stand.later[in], e.left[in], e.busy[in], e.refetch, e.recs[in], len(b.st.requests())-asked)
								})
								b.restart()
								t.Logf("after a restart Beta waits with %q", b.s.PendingPaths(testNS))
							}
						})
					}
				}
			}
		}
	}
}

// The same when the hub went back for good: what the person did to the newest text holds everywhere.
func TestReview48AfterTheHubWentBack(t *testing.T) {
	for act, what := range r48Acts() {
		for _, restart := range []bool{false, true} {
			for _, first := range []string{"Alpha", "Beta"} {
				t.Run(fmt.Sprintf("%s/restart %v/%s looks first", act, restart, first), func(t *testing.T) {
					t.Parallel()
					c := newCluster(t)
					a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
					a.write("notes.md", "notes")
					a.puts(plan, "one")
					b.apply()
					save := c.base.Copy()
					a.puts(plan, r48Newest)
					b.apply()
					b.mustRead(plan, r48Newest)
					c.base = save
					b.onCommit(r48BadLine)
					b.reconnects(c.base)
					b.apply()
					b.mustRead(plan, r48Newest)
					what.do(b)
					if restart {
						b.restart()
					}
					b.onCommit(nil)
					if first == "Beta" {
						_, _ = b.s.Flush(testCtx(t), testNS)
					}
					a.reconnects(c.base)
					c.round(a, b)
					want := map[string]string{"notes.md": "notes"}
					maps.Copy(want, what.want)
					for _, d := range []*device{a, b} {
						if got := r48Files(d); !maps.Equal(got, want) && first == "Beta" {
							t.Errorf("%s has %v, want %v; kept: %v", d.name, got, want, d.keptTexts())
						}
						for p, text := range what.want { // when Alpha sent the newest text again first, neither saw the other: both stay
							if texts := textsIn(t, d.root); texts[text] == 0 && text != "" {
								t.Errorf("%s has lost %q of %s: %v; kept: %v", d.name, text, p, texts, d.keptTexts())
							}
						}
					}
					same(t, "", a, b)
					r48Rests(t, a, b)
				})
			}
		}
	}
}

// F5. Only the signature is missing for a moment, the text is the one that is here, and the person deletes the file.
func TestReview48DeletedWhileTheSameTextIsNotSigned(t *testing.T) {
	_, a, b := withPlan(t)
	b.onCommit(r48BadLine)
	b.lie(func(l *lies) { l.say[plan] = func(e *contract.Entry) { e.Signed = nil } })
	b.relists()
	b.mustRead(plan, "one")
	b.remove(plan)
	_, _ = b.s.Flush(testCtx(t), testNS)
	b.truth()
	b.onCommit(nil)
	b.relists()
	rounds(3, b, a)
	a.wantNone(plan)
	b.wantNone(plan)
}

// F7. Two versions come in one page, and only the second one is called unsigned for a moment.
func TestReview48AGoodVersionAndABadOne(t *testing.T) {
	c, a, b := withPlan(t)
	a.puts(plan, "two")
	a.puts(plan, r48Newest)
	last := c.mustEntry(plan).Version
	b.onCommit(r48BadLine)
	b.lie(func(l *lies) {
		l.say[plan] = func(e *contract.Entry) {
			if e.Version == last {
				e.Signed = nil
			}
		}
	})
	b.apply()
	_, _ = b.s.Flush(testCtx(t), testNS)
	b.truth()
	b.onCommit(nil)
	b.relists()
	rounds(3, b, a)
	for _, d := range []*device{a, b} {
		d.mustRead(plan, r48Newest)
		if n := d.conflictCopies("work", "plan.txt"); len(n) > 0 {
			t.Errorf("%s has conflict copies that nobody wrote: %q", d.name, n)
		}
	}
	same(t, "work", a, b)
	r48Rests(t, a, b)
}

// C4. A server's change of the rules waits for the person, and the hub lies of it for a moment.
func TestReview48AChangeOfTheRulesStillWaits(t *testing.T) {
	for _, way := range []string{"no lie", "a lie of a moment", "the hub went back"} {
		t.Run(way, func(t *testing.T) {
			c, l, m := shop(t)
			save := c.base.Copy()
			if way == "the hub went back" {
				l.write(shopRules, allowing(ls, rm, npm)) // the owner's own newer version, which the hub forgets
				l.flush()
				m.apply()
				m.mustRead(shopRules, allowing(ls, rm, npm))
			}
			was, _ := l.read(shopRules)
			m.write(shopRules, strings.Replace(was, "]", `,"`+makeRule+`"]`, 1))
			m.flush()
			l.apply()
			l.held(1)
			l.mustRead(shopRules, was)
			r48Tell(t, "it waits", c, shopRules, l, m)
			switch way {
			case "a lie of a moment":
				l.lie(func(x *lies) { x.say[shopRules] = func(e *contract.Entry) { e.Signed = nil } })
				l.relists()
				r48Tell(t, "the lie", c, shopRules, l, m)
				l.truth()
			case "the hub went back":
				c.base = save
				l.reconnects(c.base)
				m.reconnects(c.base)
				m.apply()
				m.flush()
			}
			l.relists()
			r48Tell(t, "after it", c, shopRules, l, m)
			rounds(3, l, m)
			r48Tell(t, "the end", c, shopRules, l, m)
			l.held(1)
			if got, _ := m.read(shopRules); !strings.Contains(got, makeRule) {
				t.Errorf("the server has %q: its change was taken back, and nobody was asked", got)
			}
		})
	}
}

// r48Busy has ask run while the engine has no time to answer.
func r48Busy(t *testing.T, a *device, ask func()) {
	t.Helper()
	began, over, ended := make(chan bool), make(chan bool), make(chan error, 1)
	go func() {
		ended <- a.s.engine(testNS).call(testCtx(t), func(context.Context) error { close(began); <-over; return nil })
	}()
	<-began
	ask()
	close(over)
	if err := <-ended; err != nil {
		t.Fatal(err)
	}
}

// F3. Another file goes up by itself between the flush and the question.
func TestReview48AnotherRoundForgetsTheNames(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, onlyFlushes)
	a.write("log.txt", "1")
	n := 1
	a.st.mu.Lock()
	a.st.onAsk = func() error {
		n++
		return os.WriteFile(a.abs("log.txt"), []byte(strings.Repeat("x", n)), 0o644)
	}
	a.st.mu.Unlock()
	a.flush()
	a.st.mu.Lock()
	a.st.onAsk = nil
	a.st.mu.Unlock()
	a.write("other.txt", "other")
	a.onEngine(func(ctx context.Context, e *engine) error { return e.scanRound(ctx, false, []string{"other.txt"}, stepBackground) })
	if c.exists("log.txt") && c.remoteContent("log.txt") == strings.Repeat("x", n) {
		t.Fatal("log.txt went up: the test says nothing")
	}
	r48Busy(t, a, func() { a.wantStays("log.txt") })
}

// F4. A file that went up once is ignored since, and goes on changing.
func TestReview48AnIgnoredFileIsNotNamed(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, onlyFlushes)
	a.write("log.txt", "1")
	a.flush()
	a.write(".gitignore", "log.txt\n")
	for i := range 3 {
		a.write("log.txt", strings.Repeat("2", i+2))
		a.flush()
		a.wantStays()
		r48Busy(t, a, func() { a.wantStays() })
	}
	if !slices.Contains(c.remotePaths(""), ".gitignore") {
		t.Error("the rule did not go up")
	}
}
