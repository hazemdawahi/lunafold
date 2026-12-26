package profiles

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// Where a program counts, per system (agent-profiles.md §2). The stand-ins are files in a folder that plays the root of the
// computer, and nothing is started, so every system's rules are tried on each.
func TestWhere(t *testing.T) {
	const windows, program, text = "windows", "MZ\x90\x00", "echo Error: the program is not installed"
	npm := "node_modules/@anthropic-ai/claude-code/bin/claude.exe"
	for _, c := range []struct {
		name, system, kind string
		path               string   // folders, "|" between them
		files              []string // executable; "=content" for a stand-in of Windows, "->target" for a link
		want               string
	}{
		{"the first on the PATH", "darwin", "claude", "a|home/.local/bin|usr/local/bin", []string{"home/.local/bin/claude", "usr/local/bin/claude"}, "home/.local/bin/claude"},
		{"npm's link in Homebrew's folder, not followed", "darwin", "gemini", "opt/homebrew/bin", []string{"lib/gemini-cli/bundle/gemini.js", "opt/homebrew/bin/gemini->../../../lib/gemini-cli/bundle/gemini.js"}, "opt/homebrew/bin/gemini"},
		{"not installed", "darwin", "codex", "bin", []string{"bin/claude"}, ""},
		{"where the maker's installer put it", "darwin", "opencode", "usr/bin", []string{"usr/bin/claude", "home/.opencode/bin/opencode"}, "home/.opencode/bin/opencode"},
		{"on the PATH before that", "linux", "opencode", "usr/bin", []string{"usr/bin/opencode", "home/.opencode/bin/opencode"}, "usr/bin/opencode"},
		{"a project's dependency", "darwin", "gemini", "dev/app/node_modules/.bin|usr/bin", []string{"dev/app/node_modules/.bin/gemini", "usr/bin/gemini"}, "usr/bin/gemini"},
		{"a folder that Lunafold syncs", "linux", "gemini", "space/tools/bin|usr/bin", []string{"space/tools/bin/gemini", "usr/bin/gemini"}, "usr/bin/gemini"},
		{"a link into one", "linux", "gemini", "tools|usr/bin", []string{"space/tools/bin/gemini", "tools->space/tools/bin", "usr/bin/gemini"}, "usr/bin/gemini"},
		{"a folder beside one", "linux", "gemini", "space-2/bin", []string{"space/x", "space-2/bin/gemini"}, "space-2/bin/gemini"},
		{"a program that everyone may change", "linux", "gemini", "a|usr/bin", []string{"a/gemini=!w", "usr/bin/gemini"}, "usr/bin/gemini"},
		{"another case of the name", "linux", "codex", "bin", []string{"bin/codex-old"}, ""},
		{"a folder everyone may write", "linux", "opencode", "everyone|home/.opencode/bin", []string{"everyone/opencode", "home/.opencode/bin/opencode"}, "home/.opencode/bin/opencode"},
		{"only in a folder everyone may write", "linux", "opencode", "everyone", []string{"everyone/opencode"}, ""},
		{"a folder, a dead link and a file nobody may run", "linux", "opencode", "a|b|c|d", []string{"a/opencode/x", "b/opencode->gone", "c/opencode=!x", "d/opencode"}, "d/opencode"},
		{"a relative folder and an empty one", "linux", "opencode", "./bin||bin", []string{"bin/opencode"}, "bin/opencode"},
		{"only the Windows build in WSL", "wsl", "gemini", "mnt/c/Users/me/AppData/Roaming/npm", []string{"mnt/c/Users/me/AppData/Roaming/npm/gemini"}, ""},
		{"the Windows build first in WSL", "wsl", "gemini", "mnt/c/npm|mnt/d|usr/bin", []string{"mnt/c/npm/gemini", "mnt/d/gemini", "usr/bin/gemini"}, "usr/bin/gemini"},
		{"a Linux disk in WSL", "wsl", "gemini", "mnt/data/bin", []string{"mnt/data/bin/gemini"}, "mnt/data/bin/gemini"},
		{"a disk of a plain Linux", "linux", "gemini", "mnt/d/bin", []string{"mnt/d/bin/gemini"}, "mnt/d/bin/gemini"},
		{"a program", windows, "claude", "a|b", []string{"b/claude.exe=" + program}, "b/claude.exe"},
		{"a quoted folder", windows, "opencode", `"Program Files"`, []string{"Program Files/opencode.exe=" + program}, "Program Files/opencode.exe"},
		{"npm's text in a program's place", windows, "claude", "a|b", []string{"a/claude.exe=" + text, "b/claude.exe=" + program}, "b/claude.exe"},
		{"the program behind npm's .cmd", windows, "claude", "npm", []string{"npm/claude", "npm/claude.cmd", "npm/" + npm + "=" + program}, "npm/" + npm},
		{"nothing behind npm's .cmd", windows, "claude", "npm", []string{"npm/claude", "npm/claude.cmd", "npm/" + npm + "=" + text}, "npm/claude.cmd"},
		{"npm's .cmd for a script", windows, "gemini", "npm", []string{"npm/gemini", "npm/gemini.cmd", "npm/node_modules/@google/gemini-cli/bundle/gemini.js"}, "npm/gemini.cmd"},
		{"npm's script for other shells alone", windows, "gemini", "npm", []string{"npm/gemini", "npm/gemini.ps1"}, ""},
		{"no rights are read", windows, "opencode", "everyone", []string{"everyone/opencode.exe=" + program}, "everyone/opencode.exe"},
		{"the person's own, by its path", "linux", "ROOT/opt/acme/acme-acp", "bin", []string{"opt/acme/acme-acp", "bin/acme-acp"}, "opt/acme/acme-acp"},
		{"the person's own, gone", "linux", "ROOT/opt/acme/acme-acp", "bin", []string{"bin/acme-acp"}, ""},
		{"the person's own, by its name", "linux", "acme", "bin", []string{"bin/acme"}, "bin/acme"},
		{"the person's own with its ending", windows, "acme.exe", "bin", []string{"bin/acme.exe=" + program}, "bin/acme.exe"},
	} {
		t.Run(c.system+": "+c.name, func(t *testing.T) {
			if runtime.GOOS == windows && c.system != windows {
				t.Skip("Windows keeps no rights and no links to try this with")
			}
			root := t.TempDir()
			t.Chdir(root)
			for _, f := range c.files {
				file, content, _ := strings.Cut(f, "=")
				if link, target, ok := strings.Cut(file, "->"); ok {
					write(t, filepath.Join(root, filepath.Dir(link), ".keep"), "")
					if err := os.Symlink(target, filepath.Join(root, link)); err != nil {
						t.Fatal(err)
					}
					continue
				}
				write(t, filepath.Join(root, file), content)
				if mode, ok := map[string]os.FileMode{"!x": 0o644, "!w": 0o777}[content]; ok {
					if err := os.Chmod(filepath.Join(root, file), mode); err != nil {
						t.Fatal(err)
					}
				}
				if strings.HasPrefix(file, "everyone/") {
					if err := os.Chmod(filepath.Join(root, "everyone"), 0o777); err != nil {
						t.Fatal(err)
					}
				}
			}
			var folders []string
			for _, dir := range strings.Split(c.path, "|") {
				switch name, quoted := strings.CutPrefix(dir, `"`); {
				case quoted:
					dir = `"` + filepath.Join(root, name[:len(name)-1]) + `"`
				case dir != "" && !strings.HasPrefix(dir, "./"):
					dir = filepath.Join(root, dir)
				}
				folders = append(folders, dir)
			}
			s := &Scanner{goos: c.system, path: strings.Join(folders, ":"), home: filepath.Join(root, "home"), spaces: func() []string { return []string{filepath.Join(root, "space")} }}
			switch c.system {
			case windows:
				s.path = strings.Join(folders, ";")
			case "wsl":
				s.goos, s.drives = "linux", regexp.MustCompile("^"+regexp.QuoteMeta(root)+`/mnt/[a-z](/|$)`)
			}
			p, ok := contract.AgentProfileOf(c.kind)
			if !ok {
				p = own(t, strings.Replace(c.kind, "ROOT", filepath.ToSlash(root), 1), "acp")
			}
			want := c.want
			if want != "" {
				want = filepath.Join(root, want)
			}
			if got := s.where(p); got != want {
				t.Errorf("%q, want %q", got, want)
			}
		})
	}
}

