package sync

import (
	"fmt"
	"maps"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The new spelling of a name comes to Beta while the delete of the old one does not: a hub that hides it for a while, or an honest one whose list Beta
// reads in two pages while Alpha gives the file its new name in between. Nobody deleted anything, so the text is in both folders in the end.
func TestNamesBBothNamesAtOnce(t *testing.T) {
	onOnePlace(t)
	for _, folder := range []bool{false, true} {
		old, now := "work/Notes.txt", "work/notes.txt" // "N" stands before "a", and "n" after it
		if folder {
			old, now = "work/Notes", "work/notes"
		}
		file := func(p string) string {
			if folder {
				return p + "/one.txt"
			}
			return p
		}
		for _, hub := range []string{"hides the delete in the feed", "hides the delete in the index", "honest, and renamed between two pages"} {
			for _, edited := range []bool{false, true} {
				t.Run(fmt.Sprintf("folder=%v/%s/edited=%v", folder, hub, edited), func(t *testing.T) {
					files := map[string]string{file(old): "one"}
					if hub == "honest, and renamed between two pages" {
						for i := range contract.PageMax + 50 {
							files[fmt.Sprintf("work/a%04d.txt", i)] = "a"
						}
					}
					c, a, b := two(t, files)
					want := "one"
					give := func() {
						a.rename(old, now)
						if edited {
							want = "two"
							a.write(file(now), want)
						}
						a.flush()
					}
					switch hub {
					case "honest, and renamed between two pages":
						start, done := b.st.indexCalls(), false
						b.hook(func(st *testStorage) {
							st.onAsk = func() error {
								if !done && b.st.indexCalls()-start == 2 {
									done = true
									give()
								}
								return nil
							}
						})
						b.relists()
						b.hook(func(st *testStorage) { st.onAsk = nil })
						if !done {
							t.Fatal("the list had one page")
						}
					default:
						was := map[string]shown{old: c.nowAt(old), file(old): c.nowAt(file(old))}
						give()
						b.lie(func(l *lies) { maps.Copy(l.instead, was) })
						if b.apply(); hub == "hides the delete in the index" {
							b.relists()
						}
						b.flush()
						b.truth()
						b.relists()
					}
					waits, err := untilCalm(t, b, a)
					if len(waits) > 0 || err != nil {
						t.Errorf("STUCK: %q, %v", waits, err)
					}
					for _, d := range []*device{a, b} {
						if text, _ := d.read(file(now)); text != want {
							t.Errorf("LOST: %s has %q at %s, want %q; it has that text %d times elsewhere too and keeps %v", d.name, text, file(now), want, textsIn(t, d.root)[want], d.keptTexts())
						}
					}
					for _, req := range b.st.requests() {
						for _, ch := range req.Changes {
							if ch.Op == contract.OpDelete {
								t.Logf("STATUS Beta sent: delete %s", ch.Path)
							}
						}
					}
				})
			}
		}
	}
}

// A new computer takes its first copy, whose list has two pages, and Alpha gives a file other capitals between the two. Nobody deleted anything.
func TestNamesBFirstCopyWhileSomebodyRenames(t *testing.T) {
	onOnePlace(t)
	for _, edited := range []bool{false, true} {
		t.Run(fmt.Sprintf("edited=%v", edited), func(t *testing.T) {
			files := map[string]string{"work/Notes.txt": "one"}
			for i := range contract.PageMax + 50 {
				files[fmt.Sprintf("work/a%04d.txt", i)] = "a"
			}
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop, withFiles(files))
			a.flush()
			want, done := "one", false
			b := c.device("Beta", contract.DeviceLaptop, func(cfg *deviceConfig) {
				cfg.storage = func(d *device, s contract.Storage) contract.Storage {
					d.hook(func(st *testStorage) {
						st.onAsk = func() error {
							if !done && d.st.indexCalls() == 2 {
								done = true
								a.rename("work/Notes.txt", "work/notes.txt")
								if edited {
									want = "two"
									a.write("work/notes.txt", want)
								}
								a.flush()
							}
							return nil
						}
					})
					return s
				}
			})
			waits, err := untilCalm(t, b, a)
			if !done || len(waits) > 0 || err != nil {
				t.Errorf("STUCK: renamed %v, %q, %v", done, waits, err)
			}
			for _, d := range []*device{a, b} {
				if text, _ := d.read("work/notes.txt"); text != want {
					t.Errorf("LOST: %s has %q, want %q; the folder has it %d times, kept/files %v", d.name, text, want, textsIn(t, d.root)[want], d.keptTexts())
				}
			}
			for _, req := range b.st.requests() {
				for _, ch := range req.Changes {
					t.Logf("STATUS Beta sent: %s %s", ch.Op, ch.Path)
				}
			}
		})
	}
}
