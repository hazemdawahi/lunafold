package sync

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Two and three machines and a hub, in memory: each machine does what the rules say and nothing else. The hub hides, repeats,
// reorders and invents, says "stored" and stores nothing, answers nothing, and goes back in time. After each step every text that
// no person replaced or deleted is in a folder or in kept/files; and when the hub is honest again, all machines are the same.

const tellStory = false // prints each step

type simFile struct {
	text  string
	own   bool // not sent, or changed since
	ofSrv bool // a server wrote it, says the plan
	came  bool // a server's change brought it, and no computer signed it since
	entry contract.Entry
}

type simMachine struct {
	s     *sim
	id    string
	book  *ruleBook
	skew  int64
	disk  map[string]*simFile
	k     map[string]known
	was   map[string]whatItIs // of the entry that K stands for
	sent  map[string]string
	kept  []string
	copy  []string // the conflict copies that it made
	pos   int      // in the feed
	older map[string]bool
	anew  bool // it reads the index next: the hub went back
}

// simDay is the hub as it was.
type simDay struct {
	entries, gone map[string]*simChange
	seq           int64
	feed          int
}

type simChange struct {
	incoming
	text string
	seq  int64
}

type sim struct {
	t        testing.TB
	rnd      *rand.Rand
	now      int64
	seq      int64
	machines []*simMachine
	texts    map[string]string // by contentId
	replaced map[string]bool   // the texts that a person replaced or deleted
	computer map[string]bool   // the texts that were written on a computer
	shared   map[string]bool   // the texts that came to another machine
	written  []string
	// The hub: what it has now, all that it took in order, and all that anybody ever sent.
	entries map[string]*simChange
	gone    map[string]*simChange
	feed    []*simChange
	all     []*simChange
	history map[string]bool
	hostile bool
	n       int
	log     []string
}

func (s *sim) say(format string, a ...any) {
	if line := fmt.Sprintf(format, a...); tellStory {
		s.t.Log(line)
	} else {
		s.log = append(s.log, line)
	}
}

func (s *sim) fail(format string, a ...any) {
	s.t.Helper()
	s.t.Fatalf("%s\n%s", fmt.Sprintf(format, a...), strings.Join(s.log[max(0, len(s.log)-60):], "\n"))
}

func (s *sim) text() string {
	s.n++
	text := fmt.Sprint("text ", s.n)
	s.written = append(s.written, text)
	return text
}

func newSim(t testing.TB, seed uint64, machines int) *sim {
	s := &sim{
		t: t, rnd: rand.New(rand.NewPCG(seed, 1)), now: 1_800_000_000_000, texts: map[string]string{}, replaced: map[string]bool{}, computer: map[string]bool{}, shared: map[string]bool{},
		entries: map[string]*simChange{}, gone: map[string]*simChange{}, history: map[string]bool{},
	}
	books := ruleBooks()
	for _, id := range []string{devA, devB, devC}[:machines] {
		m := &simMachine{s: s, id: id, book: books[id], disk: map[string]*simFile{}, k: map[string]known{}, was: map[string]whatItIs{}, sent: map[string]string{}, older: map[string]bool{}}
		if s.rnd.IntN(3) == 0 {
			m.skew = []int64{-50_000_000_000, 40, 3000, 90_000_000_000}[s.rnd.IntN(4)]
		}
		s.machines = append(s.machines, m)
	}
	return s
}

func (m *simMachine) clock() int64 { return m.s.now + m.skew }

func (m *simMachine) here(p string) here {
	h := here{K: m.k[p], Content: m.was[p], Sent: m.sent[p]}
	if f := m.disk[p]; f != nil {
		h.Is, h.Content, h.OfServer = standsTaken, contentOf(ruleFile(p, f.text)), f.ofSrv
		if f.own {
			h.Is, h.Base = standsOwn, m.was[p]
		}
	}
	return h
}