// What Lunafold starts by itself on a PC (D-866). TestWhere has the rules that hold for the first look too.
func TestProgram(t *testing.T) {
	const program, text = "MZ\x90\x00", "echo Error: the program is not installed"
	const behind = "node_modules/@anthropic-ai/claude-code/bin/claude.exe"
	for _, c := range []struct {
		name, path string
		files      map[string]string
		want, says string
	}{
		{"the first folder's, its own", "home/.local/bin;npm", map[string]string{"home/.local/bin/claude.exe": program, "npm/" + behind: program}, "home/.local/bin/claude.exe", ""},
		{"the first folder's, npm's", "npm;home/.local/bin", map[string]string{"npm/claude.cmd": text, "npm/" + behind: program, "home/.local/bin/claude.exe": program}, "npm/" + behind, ""},
		{"behind a .cmd that has no program", "npm;b", map[string]string{"npm/claude.cmd": text, "npm/" + behind: text, "b/claude.exe": program}, "b/claude.exe", ""},
		{"the installer's, with its folder not on PATH", "windows", map[string]string{"windows/x": "", "home/.local/bin/claude.exe": program}, "home/.local/bin/claude.exe", ""},
		{"a .cmd alone", "npm", map[string]string{"npm/claude.cmd": text}, "", "npm/claude.cmd"},
		{"a text file with the program's name", "a", map[string]string{"a/claude.exe": text}, "", "claude.exe not found on PATH"},
		{"a folder with the program's name", "a", map[string]string{"a/claude.exe/x": program}, "", "claude.exe not found on PATH"},
		{"a synced folder", "space/bin", map[string]string{"space/bin/claude.exe": program}, "", "claude.exe not found on PATH"},
		{"a project's dependency", "p/node_modules/.bin", map[string]string{"p/node_modules/.bin/claude.exe": program}, "", "claude.exe not found on PATH"},
		{"a relative folder", "./bin;.;", map[string]string{"bin/claude.exe": program, "claude.exe": program}, "", "claude.exe not found on PATH"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			t.Chdir(root)
			for file, content := range c.files {
				write(t, filepath.Join(root, file), content)
			}
			folders := strings.Split(c.path, ";")
			for i, dir := range folders {
				if dir != "" && dir[0] != '.' {
					folders[i] = filepath.Join(root, dir)
				}
			}
			s := &Scanner{goos: "windows", path: strings.Join(folders, ";"), home: filepath.Join(root, "home"), spaces: func() []string { return []string{filepath.Join(root, "space")} }}
			got, err := s.program("claude")
			if c.want != "" {
				if got != filepath.Join(root, c.want) || err != nil {
					t.Errorf("%q, %v, want %q", got, err, c.want)
				}
				return
			}
			if e, ok := errors.AsType[*contract.Error](err); got != "" || !ok || e.Code != contract.CodeAgentStartFailed || !strings.Contains(e.Message, filepath.FromSlash(c.says)) {
				t.Errorf("%q, %v, want an error with %q", got, err, c.says)
			}
		})
	}
	if got, err := Program("nobody", "", nil); got != "" || err == nil {
		t.Errorf("an agent that is not in the list: %q, %v", got, err)
	}
}

