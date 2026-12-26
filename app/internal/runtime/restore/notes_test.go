package restore

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// Every line of contracts/environment.md §11.6, with its fix.
func TestNotes(t *testing.T) {
	const look, waits = "lunafold back --look", "its packages wait for your look. "
	const log, brewLog = "The log: ~/.lunafold/logs/project/packages.log", "The log: ~/.lunafold/logs/project/homebrew.log"
	for _, c := range []struct {
		name string
		of   []Trouble
		brew Homebrew
		want []Note
	}{
		{name: "nothing"},
		{"what waits for the owner's look", []Trouble{{Kind: NoProof}, {Kind: Changed, Name: "package.json"}, {Kind: Changed}, {Kind: Loose, Name: "yarn.lock"}, {Kind: OwnWaits}}, Homebrew{}, []Note{
			{Text: waits + "None of your computers is known to have installed exactly these.", Fix: look},
			{Text: waits + "package.json decides what an install does, and a server changed it.", Fix: look},
			{Text: waits + "One of them is a folder of the project, and a server changed the project.", Fix: look},
			{Text: waits + "yarn.lock has one without a checksum, so nobody can say that it is still the same.", Fix: look},
			{Text: "almost ready. The last step of its install runs code that an agent may have changed on a server, so it waits for your Enter.", Fix: look}}},
		{"packages that are not whole", []Trouble{{Kind: Gone}, {Kind: Stale}, {Kind: Half}}, Homebrew{}, []Note{
			{Text: "its packages were here and are gone. They come back when you say so.", Fix: look},
			{Text: "its packages are older than its files.", Fix: look},
			{Text: "an install of its packages did not end.", Fix: look}}},
		{"an install that failed", []Trouble{{Kind: NotInstalled, Name: "npm", Said: "no\nnetwork"}, {Kind: NotInstalled, Name: "uv"}, {Kind: OwnFailed, Said: "no such file"}}, Homebrew{}, []Note{
			{Text: "npm could not install its packages (no network). " + log, Fix: look},
			{Text: "uv could not install its packages. " + log, Fix: look},
			{Text: "its packages are here, but its own install scripts failed (no such file). " + log, Fix: look}}},
		{"what the owner does himself", []Trouble{{Kind: SignIn}, {Kind: SignIn, Fix: "npm login"}, {Kind: NoCompiler}, {Kind: Also, Name: "Ruby and Redis"}}, Homebrew{}, []Note{
			{Text: "some of its packages are private. Sign in where they come from."},
			{Text: "some of its packages are private. Sign in where they come from.", Fix: "npm login"},
			{Text: "a package needs Apple's command line tools.", Fix: "xcode-select --install"},
			{Text: "it also needs Ruby and Redis, which Lunafold does not bring to a computer."}}},
		{"what goes on by itself", []Trouble{{Kind: NoTool, Name: "Node 22", Said: "nodejs.org does not answer"}, {Kind: NoRoom, Said: "not enough room: it needs 2 GB"}}, Homebrew{}, []Note{
			{Text: "Node 22 did not come (nodejs.org does not answer). It is tried again by itself."},
			{Text: "not enough room (it needs 2 GB). It goes on when there is room."}}},
		{"no Homebrew", nil, Homebrew{Missing: 38}, []Note{
			{Text: "38 of your tools come from Homebrew, which is not here.", Fix: `/bin/bash -c "$(curl -fsSL https://raw.githubusercontent.com/Homebrew/install/HEAD/install.sh)"`}}},
		{"no Homebrew for one", nil, Homebrew{Missing: 1}, []Note{
			{Text: "1 of your tools comes from Homebrew, which is not here.", Fix: `/bin/bash -c "$(curl -fsSL https://raw.githubusercontent.com/Homebrew/install/HEAD/install.sh)"`}}},
		{"Homebrew without Apple's tools", nil, Homebrew{NoApple: 38}, []Note{
			{Text: "Homebrew needs Apple's command line tools. 38 of your tools wait for them.", Fix: "xcode-select --install"}}},
		{"one of each of Homebrew's", nil, Homebrew{Room: []string{"llvm"}, RoomNeed: 1_520_000_000, Failed: []string{"jq"}, Said: "no network", Unbuilt: []string{"old"},
			Password: []string{"zoom"}, Foreign: []string{"hashicorp/tap/terraform"}}, []Note{
			{Text: "1 tool waits for room, 1.6 GB more. It comes by itself."},
			{Text: "jq did not install (no network). " + brewLog, Fix: "brew install jq", Extra: true},
			{Text: "old is not built for this Mac. Homebrew would build it here, which can take hours.", Fix: "brew install old", Extra: true},
			{Text: "zoom wants your Mac's password.", Fix: "brew install --cask zoom", Extra: true},
			{Text: "terraform comes from its maker, not from Homebrew.", Fix: "brew install hashicorp/tap/terraform", Extra: true}}},
		{"two of each of Homebrew's", nil, Homebrew{Room: []string{"llvm", "qemu"}, Failed: []string{"jq", "ripgrep"}, Unbuilt: []string{"old", "older"},
			Password: []string{"temurin", "zoom"}, Foreign: []string{"a/b/c", "a/b/d"}}, []Note{
			{Text: "2 tools wait for room, 0.1 GB more. They come by themselves."},
			{Text: "2 tools did not install. " + brewLog, Fix: "brew install jq ripgrep", Extra: true},
			{Text: "2 tools are not built for this Mac. Homebrew would build them here, which can take hours.", Fix: "brew install old older", Extra: true},
			{Text: "2 apps want your Mac's password.", Fix: "brew install --cask temurin zoom", Extra: true},
			{Text: "2 tools come from their makers, not from Homebrew.", Fix: "brew install a/b/c a/b/d", Extra: true}}},
	} {
		var got []Note
		for _, one := range c.of { // each alone, by its project's name
			one.Project = "shop"
			for _, n := range Notes([]Trouble{one}, Homebrew{}) {
				text, ok := strings.CutPrefix(n.Text, "shop: ")
				if !ok {
					t.Errorf("%s: %q", c.name, n.Text)
				}
				n.Text = text
				got = append(got, n)
			}
		}
		if got = append(got, Notes(nil, c.brew)...); !slices.Equal(got, c.want) {
			t.Errorf("%s:\n got %+v\nwant %+v", c.name, got, c.want)
		}
	}
	for k := range kinds {
		of := []Trouble{{Project: "a", Kind: k}, {Project: "b", Kind: k}, {Project: "c", Kind: k}}
		if got := Notes(of, Homebrew{}); len(got) != 1 || !strings.HasPrefix(got[0].Text, "3 projects ") || len(got[0].Text) < 20 || got[0].Fix != of[0].fix() {
			t.Errorf("three of kind %d: %+v", k, got)
		}
		if got := Notes(of[:2], Homebrew{}); len(got) != 2 {
			t.Errorf("two of kind %d: %+v", k, got)
		}
	}
	got := Notes([]Trouble{{Project: "a", Kind: SignIn}, {Project: "x", Kind: Half}, {Project: "b", Kind: SignIn, Fix: "npm login"}, {Project: "c", Kind: SignIn}}, Homebrew{})
	if want := []Note{{Text: "3 projects have private packages. Sign in where they come from.", Fix: look}, {Text: "x: an install of its packages did not end.", Fix: look}}; !slices.Equal(got, want) {
		t.Errorf("three of a kind stand at the place of the first, and their fixes differ: %+v", got)
	}
}