// do carries out a plan, as the engine will.
func (m *simMachine) do(p string, plan signedPlan) {
	for _, st := range plan.Steps {
		f := m.disk[p]
		m.s.say("  %s %s: %s", m.book.me[27:], p, say(signedPlan{Steps: []step{st}}))
		switch st.Do {
		case deedKnow:
			if f != nil && st.In.Entry != nil && f.text == m.s.texts[st.In.Entry.ContentID] {
				f.own = false
			} else if f != nil {
				f.own = true
			}
		case deedStays:
			f.own = true
		case deedBoth:
			if f != nil {
				m.aside(p, f, st.Was)
			}
		case deedLand:
			if f != nil && f.own && !m.s.shared[f.text] {
				m.s.fail("a text that nobody else has is replaced at %s", p)
			}
			if f != nil && st.Keep {
				m.kept = append(m.kept, f.text)
			}
			if f != nil && st.In.By.Kind == contract.KindServer && st.In.Signed.Before == m.k[p].Stamp && m.s.computer[f.text] && !f.came && !slices.Contains(m.kept, f.text) {
				m.s.fail("a server takes a computer's text away at %s", p)
			}
		}
		if st.Do == deedLand || st.Do == deedBoth {
			delete(m.disk, p)
			if st.In.Entry != nil {
				m.s.shared[m.s.texts[st.In.Entry.ContentID]] = true
				m.disk[p] = &simFile{text: m.s.texts[st.In.Entry.ContentID], came: st.In.By.Kind == contract.KindServer}
			}
		}
		k := st.In.K
		if was := m.k[p]; k.Stamp < was.Stamp {
			if was.Gone && was.Saw == 0 || k.Stamp <= was.Saw {
				m.s.fail("K of %s goes down", p)
			}
			k = was       // that change did not see this text, nor what came on top of it: it lands, and goes up again on top (D-1589)
			m.anew = true // the engine asks for that path once more (askFor)
		}
		if f := m.disk[p]; f != nil {
			f.ofSrv = st.OfServer
			f.came = f.came && st.In.By.Kind == contract.KindServer
		}
		if m.k[p] = k; st.In.K.Sum == m.sent[p] {
			delete(m.sent, p)
		}
		delete(m.was, p)
		if st.In.Entry != nil {
			m.was[p] = contentOf(*st.In.Entry)
		}
	}
	m.older[p] = slices.ContainsFunc(plan.Not, func(c checked) bool { return c.Why == reasonOlder })
}

func (m *simMachine) aside(p string, f *simFile, was known) {
	if !was.is() {
		was = known{By: m.id, Stamp: m.clock()}
	}
	cp, there := copyName(p, was, m.book.list, func(q string) (bool, bool) { g := m.disk[q]; return g != nil, g != nil && g.text == f.text })
	if !there {
		m.disk[cp] = &simFile{text: f.text, own: true}
		m.copy = append(m.copy, cp)
	}
}

// send puts what is at p to the hub, or that it is not there any more.
func (m *simMachine) send(p string, before int64, base *contract.Base) {
	for range 4 {
		var c contract.Change
		if f := m.disk[p]; f != nil {
			e := ruleFile(p, f.text)
			c = contract.PutFile(p, base, e.Chunks, "", m.clock(), false)
		} else {
			c = contract.Delete(p, base, false)
		}
		out, err := m.book.rules().sign(m.clock(), []contract.Change{c}, []int64{before})
		if err != nil {
			m.s.t.Fatal(err)
		}
		put := out[0]
		ch := &simChange{incoming: incoming{Path: p, Signed: &put.Signed}}
		if f := m.disk[p]; f != nil {
			e := ruleFile(p, f.text)
			e.MtimeMs = *put.Change.MtimeMs
			ch.Entry, ch.text = &e, f.text
			m.s.texts[e.ContentID] = f.text
		}
		stored, answer, now := m.s.commit(ch, base)
		m.s.say("  %s sends %s %q on %d, stamp %d: stored %v, answer %v", m.book.me[27:], p, ch.text, before, put.Signed.Stamp, stored, answer)
		if !answer {
			m.sent[p] = put.K.Sum
			return
		}
		if stored {
			m.k[p] = put.K
			delete(m.sent, p)
			delete(m.was, p)
			if f := m.disk[p]; f != nil {
				if m.id != devC || f.own { // a server that only sends again what it has did not write it
					f.ofSrv, f.came = m.id == devC, m.id == devC
				}
				f.own, m.was[p] = false, contentOf(*ch.Entry)
			}
			return
		}
		plan := m.book.rules().plan(m.here(p), now, true)
		m.do(p, plan)
		if !plan.Send {
			return
		}
		before, base = plan.Before, plan.Base
	}
}