func TestScan(t *testing.T) {
	bin := t.TempDir()
	at := func(name string) string { return filepath.Join(bin, name) }
	standIn(t, at("claude"), "echo '2.1.347 (Claude Code)'")
	standIn(t, at("codex"), "echo codex-cli 0.170.9")
	standIn(t, at("opencode"), "echo asked >> "+at("asked")+"; echo opencode v2.6.6")
	standIn(t, at("gemini"), "echo 1.0.0-preview.1")
	standIn(t, at("acme"), "echo asked >> "+at("asked")+"; echo 9.9.9")
	asked := func() int {
		b, _ := os.ReadFile(at("asked"))
		return strings.Count(string(b), "asked")
	}
	clock := fakes.NewClock(time.Unix(1_800_000_000, 0))
	s := NewScanner(bin, noSpaces, clock)
	ps := append(contract.AgentProfiles(), own(t, "acme", "acp"))
	want := []Found{
		{Kind: "claude", Path: at("claude"), Version: "2.1.347"},
		{Kind: "codex", Path: at("codex"), Version: "0.170.9", TooOld: true},
		{Kind: "opencode", Path: at("opencode"), Version: "2.6.6"},
		{Kind: "gemini", Path: at("gemini"), Version: "1.0.0-preview.1", TooNew: true},
		{Kind: "myacme", Path: at("acme")}, // nobody knows what it does with --version
	}
	check := func(when string, asks int) {
		t.Helper()
		if got := s.Scan(t.Context(), ps); !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n%+v, want\n%+v", when, got, want)
		}
		if asked() != asks {
			t.Errorf("%s: asked %d times, want %d", when, asked(), asks)
		}
	}
	check("the first time", 1)
	pass := func(ms int) { clock.Advance(time.Duration(ms) * time.Millisecond) }

	standIn(t, at("opencode"), "echo asked >> "+at("asked")+"; echo opencode v2.10.0")
	if err := os.Remove(at("gemini")); err != nil {
		t.Fatal(err)
	}
	pass(contract.AgentScanMs - 1)
	check("before agentScanMs", 1)
	pass(1)
	want[2].Version = "2.10.0" // newer than the tested one, of the same major version
	want = slices.Delete(want, 3, 4)
	check("after agentScanMs", 2)
	pass(contract.AgentScanMs)
	check("with the same file", 2)

	// Another program for the same kind is looked for at once.
	ps[4] = own(t, "acme2")
	want = want[:3]
	check("after the person's file changed", 2)
}

