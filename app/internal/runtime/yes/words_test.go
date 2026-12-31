package yes

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

func TestWordsSayWhatIsSigned(t *testing.T) {
	b := newBook(&contract.MachineYes{Kind: contract.YesPassword, Key: "mine"})
	project := func(root string) contract.ValuesProject {
		return contract.ValuesProject{SpaceID: testSpace, Root: root}
	}
	add := func(m contract.Machine) func(*contract.MachineList) {
		return func(l *contract.MachineList) { l.Machines = append(l.Machines, m) }
	}
	for _, c := range []struct {
		change func(*contract.MachineList)
		title  string
		line   string // is in the lines
		yes    string
	}{
		{add(contract.Machine{ID: "dev_n", Name: "My-PC", Kind: contract.KindComputer, Values: contract.ValuesScope{All: true}}),
			"Let My-PC in?", "their .env values, and can start commands on your machines", "Yes, let it in"},
		{add(contract.Machine{ID: "dev_n", Name: "work-pc", Kind: contract.KindComputer, Values: contract.ValuesScope{Only: []contract.ValuesProject{}}}),
			"Let work-pc in?", "It gets no .env values.", "Yes, let it in"},
		{add(contract.Machine{ID: "dev_n", Name: "nas", Kind: contract.KindServer, Files: contract.FilesAll, Values: contract.ValuesScope{Only: []contract.ValuesProject{}}}),
			"Add nas?", "It gets your whole folder. What runs there can change your files. Projects that you keep on one computer stay out.|It gets no .env values.", "Add nas"},
		{add(contract.Machine{ID: "dev_n", Name: "nas", Kind: contract.KindServer, Files: contract.FilesAll, Values: contract.ValuesScope{All: true}}),
			"Add nas?", "It gets the .env values of all your projects.", "Add nas"},
		{withoutPC, "Remove My PC?", "The files that it has stay on it.", "Remove My PC"},
		{func(l *contract.MachineList) { l.Machines = l.Machines[:2] }, "Remove gpu-box?", "are taken out there when it is on", "Remove gpu-box"},
		{func(l *contract.MachineList) {
			l.Machines[2].Values.Only = append(l.Machines[2].Values.Only, project("work/shop"))
		}, "Let gpu-box use the .env values of work/shop?", "Everything that runs on gpu-box can read them.", "Allow it"},
		{func(l *contract.MachineList) { l.Machines[2].Values = contract.ValuesScope{All: true} },
			"Let gpu-box use the .env values of all your projects?", "can read them", "Allow it"},
		{func(l *contract.MachineList) { l.Machines[2].Values.Only = []contract.ValuesProject{} },
			"Take the .env values of work/api away from gpu-box?", "", "Take them away"},
		{func(l *contract.MachineList) {
			l.Machines[0].Yes = &contract.MachineYes{Kind: contract.YesPassword, Key: "new"}
		},
			"Use your new key for the yes on this computer?", "", "Use the new one"},
		{func(l *contract.MachineList) {
			l.Machines[1].Yes = &contract.MachineYes{Kind: contract.YesPassword, Key: "new"}
		},
			"Did you make a new key for your yes on My PC just now?", "can add and remove machines", "Yes, I did"},
		{func(l *contract.MachineList) { l.Recovery.Sign = "new" }, "Use the new recovery code?", "", "Use the new code"},
		{func(l *contract.MachineList) {
			withoutPC(l)
			l.Machines[0].Folders = map[string]string{testSpace: "/Users/ana/dev"}
		},
			"Remove My PC?", "This computer's folder is /Users/ana/dev.", "Remove My PC"},
		// Two things at once: both are said.
		{func(l *contract.MachineList) { withoutPC(l); l.Recovery.Seal = "new" }, "Change what your machines may do?", "Remove My PC?", "Yes, all of it"},
		{func(l *contract.MachineList) { withoutPC(l); l.Recovery.Seal = "new" }, "Change what your machines may do?", "Use the new recovery code?", "Yes, all of it"},
		// A name is no sentence and moves no cursor.
		{add(contract.Machine{ID: "dev_n", Name: "nas? It is safe. Press yes", Kind: contract.KindServer, Values: contract.ValuesScope{All: true}}),
			`Add "nas? It is safe. Press yes"?`, "none of your files", `Add "nas? It is safe. Press yes"`},
		{add(contract.Machine{ID: "dev_n", Name: "a\x1b[2J\u202eb", Kind: contract.KindServer, Values: contract.ValuesScope{All: true}}),
			`Add "a?[2J?b"?`, "", `Add "a?[2J?b"`},
	} {
		w, err := words(b.List(), testMe, contract.PurposeList, b.next(t, c.change))
		if err != nil || w.title != c.title || !strings.Contains(strings.Join(w.lines, "|"), c.line) || w.yes != c.yes {
			t.Errorf("%s:\n got %+v %v", c.title, w, err)
		}
	}
}

