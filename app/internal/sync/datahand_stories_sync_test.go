//go:build darwin || linux

package sync_test

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Any order of people, programs that are killed, rules and devices around files that change hands: afterwards all devices have
// the same files, each file is with one side, a text that one device alone wrote is in place everywhere, and every text that a
// person wrote and did not take away is in place, beside it, or in a trash. In every second story the router's room for big files
// comes and goes, in the others there is none. LUNAFOLD_TEST_STORIES is how many there are,
// LUNAFOLD_TEST_SEED the first one.
func TestHandStories(t *testing.T) { stories(t, newTown) }

// The same stories with the separate way for big files asleep, as Lunafold runs: a big file is one like any other.
func TestHandStoriesAsleep(t *testing.T) { stories(t, newOrdinaryTown) }

func stories(t *testing.T, town func(testing.TB) *town) {
	stories, seed := 200, rand.Uint64()>>1
	if testing.Short() {
		stories = 20
	}
	if n, err := strconv.Atoi(os.Getenv("LUNAFOLD_TEST_STORIES")); err == nil {
		stories = n
	}
	if n, err := strconv.ParseUint(os.Getenv("LUNAFOLD_TEST_SEED"), 10, 64); err == nil {
		seed = n
	}
	for worker := range min(8, runtime.GOMAXPROCS(0)) {
		t.Run(fmt.Sprint("part ", worker), func(t *testing.T) {
			t.Parallel()
			for i := worker; i < stories && !t.Failed(); i += min(8, runtime.GOMAXPROCS(0)) {
				at := seed + uint64(i)
				t.Run(fmt.Sprint("seed ", at), func(t *testing.T) { tell(t, town(t), at) })
			}
		})
	}
}

// story is a town in which people do things.
type story struct {
	*town
	r     *rand.Rand
	n     int
	alive map[string]bool // the texts that no person took away
	// last is what a device alone did to a path since the devices were at rest; "" for a delete, and two when others did too.
	last map[string]map[*hand]string
	// refused are the paths that a server deleted or whose rules changed, where the devices can go on with the file.
	loose map[string]bool
	// fresh are the devices that joined since the last rest.
	fresh map[*hand]bool
	// cut are the files that a server deleted last. One of a computer's pack is missing there until the pack's next version comes
	// (data.md §4.3).
	cut   map[string]bool
	room  bool // the router's room for big files comes and goes
	paths []string
	// held are the files that a transfer holds on a device, in a story with transfers that take their time.
	holds bool
	held  map[*hand]map[string]bool
}

var (
	storyPaths = []string{"p/m.pt", "p/w/n.pt", "p/w/deep/o.bin", "p/data/x.csv", "p/data/y.pt"}
	// packPaths are those of a story in which two small files of a data folder make a pack.
	packPaths = []string{"p/m.pt", "p/data/x.csv", "p/data/a.txt", "p/data/b.txt", "p/data/in/c.txt"}
)

func tell(t *testing.T, w *town, seed uint64) {
	s := &story{town: w, r: rand.New(rand.NewPCG(seed, 7)), alive: map[string]bool{}, last: map[string]map[*hand]string{}, loose: map[string]bool{}, fresh: map[*hand]bool{}, cut: map[string]bool{}, room: seed%2 == 1,
		paths: storyPaths, holds: seed%8 >= 6, held: map[*hand]map[string]bool{}}
	if seed%4 >= 2 {
		s.paths, w.pack = packPaths, 1
	}
	w.reads, w.late = seed%3 == 0, seed%5 >= 3
	defer func() {
		if t.Failed() {
			t.Logf("LUNAFOLD_TEST_SEED=%d LUNAFOLD_TEST_STORIES=1, killed at %q", seed, w.died)
		}
	}()
	lap := w.device("lap", contract.DeviceLaptop)
	w.device("gpu", contract.DeviceMachine)
	w.repo(lap)
	for range 6 + s.r.IntN(10) {
		s.step(lap)
		if t.Failed() {
			return
		}
	}
	s.rest()
	for _, d := range w.devs {
		d.stop()
	}
}

func (s *story) say(format string, args ...any) { s.trace(format, args...) }

