package agentstate_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What the setup of two computers must not lose (state.md §13.7, D-874 to D-876).

// holds fails when a file of the setup lacks one of texts on one of cs.
func holds(t *testing.T, when, rel string, texts []string, cs ...*computer) {
	t.Helper()
	for _, c := range cs {
		got := c.read(t, rel)
		for _, text := range texts {
			if !strings.Contains(got, text) {
				t.Errorf("%s: %s on %s = %q, it has no %q", when, rel, c.name, got, text)
			}
		}
	}
}

// updated gives c, which ran a version from before, today's one.
func (f *fleet) updated(t *testing.T, id string, c *computer) {
	t.Helper()
	f.row(id).Capabilities = []contract.Capability{contract.CapabilitySetupSync}
	c.deps.Storage = &fleetHub{c.hub, f}
	c.restart(t)
}

// tries is n passes of each of cs, of which some may fail.
func (f *fleet) tries(n int, step time.Duration, cs ...*computer) {
	for range n {
		f.clock.Advance(step)
		for _, c := range cs {
			c.s.OnHead(ns, f.storage.Head(ns))
			_ = c.s.RunOnce(context.Background())
		}
	}
}

func hooks(command string) string {
	return `{"matcher":"Bash","hooks":[{"type":"command","command":"` + command + `"}]}`
}

// Two computers that were used for a year each, with a setup of their own, meet: at a first meeting, and at the update of
// both, where the second one's setup had stayed at home until now.
func TestTwoComputersWithTheirOwnSetupMeet(t *testing.T) {
	t.Parallel()
	mine := map[string]string{"CLAUDE.md": "be brief\n", "agents/x.md": "of the MacBook\n",
		"settings.json":  `{"model":"opus","permissions":{"allow":["Bash(a)"],"deny":["Read(a)"]},"env":{"A":"1"},"hooks":{"PreToolUse":[` + hooks("block-rm.sh") + `]}}`,
		"~/.claude.json": `{"mcpServers":{"one":{"command":"one"},"same":{"command":"a"}}}`}
	theirs := map[string]string{"CLAUDE.md": "be kind\n", "agents/x.md": "of the Desktop\n",
		"settings.json":  `{"model":"sonnet","permissions":{"allow":["Bash(b)"],"deny":["Read(b)"]},"env":{"B":"1"},"hooks":{"PreToolUse":[` + hooks("log-it.sh") + `]}}`,
		"~/.claude.json": `{"mcpServers":{"two":{"command":"two"},"same":{"command":"b"}}}`}
	put := func(t *testing.T, c *computer, files map[string]string) {
		for rel, text := range files {
			c.write(t, rel, text)
		}
	}
	for name, meet := range map[string]func(t *testing.T, f *fleet) (book, desk *computer){
		"a first meeting": func(t *testing.T, f *fleet) (book, desk *computer) {
			book = f.laptop(t, bookID, "MacBook", nil)
			put(t, book, mine)
			f.meet(t, book)
			desk = f.laptop(t, deskID, "Desktop", nil)
			put(t, desk, theirs)
			return book, desk
		},
		"at the update": func(t *testing.T, f *fleet) (book, desk *computer) {
			book, desk = f.olderLaptop(t, bookID, "MacBook", nil), f.olderLaptop(t, deskID, "Desktop", nil)
			put(t, book, mine)
			put(t, desk, theirs)
			f.meet(t, book, desk)
			f.updated(t, bookID, book)
			f.updated(t, deskID, desk)
			return book, desk
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFleet()
			book, desk := meet(t, f)
			f.meet(t, book, desk)
			holds(t, name, "CLAUDE.md", []string{"be brief\n", "be kind\n"}, book, desk)
			holds(t, name, "settings.json", []string{"Bash(a)", "Bash(b)", "Read(a)", "Read(b)", `"A"`, `"B"`, "block-rm.sh", "log-it.sh"}, book, desk)
			holds(t, name, "~/.claude.json", []string{`"one"`, `"two"`}, book, desk)
			if a, b := book.read(t, "agents/x.md"), desk.read(t, "agents/x.md"); a != b || a == "" {
				t.Errorf("one agent is %q and %q", a, b)
			}
			lost := map[string]string{"of the MacBook\n": "of the Desktop\n", "of the Desktop\n": "of the MacBook\n"}[book.read(t, "agents/x.md")]
			if kept := append(book.keptTexts(t, "agents/x.md"), desk.keptTexts(t, "agents/x.md")...); !slices.Contains(kept, lost) {
				t.Errorf("the agent that was replaced is not kept: %q", kept)
			}
			f.idle(t, book, desk)
		})
	}
}

