package sync

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const (
	qPrivate = "nobody else may read this"
	qBuilt   = "built"
)

// qStory: Beta has a folder with a rule file and things that it leaves out; Box gives the folder other capitals, hop by hop.
type qStory struct {
	asked string // what a server wrote into the rule file before, and Beta was asked about already
	name  string
	kind  contract.DeviceKind
	file  string // the rule file, under the folder of the rules
	in    string // the folder of the rules below App
	hops  [][2]string
	after string                                   // what the rule file says at the end, "" for none, "=" for the same
	steps bool                                     // each change is a commit of its own, and Beta looks after each
	pulls bool                                     // Beta looks after each hop, not only at the end
	late  bool                                     // ten minutes go by before the answer
	no    bool                                     // the answer is no
	here  func(t *testing.T, b *device)            // what happens on Beta before the first hop, with no look after it
	mid   func(t *testing.T, b *device, op string) // in steps, before each look
}

func (s qStory) play(t *testing.T) {
	const text = "private.txt\nbuild/\n"
	c := newCluster(t)
	clk := &aheadClock{Clock: contract.SystemClock}
	rule := "App" + s.in + "/" + s.file
	files := map[string]string{rule: text, "App" + s.in + "/main.py": "main", "App/z.txt": "z", "App/y.txt": "y"}
	if strings.Contains(s.file, ".git/") {
		files["App"+s.in+"/.git/HEAD"] = "ref: refs/heads/main\n"
	}
	a := c.device("Alpha", contract.DeviceLaptop, withFiles(files))
	a.flush()
	b, box := c.device("Beta", contract.DeviceLaptop, withClock(clk)), c.device("Box", s.kind)
	rounds(2, b, box, a)
	b.write("App"+s.in+"/private.txt", qPrivate)
	b.write("App"+s.in+"/build/out.bin", qBuilt)
	b.rescan()
	b.flush()
	look := func() {
		if _, err := b.s.Apply(testCtx(t), testNS); err != nil {
			t.Logf("apply: %v", err)
		}
		if err := b.s.Rescan(testCtx(t), testNS); err != nil {
			t.Logf("rescan: %v", err)
		}
		if _, err := b.s.Flush(testCtx(t), testNS); err != nil {
			t.Logf("flush: %v", err)
		}
	}
	bad := map[string]bool{}
	safe := func(when string) {
		t.Helper()
		for _, p := range c.remotePaths("") {
			if en := c.mustEntry(p); en.Kind == contract.EntryFile && !bad[p] && (c.remoteContent(p) == qPrivate || c.remoteContent(p) == qBuilt) {
				bad[p] = true
				t.Errorf("LEAK %s the hub has %s, which a rule left out", when, p)
			}
		}
	}
	if s.asked != "" {
		box.write(rule, s.asked)
		box.flush()
		look()
		safe("asked")
		if got := reviewPaths(b); len(got) != 1 {
			t.Fatalf("Beta is asked about %q", got)
		}
	}
	if s.here != nil {
		s.here(t, b)
	}
	at := "App"
	for i, hop := range s.hops {
		from, to := hop[0], hop[1]
		last := i == len(s.hops)-1
		now := func(p string) string { return to + strings.TrimPrefix(p, from) }
		if s.steps {
			step := func(ch contract.Change) {
				c.commitAs(box.id, "Box", ch)
				if s.mid != nil {
					s.mid(t, b, string(ch.Op)+" "+ch.Path)
				}
				look()
				safe(fmt.Sprintf("hop %d after the %s of %s", i, ch.Op, ch.Path))
			}
			was, texts := c.remotePaths(from), map[string]string{}
			was = slices.DeleteFunc(was, func(p string) bool { return !isUnder(p, from) })
			var folders, others, rules []string
			for _, p := range was {
				if c.mustEntry(p).Kind == contract.EntryDir {
					folders = append(folders, p)
					continue
				} else if isRuleFile(p) {
					rules = append(rules, p)
				} else {
					others = append(others, p)
				}
				texts[p] = c.remoteContent(p)
			}
			order := slices.Concat(others, rules)
			if strings.Contains(s.file, ".git/") { // the deepest goes first (shapeDeletes)
				order = slices.Concat(rules, others)
			}
			for _, p := range order {
				step(c.del(p))
			}
			for _, p := range slices.Backward(folders) {
				step(c.del(p))
			}
			for _, p := range folders {
				if _, there := c.entry(now(p)); !there {
					step(contract.Mkdir(now(p), contract.BaseAbsent(), time.Now().UnixMilli()))
				}
			}
			for _, p := range was {
				if slices.Contains(others, p) {
					step(c.put(now(p), texts[p]))
				} else if slices.Contains(rules, p) {
					if last && s.after != "=" {
						if s.after != "" {
							step(c.put(now(p), s.after))
						}
					} else {
						step(c.put(now(p), texts[p]))
					}
				}
			}
		} else {
			box.apply()
			box.rename(from, to)
			if r := now(at + strings.TrimPrefix(rule, "App")); last && s.after != "=" && isUnder(r, to) {
				if s.after == "" {
					box.remove(r)
				} else {
					box.write(r, s.after)
				}
			}
			box.flush()
			if s.pulls {
				look()
				safe(fmt.Sprintf("after hop %d", i))
			}
		}
		if from == at {
			at = to
		}
	}
	end := "App" + s.in
	for _, hop := range s.hops {
		if isUnder(end, hop[0]) {
			end = hop[1] + strings.TrimPrefix(end, hop[0])
		}
	}
	for range 4 {
		look()
	}
	safe("at rest")
	if s.late {
		for range 3 {
			clk.by.Add(int64(11 * time.Minute))
			look()
		}
		safe("ten minutes later")
	}
	t.Logf("STATE asks %q; notes %v; left rules %d; own %v", reviewPaths(b), qNotes(b), qLeft(b), qOwn(b))
	for _, p := range reviewPaths(b) {
		if !strings.HasPrefix(p, end) {
			t.Errorf("NAME Beta is asked about %q, and the folder is %s", p, end)
		}
		var err error
		if s.no {
			err = b.s.RejectReview(testCtx(t), testNS, p)
		} else {
			err = b.s.AcceptReview(testCtx(t), testNS, p)
		}
		if err != nil {
			t.Errorf("ANSWER to %s: %v", p, err)
		}
	}
	for range 3 {
		look()
	}
	safe("after the answer")
	if s.late {
		clk.by.Add(int64(11 * time.Minute))
		look()
		clk.by.Add(int64(11 * time.Minute))
		look()
		safe("long after the answer")
	}
	if got := reviewPaths(b); len(got) > 0 {
		t.Errorf("STILL asks %q", got)
	}
	for p, want := range map[string]string{"private.txt": qPrivate, "build/out.bin": qBuilt} {
		if got, ok := b.read(end + "/" + p); !ok || got != want {
			t.Errorf("LOST Beta has %s/%s as %q (%t); all: %q", end, p, got, ok, b.names(end))
		}
	}
	if got := b.spelled(end + "/main.py"); got != end+"/main.py" {
		t.Errorf("SPELL on Beta it is %q, want %q", got, end+"/main.py")
	}
	if s.no {
		if got := c.remoteContent(end + "/" + s.file); got != text {
			t.Errorf("NO the hub's rule file says %q after a no", got)
		}
		if got, _ := b.read(end + "/" + s.file); got != text {
			t.Errorf("NO Beta's rule file says %q after a no", got)
		}
	}
	t.Logf("END notes %v; left rules %d; own %v; hub %q", qNotes(b), qLeft(b), qOwn(b), c.remotePaths(""))
}

