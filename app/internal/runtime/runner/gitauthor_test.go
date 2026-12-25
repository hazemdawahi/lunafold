//go:build !windows

package runner

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A commit on the server has the name of the computer that was used last, as it is written there; a repository's own setting
// wins, and without an author git says itself what it needs.
func TestCommitsHaveTheOwnersName(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git here")
	}
	dir := t.TempDir()
	run, home, repo := filepath.Join(dir, "run"), filepath.Join(dir, "home"), filepath.Join(dir, "repo")
	manifest, system := filepath.Join(home, "manifest.json"), filepath.Join(dir, "gitconfig")
	lists := filepath.Join(home, "devices")
	writeTestFile(t, system, "[include]\n\tpath = "+filepath.Join(run, gitAuthorFile)+"\n") // the image's /etc/gitconfig
	in := func(args ...string) (string, error) {
		c := exec.Command(git, append([]string{"-C", repo}, args...)...)
		c.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + home, "GIT_CONFIG_SYSTEM=" + system}
		out, err := c.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := in("init", "-q"); err != nil {
		t.Fatal(out, err)
	}
	if out, err := in("config", "user.useConfigOnly", "true"); err != nil { // no name from this Mac's user
		t.Fatal(out, err)
	}
	g := &gitAuthor{dir: run}
	at := time.Now().Add(-time.Hour)
	follow := func(text string) error {
		t.Helper()
		writeTestFile(t, manifest, text)
		at = at.Add(time.Second)
		if err := os.Chtimes(manifest, at, at); err != nil {
			t.Fatal(err)
		}
		return g.follow(manifest, lists)
	}
	commit := func() string {
		t.Helper()
		if out, err := in("commit", "-q", "--allow-empty", "-m", "x"); err != nil {
			return "refused: " + out
		}
		out, err := in("log", "-1", "--format=%an <%ae>, %cn")
		if err != nil {
			t.Fatal(out, err)
		}
		return out
	}
	if err := g.follow(manifest, lists); err != nil || !strings.HasPrefix(commit(), "refused") {
		t.Errorf("without a manifest: %v", err)
	}
	for _, name := range []string{"Ada", `Ada "the \ first" Löve; # one`, ` spaces `, "[user] \\n"} {
		raw, err := contract.Marshal(contract.ToolingManifest{Git: &contract.GitAuthor{Name: name, Email: "ada@example.com"}})
		if err != nil {
			t.Fatal(err)
		}
		if err := follow(string(raw)); err != nil {
			t.Fatal(err)
		}
		want := strings.TrimSpace(name) // git takes the spaces at the ends away itself
		if got := commit(); got != want+" <ada@example.com>, "+want {
			t.Errorf("%q commits as %q", name, got)
		}
	}
	if st, err := os.Stat(filepath.Join(run, gitAuthorFile)); err != nil || st.Mode().Perm() != 0o644 {
		t.Errorf("the agents' user cannot read it: %v %v", st, err)
	}
	if out, err := in("config", "user.name", "Of the project"); err != nil {
		t.Fatal(out, err)
	}
	if got := commit(); !strings.HasPrefix(got, "Of the project <") {
		t.Errorf("the repository's own name does not win: %s", got)
	}
	if err := follow("{ damaged"); err == nil || !strings.HasPrefix(commit(), "Of the project <ada@") {
		t.Errorf("a damaged manifest took the author away: %v", err)
	}
	if err := g.follow(manifest, lists); err != nil {
		t.Errorf("the same damaged manifest is said again: %v", err)
	}
	for _, none := range []string{`{}`, `{"git":{"name":"Ada\nemail = x","email":"a@b"}}`} {
		if err := follow(none); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(filepath.Join(run, gitAuthorFile)); err == nil {
			t.Errorf("%s has an author", none)
		}
	}
	// The lists that each computer has of its own come before the one list: the newest that names an author. A damaged one
	// holds up nobody.
	for id, list := range map[string]string{"dev_a": `{"generatedAt":10,"git":{"name":"Ada","email":"ada@example.com"}}`, "dev_b": `{"generatedAt":20,"git":{"name":"Bea","email":"bea@example.com"}}`,
		"dev_c": `{"generatedAt":30}`, "dev_d": "{ damaged"} {
		writeTestFile(t, filepath.Join(lists, id+".json"), list)
	}
	if err := follow(`{"generatedAt":99,"git":{"name":"Old","email":"old@example.com"}}`); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(run, gitAuthorFile)); err != nil || !strings.Contains(string(got), `name = "Bea"`) {
		t.Errorf("the lists of four computers name %s, %v", got, err)
	}
	if err := os.RemoveAll(lists); err != nil {
		t.Fatal(err)
	}
	// What the agents' user can put in its place is not followed, and nothing waits for it.
	if err := os.Remove(manifest); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(manifest, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := g.follow(manifest, lists); err == nil {
		t.Error("a pipe was read")
	}
	if err := (&gitAuthor{}).follow(manifest, lists); err != nil {
		t.Errorf("a computer: %v", err)
	}
}