// commit is the hub: state.md §18.2 while it is honest.
func (s *sim) commit(c *simChange, base *contract.Base) (stored, answer bool, now []checked) {
	s.all = append(s.all, c)
	m := s.machines[slices.IndexFunc(s.machines, func(m *simMachine) bool { return m.id == c.Signed.By })]
	if s.hostile {
		switch s.rnd.IntN(6) {
		case 0: // it says "stored" and stores nothing
			return true, true, nil
		case 1:
			if s.rnd.IntN(2) == 0 {
				s.store(c)
			}
			return false, false, nil
		case 2:
			if in, ok := s.lie(c.Path); ok {
				return false, true, []checked{m.book.rules().check(in)}
			}
			return false, true, nil
		}
	}
	e, g := s.entries[c.Path], s.gone[c.Path]
	conflict := func() (bool, bool, []checked) {
		switch {
		case e != nil:
			return false, true, []checked{m.book.rules().check(e.incoming)}
		case g != nil && g.Signed.Stamp > c.Signed.Before:
			return false, true, []checked{m.book.rules().check(g.incoming)}
		}
		return false, true, nil
	}
	if e == nil != base.Absent || e != nil && *base.Version != e.Entry.Version {
		return conflict()
	}
	there := e
	if there == nil {
		there = g
	}
	if there != nil && m.book.rules().check(there.incoming).Why == "" && c.Signed.Before < there.Signed.Stamp {
		return conflict()
	}
	s.store(c)
	return true, true, nil
}

func (s *sim) store(c *simChange) {
	s.seq++
	c.seq = s.seq
	if e := s.entries[c.Path]; e != nil {
		s.history[e.text] = true
	}
	delete(s.entries, c.Path)
	delete(s.gone, c.Path)
	if c.Entry == nil {
		s.gone[c.Path] = c
	} else {
		c.Entry.Version = s.seq
		s.entries[c.Path] = c
	}
	s.feed = append(s.feed, c)
}

// lie is something that a hub can say of p: anything that somebody signed at any time, or that it made up.
func (s *sim) lie(p string) (incoming, bool) {
	var of []*simChange
	for _, c := range s.all {
		if c.Path == p {
			of = append(of, c)
		}
	}
	if len(of) == 0 || s.rnd.IntN(5) == 0 {
		e := ruleFile(p, "made up by the hub")
		s.texts[e.ContentID] = "made up by the hub"
		c := contract.ChangeSigned{SignedHead: contract.SignedHead{Format: contract.SignedFormat, By: devB, List: 7}, Before: s.now, Stamp: s.now + 1<<40, Sig: strings.Repeat("A", 86)}
		switch s.rnd.IntN(4) {
		case 0:
			return incoming{Path: p, Entry: &e}, true
		case 1:
			return incoming{Path: p, Signed: &c}, true
		case 2:
			return incoming{Path: p, Entry: &e, Signed: &c}, true
		}
		return incoming{}, false
	}
	return of[s.rnd.IntN(len(of))].incoming, true
}

// pull reads the feed from where this machine was, or what the hub says instead of it.
func (m *simMachine) pull() {
	s := m.s
	if m.anew {
		m.index()
		return
	}
	items := map[string][]checked{}
	now := map[string]bool{}
	add := func(in incoming) { items[in.Path] = append(items[in.Path], m.book.rules().check(in)) }
	if s.hostile && s.rnd.IntN(3) > 0 {
		for _, p := range s.paths() {
			for range s.rnd.IntN(4) {
				if in, ok := s.lie(p); ok && s.rnd.IntN(3) > 0 {
					add(in)
				}
			}
			now[p] = s.rnd.IntN(2) == 0
		}
	} else {
		for _, c := range s.feed[m.pos:] {
			if !s.hostile || s.rnd.IntN(4) > 0 { // one that is hidden
				add(c.incoming)
			}
			now[c.Path] = !s.hostile
		}
		m.pos = len(s.feed)
	}
	m.settle(items, now)
}

// index is the whole state of the hub, with its signed deletes.
func (m *simMachine) index() {
	items, now := map[string][]checked{}, map[string]bool{}
	for _, p := range m.s.paths() {
		now[p] = true
		if e := m.s.entries[p]; e != nil {
			items[p] = []checked{m.book.rules().check(e.incoming)}
		} else if g := m.s.gone[p]; g != nil {
			items[p] = []checked{m.book.rules().check(g.incoming)}
		}
	}
	m.pos, m.anew = len(m.s.feed), false
	m.settle(items, now)
}

func (m *simMachine) settle(items map[string][]checked, now map[string]bool) {
	paths := map[string]bool{}
	for p := range items {
		paths[p] = true
	}
	for p, is := range now {
		paths[p] = paths[p] || is
	}
	for _, p := range slices.Sorted(maps.Keys(paths)) {
		plan := m.book.rules().plan(m.here(p), items[p], now[p])
		m.do(p, plan)
		if plan.Send {
			m.send(p, plan.Before, plan.Base)
		}
	}
}

func (s *sim) paths() []string {
	all := map[string]bool{}
	for p := range s.entries {
		all[p] = true
	}
	for p := range s.gone {
		all[p] = true
	}
	for _, c := range s.all {
		all[c.Path] = true
	}
	for _, m := range s.machines {
		for p := range m.disk {
			all[p] = true
		}
	}
	return slices.Sorted(maps.Keys(all))
}