func TestACommandIsShownAsItIsOrNotAtAll(t *testing.T) {
	long := "brew install " + strings.Repeat("name ", 40) + "end"
	for command, want := range map[string]string{
		long: "To fix it: " + long, "brew install jq": "To fix it: brew install jq", "lunafold back --look": "To see it: lunafold back --look", "": "",
		"rm a\x1b[2K": "", "a\nb": "", "cd 'two  blanks'": "", "echo \u202ex": "", "echo a\u200bb": "",
	} {
		lines := Note{Text: "x.", Fix: command}.Lines(35)
		if got := strings.Join(lines[1:], "|"); got != want {
			t.Errorf("%q: %q", command, got)
		}
		if got := len(Terminal{Project: "shop", Tool: "Node 22", Line: command}.Lines(80)); (got == 2) != (want != "") {
			t.Errorf("%q for the terminal: %d lines", command, got)
		}
	}
}

// Shown leaves nothing out of what the owner says yes to.
func TestShown(t *testing.T) {
	for text, want := range map[string]string{
		"npm run build && echo é":     "npm run build && echo é",
		"a\tb":                        "a b",
		"rm\u00a0x":                   "rm<U+00A0>x",
		"a\u200bb\u202ec\x1b[2K\rd":   "a<U+200B>b<U+202E>c<U+001B>[2K<U+000D>d",
		"va\u3164r\ufe0f \U000e0041 ": "va<U+3164>r<U+FE0F> <U+E0041>",
		"\xff":                        "\ufffd",
	} {
		if got := Shown(text); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
}

func TestWorkLines(t *testing.T) {
	w := Work{What: "npm installs shop", Since: 1_000_000}
	for now, want := range map[int64]string{1_000_000: "Now: npm installs shop.", 1_059_999: "Now: npm installs shop.", 1_060_000: "Now: npm installs shop, 1 minute.",
		1_720_000: "Now: npm installs shop, 12 minutes.", 0: "Now: npm installs shop."} {
		if got := w.Lines(now, 80); !slices.Equal(got, []string{want}) {
			t.Errorf("at %d: %q", now, got)
		}
	}
	if got := w.Lines(1_720_000, 20); fmt.Sprint(got) != "[Now: npm installs shop, 12 minutes.]" || len(got) != 2 {
		t.Errorf("on a narrow screen: %q", got)
	}
}

func TestNotesOnAScreenAndInAPipe(t *testing.T) {
	f := with(func(f *Facts) {
		allHere(f)
		f.Tools, f.Ready = Count{Here: 31, All: 43}, Count{Here: 4, All: 6}
		f.Notes = Notes([]Trouble{{Project: "shop", Kind: NoProof}, {Project: "api", Kind: NoRoom}},
			Homebrew{Failed: []string{"jq"}, Password: []string{"zoom"}})
	})
	v := Look(f, View{})
	if got := text(v, 80); !strings.HasSuffix(got, "did not install. The log: ~/.lunafold/logs/project/homebrew.log\nTo have it here too: brew install jq\nAnd 1 more. See them: lunafold back\n") {
		t.Errorf("on a screen:%s", got)
	}
	v.Still = true
	if got := text(v, 80); !strings.HasSuffix(got, "\nzoom wants your Mac's password.\nTo have it here too: brew install --cask zoom\n") {
		t.Errorf("once:%s", got)
	}

	before := Look(with(func(f *Facts) {
		workHere(f)
		f.Tools, f.Ready, f.Coming = Count{Here: 31, All: 43}, Count{Here: 4, All: 6}, true
	}), View{})
	if got := before.Change(View{}); !strings.HasSuffix(got, "The rest comes by itself. Projects 6 of 6 · Sessions 18 of 18 · Claude's setup 230 of 230 · Tools 31 of 43 · Projects ready 4 of 6.") {
		t.Errorf("%q", got)
	}
	f.Notes = f.Notes[:1]
	next := Look(f, before)
	if got := next.Change(before); got != "Everything that can come is back on MacBook-Air.\n"+f.Notes[0].Text+"\nTo see it: lunafold back --look" {
		t.Errorf("%q", got)
	}
	if got := Look(f, next).Change(next); got != "" {
		t.Errorf("twice: %q", got)
	}
}
