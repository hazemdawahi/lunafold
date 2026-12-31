package sync

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsGitConfig(t *testing.T) {
	for p, want := range map[string]bool{".git/config": true, "web/.git/config": true, "web/.git/modules/lib/config": true,
		"web/.git/modules/a/b/modules/c/config": true, ".git/modules/prefs/config": true, "web/.git/modules/crossrefs/lib/config": true,
		"web/.git/refs/heads/config": false, "web/.git/modules/lib/refs/heads/config": false, "web/.git/modules/lib/logs/refs/heads/config": false,
		"web/.git/worktrees/w/modules/lib/config": true, "web/.git/worktrees/w/modules/lib/refs/heads/config": false,
		"web/.git/worktrees/w/config": false, "web/.git/config.worktree": false,
		"web/config": false, "config": false, "web/.git": false, "modules/x/config": false} {
		if got := isGitConfig(p); got != want {
			t.Errorf("%s: %v", p, got)
		}
	}
}

// onMac is what git init writes on a Mac, onPC what it writes on a PC.
const (
	onMac = "[core]\n\trepositoryformatversion = 0\n\tfilemode = true\n\tbare = false\n\tlogallrefupdates = true\n\tignorecase = true\n\tprecomposeunicode = true\n"
	onPC  = "[core]\n\trepositoryformatversion = 0\n\tfilemode = false\n\tbare = false\n\tlogallrefupdates = true\n\tsymlinks = false\n\tignorecase = true\n"
	mine  = "\tfilemode = false\n\tsymlinks = false\n\tignorecase = true\n"
)

// gitConfigs are configs and what a PC makes of them; "" is: it stays.
var gitConfigs = []struct{ what, config, onPC string }{
	{"git init on a Mac", onMac,
		"[core]\n\tsymlinks = false\n\trepositoryformatversion = 0\n\tfilemode = false\n\tbare = false\n\tlogallrefupdates = true\n\tignorecase = true\n\tprecomposeunicode = true\n"},
	{"from a PC", "[core]\n\tbare = false\n[remote \"origin\"]\n\turl = https://git.invalid/x.git\n",
		"[core]\n" + mine + "\tbare = false\n[remote \"origin\"]\n\turl = https://git.invalid/x.git\n"},
	{"a submodule", "[core]\n\tworktree = ../../../lib\n\tfilemode = true\n", "[core]\n\tsymlinks = false\n\tignorecase = true\n\tworktree = ../../../lib\n\tfilemode = false\n"},
	{"odd letters, tabs, comments", "# mine\n[CoRe]; here\n  FileMode\t=  true  # keep\n\n;[core]\n\tsymLinks=true;x\n\tignorecase = \"false\"\n",
		"# mine\n[CoRe]; here\n  FileMode\t=  false  # keep\n\n;[core]\n\tsymLinks=false;x\n\tignorecase = true\n"},
	{"CRLF", "[core]\r\n\tbare = false\r\n[user]\r\n\tname = Ada\r\n",
		"[core]\r\n" + strings.ReplaceAll(mine, "\n", "\r\n") + "\tbare = false\r\n[user]\r\n\tname = Ada\r\n"},
	{"two of [core]", "[core]\n\tfilemode = true\n[user]\n\tname = x\n[core]\n\tfilemode = yes\n",
		"[core]\n\tsymlinks = false\n\tignorecase = true\n\tfilemode = true\n[user]\n\tname = x\n[core]\n\tfilemode = false\n"},
	{"no line break at the end", "[core]", "[core]\n\tfilemode = false\n\tsymlinks = false\n\tignorecase = true"},
	{"a key on the line of [core]", "[core] filemode = true\n\tbare = false\n", "[core] filemode = false\n\tsymlinks = false\n\tignorecase = true\n\tbare = false\n"},
	{"values over two lines", "[core] editor = vi \\\n -n\n\tfilemode = tr\\\nue\n[alias]\n\tl = log \\\n[core]\n",
		"[core] editor = vi \\\n -n\n\tsymlinks = false\n\tignorecase = true\n\tfilemode = false\n[alias]\n\tl = log \\\n[core]\n"},
	{"it ends in such a value", "[core] editor = vi\\\n", "[core] editor = vi\\\n\n" + strings.TrimSuffix(mine, "\n")},
	{"includes and other sections", "[include]\n\tpath = ~/x\n[core \"a]\\\"b\"]\n\tfilemode = 1\n[core.sub]\n\tsymlinks = 1\n[core]\n[lfs]\n\tfilemode = 2\n",
		"[include]\n\tpath = ~/x\n[core \"a]\\\"b\"]\n\tfilemode = 1\n[core.sub]\n\tsymlinks = 1\n[core]\n" + mine + "[lfs]\n\tfilemode = 2\n"},
	{"a byte order mark", "\ufeff[core]\n", "\ufeff[core]\n" + mine},
	{"a name that is not UTF-8", "[user]\n\tname = Andr\xe9\n[core]\n", "[user]\n\tname = Andr\xe9\n[core]\n" + mine},
	{"no [core]", "[user]\n\tname = Ada\n", ""},
	{"[core] ends on its line", "[core] [user]\n\tname = Ada\n", ""},
	{"nothing", "", ""},
}

