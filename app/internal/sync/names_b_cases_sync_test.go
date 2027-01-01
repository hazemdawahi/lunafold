package sync

import (
	"fmt"
	"maps"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// One file gets another text and then other capitals, by a computer or by a server, and the hub tells Beta of it in every wrong way, while Beta's person did
// something there too. What the person wrote, and what a server took away, is in a folder or in kept/files at each moment, and in the end all have the same.
func TestNamesBCases(t *testing.T) {
	onOnePlace(t)
	const file, other = "work/notes.txt", "work/Notes.txt"
	for _, by := range []string{"a computer", "a server", "a server that deletes alone"} {
		for _, hub := range []string{"honest", "the new name first", "never the delete", "never the new name", "the old one again", "the delete alone, and then the rest"} {
			for _, mine := range []string{"nothing", "an edit", "the same text", "other capitals", "an edit and other capitals", "sent an edit", "deleted", "deleted and anew in other capitals"} {
				for _, index := range []bool{false, true} {
					for _, again := range []bool{false, true} {
						t.Run(fmt.Sprintf("%s/%s/%s/index=%v/restart=%v", by, hub, mine, index, again), func(t *testing.T) {
							t.Parallel()
							c := newCluster(t)
							a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{file: "one"}))
							b := c.device("Beta", contract.DeviceLaptop)
							x := c.device("Box", contract.DeviceMachine)
							rounds(2, a, b, x)
							first := said(t, c.base, file)
							w := a
							if by != "a computer" {
								w = x
							}
							want := map[string]bool{"one": w == x}
							switch mine {
							case "an edit":
								b.write(file, "beta")
								want["beta"] = true
							case "the same text":
								b.write(file, "new")
							case "other capitals":
								b.rename(file, other)
							case "an edit and other capitals":
								b.write(file, "beta")
								b.rename(file, other)
								want["beta"] = true
							case "sent an edit": // neither saw the other
								want["beta"] = true
							case "deleted":
								b.remove(file)
								want["one"] = false
							case "deleted and anew in other capitals":
								b.remove(file)
								b.write(other, "beta")
								want["beta"], want["one"] = true, false
							}
							var items []contract.ChangeItem
							if by == "a server that deletes alone" {
								w.remove(file)
								w.flush()
								items = append(items, said(t, c.base, file))
								w.write(other, "new")
								w.flush()
								items = append(items, said(t, c.base, other))
							} else {
								w.write(file, "new")
								w.flush()
								items = append(items, said(t, c.base, file))
								w.rename(file, other)
								w.flush()
								items = append(items, said(t, c.base, file), said(t, c.base, other))
							}
							if mine == "sent an edit" {
								b.write(file, "beta")
								b.onCommit(func(contract.CommitRequest) error {
									return contract.NewError(contract.CodeUnavailable, "the line is cut")
								})
								_, _ = b.s.Flush(testCtx(t), testNS)
								b.onCommit(nil)
							}
							del, name := items[len(items)-2], items[len(items)-1]
							older := items[:len(items)-2]
							has := func(f, o shown, more ...contract.ChangeItem) {
								b.lie(func(l *lies) { l.instead[file], l.instead[other], l.more = f, o, more })
							}
							switch hub {
							case "the new name first":
								has(shownIn(del), shownIn(name), append(append([]contract.ChangeItem{name}, older...), del)...)
							case "never the delete":
								has(shownIn(first), shownIn(name), append(older, name)...)
							case "never the new name":
								has(shownIn(del), shown{}, append(older, del)...)
							case "the old one again":
								has(shownIn(first), shownIn(name), append(older, del, name, first)...)
							case "the delete alone, and then the rest":
								has(shownIn(del), shown{}, del)
							}
							if index {
								b.lie(func(l *lies) { l.expired = true })
							}
							gone := func(when string) {
								all := map[string]bool{}
								for _, d := range []*device{a, b, x} {
									for _, in := range []map[string]int{textsIn(t, d.root), d.keptTexts()} {
										for text := range in {
											all[text] = true
										}
									}
								}
								for text, must := range want {
									if must && !all[text] {
										t.Errorf("LOST %s: %q", when, text)
									}
								}
							}
							go1 := func() {
								_, _ = b.s.Apply(testCtx(t), testNS)
								gone("after Beta took it")
								if again {
									b.restart()
								}
								_ = b.s.Rescan(testCtx(t), testNS)
								_, _ = b.s.Flush(testCtx(t), testNS)
								_, _ = b.s.Apply(testCtx(t), testNS)
								gone("after Beta sent")
							}
							go1()
							if hub == "the delete alone, and then the rest" {
								has(shown{}, shownIn(name), append(append([]contract.ChangeItem{}, older...), name)...)
								go1()
							}
							for _, d := range []*device{a, x} {
								_, _ = d.s.Apply(testCtx(t), testNS)
								_, _ = d.s.Flush(testCtx(t), testNS)
							}
							gone("after the others took it")
							b.restart()
							b.truth()
							b.lie(func(l *lies) { l.expired = true })
							waits, err := untilCalm(t, b, a, x)
							if len(waits) > 0 || err != nil {
								t.Errorf("STUCK: %q still waits, %v", waits, err)
							}
							gone("at the end")
							for _, d := range []*device{a, x} {
								if p, q := d.contents(), b.contents(); !maps.Equal(p, q) {
									t.Errorf("SIDES: %s has %v\nand Beta %v", d.name, p, q)
								}
							}
							if t.Failed() {
								t.Logf("the hub has %q; Beta %v keeps %v; Alpha %v keeps %v", c.remotePaths(""), b.contents(), b.keptTexts(), a.contents(), a.keptTexts())
							}
						})
					}
				}
			}
		}
	}
}

