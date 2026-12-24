//go:build !windows

package trust

import (
	"context"
	"errors"
	"fmt"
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

// folder is a space of its own with the session folder app in it, and its list.
func folder(t *testing.T) (*List, string) {
	t.Helper()
	space, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cwd := filepath.Join(space, "app")
	if err := os.Mkdir(cwd, 0o700); err != nil {
		t.Fatal(err)
	}
	return begin(t, space, cwd), cwd
}

func begin(t *testing.T, space, cwd string) *List {
	t.Helper()
	l, err := New(t.Context(), space, cwd)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func put(t *testing.T, file, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func link(t *testing.T, to, at string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(to, at); err != nil {
		t.Fatal(err)
	}
}

func names(l *List) (out []string) {
	for _, it := range l.Items {
		out = append(out, string(it.Group)+" "+it.Name)
	}
	return out
}

// A link leads where it leads a program that was started in the session folder, whatever folder this process is in. One that
// only that program could follow is an item with the link's name, and nothing is read behind it.
func TestRealFollowsLinksAsAnAgentInTheFolder(t *testing.T) {
	const nothing = "-"
	for name, c := range map[string]struct {
		to   string // where app/x leads
		real string // the file of the space that it is, which holds its own name
		item bool
	}{
		"a file beside it":                      {"tools/s.json", "app/tools/s.json", false},
		"a file of the space":                   {"../other/s.json", "other/s.json", false},
		"over a linked folder and up again":     {"deep/../s.json", "other/s.json", false},
		"the program's own folder":              {"/proc/self/cwd/tools/s.json", "app/tools/s.json", false},
		"up from a link that the system has":    {"/proc/net/../cwd/tools/s.json", "app/tools/s.json", false},
		"up from what it has in the system":     {"/proc/self/task/../net/../cwd/../other/s.json", "other/s.json", false},
		"by way of a link into its folder":      {"way/s.json", "app/tools/s.json", false},
		"another process's folder":              {"/proc/1/cwd/tools/s.json", nothing, true},
		"another process's root":                {"/proc/1/root/etc/passwd", nothing, true},
		"a thread by its number":                {"/proc/self/task/1/cwd/tools/s.json", nothing, true},
		"its thread":                            {"/proc/thread-self/cwd/tools/s.json", nothing, true},
		"up from its thread":                    {"/proc/thread-self/../../cwd/tools/s.json", nothing, true},
		"a file it has open":                    {"/proc/self/fd/11", nothing, true},
		"the same, by its other name":           {"/dev/fd/11", nothing, true},
		"the same on a disk that ignores case":  {"/DEV/Fd/11", nothing, true},
		"by way of a link into another process": {"away/s.json", nothing, true},
		"nothing":                               {"gone/s.json", nothing, false},
		"a circle":                              {"ring", nothing, false},
		"a chain that no system follows":        {"chain/300", nothing, false},
		"its output":                            {"/dev/stdout", "", false}, // whatever that is, it is no file of the folder
		"its input":                             {"/proc/self/fd/0", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			if strings.HasPrefix(c.to, "/proc/net") && runtime.GOOS != "linux" {
				t.Skip("only Linux has this link")
			}
			l, cwd := folder(t)
			put(t, filepath.Join(cwd, "tools", "s.json"), "app/tools/s.json")
			put(t, filepath.Join(l.Space, "other", "s.json"), "other/s.json")
			put(t, filepath.Join(l.Space, "other", "deep", "x"), "x")
			link(t, "../other/deep", filepath.Join(cwd, "deep"))
			link(t, "/proc/self/cwd/tools", filepath.Join(cwd, "way"))
			link(t, "/proc/1/cwd/tools", filepath.Join(cwd, "away"))
			link(t, "ring", filepath.Join(cwd, "ring"))
			link(t, "../tools/s.json", filepath.Join(cwd, "chain", "0"))
			for i := range 300 {
				link(t, fmt.Sprint(i), filepath.Join(cwd, "chain", fmt.Sprint(i+1)))
			}
			x := filepath.Join(cwd, "x")
			link(t, c.to, x)
			data, whole := l.Read(x)
			if got := names(l); c.item != (len(got) > 0) || c.item && got[0] != "helpers x" && got[0] != "helpers away" {
				t.Errorf("items %q", got)
			}
			if c.real == "" {
				return
			}
			if want := strings.Trim(c.real, nothing); !whole || string(data) != want {
				t.Errorf("it holds %q, not %q", data, want)
			}
			if c.item || runtime.GOOS != "linux" && (strings.HasPrefix(c.to, "/proc") || c.to == "way/s.json") {
				return
			}
			cat := exec.Command("cat", "x")
			cat.Dir = cwd
			if out, err := cat.Output(); (err == nil) != (c.real != nothing) || err == nil && string(out) != c.real {
				t.Errorf("a program in the folder reads %q (%v) there", out, err)
			}
		})
	}
	// The longest chains that a system still follows (40 links on Linux, 32 on macOS) are followed, and the item of a link says
	// where it leads.
	l, cwd := folder(t)
	put(t, filepath.Join(cwd, "0"), "end")
	for i := range 40 {
		link(t, fmt.Sprint(i), filepath.Join(cwd, fmt.Sprint(i+1)))
	}
	if data, _ := l.Read(filepath.Join(cwd, "40")); string(data) != "end" {
		t.Errorf("behind 40 links: %q", data)
	}
	link(t, "/proc/7/cwd/a", filepath.Join(cwd, "away"))
	link(t, "/proc/7/cwd/b", filepath.Join(l.Space, "b", "app", "away"))
	l.Real(filepath.Join(cwd, "away"))
	other := begin(t, filepath.Join(l.Space, "b"), filepath.Join(l.Space, "b", "app"))
	if other.Real(filepath.Join(other.Cwd, "away")); len(l.Items) != 1 || len(other.Items) != 1 || l.Items[0].Digest == other.Items[0].Digest {
		t.Errorf("a link that leads elsewhere now is the same item: %+v, %+v", l.Items, other.Items)
	}
}

// A real path can be too long for one call although links lead there in short steps. The list says that it did not read it.
func TestAPathTooLongForOneCallIsAnItem(t *testing.T) {
	l, cwd := folder(t)
	const steps = 6 // of 800 bytes each: Linux takes 4,096 bytes and 40 links, macOS 1,024 and 32
	part := strings.Repeat("d", 200)
	step := filepath.Join(part, part, part, part)
	t.Chdir(cwd)
	for range steps {
		link(t, step, "on")
		if err := errors.Join(os.MkdirAll(step, 0o700), os.Chdir(step)); err != nil {
			t.Fatal(err)
		}
	}
	link(t, filepath.Join(cwd, "0"), "back")
	if err := os.WriteFile("c.md", []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(cwd, "0", "c.md"), "y")
	deep := filepath.Join(cwd, strings.Repeat("on"+string(filepath.Separator), steps))
	for _, p := range []string{deep, deep + "/back", deep + "/back/../0"} {
		if _, err := os.ReadFile(p + "/c.md"); err != nil {
			t.Errorf("the system does not open %s either: %v", p, err)
		}
		tree, read := begin(t, l.Space, cwd), begin(t, l.Space, cwd)
		tree.Tree(p, func(string, string) {})
		read.Read(p + "/c.md")
		for _, l := range []*List{tree, read} {
			if ft, err := l.Done(false); err != nil || len(ft.Items) != 1 || ft.Items[0].Name != Unread {
				t.Errorf("%s: %+v, %v", p, ft.Items, err)
			}
		}
	}
}

// The value of a large file is a digest of all of it, as long as the files of one list stay below the limit. The list says so
// when it goes past that, and the item has the size and the time of each file.
func TestReadCoversWholeFiles(t *testing.T) {
	l, cwd := folder(t)
	big, small, late := filepath.Join(cwd, "big"), filepath.Join(cwd, "small"), filepath.Join(cwd, "late")
	text := strings.Repeat("a", 3*contract.TrustFileMaxBytes)
	put(t, big, text+"x")
	first, whole := l.Read(big)
	if whole || !strings.HasPrefix(string(first), fmt.Sprintf("%d bytes, ", len(text)+1)) {
		t.Fatalf("a large file is %q, whole %v", first, whole)
	}
	put(t, big, text+"y")
	if again, _ := l.Read(big); string(again) == string(first) {
		t.Error("the last byte of a large file changed, its value did not")
	}
	put(t, small, strings.Repeat("a", contract.TrustFileMaxBytes))
	if data, whole := l.Read(small); !whole || len(data) != contract.TrustFileMaxBytes {
		t.Errorf("a file of the size that is read: %d bytes, whole %v", len(data), whole)
	}
	l.left = 10 // the files read before stay free: many folders can link to the same ones
	if _, whole := l.Read(small); !whole {
		t.Error("a file that was read counts twice")
	}
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	past := func(text string, at time.Time) contract.TrustItem {
		put(t, late, text)
		if err := os.Chtimes(late, at, at); err != nil {
			t.Fatal(err)
		}
		l := begin(t, l.Space, cwd)
		l.left = 10
		if data, whole := l.Read(late); whole || string(data) != "not read" {
			t.Errorf("a file past the limit was read: %q", data)
		}
		ft, err := l.Done(false)
		if err != nil || len(ft.Items) != 1 || ft.Items[0].Name != "files that Lunafold did not read" {
			t.Fatalf("a list past the limit: %+v, %v", ft, err)
		}
		return ft.Items[0]
	}
	one := past("eleven byte", at)
	if one != past("eleven byte", at.Add(300*time.Microsecond)) { // the sync keeps milliseconds
		t.Error("the item of a file past the limit is another one on the next device")
	}
	if one != past("eleven byte", at) || one == past("twelve bytes", at) || one == past("eleven byte", at.Add(time.Second)) {
		t.Error("the item of a file past the limit is another one with nothing changed, or the same with another size or time")
	}
	for name, want := range map[string]string{"pipe": "a pipe", "zero": "not a regular file"} {
		p := filepath.Join(cwd, name)
		if name == "zero" {
			link(t, "/dev/zero", p)
		} else if err := syscall.Mkfifo(p, 0o600); err != nil {
			t.Fatal(err)
		}
		if data, whole := l.Read(p); whole || string(data) != want {
			t.Errorf("%s: %q, whole %v", name, data, whole)
		}
	}
	if data, whole := l.Read(cwd); data != nil || !whole {
		t.Errorf("a folder: %q, %v", data, whole)
	}
	if _, err := l.Done(false); err != nil {
		t.Error(err)
	}
}

// The owner's yes to a small file is none to a large one or a pipe that comes later, whatever the small one says. What a list
// says of a device stays as it was before D-888.
func TestNoFileHasTheDigestOfAnotherKind(t *testing.T) {
	digest := func(make func(file string)) string {
		l, cwd := folder(t)
		file := filepath.Join(cwd, "s.json")
		make(file)
		data, whole := l.Read(file)
		l.AddFile(contract.TrustHelpers, cwd, "s.json", data, whole)
		return l.Items[0].Digest
	}
	large := strings.Repeat("a", contract.TrustFileMaxBytes+1)
	for name, c := range map[string]struct {
		later func(file string)
		text  string
	}{
		"a large file": {func(file string) { put(t, file, large) }, fmt.Sprintf("%d bytes, %s", len(large), contract.SHA256Hex([]byte(large)))},
		"a pipe": {func(file string) {
			if err := syscall.Mkfifo(file, 0o600); err != nil {
				t.Fatal(err)
			}
		}, "a pipe"},
	} {
		later := digest(c.later)
		if later != digest(c.later) || later == digest(func(file string) { put(t, file, c.text) }) {
			t.Errorf("%s has another digest each time, or the one of a file that says %q", name, c.text)
		}
	}
	if got := digest(func(file string) { link(t, "/dev/null", file) }); got != contract.TrustDigest(contract.TrustHelpers, "app", "s.json", "not a regular file") {
		t.Errorf("a device has the digest %s", got)
	}
}

// A folder that the agent may enter and not list opens by its names all the same, so the list says that it did not read it.
func TestAFolderThatCannotBeListedIsAnItem(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root lists every folder")
	}
	l, cwd := folder(t)
	for name, mode := range map[string]os.FileMode{"enter": 0o300, "closed": 0} {
		dir := filepath.Join(cwd, name)
		put(t, filepath.Join(dir, "x"), "x")
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
		l.ReadDir(dir)
	}
	if want := []string{"app/enter"}; !slices.Equal(l.unread, want) {
		t.Errorf("unread %q, want %q", l.unread, want)
	}
}

// Past the entries that a list reads, every file still counts by its name, size and time, and a folder without end fails the
// list.
func TestTreeCoversEveryName(t *testing.T) {
	l, cwd := folder(t)
	dir := filepath.Join(cwd, "commands")
	for i := range 8 {
		put(t, filepath.Join(dir, fmt.Sprintf("c%d.md", i)), "hi")
	}
	link(t, "..", filepath.Join(dir, "c8")) // read once
	tree := func(entries int) (files []string, rest string) {
		l := begin(t, l.Space, cwd)
		l.MaxEntries = entries
		rest = l.Tree(dir, func(rel, file string) {
			if data, _ := l.Read(file); string(data) != "hi" {
				t.Errorf("%s holds %q", file, data)
			}
			files = append(files, rel)
		})
		if _, err := l.Done(false); err != nil {
			t.Fatal(err)
		}
		return files, rest
	}
	all := []string{"c0.md", "c1.md", "c2.md", "c3.md", "c4.md", "c5.md", "c6.md", "c7.md"}
	if files, rest := tree(10); !slices.Equal(files, all) || rest != "" { // the link, and commands in the folder that it leads to
		t.Fatalf("files %q, rest %q", files, rest)
	}
	files, rest := tree(5)
	if !slices.Equal(files, all[:5]) || rest == "" {
		t.Fatalf("past the limit: files %q, rest %q", files, rest)
	}
	last := filepath.Join(dir, "c7.md")
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(last, at, at); err != nil {
		t.Fatal(err)
	}
	if _, before := tree(5); os.Chtimes(last, at.Add(300*time.Microsecond), at.Add(300*time.Microsecond)) != nil || before == rest {
		t.Fatal("the time of a file past the limit does not count")
	} else if _, rest = tree(5); rest != before { // the sync keeps milliseconds
		t.Error("the files past the limit are others on the next device")
	}
	at = at.Add(time.Second)
	for _, step := range []struct {
		name   string
		change func() error
	}{
		{"another time", func() error { return os.Chtimes(last, at, at) }},
		{"another size", func() error { return errors.Join(os.WriteFile(last, []byte("hi!"), 0o600), os.Chtimes(last, at, at)) }},
		{"another name", func() error { return os.Rename(last, filepath.Join(dir, "c7x.md")) }},
		{"one more", func() error { return os.WriteFile(filepath.Join(dir, "d", "e.md"), []byte("hi"), 0o600) }},
	} {
		if err := errors.Join(os.MkdirAll(filepath.Join(dir, "d"), 0o700), step.change()); err != nil {
			t.Fatal(err)
		}
		_, now := tree(5)
		if now == rest {
			t.Errorf("%s past the limit changed nothing", step.name)
		}
		rest = now
	}
	l.MaxEntries = 3
	l.Tree(dir, func(string, string) {})
	if _, err := l.Done(false); !contract.IsCode(err, contract.CodeCreateFailed) {
		t.Errorf("three times the limit: %v", err)
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if l, _ := New(ended, l.Space, cwd); !l.Ended() {
		t.Error("the list goes on after its time")
	} else if _, err := l.Done(false); err == nil {
		t.Error("a list that ended early counts as whole")
	}
}

// The look for a repository goes on past a .git that git does not take, and names it, since an agent may end there.
func TestReposGoOnWhereGitDoes(t *testing.T) {
	const head = "ref: refs/heads/main\n"
	for name, c := range map[string]struct {
		files map[string]string // in app/.git, "" itself; a name with a slash at its end is a folder, "!" one its owner may not open
		ends  bool              // the look ends at app
		git   string            // what git says; "": it fails, "?": the list cannot be sure, or versions of git differ
	}{
		"a repository":                       {map[string]string{"HEAD": head, "objects/": "", "refs/": ""}, true, "app"},
		"one at a commit":                    {map[string]string{"HEAD": strings.Repeat("0aF1", 10) + "\n", "objects/": "", "refs/": ""}, true, "app"},
		"the .git file of a submodule":       {map[string]string{"": "gitdir: ../.git/modules/app\n"}, true, "app"},
		"the .git file of a linked worktree": {map[string]string{"": "gitdir: ../.git/worktrees/app\n"}, true, "app"},
		"an empty folder":                    {map[string]string{"hooks/": ""}, false, "."},
		"a HEAD alone":                       {map[string]string{"HEAD": head}, false, "."},
		"no refs":                            {map[string]string{"HEAD": head, "objects/": ""}, false, "."},
		"no objects":                         {map[string]string{"HEAD": head, "refs/": ""}, false, "."},
		"a HEAD that names nothing":          {map[string]string{"HEAD": "main\n", "objects/": "", "refs/": ""}, false, "."},
		"a HEAD with another kind of space":  {map[string]string{"HEAD": "ref:\frefs/heads/main\n", "objects/": "", "refs/": ""}, false, "."},
		"a HEAD that is a link into refs":    {map[string]string{"HEAD": "->refs/heads/main", "objects/": "", "refs/": ""}, true, "app"},
		"one that only nearly is":            {map[string]string{"HEAD": "-> refs/heads/main", "objects/": "", "refs/": ""}, false, "."},
		"an empty commondir":                 {map[string]string{"HEAD": head, "objects/": "", "refs/": "", "commondir": ""}, false, ""},
		"a .git file with no space":          {map[string]string{"": "gitdir:../.git/modules/app\n"}, true, ""},
		"a linked HEAD":                      {map[string]string{"HEAD": "->../../HEAD", "objects/": "", "refs/": ""}, false, "."},
		"a .git file that leads nowhere":     {map[string]string{"": "gitdir: gone\n"}, true, ""},
		"a .git file with no pointer":        {map[string]string{"": "../.git\n"}, true, ""},
		"an empty .git file":                 {map[string]string{"": ""}, true, ""},
		"a HEAD behind more than git reads":  {map[string]string{"HEAD": "ref:" + strings.Repeat(" ", 300) + "refs/heads/main\n", "objects/": "", "refs/": ""}, false, "."},
		"a link to a repository":             {map[string]string{"": "->../.git"}, true, "app"},
		"one up from a missing folder":       {map[string]string{"": "->nowhere/../../.git"}, false, "?"},
		"one behind too many links":          {map[string]string{"": "->chain/45"}, false, "?"},
		"objects behind too many links":      {map[string]string{"HEAD": head, "objects": "->../chain/45", "refs/": ""}, false, "."},
		"a circle":                           {map[string]string{"": "->.git"}, false, "?"},
		"a link into a process":              {map[string]string{"": "->/proc/7/cwd/.git"}, false, "?"},
		"one that nobody may enter":          {map[string]string{"HEAD": head, "objects/": "", "refs/": "", "/": "!"}, false, "."},
		"a HEAD that nobody may read":        {map[string]string{"HEAD": "!" + head, "objects/": "", "refs/": ""}, false, "."},
		"objects that nobody may enter":      {map[string]string{"HEAD": head, "objects/": "!", "refs/": ""}, false, "."},
	} {
		t.Run(name, func(t *testing.T) {
			l, cwd := folder(t)
			put(t, filepath.Join(l.Space, "HEAD"), head)
			for _, git := range []string{".git", ".git/modules/app"} {
				put(t, filepath.Join(l.Space, git, "HEAD"), head)
				for _, d := range []string{"objects", "refs"} {
					if err := os.MkdirAll(filepath.Join(l.Space, git, d), 0o700); err != nil {
						t.Fatal(err)
					}
				}
			}
			for f, text := range map[string]string{"HEAD": head, "commondir": "../..\n", "gitdir": filepath.Join(cwd, ".git") + "\n"} {
				put(t, filepath.Join(l.Space, ".git", "worktrees", "app", f), text)
			}
			link(t, "../../.git", filepath.Join(cwd, "chain", "0"))
			for i := range 45 {
				link(t, fmt.Sprint(i), filepath.Join(cwd, "chain", fmt.Sprint(i+1)))
			}
			var closed []string
			for f, text := range c.files {
				p := filepath.Join(cwd, ".git", f)
				text, shut := strings.CutPrefix(text, "!")
				if shut {
					closed = append(closed, p)
				}
				if to, isLink := strings.CutPrefix(text, "->"); isLink {
					link(t, to, p)
				} else if strings.HasSuffix(f, "/") {
					put(t, filepath.Join(p, "x"), "")
				} else {
					put(t, p, text)
				}
			}
			if closed != nil && os.Geteuid() == 0 {
				t.Skip("no folder is closed to root, whose list is made as the agent's user (As)")
			}
			for _, p := range closed {
				if err := os.Chmod(p, 0); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(p, 0o700) })
			}
			sub := filepath.Join(cwd, "sub")
			if err := os.Mkdir(sub, 0o700); err != nil {
				t.Fatal(err)
			}
			repos, git := l.Repos(sub)
			var roots []string
			for _, r := range repos {
				roots = append(roots, rel(l.Space, r.Root))
			}
			want, top := []string{"app", "."}, "."
			if c.ends {
				want, top = []string{"app"}, "app"
			}
			if !slices.Equal(roots, want) || git == nil || rel(l.Space, git.Root) != top || (git.Git == "") != (c.git == "" || c.git == "?") {
				t.Errorf("the look ends with %q at %+v", roots, git)
			}
			if _, err := exec.LookPath("git"); err != nil {
				t.Skip("no git to compare with")
			}
			cmd := exec.Command("git", "-C", sub, "rev-parse", "--show-toplevel")
			cmd.Env = append(os.Environ(), "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=safe.directory", "GIT_CONFIG_VALUE_0=*")
			said, err := cmd.Output()
			if says := rel(l.Space, strings.TrimSpace(string(said))); c.git != "?" && (err == nil && says != c.git || err != nil && c.git != "") {
				t.Errorf("git says %q (%v), not %q", says, err, c.git)
			}
		})
	}
	// With no repository above, the .git that git does not take is named still.
	l, cwd := folder(t)
	if err := os.Mkdir(filepath.Join(cwd, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if repos, git := l.Repos(cwd); len(repos) != 1 || git != nil {
		t.Errorf("outside a repository: %+v, %+v", repos, git)
	}
	// In a folder that is a bare repository itself, as plain files can make one, git has no work tree and fails, though a .git
	// stands above. It fails at a pipe too, in newer versions. Older ones go past it, as Claude Code does.
	sub, up := filepath.Join(cwd, "sub"), filepath.Join(l.Space, ".git")
	for _, f := range []string{up + "/HEAD", sub + "/HEAD"} {
		put(t, f, head)
		put(t, filepath.Dir(f)+"/objects/x", "")
		put(t, filepath.Dir(f)+"/refs/x", "")
	}
	look := func(dir, want string, n int) {
		t.Helper()
		if repos, git := l.Repos(dir); len(repos) != n || git == nil || git.Root != l.Space || git.Git != want {
			t.Errorf("above %s: %+v, %+v", dir, repos, git)
		}
	}
	look(cwd, up, 2)
	look(sub, "", 2)
	if err := errors.Join(os.Remove(filepath.Join(cwd, ".git")), syscall.Mkfifo(filepath.Join(cwd, ".git"), 0o600)); err != nil {
		t.Fatal(err)
	}
	look(cwd, "", 1)
}

// What hides something else is there only for every program: not past what the system follows, nor by a link that Claude Code
// takes for one to another computer, or cannot read. A list reads what is there all the same.
func TestFindsWhatEveryProgramFinds(t *testing.T) {
	l, cwd := folder(t)
	put(t, filepath.Join(cwd, "there", "x"), "")
	put(t, filepath.Join(cwd, `\\there`, "x"), "")
	_ = os.Mkdir(filepath.Join(cwd, "caf\xe9"), 0o700) // a Mac's disk takes no such name
	at := filepath.Join(cwd, "link")
	for to, want := range map[string]bool{
		"there": true, cwd + "/there": true, "./there/../there": true, "nowhere/../there": false, "/" + cwd + "/there": false, `\\there`: false, "caf\xe9": false, "gone": false,
	} {
		link(t, to, at)
		if got := l.Finds(at); got != want {
			t.Errorf("a link to %q: %v", to, got)
		}
		if to != "gone" && to != "caf\xe9" && l.Stat(at) == nil {
			t.Errorf("a link to %q is nothing for the list", to)
		}
		if err := os.Remove(at); err != nil {
			t.Fatal(err)
		}
	}
}

// The main checkout of a worktree is the one that Claude Code finds, which reads git's files more freely than git does. A bare
// repository's folder stands for one. A .git file that names a repository which does not point back stands for itself.
func TestReposNameTheMainCheckoutAsClaudeCodeDoes(t *testing.T) {
	const head = "ref: refs/heads/main\n"
	for name, c := range map[string]struct {
		git, common, back string // the .git file, and the commondir and gitdir of the entry that it names
		main, bare        string
	}{
		"as git writes them":       {"gitdir: ENTRY\n", "../..\n", "ROOT/.git\n", "main", ""},
		"no space":                 {"gitdir:ENTRY", "../..\n", "ROOT/.git\n", "main", ""},
		"blanks and a mark":        {"\ufeff gitdir:\t\u00a0ENTRY \n", " ../..\n", "\tROOT/.git \n", "main", ""},
		"back by a link":           {"gitdir: ENTRY\n", "../..\n", "SPACE/door/.git\n", "main", ""},
		"back to another folder":   {"gitdir: ENTRY\n", "../..\n", "SPACE/other/.git\n", "app", ""},
		"back to nothing":          {"gitdir: ENTRY\n", "../..\n", "", "app", ""},
		"an entry of another one":  {"gitdir: ENTRY\n", "../../../other/.git\n", "ROOT/.git\n", "app", ""},
		"no worktree's":            {"gitdir: SPACE/main/.git\n", "../..\n", "ROOT/.git\n", "app", ""},
		"of a bare repository":     {"gitdir: SPACE/bare/worktrees/app\n", "../..\n", "ROOT/.git\n", "app", "bare"},
		"one that holds a .git":    {"gitdir: SPACE/full/worktrees/app\n", "../..\n", "ROOT/.git\n", "app", ""},
		"its worktrees are a link": {"gitdir: SPACE/moved/.git/worktrees/app\n", "../..\n", "ROOT/.git\n", "moved", ""},
	} {
		t.Run(name, func(t *testing.T) {
			l, cwd := folder(t)
			say := strings.NewReplacer("ENTRY", filepath.Join(l.Space, "main", ".git", "worktrees", "app"), "ROOT", cwd, "SPACE", l.Space)
			for _, dir := range []string{"main/.git", "bare", "full", "full/.git", "moved/.git"} {
				for f, text := range map[string]string{"HEAD": head, "objects/x": "", "refs/x": ""} {
					put(t, filepath.Join(l.Space, dir, f), text)
				}
				entry := filepath.Join(l.Space, dir, "worktrees", "app")
				if dir == "moved/.git" {
					entry = filepath.Join(l.Space, "entries", "app")
					link(t, "../../entries", filepath.Join(l.Space, dir, "worktrees"))
				}
				for f, text := range map[string]string{"HEAD": head, "commondir": c.common, "gitdir": c.back} {
					put(t, filepath.Join(entry, f), say.Replace(text))
				}
			}
			link(t, "app", filepath.Join(l.Space, "door"))
			put(t, filepath.Join(cwd, ".git"), say.Replace(c.git))
			repos, _ := l.Repos(cwd)
			if len(repos) != 1 || rel(l.Space, repos[0].Main) != c.main || repos[0].Bare != "" && rel(l.Space, repos[0].Bare) != c.bare || (repos[0].Bare == "") != (c.bare == "") {
				t.Errorf("%+v, want the main checkout %q, bare %q", repos, c.main, c.bare)
			}
			if want := map[bool]string{true: "main", false: "app"}[c.main == "main"]; c.main != "moved" && l.Place(cwd) != want {
				t.Errorf("it stands at %q, not %q", l.Place(cwd), want)
			}
			below := filepath.Join(cwd, "src", "deep")
			if err := os.MkdirAll(below, 0o700); err != nil {
				t.Fatal(err)
			}
			if got := MainCheckout(t.Context(), below); rel(l.Space, got) != c.main {
				t.Errorf("a folder in it belongs to %q, not %q", got, c.main)
			}
			if got := MainCheckout(t.Context(), l.Space); got != "" {
				t.Errorf("a folder outside of every repository belongs to %q", got)
			}
		})
	}
}

// A worktree's folder has its main checkout's place, also with an empty .git below it; a path has the same place by a link.
func TestPlace(t *testing.T) {
	l, cwd := folder(t)
	wt, git := filepath.Join(l.Space, "copy"), filepath.Join(cwd, ".git")
	for f, text := range map[string]string{"HEAD": "ref: refs/heads/main\n", "worktrees/copy/HEAD": "ref: refs/heads/x\n",
		"worktrees/copy/commondir": "../..\n", "worktrees/copy/gitdir": filepath.Join(wt, ".git") + "\n", "objects/x": "", "refs/x": ""} {
		put(t, filepath.Join(git, f), text)
	}
	put(t, filepath.Join(wt, ".git"), "gitdir: "+filepath.Join(git, "worktrees", "copy")+"\n")
	put(t, filepath.Join(wt, "web", ".git", "hooks", "x"), "")
	link(t, "../copy/web", filepath.Join(l.Space, "links", "web"))
	for dir, want := range map[string]string{l.Space: ".", cwd: "app", wt: "app", filepath.Join(wt, "web"): "app/web", filepath.Join(l.Space, "links", "web"): "app/web",
		filepath.Dir(l.Space): "..", "/proc/self/cwd/api": "app/api"} {
		if got := l.Place(dir); got != want {
			t.Errorf("%s stands at %q, not %q", dir, got, want)
		}
	}
	if len(l.Items) != 0 {
		t.Errorf("items %+v", l.Items)
	}
}
