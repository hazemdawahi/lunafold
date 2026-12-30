package sync

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// twoStamps are a new computer and one that has been there: the second one knows n files, every third of them deleted.
func twoStamps(t *testing.T, n int, long string) (mine, theirs *stampBook) {
	t.Helper()
	mine, theirs = fakeStamps(t, t.TempDir()), fakeStamps(t, t.TempDir())
	for i := range n {
		p := fmt.Sprintf("work/%s%05d.txt", long, i)
		k := known{Stamp: int64(1000 + i), By: pcID, Gone: i%3 == 0}
		for _, s := range []*stampBook{mine, theirs} {
			if _, err := s.take(p, k); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, s := range []*stampBook{mine, theirs} {
		if err := saveStamps(t, s, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	return mine, theirs
}

func never(string) bool     { return false }
func everyPath(string) bool { return true }

func TestAnotherMachineSaysWhatIsNewer(t *testing.T) {
	mine, theirs := twoStamps(t, 2*contract.StateCompareMax+7, "")
	for p, k := range map[string]known{
		"work/00004.txt":  {Stamp: 90000, By: macID},             // the hub shows an older one
		"work/hidden.txt": {Stamp: 5, By: macID, Gone: true},     // and says nothing of this one
		"alone/x.txt":     {Stamp: 99999, By: pcID},              // stays on that machine
		"work/lost.txt":   {Stamp: 99999, By: pcID},              // its file is not there any more
		"work/é \"x\".md": {Stamp: 7, By: pcID, Sum: "whatever"}, // a name that needs care
	} {
		theirs.take(p, k)
	}
	if err := saveStamps(t, theirs, nil, nil); err != nil {
		t.Fatal(err)
	}
	pc, mac := &fakeBook{me: pcID, list: fakeListOfThree}, &fakeBook{me: macID, list: fakeListOfThree}
	asked, asks := 0, map[string]bool{}
	ask := func(_ context.Context, q contract.CompareRequest) (contract.Signed, error) {
		asked++
		asks[q.Ask] = true
		return theirs.compareAnswer(pc, q, 5, func(p string) bool { return p != "work/lost.txt" }, func(p string) bool { return strings.HasPrefix(p, "alone/") })
	}
	behind, err := mine.compareWith(t.Context(), mac, pcID, never, ask)
	if err != nil || !maps.Equal(behind, map[string]int64{"work/00004.txt": 90000, "work/hidden.txt": 5, "work/é \"x\".md": 7}) {
		t.Fatal(behind, err)
	}
	if asked != 3 || len(asks) != 3 {
		t.Fatal("pages", asked, len(asks))
	}
	if behind, err = mine.compareWith(t.Context(), mac, pcID, func(p string) bool { return p == "work/hidden.txt" }, ask); err != nil || len(behind) != 2 {
		t.Fatal("this computer takes nothing in a folder that stays here", behind, err)
	}
}

func TestAnAnswerFitsIntoAMessage(t *testing.T) {
	_, theirs := twoStamps(t, 4000, strings.Repeat("\"\\é", 60)) // letters that grow inside of a text
	var all []string
	for after, more := "", true; more; {
		res, err := theirs.compareLines(after, everyPath, never)
		if err != nil || len(res.Lines) == 0 {
			t.Fatal(len(res.Lines), err)
		}
		signed, err := (&fakeBook{me: pcID, list: fakeListOfThree}).Sign(contract.PurposeAnswer, mustJSON(t, contract.CompareAnswer{Result: res}))
		if err != nil {
			t.Fatal(err)
		}
		if n := len(mustJSON(t, signed)); n > contract.WsMessageMaxBytes/2+2000 {
			t.Fatal("an answer of", n)
		}
		for _, l := range res.Lines {
			all = append(all, l.Path)
		}
		after, more = all[len(all)-1], res.More
	}
	if len(all) != 4000 || !slices.IsSorted(all) || len(slices.Compact(all)) != 4000 {
		t.Fatal(len(all))
	}
}

func TestOnlyTheAnswerToThisQuestionCounts(t *testing.T) {
	mine, theirs := twoStamps(t, 10, "")
	if _, err := theirs.take("work/z.txt", known{Stamp: 5, By: pcID}); err != nil {
		t.Fatal(err)
	}
	if err := saveStamps(t, theirs, nil, nil); err != nil {
		t.Fatal(err)
	}
	pc, box, mac := &fakeBook{me: pcID, list: fakeListOfThree}, &fakeBook{me: boxID, list: fakeListOfThree}, &fakeBook{me: macID, list: fakeListOfThree}
	honest := func(b *fakeBook, q contract.CompareRequest) (contract.Signed, error) {
		return theirs.compareAnswer(b, q, 5, everyPath, never)
	}
	made := func(change func(a *contract.CompareAnswer)) func(contract.CompareRequest) (contract.Signed, error) {
		return func(q contract.CompareRequest) (contract.Signed, error) {
			a := contract.CompareAnswer{Ask: q.Ask, Of: contract.OfCompare, SpaceID: q.SpaceID, After: q.After, Result: contract.CompareResult{Lines: []contract.CompareLine{{Path: "b", Stamp: 1}}}}
			change(&a)
			return pc.Sign(contract.PurposeAnswer, mustJSON(t, a))
		}
	}
	old, err := honest(pc, contract.CompareRequest{SpaceID: fakeSpace, Ask: "q7mXv0yJb2n4T8sLwE1cRg"})
	if err != nil {
		t.Fatal(err)
	}
	for name, answer := range map[string]func(q contract.CompareRequest) (contract.Signed, error){
		"an old answer":      func(contract.CompareRequest) (contract.Signed, error) { return old, nil },
		"of another machine": func(q contract.CompareRequest) (contract.Signed, error) { return honest(box, q) },
		"a changed text": func(q contract.CompareRequest) (contract.Signed, error) {
			s, err := honest(pc, q)
			s.Text += " "
			return s, err
		},
		"another purpose": func(q contract.CompareRequest) (contract.Signed, error) {
			s, _ := honest(pc, q)
			return pc.Sign(contract.PurposeJobs, s.Text)
		},
		"to another question":     made(func(a *contract.CompareAnswer) { a.Of = "read" }),
		"of another folder":       made(func(a *contract.CompareAnswer) { a.SpaceID = "spc_other" }),
		"behind another path":     made(func(a *contract.CompareAnswer) { a.After = "x" }),
		"more without a line":     made(func(a *contract.CompareAnswer) { a.Result = contract.CompareResult{More: true} }),
		"the same page everyPath": made(func(a *contract.CompareAnswer) { a.Result.More = true }),
		"no answer": func(contract.CompareRequest) (contract.Signed, error) {
			return contract.Signed{}, errors.New("nobody is on")
		},
	} {
		if behind, err := mine.compareWith(t.Context(), mac, pcID, never, func(_ context.Context, q contract.CompareRequest) (contract.Signed, error) { return answer(q) }); err == nil || behind != nil {
			t.Errorf("%s is taken: %v", name, behind)
		}
	}
	if _, err := theirs.compareAnswer(pc, contract.CompareRequest{SpaceID: "spc_other", Ask: "a"}, 1, everyPath, never); err == nil {
		t.Error("an answer about a folder that it does not have")
	}
}

func TestTheLineOfAComparison(t *testing.T) {
	s := fakeStamps(t, t.TempDir())
	want := func(line ...string) {
		t.Helper()
		if err := saveStamps(t, s, nil, nil); err != nil {
			t.Fatal(err)
		}
		s = reopen(t, s)
		var got []string
		lines, err := s.comparedLines()
		for _, c := range lines {
			got = append(got, c.line())
		}
		if err != nil || !slices.Equal(got, line) {
			t.Fatalf("%q %v", got, err)
		}
	}
	want()
	if err := s.compareNext(); err != nil {
		t.Fatal(err)
	}
	const nobody = "No other computer was on, so nobody could check that these files are the newest."
	want(nobody)
	if err := s.compared("gpu-box", false, map[string]int64{"c": 7}); err != nil {
		t.Fatal(err)
	}
	const box = "gpu-box has a newer version of 1 file than your hub gave to this computer. (c)"
	want(nobody, box) // a server's answer adds, and ends nothing
	if due, err := s.compareDue(); err != nil || !due {
		t.Fatal(due, err)
	}
	if err := s.compared("My PC", true, map[string]int64{"a": 5, "b": 9}); err != nil {
		t.Fatal(err)
	}
	want("My PC has newer versions of 2 files than your hub gave to this computer. (a, b)", box)
	if due, err := s.compareDue(); err != nil || due {
		t.Fatal(due, err)
	}
	if err := s.compared("gpu-box", false, nil); err != nil { // it has nothing newer any more
		t.Fatal(err)
	}
	s.take("a", known{Stamp: 5, By: pcID})
	want("My PC has a newer version of 1 file than your hub gave to this computer. (b)")
	s.take("b", known{Stamp: 10, By: macID})
	want()
}