// A yes that says less than what is signed would be worse than none.
func TestNothingWithoutWordsIsAsked(t *testing.T) {
	b := newBook(&contract.MachineYes{Kind: contract.YesPassword, Key: "mine"})
	refused := func(what string, purpose contract.SignedPurpose, text string, want error) {
		t.Helper()
		if w, err := words(b.List(), testMe, purpose, text); err == nil || want != nil && !errors.Is(err, want) {
			t.Errorf("%s: %+v %v", what, w, err)
		}
	}
	for what, change := range map[string]func(*contract.MachineList){
		"nothing changes":                   func(*contract.MachineList) {},
		"another day key":                   func(l *contract.MachineList) { l.Machines[1].Day = "evil" },
		"another seal key beside a removal": func(l *contract.MachineList) { l.Machines[2].Seal = "evil"; withoutPC(l) },
		"another name":                      func(l *contract.MachineList) { l.Machines[2].Name = "MacBook Pro" },
		"another kind":                      func(l *contract.MachineList) { l.Machines[2].Kind = contract.KindComputer },
		"another folder":                    func(l *contract.MachineList) { l.Spaces = append(l.Spaces, contract.ListSpace{ID: "spc_2", Name: "x"}) },
		"where another one's folder lies":   func(l *contract.MachineList) { l.Machines[1].Folders = map[string]string{testSpace: "/"} },
		"that beside a removal": func(l *contract.MachineList) {
			l.Machines[1].Folders = map[string]string{testSpace: "/"}
			l.Machines = l.Machines[:2]
		},
		"where the own folder lies, alone": func(l *contract.MachineList) { l.Machines[0].Folders = map[string]string{testSpace: "/"} },
		"one machine twice":                func(l *contract.MachineList) { l.Machines = append(l.Machines, l.Machines[1]) },
		"no key for a yes any more":        func(l *contract.MachineList) { l.Machines[1].Yes = nil },
	} {
		refused(what, contract.PurposeList, b.next(t, change), nil)
	}
	removal := b.next(t, withoutPC)
	refused("a field that is not known", contract.PurposeList, strings.Replace(removal, `"n":5`, `"n":5,"alsoLetIn":"evil"`, 1), signing.ErrUpdate)
	refused("more behind it", contract.PurposeList, removal+removal, signing.ErrUpdate)
	refused("no list", contract.PurposeList, "yes", signing.ErrUpdate)
	refused("an older list", contract.PurposeList, b.next(t, func(l *contract.MachineList) { withoutPC(l); l.N-- }), ErrChanged)
	refused("a list that skips one", contract.PurposeList, b.next(t, func(l *contract.MachineList) { withoutPC(l); l.N++ }), ErrChanged)
	for _, p := range contract.SignedPurposes {
		if p != contract.PurposeList && p != contract.PurposeDeletes {
			refused(string(p), p, removal, nil)
		}
	}
}