// upload sends all that changed here, with the version that the hub showed last.
func (m *simMachine) upload() {
	for _, p := range m.s.paths() {
		h := m.here(p)
		if h.Is == standsOwn || h.deleted() {
			base := contract.BaseAbsent()
			if e := m.s.entries[p]; e != nil && m.s.rnd.IntN(4) > 0 {
				base = contract.BaseVersion(e.Entry.Version)
			}
			m.send(p, h.K.Stamp, base)
		}
	}
}

// person writes or deletes something on this machine.
func (m *simMachine) person() {
	p := []string{"a.md", "b.md"}[m.s.rnd.IntN(2)]
	if others := slices.Sorted(maps.Keys(m.disk)); len(others) > 0 && m.s.rnd.IntN(6) == 0 {
		p = others[m.s.rnd.IntN(len(others))]
	}
	f := m.disk[p]
	if f != nil {
		m.s.replaced[f.text] = true
		if m.s.rnd.IntN(4) == 0 {
			m.s.say("%s deletes %s %q", m.book.me[27:], p, f.text)
			delete(m.disk, p)
			return
		}
	}
	text := m.s.text()
	m.s.computer[text] = m.id != devC
	m.s.say("%s writes %s %q", m.book.me[27:], p, text)
	m.disk[p] = &simFile{text: text, own: true}
}

// nothingLost looks for each text that no person replaced or deleted.
func (s *sim) nothingLost() {
	s.t.Helper()
	has := map[string]bool{}
	for _, m := range s.machines {
		for _, f := range m.disk {
			has[f.text] = true
			if strings.HasPrefix(f.text, "made up") {
				s.fail("a machine took what the hub made up")
			}
		}
		for _, text := range m.kept {
			has[text] = true
		}
	}
	for _, text := range s.written {
		if !s.replaced[text] && !has[text] {
			s.fail("%q is in no folder and not in kept/files (in the hub's history: %v)", text, s.history[text])
		}
	}
}

func (s *sim) step(hostile bool) {
	s.now += 1 + s.rnd.Int64N(3000)
	s.hostile = hostile
	m := s.machines[s.rnd.IntN(len(s.machines))]
	switch s.rnd.IntN(5) {
	case 0, 1:
		m.person()
	case 2:
		s.say("%s uploads", m.book.me[27:])
		m.upload()
	case 3, 4:
		s.say("%s pulls", m.book.me[27:])
		m.pull()
	}
	if hostile && s.rnd.IntN(12) == 0 { // its storage is that of another day, or somebody else's
		for _, p := range s.paths() {
			delete(s.entries, p)
			delete(s.gone, p)
			if in, ok := s.lie(p); ok {
				s.seq++
				c := &simChange{incoming: in, seq: s.seq}
				if in.Entry == nil {
					s.gone[p] = c
				} else {
					e := *in.Entry
					e.Version = s.seq
					c.Entry, c.text = &e, s.texts[e.ContentID]
					s.entries[p] = c
				}
			}
		}
		s.say("the hub has another state")
	}
	s.nothingLost()
}

// honest runs until nothing moves any more, and gives what each machine has.
func (s *sim) honest(read func(m *simMachine)) []string {
	s.t.Helper()
	s.hostile = false
	state := func() (out []string) {
		for _, m := range s.machines {
			var lines []string
			for _, p := range slices.Sorted(maps.Keys(m.disk)) {
				lines = append(lines, fmt.Sprint(p, "=", m.disk[p].text, " ", m.disk[p].own))
			}
			out = append(out, strings.Join(lines, "\n"))
		}
		return append(out, fmt.Sprint(s.seq))
	}
	was := state()
	for range 40 {
		for _, m := range s.machines {
			s.now += 1000
			s.say("%s reads and sends, the hub is honest", m.book.me[27:])
			read(m)
			m.upload()
			s.nothingLost()
		}
		is := state()
		if slices.Equal(was, is) {
			return is[:len(s.machines)]
		}
		was = is
	}
	s.fail("the machines never come to rest")
	return nil
}