// A delete that does not count comes as the answer to Beta's commit. Before Beta's second try somebody writes a newer text there, or one under other capitals,
// and the line can break or Beta start again after that.
func TestNamesBStaysAndThenNewer(t *testing.T) {
	onOnePlace(t)
	const file, other = "work/notes.txt", "work/Notes.txt"
	for _, by := range []string{"a computer", "a server"} {
		for _, at := range []string{file, other} {
			for _, when := range []string{"before the second try", "after the line broke", "after a new start"} {
				for _, last := range []string{"two", "one", "of the other"} {
					t.Run(by+"/"+baseOf(at)+"/"+when+"/"+last, func(t *testing.T) {
						t.Parallel()
						c := newCluster(t)
						a := c.device("Alpha", contract.DeviceLaptop, withFiles(map[string]string{file: "one"}))
						b := c.device("Beta", contract.DeviceLaptop)
						x := c.device("Box", contract.DeviceMachine)
						rounds(2, a, b, x)
						w := a
						if by == "a server" {
							w = x
						}
						b.write(file, "two")
						asked := 0
						newer := func() { w.write(at, "of the other"); w.flush() }
						b.onCommit(func(contract.CommitRequest) error {
							switch asked++; {
							case asked == 1:
								w.remove(file)
								w.flush()
							case asked == 2 && when == "before the second try":
								newer()
							case asked == 2:
								return contract.NewError(contract.CodeUnavailable, "the line is cut")
							}
							return nil
						})
						_, err := b.s.Flush(testCtx(t), testNS)
						b.onCommit(nil)
						if when != "before the second try" {
							newer()
							if when == "after a new start" {
								b.restart()
							}
						}
						if asked < 2 {
							t.Errorf("Beta asked %d times: %v", asked, err)
						}
						if last != "two" {
							b.write(b.spelled(file), last)
						}
						waits, err := untilCalm(t, b, a, x)
						if len(waits) > 0 || err != nil {
							t.Errorf("STUCK: %q, %v", waits, err)
						}
						all := map[string]int{}
						for _, d := range []*device{a, b, x} {
							maps.Copy(all, textsIn(t, d.root))
							maps.Copy(all, d.keptTexts())
							if p, q := d.contents(), b.contents(); !maps.Equal(p, q) {
								t.Errorf("SIDES: %s has %v\nand Beta %v", d.name, p, q)
							}
						}
						for _, text := range []string{"of the other", last} {
							if all[text] == 0 {
								t.Errorf("LOST: %q", text)
							}
						}
						t.Logf("STATUS Beta asked %d times and has %v, the hub %q, Alpha keeps %v, Beta keeps %v", asked, b.contents(), c.remotePaths(""), a.keptTexts(), b.keptTexts())
					})
				}
			}
		}
	}
}