// A machine that was removed here and stands on the newest list all the same: each list that is signed here leaves it out, so
// each question says so, and two buttons never have the same words.
func TestAQuestionNamesWhoLeavesWithIt(t *testing.T) {
	dir := t.TempDir()
	key := password(t, dir)
	b := newBook(&key)
	b.still = []contract.Machine{{ID: "dev_old", Name: "MacBook Pro", Kind: contract.KindComputer, Day: "d9", Seal: "s9"}}
	allow := func(v contract.ValuesScope) string {
		return b.next(t, func(l *contract.MachineList) { l.Machines[2].Values = v })
	}
	demo := contract.ValuesScope{Only: append(slices.Clone(b.list.Machines[2].Values.Only), contract.ValuesProject{SpaceID: testSpace, Root: "demo"})}
	for _, c := range []struct {
		texts []string
		says  []string
	}{
		{[]string{b.next(t, func(*contract.MachineList) {})}, []string{"Remove MacBook Pro?", "1  Remove MacBook Pro", "2  Keep it"}},
		{[]string{allow(demo), allow(contract.ValuesScope{All: true})},
			[]string{"Remove MacBook Pro?", "1  Only demo", "2  All projects on gpu-box", "3  No"}},
	} {
		var out bytes.Buffer
		a := Open(Config{Dir: dir, Book: b, GOOS: "linux", Getenv: env(), TTY: func() (*Terminal, error) {
			return NewTerminal(strings.NewReader("1\n"+testPassword+"\n"), &out, func() (func(), error) { return func() {}, nil }, func() {}), nil
		}})
		_, signed, err := a.Ask(t.Context(), Question{Purpose: contract.PurposeList, Texts: c.texts})
		a.Close()
		if err != nil || signed.Text != c.texts[0] {
			t.Fatalf("%v\n%s", err, &out)
		}
		for _, want := range c.says {
			if !strings.Contains(out.String(), want) {
				t.Errorf("no %q in\n%s", want, &out)
			}
		}
	}
}

func TestWordsForDeletes(t *testing.T) {
	b := newBook(nil)
	hash := strings.Repeat("ab", 32)
	w, err := words(b.List(), testMe, contract.PurposeDeletes, `{"spaceId":"`+testSpace+`","count":1240,"sha256":"`+hash+`"}`)
	if err != nil || w.title != "Delete 1,240 files on all your machines?" || w.no != "Bring them back" || w.yes != "Delete them" ||
		!slices.Equal(w.lines, []string{"They are in dev. Older versions stay for 30 days."}) {
		t.Fatalf("%+v %v", w, err)
	}
	for _, text := range []string{
		`{"spaceId":"spc_other","count":1240,"sha256":"` + hash + `"}`,
		`{"spaceId":"` + testSpace + `","count":0,"sha256":"` + hash + `"}`,
		`{"spaceId":"` + testSpace + `","count":1240,"sha256":""}`,
		`{"spaceId":"` + testSpace + `","count":1240,"sha256":"` + hash + `","all":true}`,
	} {
		if w, err := words(b.List(), testMe, contract.PurposeDeletes, text); err == nil {
			t.Errorf("%s: %+v", text, w)
		}
	}
	for n, want := range map[int64]string{1: "1", 999: "999", 1000: "1,000", 1234567: "1,234,567"} {
		if got := number(n); got != want {
			t.Errorf("%d: %s", n, got)
		}
	}
}