// Both add a hook for the same tool at the same time.
func TestTwoComputersAddAHook(t *testing.T) {
	t.Parallel()
	set := func(commands ...string) string {
		var all []string
		for _, c := range commands {
			all = append(all, hooks(c))
		}
		return `{"hooks":{"PreToolUse":[` + strings.Join(all, ",") + `]}}`
	}
	f, book, desk := pair(t, map[string]string{"CLAUDE.md": "x\n", "settings.json": set("format.sh")})
	later(t)
	book.write(t, "settings.json", set("format.sh", "block-rm.sh"))
	desk.write(t, "settings.json", set("format.sh", "log-it.sh"))
	f.meet(t, book, desk)
	holds(t, "both added one", "settings.json", []string{"format.sh", "block-rm.sh", "log-it.sh"}, book, desk)
	f.idle(t, book, desk)
}

// A line, a server, a skill and a rule that only the second computer has stay when the first one is updated days before it:
// also when the second one, which runs a version that knows no merge, puts its own setup over the first one's again and again.
func TestTheSecondComputerIsUpdatedLater(t *testing.T) {
	t.Parallel()
	for name, open := range map[string]bool{"closed meanwhile": false, "open meanwhile": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFleet()
			book := f.olderLaptop(t, bookID, "MacBook", map[string]string{"CLAUDE.md": "be brief\n", "settings.json": allowText("Bash(ls)")})
			air := f.olderLaptop(t, laptop3ID, "Air", map[string]string{"CLAUDE.md": "be brief\nonly the Air says this\n",
				"settings.json": allowText("Bash(ls)", "Bash(air)"), "skills/air/SKILL.md": "# air\n"})
			book.write(t, "~/.claude.json", `{"mcpServers":{"both":{"command":"both"},"book":{"command":"book"}}}`)
			air.write(t, "~/.claude.json", `{"mcpServers":{"both":{"command":"both"},"air":{"command":"air"}}}`)
			week := time.Now().Add(-7 * 24 * time.Hour)
			for _, p := range []string{filepath.Join(air.cfg, "CLAUDE.md"), air.settingsPath(), air.claudeJSONPath()} {
				must(t, os.Chtimes(p, week, week))
			}
			for range 3 {
				f.clock.Advance(time.Minute)
				book.oldPass(t)
				air.run(t) // it knows what it sent
				air.oldPass(t)
			}
			book.oldPass(t)
			f.updated(t, bookID, book)
			at := func() { // it is there now
				now := f.clock.Now().UnixMilli()
				f.row(laptop3ID).LastSeenAt = &now
			}
			at()
			for range 6 {
				if open {
					at()
					air.oldPass(t)
				}
				f.tries(1, 6*time.Hour, book)
			}
			at()
			f.updated(t, laptop3ID, air)
			f.meet(t, air, book)
			f.meet(t, air, book)
			holds(t, name, "CLAUDE.md", []string{"be brief", "only the Air says this"}, book, air)
			holds(t, name, "settings.json", []string{"Bash(ls)", "Bash(air)"}, book, air)
			holds(t, name, "~/.claude.json", []string{`"both"`, `"book"`, `"air"`}, book, air)
			want(t, name, "skills/air/SKILL.md", "# air\n", book, air)
			f.idle(t, book, air)
		})
	}
}