// A program that does not say its version is not started, and is asked again: behind a version manager's link the program
// changes and the file does not.
func TestScanVersionNotKnown(t *testing.T) {
	bin := t.TempDir()
	says := filepath.Join(bin, "says")
	standIn(t, filepath.Join(bin, "opencode"), ". "+says)
	clock := fakes.NewClock(time.Unix(1_800_000_000, 0))
	s := NewScanner(bin, noSpaces, clock)
	for _, c := range []struct {
		says, version, err string
		tooOld             bool
	}{
		{"exit 127", "", "exit status 127", true},
		{"echo 2.6.6; exit 1", "", "exit status 1", true},
		{"echo hello", "", "it printed no version", true},
		{"echo 2.6.5", "2.6.5", "", true},
		{"echo opencode v2.6.6", "2.6.6", "", false},
	} {
		write(t, says, c.says)
		got := s.Scan(t.Context(), []contract.AgentProfile{shipped(t, "opencode")})
		if len(got) != 1 || got[0].Version != c.version || got[0].TooOld != c.tooOld || got[0].TooNew || (got[0].Err != nil) != (c.err != "") {
			t.Fatalf("%s: %+v", c.says, got)
		}
		if c.err != "" && got[0].Err.Error() != c.err {
			t.Errorf("%s: %v, want %s", c.says, got[0].Err, c.err)
		}
		clock.Advance(contract.AgentScanMs * time.Millisecond)
	}
}

// An agent's short command starts where no project is, since OpenCode's runs the plugins of its folder. A program that nobody
// started gets no token, and nothing of a project on its PATH.
func TestCommandsRunOutsideProjects(t *testing.T) {
	bin := t.TempDir()
	home := homeIn(t, bin)
	standIn(t, filepath.Join(bin, "opencode"), `{ /bin/pwd; echo "$PWD"; echo "$PATH"; echo "$HOME"; echo "${LUNAFOLD_TOKEN-none} ${GITHUB_TOKEN-none}"; } > `+filepath.Join(bin, "saw")+"; echo 2.6.6")
	project := t.TempDir()
	write(t, filepath.Join(project, "node_modules/.bin/node"), "")
	t.Chdir(project)
	t.Setenv("PWD", project)
	t.Setenv("LUNAFOLD_TOKEN", "secret")
	t.Setenv("GITHUB_TOKEN", "secret")
	want := "/\n/\n" + bin + "\n" + bin + "\nnone none\n"
	if got := NewScanner(filepath.Join(project, "node_modules/.bin")+":"+bin, noSpaces, contract.SystemClock).Scan(t.Context(), []contract.AgentProfile{shipped(t, "opencode")}); len(got) != 1 || got[0].Err != nil {
		t.Fatalf("%+v", got)
	}
	if saw, _ := os.ReadFile(filepath.Join(bin, "saw")); string(saw) != want {
		t.Errorf("the version command saw %q, want %q", saw, want)
	}
	standIn(t, filepath.Join(bin, "opencode"), `{ /bin/pwd; echo "$PWD"; } > `+filepath.Join(bin, "saw")+"; echo []")
	if _, err := SignedIn(t.Context(), shipped(t, "opencode"), []string{filepath.Join(bin, "opencode")}, []string{"PWD=" + project, home}); err != nil {
		t.Fatal(err)
	}
	if saw, _ := os.ReadFile(filepath.Join(bin, "saw")); string(saw) != "/\n/\n" {
		t.Errorf("the status command saw %q", saw)
	}
	// A shell mends its PWD itself; other programs take what they get.
	var out bytes.Buffer
	if err := run(t.Context(), []string{"/usr/bin/env"}, []string{home, "PWD=" + project}, &out); err != nil || out.String() != home+"\nPWD=/\n" {
		t.Errorf("a program gets %q, %v", out.String(), err)
	}
}