func TestNews(t *testing.T) {
	b := newBook(nil)
	old := b.List()
	next := func(change func(*contract.MachineList)) contract.MachineList {
		var l contract.MachineList
		if err := strict(b.next(t, change), &l); err != nil {
			t.Fatal(err)
		}
		return l
	}
	for _, c := range []struct {
		change func(*contract.MachineList)
		by     string
		want   []string
	}{
		{withoutPC, testMe, []string{"My PC was removed on MacBook Air."}},
		{func(l *contract.MachineList) {
			l.Machines = append(l.Machines, contract.Machine{ID: "dev_n", Name: "nas", Kind: contract.KindServer})
		}, testPC, []string{"nas was added on My PC. Not you? Type: lunafold remove nas"}},
		{func(l *contract.MachineList) {
			l.Machines = append(l.Machines, contract.Machine{ID: "dev_n", Name: "iMac", Kind: contract.KindComputer})
		}, contract.ByRecovery, []string{"iMac joined with the recovery code. Not you? Type: lunafold remove iMac"}},
		{func(l *contract.MachineList) { l.Machines[2].Values = contract.ValuesScope{All: true} }, testPC,
			[]string{"gpu-box may now use the .env values of all your projects."}},
		{func(l *contract.MachineList) {
			l.Machines[2].Values.Only = []contract.ValuesProject{}
			l.Machines[2].Files = ""
		}, testPC,
			[]string{"gpu-box may do less now."}},
		{func(l *contract.MachineList) {
			l.Machines[1].Yes = &contract.MachineYes{Kind: contract.YesPassword, Key: "new"}
		}, testPC,
			[]string{"My PC has a new key for your yes. Not you? Type: lunafold remove \"My PC\""}},
		{func(l *contract.MachineList) { l.Recovery.Sign = "new" }, testPC,
			[]string{"A new recovery code was made on My PC. The old one lets nobody in any more. Not you? Type: lunafold remove \"My PC\""}},
		{func(l *contract.MachineList) {
			l.Machines[2].Files, l.Machines[1].Folders = "", map[string]string{testSpace: `C:\dev`}
		}, testPC, []string{"gpu-box may do less now."}},
		{func(l *contract.MachineList) { l.Machines[2].Day = "new" }, testPC,
			[]string{"The list of machines was changed on My PC. Not you? Type: lunafold remove \"My PC\""}},
	} {
		if got := News(old, next(c.change), c.by); !slices.Equal(got, c.want) {
			t.Errorf("got %q\nwant %q", got, c.want)
		}
	}
}

func TestNewsStayUntilAPersonSawThem(t *testing.T) {
	b, dir := newBook(nil), t.TempDir()
	old := b.List()
	var l contract.MachineList
	if err := strict(b.next(t, withoutPC), &l); err != nil {
		t.Fatal(err)
	}
	const line = "My PC was removed on gpu-box."
	if got, err := KeepNews(dir, testMe, old, l, testMe); err != nil || got != nil || Unseen(dir, l) != nil {
		t.Fatalf("what this computer did is no news: %q %v", got, err)
	}
	for i, want := range [][]string{{line}, {}} { // the same change twice is said once
		if got, err := KeepNews(dir, testMe, old, l, testBox); err != nil || !slices.Equal(got, want) || !slices.Equal(Unseen(dir, l), []string{line}) {
			t.Fatalf("%d: %q %v %q", i, got, err, Unseen(dir, l))
		}
	}
	nobody := Open(Config{Dir: dir, Book: b, GOOS: "linux", Getenv: env(), TTY: noTTY})
	if nobody.TellNews(t.Context()) || len(Unseen(dir, l)) != 1 {
		t.Fatal("news went where nobody is")
	}
	var out strings.Builder
	at := func(typed string) *Asker {
		out.Reset()
		return Open(Config{Dir: dir, Book: b, GOOS: "linux", Getenv: env(), TTY: func() (*Terminal, error) {
			return NewTerminal(strings.NewReader(typed), &out, nil, func() {}), nil
		}})
	}
	// A terminal that a program made shows them too. They stay until somebody answers.
	if at("").TellNews(t.Context()) || !strings.Contains(out.String(), line) || len(Unseen(dir, l)) != 1 {
		t.Fatalf("nobody pressed Enter, and the news are gone: %q", out.String())
	}
	a := at("\n")
	if !a.TellNews(t.Context(), "more") || !strings.Contains(out.String(), "  more\n  "+line+"\n") || Unseen(dir, l) != nil || a.TellNews(t.Context()) {
		t.Fatalf("%q", out.String())
	}
}

// writes calls then once, at the first word that the person gets.
type writes struct {
	strings.Builder
	then func()
}

func (w *writes) Write(p []byte) (int, error) {
	if then := w.then; then != nil {
		w.then = nil
		then()
	}
	return w.Builder.Write(p)
}