// Everything in the folder is deleted (the folder stays) while the setup has to wait: the other computer keeps all of it, and
// it comes back.
func TestAnEmptiedFolderWhileTheSetupWaits(t *testing.T) {
	t.Parallel()
	files := map[string]string{"CLAUDE.md": "be brief\n", "settings.json": allowText("Bash(ls)"), "agents/a.md": "a\n",
		"skills/pdf/SKILL.md": "# pdf\n", "skills/pdf/run.sh": "ls\n", "commands/c.md": "c\n"}
	for name, busy := range map[string]func(t *testing.T, f *fleet, desk *computer) (free func()){
		"the hub takes nothing": func(t *testing.T, f *fleet, desk *computer) func() {
			desk.hub.onCommit = func(contract.CommitRequest) error {
				return contract.NewError(contract.CodePlatformQuotaExceeded, "the day is used up")
			}
			later(t)
			desk.write(t, "commands/new.md", "new\n")
			f.tries(1, debounce, desk)
			return func() { desk.hub.onCommit = nil }
		},
		"the commits of the hour are used up": func(t *testing.T, f *fleet, desk *computer) func() {
			for i := range 40 {
				later(t)
				desk.write(t, "commands/busy.md", strings.Repeat("x", i+1))
				f.tries(1, debounce, desk)
			}
			return func() {}
		},
		"nothing waits": func(*testing.T, *fleet, *computer) func() { return func() {} },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, book, desk := pair(t, files)
			free := busy(t, f, desk)
			emptied(t, desk.cfg)
			f.tries(5, debounce, desk, book)
			free()
			f.tries(8, 10*time.Minute, desk, book)
			for rel, content := range files {
				if rel == "settings.json" {
					holds(t, name, rel, []string{"Bash(ls)"}, book, desk)
				} else {
					want(t, name, rel, content, book, desk)
				}
			}
			for _, ch := range desk.hub.take() {
				if ch.Op == contract.OpDelete {
					t.Errorf("the emptied computer deleted %s", ch.Path)
				}
			}
			f.idle(t, book, desk)
		})
	}
}

// Everything in the folder is deleted, and Claude or its owner makes a file of the setup again before a pass sees it. That
// file did not grow out of the old one: what it lacks stays on both computers, also the rules that allow something and
// whatever it has as the old one had it, and what is new in it goes to both.
func TestAFileMadeAgainInAnEmptiedFolder(t *testing.T) {
	t.Parallel()
	full := `{"model":"opus","language":"en","hooks":{"Stop":[` + hooks("old") + `]},"permissions":{"allow":["Bash(ls)"]}}`
	for name, tc := range map[string]struct {
		had, made map[string]string
		talks     bool // a conversation goes with the folder, and the next one begins in the same project
		have      map[string][]string
	}{
		"nothing is made again": {
			had:  map[string]string{"settings.json": full, "agents/a.md": "a\n"},
			have: map[string][]string{"settings.json": {"opus", "en", "old", "Bash(ls)"}, "agents/a.md": {"a"}}},
		"an empty file": {
			had:  map[string]string{"settings.json": full, "agents/a.md": "a\n"},
			made: map[string]string{"settings.json": "{}\n"},
			have: map[string][]string{"settings.json": {"opus", "en", "old", "Bash(ls)"}}},
		"with one value as it was": {
			had:  map[string]string{"settings.json": full, "CLAUDE.md": "be brief\n"},
			made: map[string]string{"settings.json": `{"model":"opus","hooks":{"Stop":[` + hooks("new") + `]}}`},
			have: map[string][]string{"settings.json": {"opus", "en", "old", "new", "Bash(ls)"}}},
		"nothing but settings and conversations": {
			had:   map[string]string{"settings.json": full},
			made:  map[string]string{"settings.json": `{"model":"opus","hooks":{"Stop":[` + hooks("new") + `]}}`},
			talks: true,
			have:  map[string][]string{"settings.json": {"opus", "en", "old", "new", "Bash(ls)"}}},
		"a setup of two values": {
			had:  map[string]string{"settings.json": `{"model":"opus","hooks":{"Stop":[` + hooks("old") + `]}}`, "CLAUDE.md": "be brief\n"},
			made: map[string]string{"settings.json": `{"hooks":{"Stop":[` + hooks("new") + `]}}`},
			have: map[string][]string{"settings.json": {"opus", "old", "new"}}},
		"another memory": {
			had:  map[string]string{"CLAUDE.md": "be brief\nuse tabs\n", "agents/a.md": "a\n"},
			made: map[string]string{"CLAUDE.md": "a new start\n"},
			have: map[string][]string{"CLAUDE.md": {"be brief", "use tabs", "a new start"}}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, book, desk := pair(t, tc.had)
			if tc.talks {
				desk.session(t, numbered(1), 2, prompt(t, "u1", desk.space, 1, "hello"))
				f.meet(t, desk, book)
			}
			later(t)
			emptied(t, desk.cfg)
			for rel, content := range tc.made {
				desk.write(t, rel, content)
			}
			if tc.talks {
				desk.session(t, numbered(2), 0, prompt(t, "u2", desk.space, 1, "hello again"))
			}
			f.tries(8, debounce, desk, book)
			f.meet(t, desk, book)
			for rel, texts := range tc.have {
				holds(t, name, rel, texts, book, desk)
			}
			f.idle(t, book, desk)
		})
	}
}

