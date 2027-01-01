package sync

import (
	"fmt"
	"maps"
	"math/rand"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Random stories of a hub that lies for a moment or goes back, a line that is bad for a while, and people who write, delete, rename and put
// the same text back. Then all of that is over, and no text is lost that nobody replaced or deleted, all have the same files and nothing waits.
func TestShownLessInAnyOrder(t *testing.T) {
	seeds, first := 240, int64(1)
	if n, err := strconv.Atoi(os.Getenv("LUNAFOLD_TEST_SEEDS")); err == nil {
		seeds = n
	}
	if n, err := strconv.ParseInt(os.Getenv("LUNAFOLD_TEST_SEED"), 10, 64); err == nil {
		first = n
	}
	for i := range seeds {
		seed := first + int64(i)
		t.Run(fmt.Sprint("seed ", seed), func(t *testing.T) {
			t.Parallel()
			r := rand.New(rand.NewSource(seed))
			c := newCluster(t)
			ds := []*device{c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)}
			if seed%3 == 0 {
				ds = append(ds, c.device("Box", contract.DeviceMachine))
			}
			paths := []string{"work/a.txt", "work/b.txt", "work/in/c.txt"}
			var told []string
			say := func(format string, args ...any) { told = append(told, fmt.Sprintf(format, args...)) }
			over, wrote, n := map[string]bool{}, map[string]bool{}, 0
			fresh := func() string { n++; return fmt.Sprintf("text %d of seed %d", n, seed) }
			gone := map[*device]map[string]string{}
			bad := map[*device]bool{}
			write := func(d *device, p, text string) {
				if was, there := d.read(p); there && was != text {
					over[was] = true
				}
				delete(over, text)
				wrote[text] = true
				d.write(p, text)
			}
			for _, d := range ds {
				gone[d] = map[string]string{}
			}
			var drive *insideDrive // one that is plugged into Beta
			if seed%4 == 1 {
				paths = append(paths, "drive/d.txt")
				drive = newInsideDrive(ds[1], "drive", true)
			}
			ds[0].write("notes.md", "notes")
			for _, p := range paths {
				write(ds[0], p, fresh())
			}
			rounds(2, ds...)
			save, wentBack := c.base.Copy(), false
			for range 14 + r.Intn(14) {
				d, p := ds[r.Intn(len(ds))], paths[r.Intn(len(paths))]
				text, there := d.read(p)
				away := drive != nil && !drive.there && d == ds[1]
				if away && strings.HasPrefix(p, "drive/") {
					continue
				}
				switch what := r.Intn(22); {
				case what >= 20 && drive != nil:
					say("the drive of Beta is there: %v", !drive.there)
					drive.now(func(*engine) { drive.swap() })
				case what < 4:
					now := fresh()
					say("%s writes %q at %s over %q", d.name, now, p, text)
					write(d, p, now)
				case what < 6 && there:
					say("%s deletes %s with %q", d.name, p, text)
					over[text], gone[d][p] = true, text
					d.remove(p)
				case what < 9 && gone[d][p] != "" && !there:
					knew := d.knows(p).Gone // else nothing happened to the file as far as Lunafold can see
					say("%s puts %q back at %s, the delete was known: %v", d.name, gone[d][p], p, knew)
					was := over[gone[d][p]]
					write(d, p, gone[d][p])
					over[gone[d][p]] = was && !knew
				case what == 9 && there:
					q := p + fmt.Sprintf(".moved%d", n)
					n++
					say("%s renames %s to %s", d.name, p, q)
					d.mv(p, q)
				case what == 10:
					bad[d] = !bad[d]
					say("the line of %s is bad: %v", d.name, bad[d])
					if d.onCommit(nil); bad[d] {
						d.onCommit(lineIsBad)
					}
				case what == 11 && (drive == nil || d != ds[1]):
					say("%s starts again", d.name)
					d.restart()
				case what == 12:
					how := r.Intn(3)
					say("the hub lies to %s of %s in way %d", d.name, p, how)
					d.lie(func(l *lies) {
						l.say[p] = func(e *contract.Entry) {
							switch how {
							case 0:
								e.Signed = nil
							case 1:
								if e.Signed != nil {
									s := *e.Signed
									s.By = "dev_nobody"
									e.Signed = &s
								}
							case 2:
								e.Result = true
							}
						}
					})
					d.relists()
				case what == 13:
					list := c.at(p)
					if len(list) == 0 {
						continue
					}
					old := list[r.Intn(len(list))]
					if old.Entry == nil {
						continue
					}
					say("the hub shows %s version %d of %s again", d.name, old.Entry.Version, p)
					d.shows(p, shown{entry: old.Entry})
				case what == 14:
					say("the hub tells %s the truth", d.name)
					d.truth()
				case what == 15 && !wentBack && seed%2 == 0:
					wentBack = true
					say("the hub goes back")
					c.base = save.Copy()
					for _, d := range ds {
						d.reconnects(c.base)
					}
				case what == 16 && !wentBack:
					say("the hub is saved")
					save = c.base.Copy()
				default:
					say("%s sends and takes", d.name)
					_, _ = d.s.Flush(testCtx(t), testNS)
					_, _ = d.s.Apply(testCtx(t), testNS)
				}
			}
			if drive != nil && !drive.there {
				drive.now(func(*engine) { drive.swap() })
			}
			say("all is well again")
			for _, d := range ds {
				d.truth()
				d.onCommit(nil)
			}
			for _, d := range ds {
				_, _ = d.s.Apply(testCtx(t), testNS)
				d.relists()
			}
			c.round(ds...)
			for _, d := range ds {
				d.truth()
				d.relists()
			}
			c.round(ds...)
			all := map[string]bool{}
			for _, d := range ds {
				for text := range textsIn(t, d.root) {
					all[text] = true
				}
				for text := range d.keptTexts() {
					all[text] = true
				}
			}
			for _, text := range slices.Sorted(maps.Keys(wrote)) {
				if !over[text] && !all[text] {
					t.Errorf("LOST: %q", text)
				}
			}
			same(t, "", ds...)
			for p, text := range c.inHub() {
				if got, _ := ds[0].read(p); got != text && !strings.HasPrefix(text, "(folder") && !strings.Contains(p, "(conflict from ") {
					t.Errorf("the hub has %q at %s, Alpha %q", text, p, got)
				}
			}
			before := ds[0].apply()
			rounds(2, ds...)
			if after := ds[0].apply(); after != before {
				t.Errorf("it does not come to rest: %d commits follow", after-before)
			}
			for _, d := range ds {
				for end := time.Now().Add(15 * time.Second); len(d.s.PendingPaths(testNS)) > 0; time.Sleep(50 * time.Millisecond) {
					if time.Now().After(end) {
						t.Errorf("%s waits with %q", d.name, d.s.PendingPaths(testNS))
						break
					}
				}
			}
			if t.Failed() {
				for _, p := range paths {
					tellOf(t, p, c, p, ds...)
				}
				t.Logf("the story of seed %d:\n  %s", seed, strings.Join(told, "\n  "))
			}
		})
	}
}