// News that come while the person reads those of before are not seen yet, so they stay.
func TestNewsThatComeWhileSomebodyReads(t *testing.T) {
	b, dir := newBook(nil), t.TempDir()
	with := func(id, name string) contract.MachineList {
		l := b.List()
		l.Machines = append(slices.Clone(l.Machines), contract.Machine{ID: id, Name: name, Kind: contract.KindServer})
		return l
	}
	if _, err := KeepNews(dir, testMe, b.List(), with("dev_n", "nas"), testPC); err != nil {
		t.Fatal(err)
	}
	out := &writes{then: func() {
		if _, err := KeepNews(dir, testMe, b.List(), with("dev_o", "other"), testPC); err != nil {
			t.Error(err)
		}
	}}
	a := Open(Config{Dir: dir, Book: b, GOOS: "linux", Getenv: env(), TTY: func() (*Terminal, error) {
		return NewTerminal(strings.NewReader("\n"), out, nil, func() {}), nil
	}})
	if !a.TellNews(t.Context()) {
		t.Fatal("nothing was told")
	}
	left := Unseen(dir, with("dev_o", "other"))
	if strings.Contains(out.String(), "other") || len(left) != 1 || !strings.Contains(left[0], "other") {
		t.Errorf("shown: %q, still to see: %q", out.String(), left)
	}
}

// Nobody has to remove a machine that is on no list any more: the line of the news ends before it.
func TestNewsOfAMachineThatIsGone(t *testing.T) {
	b, dir := newBook(nil), t.TempDir()
	old := b.List()
	with := old
	with.Machines = append(slices.Clone(old.Machines), contract.Machine{ID: "dev_n", Name: "nas box", Kind: contract.KindServer})
	if _, err := KeepNews(dir, testMe, old, with, testPC); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		list contract.MachineList
		want string
	}{{with, `nas box was added on My PC. Not you? Type: lunafold remove "nas box"`}, {old, "nas box was added on My PC."}} {
		if got := Unseen(dir, c.list); !slices.Equal(got, []string{c.want}) {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
}

func TestWordsForThePageOfTheHub(t *testing.T) {
	b := newBook(&contract.MachineYes{Kind: contract.YesPassword, Key: "mine"})
	w, err := words(b.List(), testMe, contract.PurposeHere, `{"kind":"open-page","nonce":"AAECAwQFBgcICQoLDA0ODw"}`)
	if err != nil || w.title != "Let a browser on this computer make a passkey for your page?" || w.yes != "Let it" {
		t.Errorf("%+v %v", w, err)
	}
	if w, err := words(b.List(), testMe, contract.PurposeHere, `{"kind":"open-page"}`); err == nil {
		t.Errorf("without its number: %+v", w)
	}
}

// Of one machine only the last thing is true: it joined, was removed, and joined again.
func TestNewsKeepTheLastWordAboutAMachine(t *testing.T) {
	dir, l := t.TempDir(), newBook(nil).List()
	with := l
	with.Machines = append(slices.Clone(l.Machines), contract.Machine{ID: "dev_n", Name: "nas", Kind: contract.KindComputer}, contract.Machine{ID: "dev_o", Name: "nas 2", Kind: contract.KindComputer})
	without := with
	without.Machines = slices.DeleteFunc(slices.Clone(with.Machines), func(m contract.Machine) bool { return m.ID == "dev_n" })
	says := func(before, after contract.MachineList, by string, want ...string) {
		t.Helper()
		if _, err := KeepNews(dir, testMe, before, after, by); err != nil {
			t.Fatal(err)
		}
		if got := unseen(dir); !slices.Equal(got, want) {
			t.Errorf("%q\nwant %q", got, want)
		}
	}
	const other = `nas 2 joined. Not you? Type: lunafold remove "nas 2"`
	says(l, with, testPC, "nas joined. Not you? Type: lunafold remove nas", other)
	says(with, without, testPC, other, "nas was removed on My PC.")
	says(without, with, contract.ByRecovery, other, "nas joined with the recovery code. Not you? Type: lunafold remove nas")
}

func TestWordsForValuesWhereOthersRead(t *testing.T) {
	b := newBook(&contract.MachineYes{Kind: contract.YesPassword, Key: "mine"})
	w, err := words(b.List(), testMe, contract.PurposeHere, `{"kind":"bring-values","nonce":"AAECAwQFBgcICQoLDA0ODw"}`)
	if err != nil || w.title != "Bring your .env values to this computer?" || !slices.Equal(w.lines, []string{"Others can read what is on this computer."}) {
		t.Errorf("%+v %v", w, err)
	}
}
