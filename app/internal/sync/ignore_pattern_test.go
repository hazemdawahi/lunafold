package sync

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// GitIgnores follows git's order: a deeper .gitignore and a later line win, and a folder inside an ignored one is
// ignored whatever its own rules say.
func TestGitIgnores(t *testing.T) {
	root := t.TempDir()
	for p, text := range map[string]string{
		".gitignore":          "node_modules/\n/dist\n# lib\n",
		"kept/.gitignore":     "!node_modules/\n",
		"dist/.gitignore":     "!sub/\n",
		"web/pkg/.gitignore":  "/only-here\n",
		"other/x/placeholder": "",
		"large/.gitignore":    strings.Repeat("#", contract.TrustFileMaxBytes) + "\n!node_modules/\n", // not read here: it could take a rule back
		"no/.gitignore/file":  "",
	} {
		if err := os.MkdirAll(filepath.Join(root, filepath.Dir(p)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, p), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("../../.gitignore", filepath.Join(root, "other", "x", ".gitignore")); err != nil { // git follows none
		t.Fatal(err)
	}
	for rel, want := range map[string]bool{
		"other/x/dist": false, "other/x/node_modules": true, "large/node_modules": false, "no/node_modules": false,
		"node_modules": true, "web/node_modules": true, "kept/node_modules": false, "dist": true, "dist/sub": true,
		"web/dist": false, "lib": false, "web/pkg/only-here": true, "web/only-here": false, "other/x": false,
	} {
		if got := GitIgnores(root, rel); got != want {
			t.Errorf("%s: %v, want %v", rel, got, want)
		}
	}
}

// Git is the judge: what GitIgnores calls ignored, git ignores. Where the two could read a line in two ways, GitIgnores says no.
func TestGitIgnoresNoMoreThanGit(t *testing.T) {
	d := newDataSpace(t)
	d.git("p", "init")
	rows := []struct {
		folder, lines string
		want          bool
	}{
		{"w", "node_modules/", true},
		{"w", "\ufeff/w/node_modules \r\n", true},
		{"w", "/**/node_modules\n!#\n", true},
		{"w", "w/**", true},
		{"w", "[Nn]?de_mod*\n!**/[Pp]ackages/build/*\n!?*.[Cc]ache/\n!**.md\n!src/**/x\n", true},
		{"w", "!node_modules/\nnode_modules//", false},
		{"w", "\ufeff!node_modules\n#\n", false},
		{"w", "node_modules\n!node_modules\x00x", false},
		{"w", "node_modules\n!NODE_Modules/", false},
		{"w", "node_modules/\n!/**/\r", false},
		{"w", "node_modules\n!/w**", false},
		{"w", "node_modules\n!/***/node_modules", false},
		{"w", "node_modules\n![[:alpha:]]ode_modules", false},
		{"w", "node_modules\n![!N]ode_modules", false},
		{"w", "node_modules\n![n-a]ode_modules", false},
		{"w", "node_modules\n!node\\_modules", false},
		{"w", "[a\\-z]ode_modules", false},
		{"w", "[[:n:]ode_modules", false},
		{"w[", "w[", false},
		{"w\\", "w\\", false},
		{"w\\", "w*\n!w\\\\ ", false},
		{"\u00e9", "?", false},
	}
	var asked []string
	for i, r := range rows {
		at := strconv.Itoa(i)
		d.write("p/"+at+"/.gitignore", r.lines)
		d.dir("p/" + at + "/" + r.folder + "/node_modules")
		asked = append(asked, at+"/"+r.folder+"/node_modules")
	}
	cmd := exec.Command("git", "check-ignore", "-z", "--stdin")
	cmd.Dir, cmd.Stdin, cmd.Stderr = d.path("p"), strings.NewReader(strings.Join(asked, "\x00")), os.Stderr
	cmd.Env = append(os.Environ(), "HOME="+d.root, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	git := strings.Split(string(out), "\x00")
	for i, r := range rows {
		if got := GitIgnores(d.path("p"), asked[i]); got != r.want || got && !slices.Contains(git, asked[i]) {
			t.Errorf("%q with %q: %v, want %v; git: %v", asked[i], r.lines, got, r.want, slices.Contains(git, asked[i]))
		}
	}
}
