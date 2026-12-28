package tools

import (
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// quotedForPC are words behind a program's name, each with what it is in the line for cmd.exe; "": it is refused.
var quotedForPC = []struct{ word, line string }{
	{"train.py", `train.py`},
	{"--epochs=3", `"--epochs=3"`},
	{"--lr", `--lr`},
	{"1e-4", `1e-4`},
	{"-u", `-u`},
	{"/c", `/c`},
	{"/EHsc", `/EHsc`},
	{"/", `"/"`},
	{"//nas/share", `"//nas/share"`},
	{"/p:Platform=x64", `"/p:Platform=x64"`},
	{"runs/s", `"runs/s"`},
	{"data/raw/a.csv", `"data/raw/a.csv"`},
	{`data\raw\a.csv`, `data\raw\a.csv`},
	{`C:\data\raw`, `C:\data\raw`},
	{`C:\data\raw\`, `C:\data\raw\`},
	{`\\nas\share`, `\\nas\share`},
	{`\`, `\`},
	{"a@b.example", `a@b.example`},
	{"torch==2.9.0+cu130", `"torch==2.9.0+cu130"`},
	{"1,2,3", `"1,2,3"`},
	{"KEY=value", `"KEY=value"`},
	{"_", `_`},
	{"", `""`},
	{" ", `" "`},
	{"a b", `"a b"`},
	{" a  b ", `" a  b "`},
	{"a\tb", "\"a\tb\""},
	{"--name=my model", `"--name=my model"`},
	{`C:\my data\raw`, `"C:\my data\raw"`},
	{`C:\my data\`, `"C:\my data\\"`},
	{`C:\my data\\`, `"C:\my data\\\\"`},
	{`a \b c`, `"a \b c"`},
	{"f(x)", `"f(x)"`},
	{"(", `"("`},
	{")", `")"`},
	{"[1, 2]", `"[1, 2]"`},
	{"{a}", `"{a}"`},
	{"a;b", `"a;b"`},
	{"it's", `"it's"`},
	{"'a b'", `"'a b'"`},
	{"*.py", `"*.py"`},
	{"what?", `"what?"`},
	{"$HOME", `"$HOME"`},
	{"~", `"~"`},
	{"#1", `"#1"`},
	{"`id`", "\"`id`\""},
	{"größe", `"größe"`},
	{"Übung 3.txt", `"Übung 3.txt"`},
	{"日本語", `"日本語"`},
	{"🌙", `"🌙"`},
	{"a 🌙 b", `"a 🌙 b"`},
	{`say "yes"`, ""},
	{`"`, ""},
	{"100%", ""},
	{"%PATH%", ""},
	{"wow!", ""},
	{"a^b", ""},
	{"a&b", ""},
	{"a && b", ""},
	{"a|b", ""},
	{"a<b", ""},
	{"a>b", ""},
	{"a\nb", ""},
	{"a\rb", ""},
}

func TestQuoteForAPC(t *testing.T) {
	const pc = string(contract.OSWindows)
	good, goodLine := []string{"python"}, "python"
	for _, q := range quotedForPC {
		line, err := Quote(pc, []string{"python", q.word})
		if want := "python " + q.line; q.line != "" && (err != nil || line != want) {
			t.Errorf("%q: %s %v, want %s", q.word, line, err, want)
		} else if q.line == "" && (err == nil || line != "") {
			t.Errorf("%q was let through: %s", q.word, line)
		}
		if q.line != "" {
			good, goodLine = append(good, q.word), goodLine+" "+q.line
		}
		// One word behind -- is a line, and nobody touches it.
		if line, err := Quote(pc, []string{q.word}); err != nil || line != q.word {
			t.Errorf("a line %q: %q %v", q.word, line, err)
		}
	}
	if line, err := Quote(pc, good); err != nil || line != goodLine {
		t.Errorf("all of them: %s %v", line, err)
	}
	// In the first word a / would begin a switch.
	for word, want := range map[string]string{
		"python":                      `python`,
		".venv/Scripts/python":        `.venv\Scripts\python`,
		"./train.cmd":                 `.\train.cmd`,
		"C:/Program Files/x/tool.exe": `"C:\Program Files\x\tool.exe"`,
		`C:\my tools\run.cmd`:         `"C:\my tools\run.cmd"`,
		"C:/a=b/run":                  `"C:\a=b\run"`,
	} {
		if line, err := Quote(pc, []string{word, "a/b"}); err != nil || line != want+` "a/b"` {
			t.Errorf("the program %q: %s %v", word, line, err)
		}
	}
	if _, err := Quote(pc, []string{"R&D/run", "x"}); err == nil {
		t.Error("a program's name that no quotes make safe")
	}
}

// Every other system has the quotes that it always had.
func TestQuoteForAShell(t *testing.T) {
	for _, os := range []string{"", string(contract.OSDarwin), string(contract.OSLinux), "plan9"} {
		for want, words := range map[string][]string{
			"cd app && npm test | tail":            {"cd app && npm test | tail"},
			"python train.py --epochs=3":           {"python", "train.py", "--epochs=3"},
			`git commit -m 'it'\''s "done"' ''`:    {"git", "commit", "-m", `it's "done"`, ""},
			"echo '$HOME' '`id`' 'a\nb' '*' 'x;y'": {"echo", "$HOME", "`id`", "a\nb", "*", "x;y"},
			"./a/b 100% 'C:\\x' 'a&b' '^' '!'":     {"./a/b", "100%", `C:\x`, "a&b", "^", "!"},
		} {
			if got, err := Quote(os, words); err != nil || got != want {
				t.Errorf("%s, %q: %s %v, want %s", os, words, got, err, want)
			}
		}
		for _, q := range quotedForPC { // nothing is refused there
			if line, err := Quote(os, []string{"x", q.word}); err != nil || !strings.HasPrefix(line, "x ") {
				t.Errorf("%s, %q: %s %v", os, q.word, line, err)
			}
		}
	}
}