// The only file beside settings.json is deleted: that is no emptied folder, so it is deleted on both computers. Settings that
// are edited in the same moment are edits, as long as the folder still has its conversations.
func TestTheOnlyAgentIsDeleted(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]bool{"alone": false, "and the settings are edited": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, book, desk := pair(t, map[string]string{"settings.json": allowText("Bash(ls)", "Bash(rm:*)"), "agents/a.md": "a\n"})
			desk.session(t, numbered(1), 2, prompt(t, "u1", desk.space, 1, "hello"))
			f.meet(t, desk, book)
			desk.remove(t, "agents/a.md")
			if edit {
				desk.write(t, "settings.json", allowText("Bash(ls)"))
			}
			f.tries(3, debounce, desk, book)
			f.meet(t, desk, book)
			if edit {
				for _, c := range []*computer{book, desk} {
					if got := c.allowed(t); !slices.Equal(got, []string{"Bash(ls)"}) {
						t.Errorf("%s allows %v", c.name, got)
					}
				}
			} else {
				want(t, name, "agents/a.md", "", book, desk)
			}
			f.idle(t, book, desk)
		})
	}
}

// Every file changed while Lunafold was off, and no conversation says that the folder is the old one. One that still has most
// of what it had is an edited file all the same: what another computer took back meanwhile stays away.
func TestEveryFileChangedWhileItWasOff(t *testing.T) {
	t.Parallel()
	f, book, desk := pair(t, map[string]string{"settings.json": allowText("Bash(ls)", "Bash(pwd)", "Bash(rm:*)"), "CLAUDE.md": "one\ntwo\nthree\n",
		"agents/a.md": "a\n"})
	later(t)
	book.write(t, "settings.json", allowText("Bash(ls)", "Bash(pwd)"))
	book.write(t, "CLAUDE.md", "one\ntwo\n")
	desk.write(t, "settings.json", allowText("Bash(ls)", "Bash(pwd)", "Bash(rm:*)", "Bash(cat)"))
	desk.write(t, "CLAUDE.md", "zero\none\ntwo\nthree\n")
	desk.remove(t, "agents/a.md")
	f.meet(t, book)
	f.meet(t, desk, book)
	for _, c := range []*computer{book, desk} {
		if got := c.allowed(t); !slices.Equal(slices.Sorted(slices.Values(got)), []string{"Bash(cat)", "Bash(ls)", "Bash(pwd)"}) {
			t.Errorf("%s allows %v", c.name, got)
		}
	}
	want(t, "both edits", "CLAUDE.md", "zero\none\ntwo\n", book, desk)
	f.idle(t, book, desk)
}

// emptied deletes everything in dir; the folder stays.
func emptied(t *testing.T, dir string) {
	t.Helper()
	list, err := os.ReadDir(dir)
	must(t, err)
	for _, e := range list {
		must(t, os.RemoveAll(filepath.Join(dir, e.Name())))
	}
}

// The power goes right after a commit, before this computer noted it. What another computer takes out of that version
// stays out, whether this one looked at its own in between or not.
func TestWhatIsTakenOutAfterAPowerCut(t *testing.T) {
	t.Parallel()
	for name, looked := range map[string]bool{"it looked at its own before that": true, "it was off until then": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, book, desk := pair(t, map[string]string{"settings.json": allowText("Bash(ls)"), "CLAUDE.md": "one\n"})
			later(t)
			desk.write(t, "settings.json", allowText("Bash(ls)", "Bash(rm:*)"))
			desk.write(t, "CLAUDE.md", "one\ntwo\n")
			desk.hub.committed = func() { panic("power") }
			func() {
				defer func() { _ = recover() }()
				f.clock.Advance(debounce)
				desk.run(t)
			}()
			desk.hub.committed = nil
			if looked {
				desk.restart(t)
				f.meet(t, desk)
			}
			f.meet(t, book)
			want(t, "after the cut", "CLAUDE.md", "one\ntwo\n", book)
			book.write(t, "settings.json", allowText("Bash(ls)"))
			book.write(t, "CLAUDE.md", "one\n")
			f.meet(t, book)
			if !looked {
				desk.restart(t)
			}
			f.meet(t, desk, book)
			want(t, "at the end", "CLAUDE.md", "one\n", book, desk)
			for _, c := range []*computer{book, desk} {
				if got := c.allowed(t); !slices.Equal(got, []string{"Bash(ls)"}) {
					t.Errorf("%s allows %v", c.name, got)
				}
			}
			f.idle(t, book, desk)
		})
	}
}