func qNotes(d *device) (out []string) {
	e := d.s.engine(testNS)
	_ = e.call(testCtx(d.t), func(ctx context.Context) error {
		for p := range e.meta.LeftOut {
			out = append(out, p)
		}
		return nil
	})
	slices.Sort(out)
	return out
}

func qLeft(d *device) (n int) {
	e := d.s.engine(testNS)
	_ = e.call(testCtx(d.t), func(ctx context.Context) error { n = len(e.meta.LeftRules); return nil })
	return n
}

func qOwn(d *device) (out []string) {
	e := d.s.engine(testNS)
	_ = e.call(testCtx(d.t), func(ctx context.Context) error {
		for p, o := range e.meta.OwnRules {
			out = append(out, fmt.Sprintf("%s=%q", p, o.Data))
		}
		return nil
	})
	slices.Sort(out)
	return out
}

const qText = "private.txt\nbuild/\n"

func TestRulesQ(t *testing.T) {
	onOnePlace(t)
	server, laptop := contract.DeviceMachine, contract.DeviceLaptop
	app := [][2]string{{"App", "app"}}
	stories := []qStory{}
	add := func(s qStory) { stories = append(stories, s) }
	for _, steps := range []bool{false, true} {
		for _, in := range []string{"", "/Sub"} {
			n := fmt.Sprintf(" in%s steps=%t", in, steps)
			for _, f := range []string{".gitignore", ".lunafoldignore", ".git/info/exclude"} {
				add(qStory{name: "kinds server same " + f + n, kind: server, file: f, in: in, hops: app, after: "=", steps: steps})
				add(qStory{name: "kinds server lets in " + f + n, kind: server, file: f, in: in, hops: app, after: "build/\n", steps: steps})
				add(qStory{name: "kinds server lets in, no " + f + n, kind: server, file: f, in: in, hops: app, after: "build/\n", steps: steps, no: true})
				add(qStory{name: "kinds server takes away, no " + f + n, kind: server, file: f, in: in, hops: app, after: "", steps: steps, no: true})
				add(qStory{name: "kinds server takes away " + f + n, kind: server, file: f, in: in, hops: app, after: "", steps: steps})
				add(qStory{name: "kinds laptop same " + f + n, kind: laptop, file: f, in: in, hops: app, after: "=", steps: steps})
			}
			add(qStory{name: "late server lets in" + n, kind: server, file: ".gitignore", in: in, hops: app, after: "build/\n", steps: steps, late: true})
			add(qStory{name: "late server takes away" + n, kind: server, file: ".gitignore", in: in, hops: app, after: "", steps: steps, late: true})
			add(qStory{name: "late laptop takes away" + n, kind: laptop, file: ".gitignore", in: in, hops: app, after: "", steps: steps, late: true})
		}
	}
	for _, pulls := range []bool{false, true} {
		for _, steps := range []bool{false, true} {
			for _, k := range []contract.DeviceKind{server, laptop} {
				for _, after := range []string{"=", "build/\n", ""} {
					n := fmt.Sprintf(" %s after=%q pulls=%t steps=%t", k, after, pulls, steps)
					if steps && !pulls {
						continue
					}
					add(qStory{name: "chain App app App" + n, kind: k, file: ".gitignore", hops: [][2]string{{"App", "app"}, {"app", "App"}}, after: after, pulls: pulls, steps: steps})
					add(qStory{name: "chain App app APP" + n, kind: k, file: ".gitignore", in: "/Sub", hops: [][2]string{{"App", "app"}, {"app", "APP"}}, after: after, pulls: pulls, steps: steps})
					add(qStory{name: "chain both" + n, kind: k, file: ".gitignore", in: "/Sub", hops: [][2]string{{"App", "app"}, {"app/Sub", "app/sub"}}, after: after, pulls: pulls, steps: steps})
					add(qStory{name: "chain inner first" + n, kind: k, file: ".gitignore", in: "/Sub", hops: [][2]string{{"App/Sub", "App/SUB"}, {"App", "app"}}, after: after, pulls: pulls, steps: steps})
				}
			}
		}
	}
	for _, s := range stories {
		t.Run(s.name, func(t *testing.T) { t.Parallel(); s.play(t) })
	}
}

