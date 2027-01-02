//go:build !windows

package envfile

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// tree makes a space with these files; a name that ends in "/" is a folder.
func tree(t *testing.T, files map[string]string) (*os.Root, string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range files {
		put(t, dir, name, text)
	}
	space, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { space.Close() })
	return space, dir
}

func put(t *testing.T, dir, name, text string) {
	t.Helper()
	p := filepath.Join(dir, name)
	err := os.MkdirAll(filepath.Dir(p), 0o755)
	if strings.HasSuffix(name, "/") {
		err = os.MkdirAll(p, 0o755)
	} else if err == nil {
		err = os.WriteFile(p, []byte(text), 0o644)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "HOME="+t.TempDir(), "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func find(t *testing.T, space *os.Root, root string) (names []string, left map[string]string, cut bool) {
	t.Helper()
	found, out, _, cut, err := Find(context.Background(), space, root, Look{})
	if err != nil {
		t.Fatalf("find %q: %v", root, err)
	}
	for _, f := range found {
		names = append(names, f.Name)
	}
	left = map[string]string{}
	for _, l := range out {
		left[l.Name] = l.Why
	}
	return names, left, cut
}

// Every case of values.md §4.1 in one project.
func TestFind(t *testing.T) {
	space, dir := tree(t, map[string]string{
		".gitignore":                    "secret-folder/\n",
		".env":                          "OUTER=1\n",
		"shop/.git/HEAD":                "ref: refs/heads/main\n",
		"shop/.git/info/exclude":        "excluded/\n",
		"shop/.git/.env":                "NO=1\n",
		"shop/.gitignore":               ".env\n.env.*\n/dist\nlogs/**\n*.log\n",
		"shop/.lunafoldignore":          ".env.private\n!kept/\nbig/\n",
		"shop/.env":                     "A=1\nB=2\n",
		"shop/.env.local":               "C=3\n",
		"shop/.env.example":             "A=\n",
		"shop/.env.private":             "NO=1\n",
		"shop/upper/.ENV":               "NO=1\n",
		"shop/.dev.vars":                "D=4\n",
		"shop/env":                      "NO=1\n",
		"shop/apps/web/.env.production": "E=5\n",
		"shop/dist/.env":                "NO=1\n",
		"shop/big/.env":                 "NO=1\n",
		"shop/excluded/.env":            "NO=1\n",
		"shop/secret-folder/.env":       "NO=1\n",
		"shop/node_modules/x/.env":      "NO=1\n",
		"shop/.venv/.env":               "NO=1\n",
		"shop/logs/.env":                "F=6\n", // logs/** names what is in the folder, not the folder
		"shop/inner/.git/HEAD":          "x",
		"shop/inner/.env":               "NO=1\n",
		"shop/worktree/.git":            "gitdir: ../.git/worktrees/worktree\n",
		"shop/worktree/.env":            "NO=1\n",
		"shop/envs/.env/":               "",
		"shop/a/large/.env":             strings.Repeat("x", contract.ValueFileMaxBytes+1),
		"shop/a/full/.env":              "X=" + strings.Repeat("x", contract.ValueFileMaxBytes-2),
		"shop/a/binary/.env":            "A=\x00\n",
		"other/.env":                    "NO=1\n",
	})
	why := map[string]string{"a/.env": WhyLink, "a/link/.env": WhyLink, "a/large/.env": WhyTooLarge, "a/binary/.env": WhyNotText, "a/pipe/.env": WhyUnreadable}
	if os.Getuid() != 0 { // root reads every file
		put(t, dir, "shop/a/shut/.env", "A=1\n")
		if err := os.Chmod(filepath.Join(dir, "shop/a/shut/.env"), 0); err != nil {
			t.Fatal(err)
		}
		why["a/shut/.env"] = WhyUnreadable
	}
	for link, to := range map[string]string{"shop/linked": "../other", "shop/a/link/.env": "../../.env", "shop/a/.env": "../../other/.env"} {
		put(t, dir, filepath.Dir(link)+"/", "")
		if err := os.Symlink(to, filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	put(t, dir, "shop/a/pipe/", "")
	if err := syscall.Mkfifo(filepath.Join(dir, "shop/a/pipe/.env"), 0o600); err != nil {
		t.Fatal(err)
	}

	names, left, cut := find(t, space, "shop")
	want := []string{".dev.vars", ".env", ".env.local", "logs/.env", "a/full/.env", "apps/web/.env.production"}
	if !slices.Equal(names, want) || cut {
		t.Errorf("found %q cut %v, want %q", names, cut, want)
	}
	if !maps.Equal(left, why) {
		t.Errorf("left out %q, want %q", left, why)
	}
	if _, _, inner, _, _ := Find(context.Background(), space, "shop", Look{}); !slices.Equal(inner, []string{"shop/inner", "shop/worktree"}) {
		t.Errorf("projects of their own in there: %q", inner)
	}

	// A project's folder that never syncs: no machine has it, and the owner hears it.
	if _, _, _, _, err := Find(context.Background(), space, "shop/dist", Look{}); !errors.Is(err, ErrLeftOut) {
		t.Errorf("a folder that is left out: %v", err)
	}
	if _, _, _, _, err := Find(context.Background(), space, "gone", Look{}); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("no such folder: %v", err)
	}
	if _, _, _, _, err := Find(context.Background(), space, "shop/linked", Look{}); err == nil {
		t.Error("a link was taken for a project's folder")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, _, _, err := Find(ctx, space, "shop", Look{}); !errors.Is(err, context.Canceled) {
		t.Errorf("after a cancel: %v", err)
	}
}

func TestFindStopsAtItsLimits(t *testing.T) {
	files := map[string]string{}
	for i := range contract.ValueFilesPerProjectMax + 2 {
		files[fmt.Sprintf("p/%03d/.env", i)] = "A=1\n"
	}
	space, dir := tree(t, files)
	names, left, _ := find(t, space, "p")
	if len(names) != contract.ValueFilesPerProjectMax || len(left) != 2 || left["050/.env"] != WhyTooMany || left["051/.env"] != WhyTooMany {
		t.Errorf("found %d, left out %q", len(names), left)
	}
	// The upper folders come first, so a folder full of data below does not hide the file beside it.
	defer func(n int) { scanMax = n }(scanMax)
	scanMax = 20
	put(t, dir, "q/web/.env", "A=1\n")
	put(t, dir, "q/.env", "A=1\n")
	put(t, dir, "q/web/empty/", "")
	for i := range scanMax - 5 { // with .env, web, web/.env, web/data and web/empty these are all it may look at
		put(t, dir, fmt.Sprintf("q/web/data/%02d", i), "")
	}
	if names, _, cut := find(t, space, "q"); cut || !slices.Equal(names, []string{".env", "web/.env"}) {
		t.Errorf("at the limit: found %q cut %v", names, cut)
	}
	put(t, dir, "q/web/data/one-more", "")
	if names, _, cut := find(t, space, "q"); !cut || !slices.Equal(names, []string{".env", "web/.env"}) {
		t.Errorf("past the limit: found %q cut %v", names, cut)
	}

	// A list that is cut short may lack the .git of a project inside this one: its file is never this one's.
	for i := range 40 {
		put(t, dir, fmt.Sprintf("r/bank/%02d", i), "")
	}
	put(t, dir, "r/bank/.git/HEAD", "x")
	put(t, dir, "r/bank/.env", "A=1\n")
	for scanMax = 1; scanMax < 45; scanMax++ {
		if names, _, _ := find(t, space, "r"); len(names) > 0 {
			t.Fatalf("with a limit of %d the inner project's file is found: %q", scanMax, names)
		}
	}
}

// A place inside the folder keeps its files: they are named, and nobody reads them for this one.
func TestFindLeavesAPlaceInside(t *testing.T) {
	space, dir := tree(t, map[string]string{"tools/.env": "A=1\n", "tools/sub/.env": "A=1\n", "tools/sub/deep/.env.local": "A=1\n", "tools/other/.env": "A=1\n",
		"tools/lib/.git/HEAD": "x", "tools/lib/.env": "A=1\n", "tools/sub/lib/.git/HEAD": "x", "tools/sub/lib/.env": "A=1\n", "tools/.env.swp": "A=1\n"})
	link := os.Symlink(filepath.Join(dir, "tools/.env"), filepath.Join(dir, "tools/sub/.env.link")) == nil
	found, left, inner, cut, err := Find(t.Context(), space, "tools", Look{Inner: func(folder string) bool { return folder == "tools/sub" }})
	var names []string
	for _, f := range found {
		names = append(names, f.Name)
	}
	want := []Left{{"sub/.env", WhyInner}, {"sub/deep/.env.local", WhyInner}}
	if link {
		want = slices.Insert(want, 1, Left{"sub/.env.link", WhyInner})
	}
	if err != nil || cut || !slices.Equal(names, []string{".env", "other/.env"}) || !slices.Equal(left, want) || !slices.Equal(inner, []string{"tools/lib", "tools/sub/lib"}) {
		t.Errorf("found %q, left out %q, repositories %q, cut %v: %v", names, left, inner, cut, err)
	}
	for i := range contract.ValueFilesPerProjectMax { // and they do not count
		put(t, dir, fmt.Sprintf("tools/sub/%03d/.env", i), "A=1\n")
	}
	if found, _, _, _, err := Find(t.Context(), space, "tools", Look{Inner: func(folder string) bool { return folder == "tools/sub" }}); err != nil || len(found) != 2 {
		t.Errorf("beside a place with many files %d are found: %v", len(found), err)
	}
}

// Past the limit it takes the files that the file sync met, by the same rules, and none of them is missing.
func TestFindGoesByWhatTheFileSyncMet(t *testing.T) {
	files := map[string]string{"p/.env": "A=1\n", "p/z/app/.env": "A=1\n", "p/z/app/.env.local": "A=1\n", "p/.gitignore": "out/\n", "p/z/.lunafoldignore": "named/.env\n",
		"p/out/.env": "A=1\n", "p/z/named/.env": "A=1\n", "p/z/lib/.git/HEAD": "x", "p/z/lib/web/.env": "A=1\n", "p/z/place/.env": "A=1\n", "q/.env": "A=1\n"}
	for i := range 60 {
		files[fmt.Sprintf("p/data/%02d", i)] = ""
	}
	space, dir := tree(t, files)
	know := Look{Inner: func(folder string) bool { return folder == "p/z/place" }, Met: []string{"p/.env", "p/gone/.env", "p/out/.env", "p/z/app/.env", "p/z/app/.env.local", "p/z/gone",
		"p/z/lib/web/.env", "p/z/named/.env", "p/z/place/.env", "q/.env"}}
	all := []string{".env", "z/app/.env", "z/app/.env.local"}
	defer func(n int) { scanMax = n }(scanMax)
	for scanMax = 1; scanMax <= 90; scanMax++ {
		found, left, _, cut, err := Find(t.Context(), space, "p", know)
		var names []string
		for _, f := range found {
			names = append(names, f.Name)
		}
		slices.Sort(names)
		if err != nil || cut || !slices.Equal(names, all) || !slices.Equal(left, []Left{{"z/place/.env", WhyInner}}) {
			t.Fatalf("with a limit of %d: found %q, left out %q, cut %v: %v", scanMax, names, left, cut, err)
		}
	}
	// Without its word the same search says that it did not see everything.
	scanMax = 20
	if names, _, cut := find(t, space, "p"); !cut || slices.Contains(names, "z/app/.env") {
		t.Errorf("without the file sync: %q, cut %v", names, cut)
	}
	if runtime.GOOS != "windows" && os.Getuid() != 0 { // a rule file on the way that cannot be read says nothing about them
		if err := os.Chmod(filepath.Join(dir, "p/z/.lunafoldignore"), 0); err != nil {
			t.Fatal(err)
		}
		if found, _, _, _, err := Find(t.Context(), space, "p", know); err == nil || found != nil {
			t.Errorf("with rules that cannot be read: %d files, %v", len(found), err)
		}
	}
}

func TestProjectRoot(t *testing.T) {
	space, _ := tree(t, map[string]string{"shop/.git/HEAD": "x", "shop/apps/web/a.txt": "", "shop/lib/.git": "gitdir: x\n", "shop/lib/src/": "", "plain/deep/": ""})
	for folder, want := range map[string]string{"shop": "shop", "shop/apps/web": "shop", "shop/lib/src": "shop/lib", "plain/deep": "plain/deep", "": ""} {
		if got, err := ProjectRoot(space, folder); err != nil || got != want {
			t.Errorf("the project of %q is %q %v, want %q", folder, got, err, want)
		}
	}
	if got, err := ProjectRoot(space, "shop/none"); err == nil {
		t.Errorf("a folder that is not there: %q", got)
	}
	whole, _ := tree(t, map[string]string{".git/HEAD": "x", "a/b/": ""})
	if got, err := ProjectRoot(whole, "a/b"); err != nil || got != "" {
		t.Errorf("a space that is one repository: %q %v", got, err)
	}
}

// Names are in NFC and as the disk spells them, whatever the owner typed.
func TestNamesAreSpelledAsTheDiskDoes(t *testing.T) {
	nfd := "Cafe\u0301"
	space, dir := tree(t, map[string]string{nfd + "/U\u0308/.env": "A=1\n", "App/.git/HEAD": "x", "App/.env": "A=1\n"})
	git(t, filepath.Join(dir, nfd), "init", "-q")
	root, err := ProjectRoot(space, nfd)
	if err != nil || root != "Caf\u00e9" {
		t.Fatalf("the project is %q %v", root, err)
	}
	if names, _, _ := find(t, space, root); !slices.Equal(names, []string{"\u00dc/.env"}) {
		t.Errorf("found %q", names)
	}
	git(t, filepath.Join(dir, nfd), "add", "-f", ".")
	if names, left, _ := find(t, space, root); len(names) != 0 || left["\u00dc/.env"] != WhyTracked {
		t.Errorf("a tracked file in a folder in NFD: found %q, left out %q", names, left)
	}
	if _, err := os.Stat(filepath.Join(dir, "app")); err != nil {
		return // a disk that keeps the case
	}
	if root, err := ProjectRoot(space, "app"); err != nil || root != "App" {
		t.Errorf("typed as app: %q %v", root, err)
	}
}

// Real indexes of every version that git writes (D-541): .env.example is tracked, .env is not until somebody adds it.
func TestTracked(t *testing.T) {
	for _, c := range []struct {
		name    string
		format  string
		version string
		setup   []string // one more git command
	}{
		{"version 2", "sha1", "2", nil},
		{"version 3", "sha1", "3", []string{"add", "-N", "later.txt"}},
		{"version 4", "sha1", "4", nil},
		{"version 2 with SHA-256", "sha256", "2", nil},
		{"version 4 with SHA-256", "sha256", "4", nil},
		{"with an untracked cache", "sha1", "2", []string{"update-index", "--force-untracked-cache"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			files := map[string]string{"repo/.env": "A=1\n", "repo/.env.example": "A=\n", "repo/later.txt": "x", "repo/web/.env": "A=1\n", "repo/web/.env.local": "A=1\n"}
			for i := range 200 {
				files[fmt.Sprintf("repo/web/src/part-%d/file%s.ts", i%7, strings.Repeat("x", i%11+i))] = "x"
			}
			space, dir := tree(t, files)
			repo := filepath.Join(dir, "repo")
			git(t, repo, "init", "-q", "--object-format="+c.format)
			if Tracked(space, "repo/.env") {
				t.Error("tracked in a repository without an index")
			}
			git(t, repo, "config", "index.version", map[bool]string{true: "4", false: "2"}[c.version == "4"])
			git(t, repo, "add", ".env.example", "web/src", "web/.env.local")
			if c.setup != nil {
				git(t, repo, c.setup...)
			}
			index, err := os.ReadFile(filepath.Join(repo, ".git/index"))
			if err != nil || fmt.Sprint(index[7]) != c.version {
				t.Fatalf("the index has version %d %v, want %s", index[7], err, c.version)
			}
			// Version 4 keeps only what differs from the name before, so a long path deep in a folder is looked up too.
			deep := fmt.Sprintf("repo/web/src/part-%d/file%s.ts", 50%7, strings.Repeat("x", 50%11+50))
			for file, want := range map[string]bool{"repo/.env": false, "repo/.env.example": true, "repo/web/.env": false, "repo/web/.env.local": true, "repo/web/none/.env": true,
				deep: true, strings.Replace(deep, ".ts", ".js", 1): false} {
				if got := Tracked(space, file); got != want {
					t.Errorf("%s: tracked %v, want %v", file, got, want)
				}
			}
			git(t, repo, "add", "-f", ".env")
			if !Tracked(space, "repo/.env") {
				t.Error("not tracked after git add")
			}
			if names, left, _ := find(t, space, "repo"); !slices.Equal(names, []string{"web/.env"}) || left[".env"] != WhyTracked || left["web/.env.local"] != WhyTracked {
				t.Errorf("found %q, left out %q", names, left)
			}
			git(t, repo, "rm", "-q", "--cached", ".env")
			if Tracked(space, "repo/.env") {
				t.Error("tracked after git rm --cached")
			}
			// Cut anywhere, longer than it says, or odd in between: nobody can tell.
			at := filepath.Join(repo, ".git/index")
			index, _ = os.ReadFile(at)
			odd := slices.Clone(index)
			if c.version != "4" { // which has no zero bytes behind a name
				odd[bytes.Index(odd, []byte(".env.example\x00"))+len(".env.example")+1] = 1
			} else {
				odd = odd[:20]
			}
			for _, bad := range [][]byte{odd, index[:len(index)/2], index[:len(index)-1], index[:13], {}, append(slices.Clone(index), 0), append([]byte("XXXX"), index[4:]...), append([]byte("DIRC\x00\x00\x00\x05"), index[8:]...)} {
				if err := os.WriteFile(at, bad, 0o600); err != nil {
					t.Fatal(err)
				}
				if !Tracked(space, "repo/.env") {
					t.Errorf("an index of %d bytes instead of %d says for certain that .env is not in it", len(bad), len(index))
				}
			}
		})
	}
}

func TestTrackedElsewhere(t *testing.T) {
	space, dir := tree(t, map[string]string{"repo/.env": "A=1\n", "repo/sub/.env": "A=1\n", "repo/a.txt": "x", "plain/.env": "A=1\n"})
	repo := filepath.Join(dir, "repo")
	if Tracked(space, "plain/.env") {
		t.Error("tracked where there is no repository")
	}
	git(t, repo, "init", "-q")
	git(t, repo, "add", "-f", "a.txt", "sub/.env")
	if !Tracked(space, "repo/sub/.env") || Tracked(space, "repo/.env") {
		t.Error("the closest repository above the file does not decide")
	}

	// A worktree has a file .git that names its folder.
	git(t, repo, "commit", "-q", "-m", "x")
	git(t, repo, "worktree", "add", "-q", "../tree")
	put(t, dir, "tree/.env", "A=1\n")
	if !Tracked(space, "tree/sub/.env") || Tracked(space, "tree/.env") {
		t.Error("a worktree inside the space")
	}
	// git names the worktree's folder by its real path, also when the space is reached through a link.
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	linked, err := os.OpenRoot(link)
	if err != nil {
		t.Fatal(err)
	}
	defer linked.Close()
	if !Tracked(linked, "tree/sub/.env") || Tracked(linked, "tree/.env") {
		t.Error("a worktree in a space that is reached through a link")
	}
	outside, _ := tree(t, nil)
	git(t, repo, "worktree", "add", "-q", filepath.Join(outside.Name(), "far"))
	put(t, outside.Name(), "far/.env", "A=1\n")
	if !Tracked(outside, "far/.env") {
		t.Error("a worktree whose repository is outside the space: it cannot be told")
	}

	// A split index keeps entries in another file, a sparse one keeps folders instead of files.
	git(t, repo, "update-index", "--split-index")
	if !Tracked(space, "repo/.env") {
		t.Error("a split index")
	}
	git(t, repo, "update-index", "--no-split-index")
	if Tracked(space, "repo/.env") {
		t.Error("tracked after the split was undone")
	}
	git(t, repo, "sparse-checkout", "set", "--cone", "--sparse-index", "other")
	put(t, dir, "repo/sub/.env", "A=1\n")
	if !Tracked(space, "repo/sub/.env") {
		t.Error("a folder of a sparse index holds the file")
	}

	// What stands at .git or at its index may be anything on a machine; nothing blocks and nothing is followed.
	for name, make := range map[string]func(p string) error{
		"a pipe":      func(p string) error { return syscall.Mkfifo(p, 0o600) },
		"a link":      func(p string) error { return os.Symlink("../repo/.git", p) },
		"other words": func(p string) error { return os.WriteFile(p, []byte("hello"), 0o600) },
		"a path up":   func(p string) error { return os.WriteFile(p, []byte("gitdir: ../../x"), 0o600) },
	} {
		p := filepath.Join(dir, "plain/.git")
		os.RemoveAll(p)
		if err := make(p); err != nil {
			t.Fatal(err)
		}
		if !Tracked(space, "plain/.env") {
			t.Errorf(".git is %s: it cannot be told", name)
		}
	}
	os.RemoveAll(filepath.Join(dir, "plain/.git"))
	put(t, dir, "plain/.git/HEAD", "x")
	if err := syscall.Mkfifo(filepath.Join(dir, "plain/.git/index"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !Tracked(space, "plain/.env") {
		t.Error("the index is a pipe: it cannot be told")
	}
}

// What cannot be told now is an error, so that somebody asks again; what nobody can ever tell is none.
func TestTrackedNow(t *testing.T) {
	space, dir := tree(t, map[string]string{"repo/.env": "A=1\n", "tree/.env": "A=1\n", "tree/.git": "gitdir: ../main/.git/worktrees/tree\n",
		"far/.env": "A=1\n", "far/.git": "gitdir: ../../main/.git/worktrees/far\n"})
	repo := filepath.Join(dir, "repo")
	git(t, repo, "init", "-q")
	git(t, repo, "add", "-f", ".env")
	says := func(what, file string, want, sure bool) {
		t.Helper()
		if is, err := TrackedNow(space, file); is != want || (err == nil) != sure {
			t.Errorf("%s: tracked %v %v, want %v", what, is, err, want)
		}
	}
	says("a worktree whose repository is outside", "far/.env", true, true)
	says("a worktree whose repository is not there yet", "tree/.env", false, false)
	if _, left, _ := find(t, space, "tree"); left[".env"] != WhyUnreadable {
		t.Errorf("meanwhile it is left out as %q", left)
	}
	index, err := os.ReadFile(filepath.Join(repo, ".git/index"))
	if err != nil {
		t.Fatal(err)
	}
	put(t, dir, "main/.git/worktrees/tree/index", string(index))
	says("after it came", "tree/.env", true, true)
	if os.Getuid() == 0 {
		return // root reads everything
	}
	at := filepath.Join(repo, ".git/index")
	for mode, sure := range map[os.FileMode]bool{0: false, 0o600: true} {
		if err := os.Chmod(at, mode); err != nil {
			t.Fatal(err)
		}
		says(fmt.Sprintf("an index of mode %v", mode), "repo/.env", sure, sure)
	}
}

func TestPlaced(t *testing.T) {
	space, dir := tree(t, map[string]string{"plain/web/": "", "Blog/": "", "repo/.git/HEAD": "x", "tree/.git": "gitdir: ../main/.git/worktrees/tree\n",
		"far/.git": "gitdir: ../../main/.git/worktrees/far\n"})
	says := func(root, file string, repository, want bool) {
		t.Helper()
		if is := Placed(space, root, file, repository); is != want {
			t.Errorf("%s of %q, a repository %v: placed %v", file, root, repository, is)
		}
	}
	says("", ".env", false, true)
	says("plain", "web/.env", false, true)
	says("plain", "api/.env", false, false)
	says("none", ".env", false, false)
	says("plain", ".env", true, false) // its .git is still to come
	says("repo", ".env", true, true)
	says("far", ".env", true, true) // nobody waits for what never comes
	says("blog", ".env", false, false)
	says("Blog", ".env", false, true)
	says("tree", ".env", true, false)
	put(t, dir, "main/.git/worktrees/tree/HEAD", "x")
	says("tree", ".env", true, true)
}

// A link that takes a folder's place after the look at it is not followed (values.md §8).
func TestALinkIsNeverFollowed(t *testing.T) {
	space, dir := tree(t, map[string]string{"shop/.env": "SHOP=1\n", "bank/.env": "BANK=1\n"})
	if err := os.Symlink("../bank", filepath.Join(dir, "shop/api")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../bank/.env", filepath.Join(dir, "shop/.env.local")); err != nil {
		t.Fatal(err)
	}
	// These two stay in the folder, where os.Root follows them.
	put(t, dir, "shop/inner/.env", "INNER=1\n")
	if err := os.Symlink("inner", filepath.Join(dir, "shop/web")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("inner/.env", filepath.Join(dir, "shop/.env.web")); err != nil {
		t.Fatal(err)
	}
	shop, err := openPath(space, "shop")
	if err != nil {
		t.Fatal(err)
	}
	defer shop.Close()
	for _, name := range []string{"api", "web"} {
		if d, err := openDir(shop, name); err == nil {
			d.Close()
			t.Errorf("the link %s was opened as a folder", name)
		}
	}
	for _, name := range []string{".env.local", ".env.web"} {
		if f, err := openFile(shop, name); err == nil {
			f.Close()
			t.Errorf("the link %s was opened as a file", name)
		}
	}
	// A pipe in a folder's place does not hold anybody up.
	if err := syscall.Mkfifo(filepath.Join(dir, "shop/pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	opened := make(chan error, 1)
	go func() { _, err := openDir(shop, "pipe"); opened <- err }()
	select {
	case err := <-opened:
		if err == nil {
			t.Error("a pipe was opened as a folder")
		}
	case <-time.After(10 * time.Second):
		t.Error("opening a pipe as a folder waits for somebody to write")
	}
	if names, _, _ := find(t, space, "shop"); !slices.Equal(names, []string{".env", "inner/.env"}) {
		t.Errorf("found %q", names)
	}
}

// An ignore file that cannot be read may name a file with secrets: nothing is found then. A link says nothing.
func TestAnIgnoreFileThatCannotBeRead(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads every file")
	}
	for _, at := range []string{".lunafoldignore", "shop/.lunafoldignore", "shop/.gitignore", "shop/web/.lunafoldignore", "shop/.git/info/exclude"} {
		space, dir := tree(t, map[string]string{"shop/web/.env.live": "KEY=1\n", "shop/.env": "A=1\n", at: "/web\n.env.live\n"})
		if err := os.Chmod(filepath.Join(dir, at), 0); err != nil {
			t.Fatal(err)
		}
		if found, _, _, _, err := Find(context.Background(), space, "shop", Look{}); err == nil || found != nil {
			t.Errorf("%s: found %d files, %v", at, len(found), err)
		}
		for what, put := range map[string]func(name string) error{
			"a link":   func(name string) error { return os.Symlink("..", name) },
			"a folder": func(name string) error { return os.Mkdir(name, 0o755) },
		} {
			if err := os.Remove(filepath.Join(dir, at)); err != nil {
				t.Fatal(err)
			}
			if err := put(filepath.Join(dir, at)); err != nil {
				t.Fatal(err)
			}
			if names, _, _ := find(t, space, "shop"); !slices.Equal(names, []string{".env", "web/.env.live"}) {
				t.Errorf("%s at %s: found %q", what, at, names)
			}
		}
	}
}

// No value is in an error text.
func TestErrorsHoldNoValue(t *testing.T) {
	space, dir := tree(t, map[string]string{"p/.env": "A=topsecret\n", "p/.git": "topsecret"})
	if err := os.Chmod(filepath.Join(dir, "p/.env"), 0); err != nil {
		t.Fatal(err)
	}
	p, _ := openPath(space, "p")
	defer p.Close()
	_, err1 := gitDir(space, p, "p")
	_, _, _, err2 := readFile(p, ".env", 10)
	_, _, err3 := Make([]byte("A=topsecret"), []string{"A=topsecret"}, true)
	for _, err := range []error{err1, err2, err3} {
		if err != nil && strings.Contains(err.Error(), "topsecret") {
			t.Errorf("an error names a value: %v", err)
		}
	}
}

// A folder that the file sync leaves out is on no other machine.
func TestSynced(t *testing.T) {
	space, _ := tree(t, map[string]string{"shop/src/a.py": "x", "shop/node_modules/x/a.js": "x", "shop/.git/HEAD": "x", "shop/my data/a": "x"})
	for folder, want := range map[string]string{"": "", "shop": "shop", "shop/src": "shop/src", "shop/my data": "shop/my data"} {
		if got, err := Synced(space, folder); err != nil || got != want {
			t.Errorf("%q: %q %v", folder, got, err)
		}
	}
	for _, folder := range []string{"shop/node_modules", "shop/node_modules/x"} {
		if _, err := Synced(space, folder); !errors.Is(err, ErrLeftOut) {
			t.Errorf("%q: %v", folder, err)
		}
	}
	if _, err := Synced(space, "../x"); err == nil {
		t.Error("a folder outside")
	}
}