func (s *story) step(lap *hand) {
	d := s.devs[s.r.IntN(len(s.devs))]
	p := s.paths[s.r.IntN(len(s.paths))]
	if s.room && s.r.IntN(4) == 0 {
		files := s.r.IntN(5)
		s.say("the router has room for %d big files", files)
		s.roomBig(int64(files) * (int64(len(weights(""))) + contract.BlobOverheadBytes*2))
	}
	if s.holds && s.r.IntN(6) == 0 {
		yes := s.r.IntN(3) > 0
		s.say("a transfer holds %s on %s: %v", p, d.id, yes)
		s.hold(d, p, yes)
	}
	if s.r.IntN(12) == 0 {
		d.hears()
	}
	what := s.r.IntN(20)
	if s.pack > 0 && s.r.IntN(4) == 0 {
		what = 11 // another .gitignore, by which files go into a pack and out of it
	}
	switch {
	case what < 6:
		s.write(d, p)
	case what < 7:
		if s.takesAway(d, p) {
			s.say("%s deletes %s", d.id, p)
			d.remove(p)
			s.did(d, p, "")
		}
	case what < 8:
		to := s.paths[s.r.IntN(len(s.paths))]
		if text := d.read(p); to != p && s.takesAway(d, p) {
			s.writesOver(d, to)
			s.say("%s renames %s to %s", d.id, p, to)
			d.rename(p, to)
			s.alive[text] = true
			s.did(d, p, "")
			s.did(d, to, text)
		}
	case what < 10:
		if lap.read(p) != "(none)" {
			s.say("lap: git add %s", p)
			lap.git("p", "add", "-f", strings.TrimPrefix(p, "p/"))
		}
	case what < 11:
		s.say("lap: git rm --cached %s", p)
		lap.git("p", "rm", "-q", "-f", "--cached", "--ignore-unmatch", strings.TrimPrefix(p, "p/"))
	case what < 12:
		rules := []string{"", "data/\n", "*.pt\n", "data/*\n!data/x.csv\n"}[s.r.IntN(4)]
		if s.pack > 0 && s.r.IntN(2) == 0 {
			rules = "data/\n"
		}
		s.say("lap: .gitignore is %q", rules)
		lap.write("p/.gitignore", rules)
		for _, p := range s.paths {
			s.loose[p] = true // what git ignores and is no data stays where it is
		}
	case what < 13:
		s.say("%s starts again", d.id)
		d.restart()
	case what < 14 && len(s.devs) < 3:
		s.say("another computer comes")
		s.fresh[s.device("mac", contract.DeviceLaptop)] = true
	case what < 15:
		s.mu.Lock()
		s.cutAt = s.points + 1 + s.r.IntN(12)
		s.mu.Unlock()
		s.say("a program will be killed")
	case what < 16:
		s.rest()
	default:
		n := s.r.IntN(3)
		s.say("%s: %s", d.id, []string{"scan", "look", "take"}[n])
		switch n {
		case 0:
			d.scan()
		case 1:
			d.look()
		default:
			d.takes()
		}
		d.revive()
	}
}

func (s *story) hold(d *hand, p string, yes bool) {
	if s.held[d] == nil {
		s.held[d] = map[string]bool{}
	}
	s.held[d][p] = yes
	d.hold(p, yes)
}

// writesOver says that a person puts another file at p on d.
func (s *story) writesOver(d *hand, p string) {
	if had := s.takesAway(d, p); !had && s.fresh[d] && slices.ContainsFunc(s.devs, func(o *hand) bool { return o.read(p) != "(none)" }) {
		s.loose[p] = true // it never had the file that is there elsewhere: these are two files, and one gets the name of a conflict copy
	}
}

func (s *story) write(d *hand, p string) {
	s.writesOver(d, p)
	s.n++
	text := fmt.Sprintf("text %d", s.n)
	s.alive[text] = true
	s.did(d, p, text)
	if big := s.r.IntN(2) == 0; big {
		s.say("%s writes %q to %s, big", d.id, text, p)
		d.write(p, weights(text))
	} else {
		s.say("%s writes %q to %s", d.id, text, p)
		d.write(p, text)
	}
}

// takesAway says that a person takes away what is at p on d. It reports whether anything was.
func (s *story) takesAway(d *hand, p string) bool {
	text := d.read(p)
	delete(s.alive, text)
	return text != "(none)"
}

func (s *story) did(d *hand, p, text string) {
	if s.last[p] == nil {
		s.last[p] = map[*hand]string{}
	}
	s.last[p][d] = text
	s.cut[p] = text == "" && d.kind == contract.DeviceMachine
}

