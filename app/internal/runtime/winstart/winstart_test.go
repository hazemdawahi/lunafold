package winstart

import (
	"encoding/binary"
	"encoding/xml"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"
)

const program = `C:\Users\Jörg Müller & Co\.lunafold\bin\lunafoldw.exe`

func TestRunValue(t *testing.T) {
	v, err := RunValue(program)
	if want := `"` + program + `" daemon --supervise`; err != nil || v != want {
		t.Fatalf("got %s, %v", v, err)
	}
	// ü is two bytes and one character of Windows, a moon two characters.
	long := func(n int) string {
		start := `C:\ü🌙`
		return start + strings.Repeat("a", n-len(`"`+`C:\`+"123"+`" `+arguments)) // 123: how Windows counts ü and the moon
	}
	if v, err := RunValue(long(260)); err != nil || len(utf16.Encode([]rune(v))) != 260 {
		t.Fatalf("260 characters: %q, %v", v, err)
	}
	if _, err := RunValue(long(261)); err == nil || !strings.Contains(err.Error(), "261") || !strings.Contains(err.Error(), "shorter path") {
		t.Fatalf("261 characters: %v", err)
	}
	for _, bad := range []string{"", `lunafoldw.exe`, `C:lunafoldw.exe`, `C:\a" --evil "\lunafoldw.exe`} {
		if v, err := RunValue(bad); err == nil {
			t.Errorf("%q gave %q", bad, v)
		}
	}
}

func TestTaskXML(t *testing.T) {
	const sid = "S-1-5-21-1-2-3-1001"
	raw := TaskXML(sid, program)
	if raw[0] != 0xff || raw[1] != 0xfe || len(raw)%2 != 0 {
		t.Fatalf("not UTF-16 LE with its mark: % x", raw[:4])
	}
	var units []uint16
	for i := 2; i < len(raw); i += 2 {
		units = append(units, binary.LittleEndian.Uint16(raw[i:]))
	}
	// The decoder takes UTF-8 only.
	text := strings.Replace(string(utf16.Decode(units)), `encoding="UTF-16"`, `encoding="UTF-8"`, 1)
	var task struct {
		XMLName  xml.Name
		Triggers struct {
			Any []struct{ XMLName xml.Name } `xml:",any"`
		}
		Principal struct {
			ID                          string `xml:"id,attr"`
			UserId, LogonType, RunLevel string
		} `xml:"Principals>Principal"`
		Settings struct {
			MultipleInstancesPolicy, DisallowStartIfOnBatteries, StopIfGoingOnBatteries, ExecutionTimeLimit, Priority string
		}
		Actions struct {
			Context string `xml:",attr"`
			Exec    []struct{ Command, Arguments string }
		}
	}
	if err := xml.Unmarshal([]byte(text), &task); err != nil {
		t.Fatal(err)
	}
	if task.XMLName.Space != "http://schemas.microsoft.com/windows/2004/02/mit/task" || len(task.Triggers.Any) != 0 {
		t.Errorf("name %v, triggers %v", task.XMLName, task.Triggers.Any)
	}
	p := task.Principal
	if p.UserId != sid || p.LogonType != "InteractiveToken" || p.RunLevel != "LeastPrivilege" || p.ID != task.Actions.Context {
		t.Errorf("principal %+v, actions for %s", p, task.Actions.Context)
	}
	if s := task.Settings; s.MultipleInstancesPolicy != "Parallel" || s.DisallowStartIfOnBatteries != "false" ||
		s.StopIfGoingOnBatteries != "false" || s.ExecutionTimeLimit != "PT0S" || s.Priority != "4" {
		t.Errorf("settings %+v", s)
	}
	if e := task.Actions.Exec; len(e) != 1 || e[0].Command != program || e[0].Arguments != "daemon --supervise" {
		t.Errorf("actions %+v", e)
	}
}

func TestPath(t *testing.T) {
	const dir = `C:\Users\Jörg Müller\.lunafold\bin`
	expand := func(s string) string { return strings.ReplaceAll(s, "%USERPROFILE%", `C:\Users\Jörg Müller`) }
	long := strings.Repeat(`C:\a folder\of some length;`, 400) + `%USERPROFILE%\go\bin`
	for _, path := range []string{
		"", `C:\Windows`, `%USERPROFILE%\AppData\Local\Microsoft\WindowsApps;`, `;C:\a;;"C:\b;c";C:\A\;c:\a`,
		dir + `2;` + dir + `\sub`, long,
	} {
		with, changed := WithDir(path, dir, expand)
		if !changed || strings.TrimSuffix(with, ";"+path) != dir {
			t.Errorf("%.60q became %.60q", path, with)
		}
		if again, changed := WithDir(with, dir, expand); changed || again != with {
			t.Errorf("a second time changed %.60q", with)
		}
		if back, changed := WithoutDir(with, dir, expand); !changed || back != path {
			t.Errorf("%.60q came back as %.60q", path, back)
		}
		if same, changed := WithoutDir(path, dir, expand); changed || same != path {
			t.Errorf("%.60q lost something: %.60q", path, same)
		}
	}
	for _, entry := range []string{dir, dir + `\`, `"` + dir + `"`, ` ` + dir, strings.ToUpper(dir), strings.ReplaceAll(dir, `\`, "/"),
		`%USERPROFILE%\.lunafold\bin`} {
		path := `C:\Windows;` + entry + `;%X%`
		if with, changed := WithDir(path, dir, expand); changed {
			t.Errorf("%q does not count: %q", entry, with)
		}
		if without, changed := WithoutDir(path, dir, expand); !changed || without != `C:\Windows;%X%` {
			t.Errorf("without %q: %q", entry, without)
		}
	}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o700); err != nil {
		t.Fatal(err)
	}
}

// holds fails unless dir has exactly these files, as name=text.
func holds(t *testing.T, dir string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var have []string
	for _, e := range entries {
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		have = append(have, e.Name()+"="+string(raw))
	}
	if !slices.Equal(have, want) {
		t.Fatalf("the folder has %v, not %v", have, want)
	}
}

func TestRemoveOld(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Jörg Müller")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(dir, "lunafold.exe")
	write(t, program+".old-1", "1")
	write(t, program+".old-2", "2")
	write(t, program+".old-notes", "his") // not ours
	RemoveOld(program)                    // an update was cut between its two renames: the program is not there
	holds(t, dir, "lunafold.exe.old-1=1", "lunafold.exe.old-2=2", "lunafold.exe.old-notes=his")
	write(t, program, "3")
	RemoveOld(program)
	holds(t, dir, "lunafold.exe=3", "lunafold.exe.old-notes=his")
}