// A person writes on Beta while the folder gets its name.
func TestRulesQWhile(t *testing.T) {
	onOnePlace(t)
	server, laptop := contract.DeviceMachine, contract.DeviceLaptop
	app := [][2]string{{"App", "app"}}
	for _, k := range []contract.DeviceKind{server, laptop} {
		for _, steps := range []bool{false, true} {
			for _, in := range []string{"", "/Sub"} {
				for _, after := range []string{"=", "build/\n", ""} {
					n := fmt.Sprintf(" %s in=%s after=%q steps=%t", k, in, after, steps)
					// The person puts a line into the rule file, and a file that it names beside it.
					t.Run("edits the rules"+n, func(t *testing.T) {
						t.Parallel()
						qStory{kind: k, file: ".gitignore", in: in, hops: app, after: after, steps: steps, here: func(t *testing.T, b *device) {
							b.write("App"+in+"/.gitignore", "private.txt\nbuild/\nmine.txt\n")
							b.write("App"+in+"/mine.txt", qPrivate)
						}}.play(t)
					})
					// A new file of the person in the folder while it is on its way.
					t.Run("writes a file"+n, func(t *testing.T) {
						t.Parallel()
						wrote := false
						qStory{kind: k, file: ".gitignore", in: in, hops: app, after: after, steps: steps, here: func(t *testing.T, b *device) {
							if !steps {
								b.write("App/new.txt", "new")
								if _, err := b.s.Flush(testCtx(t), testNS); err != nil {
									t.Log(err)
								}
							}
						}, mid: func(t *testing.T, b *device, op string) {
							if !wrote && strings.HasPrefix(op, "mkdir app") {
								wrote = true
								b.write("App/new.txt", "new")
								if _, err := b.s.Flush(testCtx(t), testNS); err != nil { // sends it before it hears of the new name
									t.Log(err)
								}
							}
						}}.play(t)
					})
				}
			}
		}
	}
}

// The folder cannot be read for a while, and then its rule file does not name the file any more.
func TestRulesQShut(t *testing.T) {
	onOnePlace(t)
	for _, to := range []string{"app", "App"} { // App: the same name again, as it was before
		t.Run("to "+to, func(t *testing.T) {
			c := newCluster(t)
			clk := &aheadClock{Clock: contract.SystemClock}
			a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{"App/.gitignore": qText, "App/main.py": "main"}))
			a.flush()
			b := c.device("Beta", contract.DeviceLaptop, withClock(clk))
			rounds(2, b, a)
			b.write("App/private.txt", qPrivate)
			b.rescan()
			b.flush()
			a.rename("App", "Away")
			a.flush()
			b.apply()
			b.rescan()
			a.rename("Away", to)
			a.remove(to + "/.gitignore")
			a.flush()
			b.apply()
			b.rescan()
			b.flush()
			c.noEntry(to + "/private.txt")
			t.Logf("STATE notes %v", qNotes(b))
			if err := os.Chmod(b.abs(to), 0); err != nil {
				t.Fatal(err)
			}
			for range 4 {
				b.rescan()
				clk.by.Add(int64(11 * time.Minute))
			}
			b.rescan()
			t.Logf("STATE after it was shut: notes %v", qNotes(b))
			if err := os.Chmod(b.abs(to), 0o755); err != nil {
				t.Fatal(err)
			}
			b.rescan()
			b.flush()
			if _, there := c.entry(to + "/private.txt"); there {
				t.Errorf("LEAK the hub has %s/private.txt, and nobody was asked", to)
			}
		})
	}
}