// notUnderstood are configs that git refuses or never writes.
var notUnderstood = map[string]string{
	"a key without a section": "filemode = true\n[core]\n", "a commit": "3f786850e387550fdab836ed7e6dc881de23001b\n",
	"an open quote": "[core]\n\teditor = \"vi\n", "an open header": "[core\n\tfilemode = true\n", "an open subsection": "[a \"b\n]\n[core]\n",
	"a wrong escape": "[core]\n\teditor = c:\\vi\n", "a backslash at the end": "[core]\n\tfilemode = false\\", "no equals sign": "[core]\n\tfilemode true\n",
	"a key without a value": "[core]\n\tfilemode\n", "an empty value": "[core]\n\tsymlinks = # none\n", "a merge": "[core]\n<<<<<<< HEAD\n",
	"a line break of an old Mac": "[core]\r\tfilemode = true\r", "a zero byte": "[core]\n\x00", "a value that is not UTF-8": "[core]\n\tfilemode = \xff\n",
}

func TestGitOwnKeys(t *testing.T) {
	pc := gitOwnOnWindows(false)
	for _, tc := range gitConfigs {
		if tc.onPC == "" {
			tc.onPC = tc.config
		}
		own, ok := gitOwnOf([]byte(tc.config))
		here := string(withGitOwn([]byte(tc.config), pc))
		if !ok || here != tc.onPC {
			t.Errorf("%s (understood: %v): on the PC\n%q, want\n%q", tc.what, ok, here, tc.onPC)
		}
		if back := string(withGitOwn([]byte(here), own)); back != tc.config {
			t.Errorf("%s: sent as\n%q, stored as\n%q", tc.what, back, tc.config)
		}
		// Only the three change on the PC: what it sends is what is stored.
		if got, _ := gitOwnOf([]byte(here)); got == pc {
			if back := string(withGitOwn(withGitOwn([]byte(here), gitOwnOnWindows(true)), own)); back != tc.config {
				t.Errorf("%s: with links it is sent as %q", tc.what, back)
			}
		}
	}
	for what, config := range notUnderstood {
		if _, ok := gitOwnOf([]byte(config)); ok || string(withGitOwn([]byte(config), pc)) != config || string(withAutocrlf([]byte(config))) != config {
			t.Errorf("%s: understood %v, or changed", what, ok)
		}
	}

	// A repository that began on the PC is sent without the three, a comment of the owner's stays, and so does his edit.
	if got := string(withGitOwn([]byte(onPC), gitOwn{})); got != "[core]\n\trepositoryformatversion = 0\n\tbare = false\n\tlogallrefupdates = true\n" {
		t.Errorf("begun on a PC: %q", got)
	}
	if got := string(withGitOwn([]byte("[core] symlinks = false\n\tfilemode = false \\\n # why\n\tfilemode = false\n\tbare = false"), gitOwn{})); got != "[core] \n\t# why\n\tbare = false" {
		t.Errorf("with a comment: %q", got)
	}
	own, _ := gitOwnOf([]byte(onMac))
	edited := strings.Replace(string(withGitOwn([]byte(onMac), pc)), "bare = false\n", "bare = false\n\teditor = vi\n", 1)
	if got := string(withGitOwn([]byte(edited), own)); got != strings.Replace(onMac, "bare = false\n", "bare = false\n\teditor = vi\n", 1) {
		t.Errorf("edited on the PC: %q", got)
	}
}