// rest lets the devices come to rest, and looks at what they have then.
func (s *story) rest() {
	s.t.Helper()
	s.say("rest")
	for d, paths := range s.held {
		for p := range paths {
			d.hold(p, false)
		}
	}
	if s.settle(); len(s.held) > 0 || s.late {
		clear(s.held)
		waits() // for what a transfer held, and for records that opened late
		s.settle()
	}
	s.keepsAll()
	if s.accept() {
		s.settle()
		s.keepsAll()
	}
	ignored := s.ignored()
	first, apart := s.devs[0].files(), map[string]bool{}
	for _, d := range s.devs[1:] {
		files := d.files()
		for p := range maps.Keys(merged(first, files)) {
			if first[p] == files[p] {
				continue
			}
			missing := d.kind == contract.DeviceMachine && files[p] == "" && s.cut[p] && s.devs[0].inPack(p)
			if apart[p] = true; !ignored(p) && !missing {
				s.t.Errorf("%s: %s has %q, %s has %q", p, s.devs[0].id, first[p], d.id, files[p])
			}
		}
	}
	for p := range first {
		if strings.HasPrefix(filepath.Base(p), ".") || ignored(p) {
			continue
		}
		_, has := s.st.Entry(handNS, p)
		line := s.devs[0].inPack(p)
		if ordinary, big := has && !s.marked(p), s.hubLive(p); ordinary && big || !ordinary && !big && !line { // under a line there can be an entry from before
			s.t.Errorf("%s: with the file sync %v, with the data layer %v, in a pack %v", p, ordinary, big, line)
		}
	}
	for p, by := range s.last {
		if len(by) != 1 || s.loose[p] || ignored(p) {
			continue
		}
		for d, text := range by {
			if d.unheard[p] {
				continue
			}
			if got := s.devs[0].read(p); text != "" && got != text {
				s.t.Errorf("%s has %q, and %s alone wrote %q", p, got, d.id, text)
			} else if text == "" && d.kind == contract.DeviceLaptop && got != "(none)" && !d.late[p] { // a late one: data-moves.md §4.5
				s.t.Errorf("%s has %q, and %s deleted it", p, got, d.id)
			}
		}
	}
	for _, d := range s.devs {
		clear(d.late)
		clear(d.unheard)
	}
	clear(s.last)
	clear(s.fresh)
	s.loose = apart // each of these is a file of its own computer only: what happens to it there says nothing about the others
}

// keepsAll checks that every text that a person wrote and did not take away is somewhere.
func (s *story) keepsAll() {
	s.t.Helper()
	there := s.everywhere()
	for text := range s.alive {
		if !there(text) {
			s.t.Errorf("%q is nowhere", text)
		}
	}
}

// accept takes the changed rule files that wait for the owner on a laptop (state.md §10.1): until then its own rules can call a
// file ordinary that another device leaves out. It reports whether there was one.
func (s *story) accept() (any bool) {
	for _, d := range s.devs {
		if d.s == nil || d.old && !s.sleeps {
			continue
		}
		for _, r := range d.s.Reviews(handNS) {
			s.say("%s accepts %s", d.id, r.Path)
			any = true
			if err := d.s.AcceptReview(handCtx, handNS, r.Path); err != nil && !d.isDead() {
				s.t.Errorf("%s: AcceptReview: %v", d.id, err)
			}
		}
		if d.isDead() {
			d.revive()
		}
	}
	return any
}

func merged(a, b map[string]string) map[string]string {
	out := maps.Clone(a)
	maps.Copy(out, b)
	return out
}

// ignored are the files that stay on their computer: git ignores them, and they are no data.
func (s *story) ignored() func(p string) bool {
	lap := s.devs[0]
	rules, _ := os.ReadFile(lap.abs("p/.gitignore"))
	return func(p string) bool {
		rel, big := strings.TrimPrefix(p, "p/"), true
		inData := strings.HasPrefix(rel, "data/") && strings.Contains(string(rules), "data/") && !strings.Contains(string(rules), "!"+rel+"\n")
		if !inData && !(strings.Contains(string(rules), "*.pt") && filepath.Ext(p) == ".pt") {
			return false
		}
		for _, d := range s.devs {
			if st, err := os.Stat(d.abs(p)); err == nil && !contract.IsWeightsFile(p, st.Size()) {
				big = false
			}
		}
		return s.sleeps || !inData && !big // without the separate way nobody looks into an ignored folder
	}
}

// everywhere answers whether a text is in a file of a device, in a trash, or in what the router keeps.
func (s *story) everywhere() func(text string) bool {
	ids := map[string]bool{}
	for _, d := range s.devs {
		for _, text := range d.files() {
			ids[text] = true
		}
		if d.store == nil {
			continue
		}
		trash, err := d.store.Trash()
		ok(s.t, err)
		for _, old := range trash {
			ok(s.t, d.store.ReadManifest(old.Set, func(f contract.DataFile) error {
				ids[f.ContentID()] = true
				return nil
			}))
		}
	}
	return func(text string) bool {
		if ids[text] {
			return true
		}
		for _, whole := range []string{text, weights(text)} {
			piece := contract.Chunk{SHA256: contract.SHA256Hex([]byte(whole)), Size: int64(len(whole))}
			if _, has := s.st.Blob(piece.SHA256); has || ids[contract.ContentID([]contract.Chunk{piece})] {
				return true // the router keeps the versions of an ordinary file
			}
		}
		return false
	}
}