// A file without a value is stored when the last one was taken out. A computer without that file makes none of it, since
// Claude cannot read an empty one, and one that a write left empty is filled: neither keeps out what comes later.
func TestAnEmptyFileOfClaude(t *testing.T) {
	t.Parallel()
	f := newFleet()
	book := f.laptop(t, bookID, "MacBook", map[string]string{"~/.claude.json": `{"mcpServers":{"old":{"command":"old"}}}`})
	f.meet(t, book)
	book.write(t, "~/.claude.json", `{"mcpServers":{}}`)
	f.meet(t, book)
	desk := f.laptop(t, deskID, "Desktop", nil)
	f.meet(t, desk, book)
	if _, err := os.Stat(desk.claudeJSONPath()); !os.IsNotExist(err) {
		t.Errorf("a file was made on the new computer: %q, %v", desk.read(t, "~/.claude.json"), err)
	}
	book.write(t, "~/.claude.json", `{"mcpServers":{"new":{"command":"new"}}}`)
	f.meet(t, book, desk)
	holds(t, "a server later", "~/.claude.json", []string{`"new"`}, book, desk)
	desk.write(t, "~/.claude.json", "")
	f.meet(t, desk, book)
	holds(t, "after a write that was cut", "~/.claude.json", []string{`"new"`}, book, desk)
	f.idle(t, book, desk)
}

// A comma too many in settings.json takes nothing from the other computer.
func TestATypoTakesNothingFromTheOthers(t *testing.T) {
	t.Parallel()
	f, book, desk := pair(t, map[string]string{"CLAUDE.md": "x\n", "settings.json": allowText("Bash(ls)")})
	good := desk.read(t, "settings.json")
	later(t)
	desk.write(t, "settings.json", strings.Replace(good, `"Bash(ls)"`, `"Bash(ls)",`, 1))
	f.tries(4, debounce, desk, book)
	if got := book.allowed(t); !slices.Equal(got, []string{"Bash(ls)"}) {
		t.Errorf("the MacBook allows %v", got)
	}
	later(t)
	desk.write(t, "settings.json", good)
	f.meet(t, desk, book)
	if got := book.allowed(t); !slices.Equal(got, []string{"Bash(ls)"}) {
		t.Errorf("after the typo was repaired the MacBook allows %v", got)
	}
	f.idle(t, book, desk)
}

// Claude Code deletes conversations older than cleanupPeriodDays: another computer's number never makes that sooner here.
func TestConversationsAreKeptAsLongAsHere(t *testing.T) {
	t.Parallel()
	f := newFleet()
	book := f.laptop(t, bookID, "MacBook", map[string]string{"settings.json": `{"cleanupPeriodDays": 20}`})
	f.meet(t, book)
	desk := f.laptop(t, deskID, "Desktop", map[string]string{"settings.json": `{"cleanupPeriodDays": 99999}`})
	f.passes(t, 2, debounce, desk.device)
	if got := value(t, desk.read(t, "settings.json"), "cleanupPeriodDays"); got != 99999.0 {
		t.Errorf("seconds after they met, the desktop deletes what is older than %v days", got)
	}
	f.meet(t, book, desk)
	if got := value(t, desk.read(t, "settings.json"), "cleanupPeriodDays"); got != 99999.0 {
		t.Errorf("the desktop deletes what is older than %v days", got)
	}
	f.idle(t, book, desk)
}