func TestWithAutocrlf(t *testing.T) {
	for _, tc := range [][2]string{
		{onMac, strings.Replace(onMac, "[core]\n", "[core]\n\tautocrlf = input\n", 1)},
		{"[core]\r\n\tbare = false\r\n", "[core]\r\n\tautocrlf = input\r\n\tbare = false\r\n"},
		{"[core]\n\tAutoCRLF = true\n", ""}, {"[core]\n[core]\n\tautocrlf = false", ""}, {"[core]\n\tautocrlf\n", ""}, {"[core]\n\tautocrlf =\n", ""},
		{"[user]\n\tname = Ada", "[user]\n\tname = Ada\n[core]\n\tautocrlf = input\n"},
		{"[user]\r\n\tname = Ada\\\r\n", "[user]\r\n\tname = Ada\\\r\n\r\n[core]\r\n\tautocrlf = input\r\n"},
		{"[core \"x\"]\n\tautocrlf = true\n", "[core \"x\"]\n\tautocrlf = true\n[core]\n\tautocrlf = input\n"},
		{"", "[core]\n\tautocrlf = input\n"},
		{"[core]\n\teol = crlf\n", ""}, {"[core]\n\tEOL = \"native\" ; mine\n", ""},
		{"[core]\n\teol = LF\n", "[core]\n\tautocrlf = input\n\teol = LF\n"},
	} {
		want := tc[1]
		if want == "" {
			want = tc[0]
		}
		got := withAutocrlf([]byte(tc[0]))
		if string(got) != want || string(withAutocrlf(got)) != want {
			t.Errorf("%q becomes %q, want %q", tc[0], got, want)
		}
	}
}

// git reads each of these configs as this code does, and what a PC writes too.
func TestGitReadsTheConfigsTheSame(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	file := filepath.Join(t.TempDir(), "config")
	read := func(config string) (map[string]string, error) {
		if err := os.WriteFile(file, []byte(config), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(gitProgram(), "config", "--file", file, "--no-includes", "--null", "--list")
		cmd.Env = append(os.Environ(), "HOME="+filepath.Dir(file), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull)
		out, err := cmd.Output()
		keys := map[string]string{}
		for entry := range strings.SplitSeq(string(out), "\x00") {
			name, value, _ := strings.Cut(entry, "\n")
			keys[name] = value
		}
		return keys, err
	}
	for _, tc := range gitConfigs {
		before, err := read(tc.config)
		if err != nil {
			t.Errorf("%s: git refuses it: %v", tc.what, err)
		}
		own, _ := gitOwnOf([]byte(tc.config))
		for key, want := range map[string]string{"core.filemode": own.FileMode, "core.symlinks": own.Symlinks, "core.ignorecase": own.IgnoreCase} {
			if want = strings.NewReplacer(`"`, "", "\\\n", "").Replace(want); before[key] != want {
				t.Errorf("%s: git reads %s as %q, this code as %q", tc.what, key, before[key], want)
			}
		}
		after, err := read(string(withGitOwn(withAutocrlf([]byte(tc.config)), gitOwnOnWindows(false))))
		if err != nil || after["core.filemode"] != "false" || after["core.symlinks"] != "false" || after["core.ignorecase"] != "true" || after["core.autocrlf"] != "input" {
			t.Errorf("%s: on the PC git reads %q, %v", tc.what, after, err)
		}
		for key, value := range before {
			if !strings.Contains(" core.filemode core.symlinks core.ignorecase ", " "+key+" ") && after[key] != value {
				t.Errorf("%s: %s was %q and is %q", tc.what, key, value, after[key])
			}
		}
	}
	for _, what := range []string{"an open quote", "an open header", "an open subsection", "a wrong escape", "no equals sign", "a merge"} {
		if _, err := read(notUnderstood[what]); err == nil {
			t.Errorf("%s: git takes it", what)
		}
	}
}

func FuzzGitOwnKeys(f *testing.F) {
	for _, tc := range gitConfigs {
		f.Add([]byte(tc.config))
	}
	for _, config := range notUnderstood {
		f.Add([]byte(config))
	}
	f.Fuzz(func(t *testing.T, stored []byte) {
		was := string(stored)
		own, ok := gitOwnOf(stored)
		for _, mine := range []gitOwn{gitOwnOnWindows(false), gitOwnOnWindows(true)} {
			here := withGitOwn(stored, mine)
			got, still := gitOwnOf(here)
			if still != ok || !ok && string(here) != was {
				t.Fatalf("understood %v, then %v: %q", ok, still, here)
			}
			c, _ := readGitConfig(stored)
			_, room := []byte(nil), false
			if ok {
				_, room = c.insert("x", "y")
			}
			if room && got != mine {
				t.Fatalf("on the PC %q has %+v", here, got)
			}
			back := withGitOwn(here, own)
			if string(back) != was || string(withGitOwn(withGitOwn(back, mine), own)) != was {
				t.Fatalf("%q came back as %q", was, back)
			}
			if string(withGitOwn(here, mine)) != string(here) {
				t.Fatalf("a second time it is another: %q", here)
			}
		}
		if with := withAutocrlf(stored); ok {
			c, ok := readGitConfig(with)
			if !ok || len(c.keys) == 0 || string(withAutocrlf(with)) != string(with) {
				t.Fatalf("with autocrlf: %q", with)
			}
		}
		if string(stored) != was {
			t.Fatal("the caller's bytes were changed")
		}
	})
}
