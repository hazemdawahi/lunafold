package sync

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// allowLists stands for the adapter (contract.RuleFiles; the real one is agents/claude/rulefiles.go, and imports this
// package): the rules of a project's settings file are the strings in permissions.allow.
type allowLists struct{}

type allowFile struct {
	Env         map[string]string `json:"env,omitempty"`
	Permissions struct {
		Allow []string `json:"allow"`
	} `json:"permissions"`
}

func allows(data []byte) (rules []string, ok bool) {
	var f allowFile
	ok = json.Unmarshal(data, &f) == nil
	return f.Permissions.Allow, ok
}

func (allowLists) HasRules(p string) bool {
	return strings.HasSuffix("/"+p, "/.claude/settings.local.json")
}

func (allowLists) TakesBack(before, now []byte) bool {
	was, _ := allows(before)
	is, _ := allows(now)
	return slices.ContainsFunc(was, func(r string) bool { return !slices.Contains(is, r) })
}

func (allowLists) PutBack(taken, own, base []byte) ([]byte, error) {
	out, ok := allows(taken)
	if !ok {
		return nil, errors.New("not JSON")
	}
	n := len(out)
	mine, _ := allows(own)
	was, had := allows(base)
	for _, r := range mine {
		if had && !slices.Contains(was, r) && !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	if len(out) == n {
		return nil, nil
	}
	return []byte(allowing(out...)), nil
}

const (
	shopRules     = "shop/.claude/settings.local.json"
	ls, rm        = "Bash(ls)", "Bash(rm:*)"
	npm, makeRule = "Bash(npm test)", "Bash(make)"
)

func allowing(rules ...string) string {
	var f allowFile
	f.Permissions.Allow = rules
	b, _ := json.Marshal(f)
	return string(b)
}

// shop is a laptop and a machine with a project's settings file that allows ls and rm, and the machine's version of it,
// which allows own, too: that one waits for review on the laptop.
func shop(t *testing.T, own ...string) (c *cluster, l, m *device) {
	t.Helper()
	c = newCluster(t)
	l, m = c.device("Laptop", contract.DeviceLaptop), c.device("Mach", contract.DeviceMachine)
	l.write("notes.md", "notes")
	l.write("shop/main.go", "package main")
	l.write(shopRules, allowing(ls, rm))
	l.flush()
	m.apply()
	m.mustRead(shopRules, allowing(ls, rm))
	if len(own) > 0 {
		m.write(shopRules, allowing(append([]string{ls, rm}, own...)...))
		m.flush()
		l.apply()
		l.held(1)
		l.mustRead(shopRules, allowing(ls, rm))
	}
	return c, l, m
}

// putBack runs a story without a Book, where a machine puts back what it had allowed itself, and with one. There it does not (state.md
// §18.14): what it would go by is a message and a text that the hub names, so a hub that somebody took over could keep a rule alive that was
// taken back. It takes the laptop's file as it is, and its own text is in kept/files. own gives what is right for each of the two.
func putBack(t *testing.T, story func(t *testing.T, book bool, own func(rules ...string) []string)) {
	t.Run("without a Book", func(t *testing.T) {
		withoutBook(t, "the machine's own rules come back")
		story(t, false, func(rules ...string) []string { return rules })
	})
	t.Run("with a Book", func(t *testing.T) { story(t, true, func(...string) []string { return nil }) })
}

// allowingToo is allowing with what a machine put back.
func allowingToo(own []string, rules ...string) string { return allowing(append(rules, own...)...) }

// held checks how many changes wait for review here.
func (d *device) held(n int) {
	d.t.Helper()
	if got := d.s.Reviews(testNS); len(got) != n {
		d.t.Errorf("%s: %d changes wait for review, not %d: %+v", d.name, len(got), n, got)
	}
}

// takenBack says of each version of the project's settings file, oldest first, whether its message names a rule that was
// taken back.
func (c *cluster) takenBack() (out []bool) {
	c.t.Helper()
	page, err := c.base.History(testCtx(c.t), testNS, contract.HistoryOptions{Path: shopRules})
	if err != nil {
		c.t.Fatal(err)
	}
	for _, v := range page.Versions {
		out = append(out, v.Message != nil && strings.HasPrefix(*v.Message, takenBack))
	}
	slices.Reverse(out)
	return out
}

// A rule that is taken back on the laptop goes over the machine's version that waits for review there: the machine stops
// to allow it, and keeps what it had allowed itself. That waits for review again, and the laptop has none of it before.
func TestARuleTakenBackGoesOverAMachinesVersion(t *testing.T) {
	putBack(t, func(t *testing.T, book bool, own func(...string) []string) {
		c, l, m := shop(t, npm)
		l.write(shopRules, allowing(ls))
		l.flush()
		l.held(0)
		m.apply()
		m.mustRead(shopRules, allowingToo(own(npm), ls))
		m.flush()
		l.apply()
		if book {
			l.held(0)
			m.wantKept(allowing(ls, rm, npm))
		} else {
			l.held(1)
		}
		l.mustRead(shopRules, allowing(ls))
		want := []bool{false, false, true, false}
		if book {
			want = want[:3] // the machine sent nothing
		}
		if got := c.takenBack(); !slices.Equal(got, want) {
			t.Errorf("the versions that took a rule back: %v", got)
		}
		for _, d := range []*device{l, m} {
			if got := d.conflictCopies("shop/.claude", "settings.local.json"); len(got) > 0 {
				t.Errorf("%s has conflict copies: %q", d.name, got)
			}
		}

		// Nothing more goes round.
		head := c.base.Head(testNS)
		for range 3 {
			l.flush()
			m.apply()
			m.flush()
			l.apply()
		}
		if got := c.base.Head(testNS); got != head {
			t.Errorf("%d more commits", got-head)
		}
		if book {
			return
		}
		if err := l.s.AcceptReview(testCtx(t), testNS, shopRules); err != nil {
			t.Fatal(err)
		}
		l.mustRead(shopRules, allowing(ls, npm))
	})
}

// The two changes cross: he takes a rule back while the machine's own one is on its way. The laptop's file stays as he
// left it, with no conflict copy beside it.
func TestARuleTakenBackWhileTheMachineAllowsOne(t *testing.T) {
	putBack(t, func(t *testing.T, book bool, own func(...string) []string) {
		_, l, m := shop(t)
		m.write(shopRules, allowing(ls, rm, npm))
		m.flush()
		l.write(shopRules, allowing(ls))
		l.flush() // meets the machine's version
		l.flush()
		l.mustRead(shopRules, allowing(ls))
		l.held(0)
		m.apply()
		m.mustRead(shopRules, allowingToo(own(npm), ls))
		if got := l.conflictCopies("shop/.claude", "settings.local.json"); len(got) > 0 {
			t.Errorf("conflict copies on the laptop: %q", got)
		}
	})
}

// The machine allows one more while the laptop's version is on its way: that one stays, too.
func TestAMachineAllowsOneMoreMeanwhile(t *testing.T) {
	putBack(t, func(t *testing.T, book bool, own func(...string) []string) {
		for _, sent := range []bool{false, true} {
			t.Run(map[bool]string{false: "not sent yet", true: "sent"}[sent], func(t *testing.T) {
				_, l, m := shop(t, npm)
				m.write(shopRules, allowing(ls, rm, npm, makeRule))
				if sent {
					m.flush()
				}
				l.write(shopRules, allowing(ls))
				l.flush()
				l.flush()
				m.apply()
				m.mustRead(shopRules, allowingToo(own(npm, makeRule), ls))
			})
		}
	})
}

// Without a file there is no rule: the file or its .claude folder is removed on the laptop. A project that is gone or was
// moved as a whole says nothing about a rule.
func TestARulesFileIsRemoved(t *testing.T) {
	for name, tc := range map[string]struct {
		remove string
		goes   bool
	}{
		"the file":    {shopRules, true},
		"its folder":  {"shop/.claude", true},
		"the project": {"shop", false},
	} {
		t.Run(name, func(t *testing.T) {
			c, l, m := shop(t, npm)
			l.remove(tc.remove)
			l.flush()
			m.apply()
			if got := slices.Contains(c.takenBack(), true); got != tc.goes {
				t.Errorf("the removal went over the machine's version: %v", got)
			}
			if got := m.exists(shopRules); got == tc.goes {
				t.Errorf("the machine has the file: %v", got)
			}
		})
	}
}

// A project on a drive: the drive goes while a machine's version of its settings file waits for review. The folder under the
// drive has no such file, and that takes no rule back. On the drive, when it is there again, he takes one back as anywhere.
func TestADriveThatGoesTakesNoRuleBack(t *testing.T) {
	putBack(t, func(t *testing.T, book bool, own func(...string) []string) {
		c, l, m := shop(t)
		drive := newInsideDrive(l, "shop", true)
		l.flush() // the records say now that it is on a drive
		m.write(shopRules, allowing(ls, rm, npm))
		m.flush()
		l.apply()
		for range 2 {
			l.held(1)
			drive.now(func(*engine) { drive.swap() })
			l.flush()
		}
		l.held(1)
		if got := c.takenBack(); slices.Contains(got, true) {
			t.Errorf("a drive that went took a rule back: %v", got)
		}
		m.apply()
		m.mustRead(shopRules, allowing(ls, rm, npm))
		l.write(shopRules, allowing(ls))
		l.flush()
		m.apply()
		m.mustRead(shopRules, allowingToo(own(npm), ls))
	})
}

// What the laptop only adds waits for the review, as every change of a protected file, and costs one read of the version
// before, not one a scan. After a rule is taken back all of the laptop's file goes.
func TestARuleThatIsOnlyAddedWaits(t *testing.T) {
	putBack(t, func(t *testing.T, book bool, own func(...string) []string) {
		_, l, m := shop(t, npm)
		l.write(shopRules, allowing(ls, rm, makeRule))
		for range 3 {
			l.flush()
		}
		l.held(1)
		if n := l.st.entriesAt(); n != 1 {
			t.Errorf("%d reads of the version before, not 1", n)
		}
		l.write(shopRules, allowing(ls, makeRule))
		l.flush()
		l.held(0)
		m.apply()
		m.mustRead(shopRules, allowingToo(own(npm), ls, makeRule))
	})
}

// A reject is the owner's word about the machine's own rules: it takes them away there, too.
func TestARejectTakesTheMachinesOwnRules(t *testing.T) {
	c, l, m := shop(t, npm)
	if err := l.s.RejectReview(testCtx(t), testNS, shopRules); err != nil {
		t.Fatal(err)
	}
	m.apply()
	m.mustRead(shopRules, allowing(ls, rm))
	if slices.Contains(c.takenBack(), true) {
		t.Errorf("a reject has the message of a rule that was taken back")
	}
}

// A machine that was off meanwhile goes by the first answer to its own version, not by a later one to another machine's.
func TestARejectWhileTheMachineIsOff(t *testing.T) {
	putBack(t, func(t *testing.T, book bool, own func(...string) []string) {
		c, l, m := shop(t, npm)
		m.stop()
		if err := l.s.RejectReview(testCtx(t), testNS, shopRules); err != nil {
			t.Fatal(err)
		}
		m2 := c.device("Box", contract.DeviceMachine)
		m2.mustRead(shopRules, allowing(ls, rm))
		m2.write(shopRules, allowing(ls, rm, makeRule))
		m2.flush()
		l.apply()
		l.held(1)
		l.write(shopRules, allowing(ls))
		l.flush()
		m.start()
		m.mustRead(shopRules, allowing(ls))
		m2.apply()
		m2.mustRead(shopRules, allowingToo(own(makeRule), ls))
	})
}

// A machine's rule that he accepted is his own from then on: taken back on the laptop it goes, while another one of the
// machine waits.
func TestARuleThatHeAcceptedGoes(t *testing.T) {
	putBack(t, func(t *testing.T, book bool, own func(...string) []string) {
		_, l, m := shop(t, npm)
		if err := l.s.AcceptReview(testCtx(t), testNS, shopRules); err != nil {
			t.Fatal(err)
		}
		l.mustRead(shopRules, allowing(ls, rm, npm))
		m.write(shopRules, allowing(ls, rm, npm, makeRule))
		m.flush()
		l.apply()
		l.held(1)
		l.write(shopRules, allowing(ls, rm))
		l.flush()
		m.apply()
		m.mustRead(shopRules, allowingToo(own(makeRule), ls, rm))
	})
}

// He takes a rule back and accepts the machine's version, which has it, right after: his removal is not undone.
func TestAnAcceptRightAfterARemoval(t *testing.T) {
	putBack(t, func(t *testing.T, book bool, own func(...string) []string) {
		_, l, m := shop(t, npm)
		l.write(shopRules, allowing(ls))
		if err := l.s.AcceptReview(testCtx(t), testNS, shopRules); !contract.IsCode(err, contract.CodeNotFound) {
			t.Errorf("the accept: %v, not not_found", err)
		}
		l.mustRead(shopRules, allowing(ls))
		m.apply()
		m.flush()
		l.apply()
		if book { // the machine put nothing back, so nothing waits
			m.mustRead(shopRules, allowing(ls))
			l.held(0)
			return
		}
		if err := l.s.AcceptReview(testCtx(t), testNS, shopRules); err != nil {
			t.Fatal(err)
		}
		l.mustRead(shopRules, allowing(ls, npm))
	})
}

// A second laptop follows the first one, and what the machine puts back waits for review there as well.
func TestASecondLaptopFollows(t *testing.T) {
	putBack(t, func(t *testing.T, book bool, own func(...string) []string) {
		c, l, m := shop(t, npm)
		l2 := c.device("Desktop", contract.DeviceLaptop)
		l.write(shopRules, allowing(ls))
		l.flush()
		l2.apply()
		l2.mustRead(shopRules, allowing(ls))
		m.apply()
		m.flush()
		for _, d := range []*device{l, l2} {
			d.apply()
			d.mustRead(shopRules, allowing(ls))
			d.held(map[bool]int{false: 1, true: 0}[book])
		}
	})
}

// The removal is made while Lunafold does not run on the laptop, and the machine stops before it has sent its own again.
func TestARuleTakenBackAcrossRestarts(t *testing.T) {
	putBack(t, func(t *testing.T, book bool, own func(...string) []string) {
		_, l, m := shop(t, npm)
		l.stop()
		l.write(shopRules, allowing(ls))
		l.start()
		l.held(0)
		m.apply()
		m.restart()
		m.mustRead(shopRules, allowingToo(own(npm), ls))
		l.apply()
		l.held(map[bool]int{false: 1, true: 0}[book])
	})
}

// The version before the machine's is not in the history any more: nobody can tell then what the machine added, and it
// takes the laptop's file as it is.
func TestTheVersionBeforeIsCleanedUp(t *testing.T) {
	c, l, m := shop(t, npm)
	l.write(shopRules, allowing(ls))
	l.flush()
	c.base.DropBlob(digestBytes([]byte(allowing(ls, rm))).Chunks[0].SHA256)
	m.apply()
	m.mustRead(shopRules, allowing(ls))
}

// A file that stays on the laptop because of a secret in it (state.md §10.3) does not go over the machine's version.
func TestARulesFileWithASecretStays(t *testing.T) {
	c, l, m := shop(t, npm)
	secret := `{"env":{"SHOP_API_KEY":"sk-test-0123456789abcdef0123456789abcdef"},"permissions":{"allow":["Bash(ls)"]}}`
	l.write(shopRules, secret)
	l.flush()
	l.held(1)
	neverUploaded(c, secret)
	m.apply()
	m.mustRead(shopRules, allowing(ls, rm, npm))
}

// Versions of different ages: a machine that does not know the message takes the laptop's file as it is and asks once
// more for its own; with an older laptop the change waits for the review, as before.
func TestRulesWithAnOlderVersion(t *testing.T) {
	for _, old := range []contract.DeviceKind{contract.DeviceMachine, contract.DeviceLaptop} {
		t.Run("older "+string(old), func(t *testing.T) {
			_, l, m := shop(t, npm)
			d, want, held := m, allowing(ls), 0
			if old == contract.DeviceLaptop {
				d, want, held = l, allowing(ls, rm, npm), 1
			}
			d.stop()
			d.cfg.rules = nil
			d.start()
			l.write(shopRules, allowing(ls))
			l.flush()
			l.held(held)
			m.apply()
			m.mustRead(shopRules, want)
		})
	}
}

// A hub that somebody took over names another text before the machine's one, and another message. No rule that was taken back comes back by
// it on the server, and on the laptop none that was taken back waits.
func TestTheHubKeepsNoPermission(t *testing.T) {
	for _, signed := range []bool{false, true} {
		t.Run(map[bool]string{false: "a text of the hub", true: "an older text, with its real signature"}[signed], func(t *testing.T) {
			c := newCluster(t)
			l, m := c.device("Laptop", contract.DeviceLaptop), c.device("Mach", contract.DeviceMachine)
			l.write("shop/main.go", "package main")
			l.puts(shopRules, allowing(ls))
			older := c.mustEntry(shopRules)
			l.puts(shopRules, allowing(ls, rm))
			had := c.mustEntry(shopRules).Version
			m.apply()
			m.mustRead(shopRules, allowing(ls, rm))
			m.puts(shopRules, allowing(ls, rm, npm))
			l.apply()
			l.held(1)
			if !signed {
				ch := c.fileChange("other.txt", allowing(ls), contract.BaseAbsent())
				older.Signed, older.ContentID, older.Chunks, older.Size = nil, ch.ContentID, ch.Chunks, *ch.Size
			}
			for _, d := range []*device{l, m} {
				d.lie(func(lies *lies) {
					lies.say[shopRules] = func(e *contract.Entry) {
						if e.Version == had {
							*e = older
							e.Version = had
						}
					}
				})
			}
			l.puts(shopRules, allowing(ls)) // rm is taken back
			l.held(0)
			for range 3 {
				m.apply()
				m.flush()
			}
			m.mustRead(shopRules, allowing(ls))
			m.wantKept(allowing(ls, rm, npm))
			m.restart()
			m.mustRead(shopRules, allowing(ls))
		})
	}
}
