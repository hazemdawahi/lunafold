package statustext

import (
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestShellWord(t *testing.T) {
	const none = "\x00"
	for in, want := range map[string]string{"demo/a.txt": "demo/a.txt", "my notes.md": "'my notes.md'", "it's": `'it'\''s'`, "-rf": "./-rf", "$HOME": "'$HOME'", "Müll.txt": "Müll.txt", "": "''",
		"out/$(touch x)": "'out/$(touch x)'", "`touch x`": "'`touch x`'", "'; touch x; '": `''\''; touch x; '\'''`, `a "b".pt`: `'a "b".pt'`, "a&b": "'a&b'", "%PATH%": "%PATH%", "5.55\u202fPM.png": "'5.55\u202fPM.png'",
		`a\`: none, `a\'; touch x; '`: none, "a\nb": none, "a\x1b[2J": none, "a\u202eb": none, "a\xffb": none} {
		if got, ok := ShellWord("linux", in); ok == (want == none) || ok && got != want {
			t.Errorf("%q is %s, %v, want %s", in, got, ok, want)
		}
	}
	for in, want := range map[string]string{"C:/work/a.txt": "C:/work/a.txt", "My report.xlsx": `"My report.xlsx"`, "Anna's report.xlsx": `"Anna's report.xlsx"`, "a,b.txt": `"a,b.txt"`, "it's $5.txt": "'it''s $5.txt'",
		"$(calc)": "'$(calc)'", "`n": "'`n'", "a&b": `"a&b"`, "%PATH%": none, "100%": none, `a "b".pt`: `'a "b".pt'`, "a”;calc;“": "'a”;calc;“'", "’;$(calc)": "'’’;$(calc)'", "-rf": "./-rf",
		"$(calc)&calc": none, `"&calc&"`: none, "`%PATH%": none, "a\nb": none} {
		if got, ok := ShellWord("windows", in); ok == (want == none) || ok && got != want {
			t.Errorf("%q is %s, %v on a PC, want %s", in, got, ok, want)
		}
	}
}

// Each shell of this computer gets each name twice in one line, as somebody types it. None runs anything of it.
func TestNoShellRunsAName(t *testing.T) {
	var names []string
	for _, around := range []string{"$(%s)", "`%s`", "';%s;'", "'&%s&'", "\"&%s&\"", "\";%s;\"", "”;%s;“", "„;%s;”", "’;%s;‘", "‛;%s;‚", "a;%s", "a|%s", "a&%s", "a && %s", "`n%s", `a\';%s;'`, `a\";%s;"`, "${x:-`%s`}", "%%PATH%%&%s", "%%CMDCMDLINE:~0,1%%&%s&", "%%CMDCMDLINE:~-1%%&%s&", "@(%s)", "{%s}",
		"-a;%s", "#;%s", "(%s)", "'$(%s)'", "\"$(%s)\"", "’$(%s)‘", "<%s", ">b;%s"} {
		names = append(names, fmt.Sprintf(around, "echo x>marker"))
	}
	names = append(names, "-rf", "~", "*", "a b", "it's", "!!", "=ls", "{a,b}", "a,b", "$HOME", "@a", "a  b", "%PATH%x", "#a", "a^b", `a "b".pt`)
	type shell struct {
		goos, name string
		command    func(dir, lines string) *exec.Cmd
		say        string
	}
	power := func(name string) func(dir, lines string) *exec.Cmd {
		return func(_, lines string) *exec.Cmd {
			var b []byte
			for _, u := range utf16.Encode([]rune(lines)) {
				b = binary.LittleEndian.AppendUint16(b, u)
			}
			return exec.Command(name, "-NoProfile", "-NonInteractive", "-EncodedCommand", base64.StdEncoding.EncodeToString(b))
		}
	}
	shells := []shell{{"windows", "pwsh", power("pwsh"), "Write-Output"}}
	if runtime.GOOS == "windows" {
		shells = append(shells, shell{"windows", "powershell", power("powershell"), "Write-Output"}, shell{"windows", "cmd", func(_, lines string) *exec.Cmd {
			c := exec.Command("cmd", "/d", "/q")
			c.Stdin = strings.NewReader(strings.ReplaceAll(lines, "\n", "\r\n"))
			return c
		}, "echo"})
	} else {
		for _, name := range []string{"sh", "bash", "zsh", "fish"} {
			shells = append(shells, shell{runtime.GOOS, name, func(_, lines string) *exec.Cmd { return exec.Command(name, "-c", lines) }, `printf '%s\n'`})
		}
	}
	if runtime.GOOS == "windows" {
		cp, err := exec.Command("cmd", "/c", "chcp").CombinedOutput()
		t.Logf("the code page: %q %v", cp, err)
	}
	for _, sh := range shells {
		if _, err := exec.LookPath(sh.name); err != nil {
			t.Logf("%s is not here", sh.name)
			continue
		}
		t.Run(sh.name, func(t *testing.T) {
			var lines, want strings.Builder
			n := 0
			for _, name := range names {
				if word, ok := ShellWord(sh.goos, name); ok {
					n++
					fmt.Fprintf(&lines, "%s %s %s\n", sh.say, word, word)
					if strings.HasPrefix(name, "-") {
						name = "./" + name
					}
					want.WriteString(name + "\n" + name + "\n")
				}
			}
			if n < len(names)/2 {
				t.Errorf("only %d of %d names can stand in a line", n, len(names))
			}
			dir := t.TempDir()
			c := sh.command(dir, lines.String())
			c.Dir = dir
			out, err := c.Output()
			if left, _ := filepath.Glob(filepath.Join(dir, "*")); len(left) > 0 {
				t.Errorf("a name ran: %q\n%s\n%s", left, lines.String(), out)
			}
			if sh.name == "cmd" { // it says the quotes too, and who pastes into it gets no more than a wrong name
				return
			}
			got, wanted := strings.Split(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n"), strings.Split(want.String(), "\n")
			if err != nil || len(got) != len(wanted) {
				t.Fatalf("it ends with %v and says %d lines, want %d:\n%s", err, len(got), len(wanted), out)
			}
			for i, line := range wanted {
				if got[i] != line && !oldCodePage(sh.name) {
					t.Errorf("it says %q, want %q", got[i], line)
				}
			}
		})
	}
}

// oldCodePage: Windows PowerShell writes what is no ASCII in the letters of that computer.
func oldCodePage(shell string) bool { return shell == "powershell" }
