package claude

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestWindowsTmpRoot(t *testing.T) {
	for _, c := range []struct {
		want string
		env  []string
	}{
		{`C:\Users\alice\AppData\Local\Temp\claude`, []string{`Temp=C:\Users\alice\AppData\Local\Temp`, `TMP=C:\other`}},
		{`C:\Users\JOHNSM~1\AppData\Local\Temp\claude`, []string{`TMP=C:\Users\JOHNSM~1\AppData\Local\Temp\`}},
		{`D:\t\claude`, []string{`TEMP=C:\x`, `claude_code_tmpdir=D:/t`}},
		{`C:\x\claude`, []string{`TEMP=C:\x`, `CLAUDE_CODE_TMPDIR=t`}},
		{`C:\Windows\temp\claude`, []string{`SystemRoot=C:\Windows`}},
		{``, nil},
	} {
		if got := WindowsTmpRoot(c.env); got != c.want {
			t.Errorf("%q: got %q, want %q", c.env, got, c.want)
		}
	}
}

func TestFindOnWindows(t *testing.T) {
	const home = `C:\Users\John Smith`
	const local, npm = home + `\.local\bin`, home + `\AppData\Roaming\npm`
	const native, packaged = local + `\claude.exe`, npm + `\node_modules\@anthropic-ai\claude-code\bin\claude.exe`
	const project = `D:\p\node_modules\.bin\..\@anthropic-ai\claude-code\bin\claude.exe`
	for _, c := range []struct {
		name, path string
		programs   []string
		want       string
	}{
		{"the first folder's, its own", local + ";" + npm, []string{packaged, native}, native},
		{"the first folder's, npm's", npm + ";" + local, []string{native, packaged}, packaged},
		{"a project's", `D:\p\node_modules\.bin;` + local, []string{native, project}, project},
		{"behind a name that nothing can open", home + `\AppData\Local\Microsoft\WindowsApps;"` + local + `\"`, []string{native}, native},
		{"the installer's, with its folder not on PATH", `C:\Windows\System32;` + npm, []string{native}, native},
		{"none, or npm's text file in its place", npm + ";" + local, nil, ""},
		{"none in a folder that depends on where a program stands", `;.;bin;\;\bin`, []string{`\claude.exe`, `.\claude.exe`, `bin\claude.exe`, `\bin\claude.exe`}, ""},
	} {
		got, err := FindOnWindows([]string{"Path=" + c.path, "UserProfile=" + home}, func(p string) bool { return slices.Contains(c.programs, p) })
		if got != c.want || (err != nil) != (c.want == "") {
			t.Errorf("%s: got %q, %v, want %q", c.name, got, err, c.want)
		}
	}
	if got, err := FindOnWindows(nil, func(string) bool { return true }); err == nil {
		t.Errorf("without any variable: %q", got)
	}
}

func TestIsWindowsProgram(t *testing.T) {
	dir := t.TempDir()
	for name, c := range map[string]struct {
		data string
		want bool
	}{
		"real.exe": {"MZ\x90\x00", true},
		"text.exe": {"The install script of this package did not run.\n", false},
		"one.exe":  {"M", false},
	} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(c.data), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := IsWindowsProgram(p); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
	if IsWindowsProgram(filepath.Join(dir, "missing.exe")) || IsWindowsProgram(dir) {
		t.Error("a missing file or a folder is a program")
	}
}

func TestWindowsNames(t *testing.T) {
	if got := windowsManagedSettings([]string{`PROGRAMFILES=D:\Programs`}); got != `D:\Programs\ClaudeCode\managed-settings.json` {
		t.Error(got)
	}
	if got := windowsManagedSettings(nil); got != `C:\Program Files\ClaudeCode\managed-settings.json` {
		t.Error(got)
	}
	for p, want := range map[string]bool{
		`C:\Users\John Smith\.lunafold\bin\lunafold.exe`: true, "C:/Users/alice/.lunafold/bin/Lunafold.EXE": true,
		"/Users/alice/.lunafold/bin/lunafold": true, "lunafold": true,
		`C:\x\lunafoldw.exe`: false, `C:\lunafold.exe\claude.exe`: false, "/opt/lunafold/bin/notify": false, "": false,
	} {
		if isLunafoldProgram(p) != want {
			t.Errorf("isLunafoldProgram(%q) = %v", p, !want)
		}
	}
	names := []string{"-work-dev", "c--Users-alice-dev-shop", "C--Users-alice-dev"}
	for want, dir := range map[string]string{
		"C--Users-alice-dev-shop": "c--Users-alice-dev-shop", // typed in VS Code, with a small drive letter
		"C--Users-alice-dev":      "C--Users-alice-dev",
		"C--Users-alice-other":    "C--Users-alice-other",
	} {
		if got := sameProjectDir(names, want); got != dir {
			t.Errorf("%s: got %s, want %s", want, got, dir)
		}
	}
	if got := sameProjectDir([]string{"c--x", "C--x"}, "C--x"); got != "C--x" {
		t.Errorf("the exact name comes first: %s", got)
	}
	env := []string{"anthropic_api_key=old", "PATH=x", "Anthropic_Api_Key=new", "broken"}
	if got := lookupEnvFold(env, "ANTHROPIC_API_KEY"); got != "new" {
		t.Error(got)
	}
	if got := lookupEnvFold(env, "BROKEN"); got != "" {
		t.Error(got)
	}
}