func TestSignedRulesRandomHackedHub(t *testing.T) {
	seeds := 3000
	if testing.Short() {
		seeds = 300
	}
	kept, copies := 0, 0
	for seed := range seeds {
		s := newSim(t, uint64(seed), 2+seed%2)
		s.say("seed %d", seed)
		for range 40 {
			s.step(true)
		}
		s.honest((*simMachine).index)
		for _, p := range s.paths() {
			texts := map[string]bool{}
			for _, m := range s.machines {
				f := m.disk[p]
				switch {
				case f != nil:
					texts[f.text] = true
				case m.k[p].Gone && m.older[p]:
					// It was deleted here, and the hub shows an older text of it that another machine has. A delete is never sent again by
					// itself, and an old text never comes back by itself (state.md §18.5): the person decides, `lunafold status` names it.
				default:
					texts[""] = true
				}
			}
			if len(texts) > 1 {
				s.fail("seed %d: %s is %q", seed, p, slices.Sorted(maps.Keys(texts)))
			}
		}
		for _, m := range s.machines {
			kept, copies = kept+len(m.kept), copies+len(m.copy)
		}
	}
	if kept == 0 || copies == 0 {
		t.Fatalf("the stories never came to kept/files (%d) or to a copy (%d)", kept, copies)
	}
}

// With an honest hub nothing goes into kept/files but what a server replaced, nothing is refused, and all machines end the same.
func TestSignedRulesRandomHonestHub(t *testing.T) {
	seeds := 1000
	if testing.Short() {
		seeds = 100
	}
	for seed := range seeds {
		s := newSim(t, uint64(seed), 2+seed%2)
		s.say("seed %d", seed)
		for range 40 {
			s.step(false)
			for _, m := range s.machines {
				if slices.ContainsFunc(m.kept, func(text string) bool { return len(s.machines) == 2 || !s.computer[text] }) {
					s.fail("seed %d: %s put %q into kept/files", seed, m.id, m.kept)
				}
				for p, older := range m.older {
					if older {
						s.fail("seed %d: %s says that the hub shows an older %s", seed, m.id, p)
					}
				}
			}
		}
		if is := s.honest((*simMachine).pull); len(slices.Compact(slices.Clone(is))) != 1 {
			s.fail("seed %d: the machines differ:\n%s", seed, strings.Join(is, "\n--\n"))
		}
	}
}

// The hub is honest, but its storage is put back to another day now and then, and clocks jump while people work. A file that somebody
// still has goes up again, and only a delete whose writer had seen that very text, or a newer one, keeps it out (state.md §18.5).
func TestSignedRulesRandomTheHubWentBack(t *testing.T) {
	seeds := 3000
	if testing.Short() {
		seeds = 300
	}
	from, _ := strconv.Atoi(os.Getenv("LUNAFOLD_TEST_SEED")) // other stories, and more of them
	if n, err := strconv.Atoi(os.Getenv("LUNAFOLD_TEST_SEEDS")); err == nil {
		seeds = n
	}
	back, jumps := 0, 0
	for seed := from; seed < from+seeds; seed++ {
		s := newSim(t, uint64(seed), 2+seed%2)
		s.say("seed %d", seed)
		var days []simDay
		for range 40 {
			switch s.rnd.IntN(16) {
			case 0, 1:
				days = append(days, simDay{maps.Clone(s.entries), maps.Clone(s.gone), s.seq, len(s.feed)})
			case 2:
				if len(days) == 0 {
					continue
				}
				at := s.rnd.IntN(len(days))
				day := days[at]
				days = days[:at]
				s.entries, s.gone, s.seq, s.feed = day.entries, day.gone, day.seq, slices.Clone(s.feed[:day.feed])
				for _, m := range s.machines {
					m.anew = true
				}
				back++
				s.say("the hub goes back to %d", s.seq)
			case 3:
				m := s.machines[s.rnd.IntN(len(s.machines))]
				m.skew = []int64{0, 0, -50_000_000_000, 40, 3000, 90_000_000_000}[s.rnd.IntN(6)]
				jumps++
				s.say("the clock of %s is wrong by %d", m.book.me[27:], m.skew)
			default:
				s.step(false)
			}
		}
		s.honest((*simMachine).pull)
		for _, p := range s.paths() {
			has := map[string]bool{}
			for _, m := range s.machines {
				f := m.disk[p]
				switch e := s.entries[p]; {
				case f != nil:
					has[f.text] = true
				case e != nil && m.k[p].Gone && m.older[p] && (e.Signed.Stamp <= m.k[p].Saw || e.Signed.Stamp == m.k[p].Stamp):
					// It was deleted here by somebody who had seen that text or a newer one: the person decides, `lunafold status` names it. Two
					// clocks that are behind give two changes the same stamp once in a thousand times (nextStamp): then nobody can tell.
				default:
					has[""] = true
				}
			}
			if len(has) > 1 {
				s.fail("seed %d: %s is %q", seed, p, slices.Sorted(maps.Keys(has)))
			}
		}
	}
	if back == 0 || jumps == 0 {
		t.Fatalf("the hub went back %d times, %d clocks jumped", back, jumps)
	}
}