// "claude mcp add" writes ~/.claude.json in the moment in which a server of the other computer is written into it.
func TestAServerAddedDuringTheWrite(t *testing.T) { // not parallel: it watches the disk
	f, book, desk := pair(t, map[string]string{"CLAUDE.md": "x\n"})
	book.write(t, "~/.claude.json", `{"mcpServers":{"a":{"command":"a"}}}`)
	f.meet(t, book, desk)
	later(t)
	book.write(t, "~/.claude.json", `{"mcpServers":{"a":{"command":"a"},"b":{"command":"b"}}}`)
	f.passes(t, 2, debounce, book.device)
	done := false
	agentstate.TraceDisk(t, func(op, lp string) {
		if op == "mergewrite" && lp == "config/claude.json" && !done {
			done = true
			desk.write(t, "~/.claude.json", `{"mcpServers":{"a":{"command":"a"},"mine":{"command":"mine"}}}`)
		}
	})
	f.passes(t, 1, debounce, desk.device)
	agentstate.TraceDisk(t, nil)
	if !done {
		t.Fatal("nothing was written")
	}
	f.meet(t, desk, book)
	holds(t, "added during the write", "~/.claude.json", []string{`"a"`, `"b"`, `"mine"`}, book, desk)
	f.idle(t, book, desk)
}

// A Mac has a skill whose name a PC cannot hold, one that is a link, which not every user of a PC may make, and a script that
// may be started. What a computer cannot put on its disk is no delete, and nothing waits for it. What it changes in the
// script leaves the script startable.
func TestWhatAPCCannotHoldStays(t *testing.T) {
	t.Parallel()
	const odd, link, script = "config/skills/what?/SKILL.md", "config/skills/mine", "config/hooks/done.sh"
	f := newFleet()
	f.row(bookID).Capabilities = []contract.Capability{contract.CapabilitySetupSync}
	pc := f.laptop(t, deskID, "PC", map[string]string{"CLAUDE.md": "be brief\n"})
	commitShared(t, f.world, bookID, "MacBook", []contract.Change{f.storeFile(odd, []byte("# what\n"), false),
		contract.PutSymlink(link, contract.BaseAbsent(), "../../dotfiles/mine", 1), f.storeFile(script, []byte("#!/bin/sh\n"), true)})
	f.meet(t, pc)
	want(t, "from the Mac", "hooks/done.sh", "#!/bin/sh\n", pc)
	if to, _ := os.Readlink(filepath.Join(pc.cfg, "skills", "mine")); mayLink(t) != (filepath.ToSlash(to) == "../../dotfiles/mine") {
		t.Errorf("the link is %q", to)
	}
	pc.write(t, "hooks/done.sh", "#!/bin/sh\ndate\n")
	f.meet(t, pc)
	f.checkStored(t, map[string]string{"skills/what?/SKILL.md": "# what\n", "hooks/done.sh": "#!/bin/sh\ndate\n"})
	if e, _ := f.storage.Entry(ns, script); !e.Exec {
		t.Error("the script may not be started any more")
	}
	if e, ok := f.storage.Entry(ns, link); !ok || e.Target != "../../dotfiles/mine" {
		t.Errorf("the link is gone for the others: %+v", e)
	}
	if st := pc.s.Status(); len(st) != 1 || st[0].PendingDownloads != 0 || st[0].Waiting != nil {
		t.Errorf("the PC waits: %+v", st)
	}
	f.idle(t, pc)
}

// A script of the setup gets its right to run some seconds after it was written. What a power cut left of a write is no
// file of the setup.
func TestAScriptAndWhatAPowerCutLeft(t *testing.T) {
	t.Parallel()
	f, book, desk := pair(t, map[string]string{"CLAUDE.md": "x\n", "commands/c.md": "c\n"})
	book.write(t, "hooks/check.sh", "#!/bin/sh\ntrue\n")
	const left = "commands/.lunafold-tmp-0a1b2c3d"
	book.write(t, left, "half a fi")
	f.passes(t, 2, debounce, book.device, desk.device)
	must(t, os.Chmod(filepath.Join(book.cfg, "hooks/check.sh"), 0o755))
	f.meet(t, book, desk)
	if info, err := os.Stat(filepath.Join(desk.cfg, "hooks/check.sh")); err != nil || info.Mode()&0o100 == 0 && runtime.GOOS != "windows" {
		t.Errorf("hooks/check.sh on the desktop: %v %v, want a program", info, err)
	}
	if got := f.storedUnder(t, "config/commands/"); !slices.Equal(got, []string{"config/commands/c.md"}) {
		t.Errorf("stored: %v", got)
	}
	want(t, "half a file", left, "", desk)
	f.idle(t, book, desk)
}
