package sync

import (
	"context"
	"fmt"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// wrongFeed lets a test answer the questions for the feed in the hub's place, and counts the questions.
type wrongFeed struct {
	contract.Storage
	mu     *gosync.Mutex
	answer *func(since int64, page contract.ChangesPage) (contract.ChangesPage, error)
	asked  *atomic.Int64
	listed *atomic.Int64
}

func (s wrongFeed) Changes(ctx context.Context, ns string, since int64, opts contract.ChangesOptions) (contract.ChangesPage, error) {
	s.asked.Add(1)
	page, err := s.Storage.Changes(ctx, ns, since, opts)
	s.mu.Lock()
	answer := *s.answer
	s.mu.Unlock()
	if answer == nil {
		return page, err
	}
	return answer(since, page)
}

func (s wrongFeed) Index(ctx context.Context, ns string, opts contract.IndexOptions) (contract.IndexPage, error) {
	if opts.Limit != 1 {
		s.listed.Add(1)
	}
	return s.Storage.Index(ctx, ns, opts)
}

// The hub went back while Gamma was off and is past its number again. The question of Gamma's first pull is answered wrongly, late or not at all.
func TestTheFirstQuestionAfterAHubThatWentBack(t *testing.T) {
	for _, how := range []string{"errors, then the truth", "over each time", "an empty page that never ends", "the old record, then nothing new", "nothing at all, each time"} {
		t.Run(how, func(t *testing.T) {
			var mu gosync.Mutex
			var answer func(since int64, page contract.ChangesPage) (contract.ChangesPage, error)
			var asked, listed atomic.Int64
			says := func(f func(since int64, page contract.ChangesPage) (contract.ChangesPage, error)) {
				mu.Lock()
				defer mu.Unlock()
				answer = f
			}
			c, _, b := withPlan(t)
			g := c.device("Gamma", contract.DeviceLaptop, func(d *deviceConfig) {
				d.storage = func(_ *device, st contract.Storage) contract.Storage {
					return wrongFeed{st, &mu, &answer, &asked, &listed}
				}
			})
			g.apply()
			was := c.base.Copy()
			b.puts("work/lost.txt", "x")
			g.apply()
			g.puts("work/mine.txt", "of Gamma")
			knew := c.base.Head(testNS)
			old, err := c.base.Changes(testCtx(t), testNS, knew-1, contract.ChangesOptions{Limit: 10})
			if err != nil || len(old.Changes) != 1 {
				t.Fatal(old, err)
			}
			g.stop()
			c.base = was
			b.on(was)
			b.puts(plan, "two")
			for i := 0; was.Head(testNS) < knew+2; i++ {
				b.puts(fmt.Sprintf("work/late%d.txt", i), "late")
			}
			n := 0
			switch how {
			case "errors, then the truth":
				says(func(_ int64, page contract.ChangesPage) (contract.ChangesPage, error) {
					if n++; n <= 3 {
						return contract.ChangesPage{}, contract.NewError(contract.CodeUnavailable, "")
					}
					return page, nil
				})
			case "over each time":
				says(func(int64, contract.ChangesPage) (contract.ChangesPage, error) {
					return contract.ChangesPage{}, contract.NewError(contract.CodeFeedExpired, "")
				})
			case "an empty page that never ends":
				says(func(since int64, page contract.ChangesPage) (contract.ChangesPage, error) {
					return contract.ChangesPage{Head: page.Head, HasMore: true, NextSince: since}, nil
				})
			case "the old record, then nothing new":
				says(func(since int64, page contract.ChangesPage) (contract.ChangesPage, error) {
					if since == knew-1 {
						return contract.ChangesPage{Changes: old.Changes, Head: knew, NextSince: knew}, nil
					}
					return contract.ChangesPage{Head: knew, NextSince: since}, nil
				})
			case "nothing at all, each time":
				says(func(since int64, page contract.ChangesPage) (contract.ChangesPage, error) {
					return contract.ChangesPage{Head: page.Head, NextSince: page.Head}, nil
				})
			}
			asked.Store(0)
			listed.Store(0)
			g.on(was)
			time.Sleep(3 * time.Second)
			see := func(when string) string {
				text, _ := g.read(plan)
				r := g.report()
				t.Logf("%s: Gamma has the plan %q, says %s, waits %d up %d down, error %v; asked the feed %d times, the index %d times", when, text, r.State, r.PendingUploads, r.PendingDownloads, r.LastError, asked.Load(), listed.Load())
				return text
			}
			see("after three seconds")
			if n := asked.Load(); n > 200 {
				t.Errorf("LOUD: %d questions in three seconds", n)
			}
			for i := range 5 {
				asked.Store(0)
				listed.Store(0)
				w, _ := g.router.Welcome()
				w.ServerTime++
				g.router.SetWelcome(w)
				g.s.OnHead(testNS, was.Head(testNS))
				time.Sleep(300 * time.Millisecond)
				if i == 4 {
					see("the fifth new connection")
				}
			}
			says(nil)
			g.s.OnHead(testNS, was.Head(testNS))
			time.Sleep(time.Second)
			see("the truth, same connection")
			g.reconnects(was)
			g.apply()
			if text := see("the truth, new connection"); text != "two" {
				t.Errorf("Gamma still has the plan %q", text)
			}
			rounds(2, g, b)
			if _, ok := b.read("work/mine.txt"); !ok {
				t.Error("what Gamma wrote is not at Beta")
			}
		})
	}
}

// A computer takes all permissions back by deleting the settings file. The server had written in it, and the computer had not seen that: the
// hub hid it for a while, or it was on its way.
func TestAPermissionAfterADelete(t *testing.T) {
	for _, book := range []bool{true, false} {
		for _, hidden := range []bool{true, false} {
			if hidden && !book {
				continue // without signed changes nobody can tell that something was hidden
			}
			for _, p := range []string{shopRules, "shop/.claude/settings.json", "shop/.codex/config.toml"} {
				t.Run(fmt.Sprintf("%s, a Book %v, hidden %v", p, book, hidden), func(t *testing.T) {
					if !book {
						withoutBook(t, "as it was before")
					}
					c := newCluster(t)
					l, m := c.device("Laptop", contract.DeviceLaptop), c.device("Mach", contract.DeviceMachine)
					l.write("shop/main.go", "package main")
					l.puts(p, allowing(ls, rm))
					m.apply()
					m.mustRead(p, allowing(ls, rm))
					if hidden {
						en := c.mustEntry(p)
						l.lie(func(x *lies) { x.instead[p] = shown{entry: &en} })
						m.puts(p, allowing(ls, rm, npm))
						l.apply()
						l.remove(p)
						l.flush()
						l.truth()
					} else {
						l.remove(p)
						m.puts(p, allowing(ls, rm, npm))
						l.flush()
					}
					for range 40 {
						time.Sleep(200 * time.Millisecond)
						if _, there := m.read(p); len(l.s.Reviews(testNS)) > 0 && l.report().State == contract.SyncIdle || !there {
							break
						}
						l.apply()
						l.rescan()
						l.flush()
						m.apply()
						m.rescan()
						m.flush()
					}
					text, here := l.read(p)
					there, onServer := m.read(p)
					en, atHub := c.entry(p)
					atHubText := ""
					if atHub {
						atHubText = c.textOf(&en)
					}
					t.Logf("Laptop has it %v (%q), %d changes wait for a yes, it says %s %v; the hub %q; the server has it %v (%q) and says %s %v", here, text, len(l.s.Reviews(testNS)), l.report().State,
						l.report().Warnings, atHubText, onServer, there, m.report().State, m.report().Warnings)
					if here {
						t.Errorf("a permission came back on the laptop without a question")
					}
					if onServer && len(l.s.Reviews(testNS)) == 0 {
						t.Errorf("the server keeps what the person deleted, and nobody is asked")
					}
				})
			}
		}
	}
}

// A new computer that never knew of the -wal: the hub shows nothing beside the database, or the delete from the last time that it was closed.
func TestANewComputerWithoutTheWal(t *testing.T) {
	for _, old := range []bool{false, true} {
		t.Run(fmt.Sprintf("the old delete %v", old), func(t *testing.T) {
			c := newCluster(t)
			a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
			b.apply()
			b.stop()
			a.putDB(shopDB, "1", "2")
			a.flush()
			a.putDB(shopDB, "1", "")
			a.flush()
			var s shown
			if s = c.nowAt(shopWal); s.gone == nil {
				t.Fatal("no delete of the -wal")
			}
			if !old {
				s = shown{}
			}
			a.putDB(shopDB, "3", "4")
			a.flush()
			db := c.nowAt(shopDB)
			b.lie(func(l *lies) { l.instead[shopWal], l.instead[shopDB], l.expired = s, db, true })
			b.start()
			for range 3 {
				b.apply()
				b.rescan()
			}
			t.Log("hidden:", b.dbSays())
			if x, _ := b.read(shopDB); x != "" && len(b.halves()) == 0 {
				t.Errorf("SILENT: Beta has the database without its last rows")
			}
			b.truth()
			for range 3 {
				b.rescan()
				b.apply()
			}
			t.Log("honest again:", b.dbSays())
			b.noMixture()
			if w, _ := b.read(shopWal); w != walText("3", "4") {
				t.Errorf("Beta never gets the last rows: %q", w)
			}
		})
	}
}

// The hub shows a -wal of its own beside the database that Alpha writes without one.
func TestAForgedWalStopsNobody(t *testing.T) {
	for _, how := range []string{"signed by nobody", "names a list that nobody has", "has a new format"} {
		t.Run(how, func(t *testing.T) {
			c := newCluster(t)
			a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
			a.putDB(shopDB, "1", "2")
			a.flush()
			b.apply()
			en := c.mustEntry(shopWal)
			s := *en.Signed
			switch how {
			case "signed by nobody":
				en.Signed = nil
			case "names a list that nobody has":
				s.List += 5
				en.Signed = &s
			case "has a new format":
				s.Format += 5
				en.Signed = &s
			}
			a.lie(func(l *lies) { l.instead[shopWal] = shown{entry: &en} })
			a.putDB(shopDB, "3", "")
			a.relists()
			for range 4 {
				a.rescan()
				a.flush()
				a.apply()
			}
			r := a.report()
			t.Logf("hub: %s", c.hubPair())
			t.Logf("Alpha says %s, %d wait to go up, error %v, warnings %v, note %q", r.State, r.PendingUploads, r.LastError, r.Warnings, a.whyNot(shopWal))
			if x := c.nowAt(shopDB).entry; x == nil || c.textOf(x) != dbText("3") {
				t.Errorf("what Alpha wrote did not go up")
				if len(r.Warnings) == 0 && a.whyNot(shopWal) == "" {
					t.Errorf("SILENT")
				}
			}
		})
	}
}
