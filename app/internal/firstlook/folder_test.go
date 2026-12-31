//go:build !windows

package firstlook

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// No test finds an agent of the person who runs it: the scanner also looks where the makers' installers put them.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "firstlook-home-")
	if err != nil {
		panic(err)
	}
	os.Setenv("HOME", home)
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

// world is a made-up computer in a temporary folder. In its paths ~ is the home folder and /Users the folder around it.
type world struct {
	t           *testing.T
	root        string
	users, home string
	settings    string // of the agent that keeps session files
	sessions    int
	o           Options
}

func newWorld(t *testing.T, goos string) *world {
	w := &world{t: t, root: real(t.TempDir()), users: "/Users"}
	if goos == "linux" {
		w.users = "/home"
	}
	w.home = w.root + w.users + "/sam"
	w.o = Options{Home: w.home, Goos: goos, Environ: []string{"TMPDIR=" + w.root + "/tmp"}, Profiles: contract.AgentProfiles(),
		Disk: func(p string) bool { return within(p, w.root+"/mnt") }}
	w.settings = w.path(sessionAgent(t).Home.Dir)
	w.dir(w.home)
	w.dir(w.root + "/tmp")
	return w
}

// sessionAgent is the agent that is on and whose session files are read.
func sessionAgent(t *testing.T) contract.AgentProfile {
	t.Helper()
	for _, p := range contract.AgentProfiles() {
		if p.On() && p.Sessions.Store == "file_per_session" {
			return p
		}
	}
	t.Fatal("no agent that is on keeps a file for each session")
	return contract.AgentProfile{}
}

func (w *world) path(p string) string {
	if rest, ok := strings.CutPrefix(p, "~"); ok {
		return w.home + rest
	}
	if rest, ok := strings.CutPrefix(p, "/Users"); ok {
		return w.root + w.users + rest
	}
	return strings.TrimSuffix(w.root+p, "/")
}

// short turns the paths of a text back.
func (w *world) short(text string) string {
	return strings.NewReplacer(w.home, "~", w.root+w.users, "/Users", w.root+"/", "/", w.root, "/").Replace(text)
}

func (w *world) dir(p string) string {
	w.t.Helper()
	if err := os.MkdirAll(p, 0o755); err != nil {
		w.t.Fatal(err)
	}
	return p
}

func (w *world) file(p, content string) {
	w.t.Helper()
	w.dir(filepath.Dir(p))
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		w.t.Fatal(err)
	}
}

// session writes a session file with this folder, newer than all before it.
func (w *world) session(cwd string) (file string) {
	w.t.Helper()
	w.sessions++
	name, err := json.Marshal(cwd)
	if err != nil {
		w.t.Fatal(err)
	}
	file = filepath.Join(w.settings, "projects", fmt.Sprint("p", w.sessions%7), fmt.Sprintf("%04d.jsonl", w.sessions))
	w.file(file, `{"type":"summary","summary":"a session"}`+"\n"+`{"parentUuid":null,"cwd":`+string(name)+`,"type":"user"}`+"\n"+
		`{"cwd":"`+w.path("~/moved-on")+`","type":"user"}`+"\n")
	at := time.Unix(1_800_000_000+int64(w.sessions), 0)
	if err := os.Chtimes(file, at, at); err != nil {
		w.t.Fatal(err)
	}
	return file
}

// make makes what is there: R a repository, S a session in a folder, RS both, D a folder, F a file, L a link -> to, W a
// worktree -> of, M a submodule -> in, X a folder that this user may not write, "S=" a session that names just this text.
func (w *world) make(lines ...string) {
	w.t.Helper()
	for _, line := range lines {
		kind, rest, _ := strings.Cut(line, " ")
		p, to, _ := strings.Cut(rest, " -> ")
		if kind == "S=" {
			w.session(p)
			continue
		}
		p, to = w.path(p), w.path(to)
		switch kind {
		case "R", "S", "RS":
			w.dir(p)
			if kind != "S" {
				w.file(p+"/.git/HEAD", "ref: refs/heads/main\n")
			}
			if kind != "R" {
				w.session(real(p))
			}
		case "D":
			w.dir(p)
		case "F":
			w.file(p, "")
		case "L":
			w.dir(to)
			w.dir(filepath.Dir(p))
			if err := os.Symlink(to, p); err != nil {
				w.t.Fatal(err)
			}
		case "W":
			meta := filepath.Join(real(w.dir(to)), ".git", "worktrees", filepath.Base(p))
			w.file(to+"/.git/HEAD", "ref: refs/heads/main\n")
			w.file(meta+"/commondir", "../..\n")
			w.file(p+"/.git", "gitdir: "+meta+"\n")
		case "M":
			rel, err := filepath.Rel(to, p)
			if err != nil {
				w.t.Fatal(err)
			}
			meta := filepath.Join(to, ".git", "modules", rel)
			w.file(meta+"/HEAD", "ref: refs/heads/main\n")
			up, _ := filepath.Rel(p, meta)
			w.file(p+"/.git", "gitdir: "+up+"\n")
		case "X":
			if err := os.Chmod(p, 0o555); err != nil {
				w.t.Fatal(err)
			}
			w.t.Cleanup(func() { os.Chmod(p, 0o755) })
		default:
			w.t.Fatalf("what is %q?", line)
		}
	}
}

// answer writes a look as one line: what is refused and why, then each folder with its reason, its projects and the last one.
func (w *world) answer(l contract.FirstLook) string {
	var out []string
	if l.Refused != nil {
		out = append(out, fmt.Sprintf("refused %s %s", l.Refused.Path, l.Refused.Why))
	}
	for _, f := range l.Folders {
		last := "-"
		if f.LastProject != nil {
			last = *f.LastProject
		}
		out = append(out, fmt.Sprintf("%s %s %d %s", f.Why, f.Path, f.Projects, last))
	}
	if !l.Complete {
		out = append(out, "not complete")
	}
	return w.short(strings.Join(out, ", "))
}

// stamps lists all that is there with the time of its last change.
func (w *world) stamps() string {
	var b strings.Builder
	filepath.WalkDir(w.root, func(p string, e fs.DirEntry, err error) error {
		if err == nil {
			if i, err := e.Info(); err == nil {
				fmt.Fprintln(&b, p, i.Mode(), i.ModTime().UnixNano())
			}
		}
		return nil
	})
	return b.String()
}

// The table of the rule: one line for each place that a person can be in. What is offered ends with "new ~/my-workspace 0 -"
// where want does not say another one, but for a folder that was named.
func TestTable(t *testing.T) {
	settings := sessionAgent(t).Home
	two := []string{"RS ~/dev/app", "RS ~/dev/site"}
	three := append(slices.Clone(two), "RS ~/play/x", "S ~/dev/site")
	const most = "most_used ~/dev 2 ~/dev/site"
	for _, c := range []struct {
		name        string
		cwd, folder string
		there       []string
		want        string
		linux       string // when it is another one there
		notRoot     bool   // nothing is closed to root
	}{
		{name: "in the folder with the projects", cwd: "~/dev", there: two, want: "here ~/dev 2 ~/dev/site"},
		{name: "in a repository with another one beside it", cwd: "~/dev/app", there: two, want: "around ~/dev 2 ~/dev/site, repository ~/dev/app 1 ~/dev/app"},
		{name: "deep in a repository", cwd: "~/dev/app/src/lib", there: two, want: "around ~/dev 2 ~/dev/site, repository ~/dev/app 1 ~/dev/app"},
		{name: "no agent was used in the other one", cwd: "~/dev/app", there: []string{"RS ~/dev/app", "R ~/dev/site"}, want: "repository ~/dev/app 1 ~/dev/app, usual_name ~/dev 2 ~/dev/app"},
		{name: "an agent was used in the other one only", cwd: "~/dev/app", there: []string{"R ~/dev/app", "RS ~/dev/site"}, want: "around ~/dev 2 ~/dev/site, repository ~/dev/app 1 -, most_used ~/dev/site 1 ~/dev/site"},
		{name: "the only project", cwd: "~/dev/app", there: []string{"RS ~/dev/app"}, want: "repository ~/dev/app 1 ~/dev/app, usual_name ~/dev 1 ~/dev/app"},
		{name: "projects in folders side by side", cwd: "~/clients/a/app", there: []string{"RS ~/clients/a/app", "RS ~/clients/a/api", "RS ~/clients/b/web"}, want: "around ~/clients 3 ~/clients/b/web, repository ~/clients/a/app 1 ~/clients/a/app"},
		{name: "two projects in one of such folders", cwd: "~/clients/a/app", there: []string{"RS ~/clients/a/app", "RS ~/clients/a/api"}, want: "around ~/clients/a 2 ~/clients/a/api, repository ~/clients/a/app 1 ~/clients/a/app"},
		{name: "in a worktree beside its repository", cwd: "~/dev/app-fix", there: []string{"W ~/dev/app-fix -> ~/dev/app", "S ~/dev/app-fix"}, want: "around ~/dev 1 ~/dev/app"},
		{name: "in a worktree inside its repository", cwd: "~/dev/app/.trees/fix", there: []string{"W ~/dev/app/.trees/fix -> ~/dev/app"}, want: "repository ~/dev/app 1 -, usual_name ~/dev 1 -"},
		{name: "in a worktree of a repository far away", cwd: "~/fix", there: []string{"W ~/fix -> /srv/repo"}, want: "repository ~/fix 1 -"},
		{name: "in a submodule", cwd: "~/dev/app/lib/ui", there: []string{"RS ~/dev/app", "M ~/dev/app/lib/ui -> ~/dev/app"}, want: "repository ~/dev/app 1 ~/dev/app, usual_name ~/dev 1 ~/dev/app"},
		{name: "in a clone inside a repository", cwd: "~/dev/app/tools/x", there: []string{"RS ~/dev/app", "RS ~/dev/app/tools/x"}, want: "around ~/dev/app 2 ~/dev/app/tools/x, repository ~/dev/app/tools/x 1 ~/dev/app/tools/x, usual_name ~/dev 2 ~/dev/app/tools/x"},
		{name: "a repository outside of the home folder", cwd: "/srv/app", there: []string{"R /srv/app"}, want: "repository /srv/app 1 -"},
		{name: "a repository that you may not write", cwd: "/srv/app", there: append(two, "R /srv/app", "X /srv/app"), want: "refused /srv/app not_yours, " + most, notRoot: true},
		{name: "projects right in Documents", cwd: "~/Documents/app", there: []string{"RS ~/Documents/app", "RS ~/Documents/site"}, want: "repository ~/Documents/app 1 ~/Documents/app, most_used ~/Documents/site 1 ~/Documents/site"},
		{name: "projects in a folder of Documents", cwd: "~/Documents/code/app", there: []string{"RS ~/Documents/code/app", "RS ~/Documents/code/site"}, want: "around ~/Documents/code 2 ~/Documents/code/site, repository ~/Documents/code/app 1 ~/Documents/code/app"},
		{name: "a folder with a session and no repository", cwd: "~/notes", there: []string{"S ~/notes"}, want: "here ~/notes 0 ~/notes"},
		{name: "a folder beside the project", cwd: "~/work/plans", there: []string{"RS ~/work/app"}, want: "here ~/work/plans 0 -, most_used ~/work/app 1 ~/work/app, usual_name ~/work 1 ~/work/app"},
		{name: "an empty folder", cwd: "~/empty", want: "here ~/empty 0 -"},
		{name: "in the home folder", cwd: "~", there: three, want: "refused ~ home, " + most},
		{name: "in the home folder with one project", cwd: "~", there: []string{"RS ~/dev/app"}, want: "refused ~ home, most_used ~/dev/app 1 ~/dev/app, usual_name ~/dev 1 ~/dev/app"},
		{name: "in the home folder with projects far apart", cwd: "~", there: []string{"RS ~/dev/app", "RS ~/play/x"}, want: "refused ~ home, most_used ~/play/x 1 ~/play/x, usual_name ~/dev 1 ~/dev/app"},
		{name: "in the home folder with projects in several folders of one", cwd: "~", there: []string{"RS ~/a/b/app", "RS ~/a/b/site", "RS ~/a/c/x"}, want: "refused ~ home, most_used ~/a 3 ~/a/c/x"},
		{name: "a session in the project and in the folder around it", cwd: "~", there: []string{"RS ~/dev/app", "S ~/dev"}, want: "refused ~ home, most_used ~/dev 1 ~/dev"},
		{name: "the usual name with the most repositories", cwd: "~", there: []string{"R ~/code/a", "R ~/code/b", "R ~/code/c", "R ~/code/d/e", "R ~/code/d/f", "R ~/dev/a", "R ~/dev/b"}, want: "refused ~ home, usual_name ~/code 5 -"},
		{name: "two usual names with as many", cwd: "~", there: []string{"R ~/projects/a", "R ~/projects/b", "R ~/code/a", "R ~/code/b"}, want: "refused ~ home, usual_name ~/code 2 -"},
		{name: "a usual name without a repository", cwd: "~", there: []string{"D ~/dev/notes"}, want: "refused ~ home"},
		{name: "nothing is there", cwd: "~", want: "refused ~ home"},
		{name: "the new folder is there and empty", cwd: "~", there: []string{"D ~/my-workspace"}, want: "refused ~ home"},
		{name: "the home folder is a repository", cwd: "~", there: []string{"RS ~"}, want: "refused ~ home"},
		{name: "in a folder of a home folder that is a repository", cwd: "~/foo", there: []string{"R ~"}, want: "here ~/foo 0 -"},
		{name: "at the root of the disk", cwd: "/", there: three, want: "refused / home, " + most},
		{name: "above the home folder", cwd: "/Users", there: three, want: "refused /Users home, " + most},
		{name: "in the settings of an agent", cwd: settings.Dir + "/projects", there: three, want: "refused " + settings.Dir + "/projects agent_settings, " + most},
		{name: "in a hidden folder", cwd: "~/.config/nvim", there: append(three, "R ~/.config/nvim"), want: "refused ~/.config/nvim hidden, " + most},
		{name: "in the library", cwd: "~/Library/Application Support/x", there: three, want: "refused ~/Library/Application Support/x library, " + most, linux: "here ~/Library/Application Support/x 0 -, " + most},
		{name: "the whole of Documents", cwd: "~/Documents", there: three, want: "refused ~/Documents whole, " + most},
		{name: "a repository in Downloads", cwd: "~/Downloads/app", there: []string{"R ~/Downloads/app"}, want: "repository ~/Downloads/app 1 -"},
		{name: "in a temporary folder", cwd: "/tmp/x", there: three, want: "refused /tmp/x temporary, " + most},
		{name: "on a disk that cannot hold a workspace", cwd: "/mnt/c/dev", there: three, want: "refused /mnt/c/dev disk, " + most},
		{name: "in a folder of another user", cwd: "/Users/anna/dev", there: append(three, "D /Users/anna/dev", "X /Users/anna/dev"), want: "refused /Users/anna/dev not_yours, " + most, notRoot: true},
		{name: "the settings of an agent lie in it", cwd: "~/dev", there: []string{"RS ~/dev/app"}, want: "refused ~/dev agent_settings, most_used ~/dev/app 1 ~/dev/app"},
		{name: "another folder is named", cwd: "~/play/x", folder: "~/dev", there: three, want: "named ~/dev 2 ~/dev/site"},
		{name: "the home folder is named", cwd: "~/dev", folder: "~", there: two, want: "refused ~ home"},
		{name: "a folder that is not there is named", cwd: "~/dev", folder: "~/apq", there: two, want: "refused ~/apq missing"},
		{name: "a link to the home folder is named", cwd: "~/dev", folder: "~/x", there: append(two, "L ~/x -> ~"), want: "refused ~/x home"},
		{name: "a link to another disk is named", cwd: "~", folder: "~/dev", there: []string{"R /Volumes/Work/dev/app", "R /Volumes/Work/dev/site", "L ~/dev -> /Volumes/Work/dev"}, want: "named ~/dev 2 -"},
		{name: "sessions that name what is not yours", cwd: "~", there: []string{"D ~/.ssh", "D /Users/anna/dev", "L ~/out -> /srv/out",
			"S= /", "S= ..", "S= ROOT~/.ssh", "S= ROOT/Users/anna/dev", "S= ROOT~/gone", "S= ROOT~/out"}, want: "refused ~ home"},

		{name: "a worktree with others around", cwd: "~/dev/x/app-fix", there: []string{"RS ~/dev/site", "W ~/dev/x/app-fix -> ~/dev/x/app", "S ~/dev/x/app-fix"}, want: "around ~/dev 2 ~/dev/x/app, around ~/dev/x 1 ~/dev/x/app"},
		{name: "a worktree and its repository right in the home folder", cwd: "~/app-fix", there: []string{"W ~/app-fix -> ~/app"}, want: "repository ~/app-fix 1 -"},
		{name: "a worktree in a folder that cannot be linked", cwd: "~/Desktop/fix", there: []string{"W ~/Desktop/fix -> ~/Desktop/app"}, want: "repository ~/Desktop/fix 1 -"},
		{name: "a worktree in a hidden folder", cwd: "~/.trees/fix", there: []string{"W ~/.trees/fix -> ~/dev/app"}, want: "refused ~/.trees/fix hidden, usual_name ~/dev 1 -"},
		{name: "a worktree of the home folder", cwd: "~/fix", there: []string{"W ~/fix -> ~"}, want: "repository ~/fix 1 -"},
		{name: "a worktree and its repository outside of the home folder", cwd: "/srv/fix", there: []string{"W /srv/fix -> /srv/repo"}, want: "repository /srv/fix 1 -"},
		{name: "used in a worktree only", cwd: "~/dev/app", there: []string{"W ~/dev/app-fix -> ~/dev/app", "S ~/dev/app-fix"}, want: "repository ~/dev/app 1 ~/dev/app, most_used ~/dev 1 ~/dev/app"},
		{name: "used in a repository and its worktree", cwd: "~", there: []string{"W ~/dev/x/app-fix -> ~/dev/app", "S ~/dev/x/app-fix",
			"S ~/dev/app", "S ~/dev/app/a", "S ~/dev/app/b", "S ~/dev/app/c", "S ~/dev/app/d", "S ~/dev/app/e", "S ~/dev/app/f", "S ~/dev/app/g"}, want: "refused ~ home, most_used ~/dev 1 ~/dev/app"},
		{name: "a clone in the repository you are in", cwd: "~/dev/app", there: []string{"RS ~/dev/app", "RS ~/dev/app/tools/x"}, want: "repository ~/dev/app 2 ~/dev/app/tools/x, usual_name ~/dev 2 ~/dev/app/tools/x"},
		{name: "a clone where no agent was used", cwd: "~/dev/app/tools/x", there: []string{"RS ~/dev/app", "R ~/dev/app/tools/x"}, want: "around ~/dev/app 2 ~/dev/app, repository ~/dev/app/tools/x 1 -, usual_name ~/dev 2 ~/dev/app"},
		{name: "a submodule used beside another project", cwd: "~/dev/app/lib/ui/src", there: []string{"R ~/dev/app", "M ~/dev/app/lib/ui -> ~/dev/app", "S ~/dev/app/lib/ui", "RS ~/dev/site"}, want: "around ~/dev 2 ~/dev/site, repository ~/dev/app 1 ~/dev/app"},
		{name: "a repository that is the whole of Documents", cwd: "~/Documents/notes", there: []string{"RS ~/Documents", "S ~/Documents/notes"}, want: "here ~/Documents/notes 0 ~/Documents/notes"},
		{name: "several folders in one repository", cwd: "~", there: []string{"R ~/play/x", "S ~/play/x/a", "S ~/play/x/b", "S ~/play/x/c", "RS ~/dev/app"}, want: "refused ~ home, most_used ~/dev/app 1 ~/dev/app, usual_name ~/dev 1 ~/dev/app"},
		{name: "used again in another folder of it", cwd: "~", there: []string{"R ~/play/x", "S ~/play/x/a", "RS ~/dev/app", "S ~/play/x/b"}, want: "refused ~ home, most_used ~/play/x 1 ~/play/x, usual_name ~/dev 1 ~/dev/app"},
		{name: "one project each, not as deep", cwd: "~", there: []string{"RS ~/a/b/c/app", "RS ~/play/x"}, want: "refused ~ home, most_used ~/play/x 1 ~/play/x"},
		{name: "two folders with two projects each", cwd: "~", there: []string{"RS ~/a/b/c/1", "RS ~/play/1", "RS ~/play/2", "RS ~/a/b/c/2", "S ~/play/1"}, want: "refused ~ home, most_used ~/play 2 ~/play/1"},
		{name: "of the usual names the repositories count", cwd: "~", there: []string{"S ~/code/a", "S ~/code/b", "R ~/projects/x"}, want: "refused ~ home, most_used ~/code 2 ~/code/b, usual_name ~/projects 1 -"},
		{name: "an agent was asked about private things", cwd: "~", there: []string{"R ~/dev/a", "R ~/dev/b", "S ~/Documents/Health"}, want: "refused ~ home, usual_name ~/dev 2 -, most_used ~/Documents/Health 0 ~/Documents/Health"},
		{name: "and used in a repository before", cwd: "~", there: []string{"R ~/dev/a", "RS ~/play/x", "S ~/Mail/old", "S ~/Mail"}, want: "refused ~ home, most_used ~/play/x 1 ~/play/x, usual_name ~/dev 1 -, most_used ~/Mail 1 ~/Mail"},
		{name: "a usual name in large letters", cwd: "~", there: []string{"R ~/Projects/a"}, want: "refused ~ home, usual_name ~/Projects 1 -"},
		{name: "what the walk does not enter", cwd: "~/code", there: []string{"R ~/code/app", "R ~/code/app/vendor/z", "R ~/code/node_modules/y", "R ~/code/.old/x", "R /srv/repo", "L ~/code/link -> /srv/repo"}, want: "here ~/code 1 -"},
		{name: "a usual name that is a link", cwd: "~", there: []string{"R ~/Documents/code/app", "L ~/code -> ~/Documents/code"}, want: "refused ~ home"},
		{name: "a file has the name", cwd: "~", there: []string{"F ~/my-workspace"}, want: "refused ~ home, new ~/my-workspace-2 0 -"},
		{name: "a file and a link home have the names", cwd: "~", there: []string{"F ~/my-workspace", "L ~/my-workspace-2 -> ~"}, want: "refused ~ home, new ~/my-workspace-3 0 -"},
		{name: "the new folder is in use", cwd: "~", there: []string{"RS ~/my-workspace/a", "RS ~/my-workspace/b"}, want: "refused ~ home, most_used ~/my-workspace 2 ~/my-workspace/b"},
		{name: "a hidden link to a folder", cwd: "~", folder: "~/.dev", there: append(two, "L ~/.dev -> ~/dev"), want: "refused ~/.dev hidden"},
		{name: "a link into a hidden folder", cwd: "~", folder: "~/x", there: []string{"L ~/x -> ~/.config/nvim"}, want: "refused ~/x hidden"},
		{name: "a link into an agent's settings", cwd: "~", folder: "~/x", there: []string{"L ~/x -> " + settings.Dir + "/skills"}, want: "refused ~/x agent_settings"},
		{name: "a link into a temporary folder", cwd: "~", folder: "~/x", there: []string{"L ~/x -> /tmp/y"}, want: "refused ~/x temporary"},
		{name: "a link into the library", cwd: "~", folder: "~/x", there: []string{"L ~/x -> ~/Library/Mail/V10"}, want: "refused ~/x library", linux: "named ~/x 0 -"},
		{name: "a link on the way", cwd: "~", folder: "~/link/app", there: append(two, "L ~/link -> ~/dev"), want: "named ~/link/app 1 ~/dev/app"},
		{name: "a file", cwd: "~", folder: "~/notes.txt", there: []string{"F ~/notes.txt"}, want: "refused ~/notes.txt not_a_folder"},
		{name: "a path that is not clean", cwd: "~", folder: "~/play/../dev/", there: two, want: "named ~/dev 2 ~/dev/site"},
		{name: "the temporary folder itself", cwd: "~", folder: "/tmp", want: "refused /tmp temporary"},
		{name: "settings that are a link into a repository", cwd: "~/dotfiles", there: []string{"R ~/dotfiles", "L " + settings.Dir + " -> ~/dotfiles/agent"}, want: "refused ~/dotfiles agent_settings"},
		{name: "in iCloud Drive", cwd: "~", folder: "~/Library/Mobile Documents/com~apple~CloudDocs/code", there: []string{"R ~/Library/Mobile Documents/com~apple~CloudDocs/code/app"}, want: "named ~/Library/Mobile Documents/com~apple~CloudDocs/code 1 -"},
		{name: "iCloud Drive as a whole", cwd: "~", folder: "~/Library/Mobile Documents/com~apple~CloudDocs", there: []string{"D ~/Library/Mobile Documents/com~apple~CloudDocs"}, want: "refused ~/Library/Mobile Documents/com~apple~CloudDocs library",
			linux: "named ~/Library/Mobile Documents/com~apple~CloudDocs 0 -"},
	} {
		for _, kind := range []string{"darwin", "linux", "home is a link"} {
			t.Run(c.name+"/"+kind, func(t *testing.T) {
				if c.notRoot && os.Geteuid() == 0 {
					t.Skip("root may write everywhere")
				}
				goos := strings.Replace(kind, "home is a link", "darwin", 1)
				w := newWorld(t, goos)
				if goos != kind {
					os.Remove(w.home)
					w.make("L ~ -> /Volumes/Data/sam")
				}
				if c.name == "the settings of an agent lie in it" {
					w.settings = w.path("~/dev/settings")
					w.o.Environ = append(w.o.Environ, settings.DirEnv+"="+w.settings)
				}
				for _, line := range c.there {
					if rest, ok := strings.CutPrefix(line, "S= ROOT"); ok {
						line = "S= " + w.path(rest)
					}
					w.make(line)
				}
				w.o.Cwd = real(w.path(c.cwd))
				if _, err := os.Stat(w.o.Cwd); err != nil {
					w.dir(w.o.Cwd)
				}
				if c.folder != "" {
					w.o.Folder = w.path(c.folder)
				}
				want := c.want
				if c.linux != "" && goos == "linux" {
					want = c.linux
				}
				if c.folder == "" && !strings.Contains(want, "~/my-workspace") {
					want += ", new ~/my-workspace 0 -"
				}
				before := w.stamps()
				if got := w.answer(w.look()); got != want {
					t.Errorf("in %s %s\n got %s\nwant %s", c.cwd, c.folder, got, want)
				}
				if after := w.stamps(); after != before {
					t.Errorf("the look changed something:\n%s\nwas\n%s", after, before)
				}
			})
		}
	}
}

// The folders with all kinds of a person's things are not linked as a whole: a Linux desktop writes down how it calls its own,
// in his language, and a cloud's program puts one into the home folder.
func TestPersonalFolders(t *testing.T) {
	const german = `# This file is written by xdg-user-dirs-update
XDG_DESKTOP_DIR="$HOME/Schreibtisch"
XDG_TEMPLATES_DIR="$HOME/"
XDG_MUSIC_DIR=
XDG_DOCUMENTS_DIR="$HOME/Dokumente"
XDG_PICTURES_DIR="ROOT/mnt/Bilder"
XDG_PROJECTS_DIR="$HOME/Projekte"
`
	for _, c := range []struct {
		cwd   string
		there []string
		want  string
	}{
		{"~", []string{"RS ~/Dokumente/shop", "RS ~/Dokumente/blog"}, "refused ~ home, most_used ~/Dokumente/blog 1 ~/Dokumente/blog"},
		{"~/Dokumente/shop", []string{"RS ~/Dokumente/shop", "RS ~/Dokumente/blog"}, "repository ~/Dokumente/shop 1 ~/Dokumente/shop, most_used ~/Dokumente/blog 1 ~/Dokumente/blog"},
		{"~/Schreibtisch", nil, "refused ~/Schreibtisch whole"},
		{"~/Schreibtisch/shop", nil, "here ~/Schreibtisch/shop 0 -"},
		{"/mnt/Bilder", nil, "refused /mnt/Bilder whole"},
		{"~", []string{"R ~/Projekte/a", "R ~/Projekte/b", "R ~/dev/x"}, "refused ~ home, usual_name ~/Projekte 2 -"},
		{"~/Pictures", nil, "refused ~/Pictures whole"},
		{"~", []string{"RS ~/Dropbox/app", "S ~/Dropbox/notes"}, "refused ~ home, most_used ~/Dropbox/app 1 ~/Dropbox/app, most_used ~/Dropbox/notes 0 ~/Dropbox/notes"},
		{"~/OneDrive - Acme", nil, "refused ~/OneDrive - Acme whole"},
		{"~/Google Drive/My Drive/a", []string{"RS ~/Google Drive/My Drive/a", "RS ~/Google Drive/My Drive/b"}, "repository ~/Google Drive/My Drive/a 1 ~/Google Drive/My Drive/a, most_used ~/Google Drive/My Drive/b 1 ~/Google Drive/My Drive/b"},
		{"~/Synced", nil, "here ~/Synced 0 -"},
	} {
		for _, where := range []string{"~/.config", "/etc/sam"} {
			w := newWorld(t, "linux")
			// The program that keeps a person's settings may have put a link there.
			w.file(w.path("~/dotfiles/dirs"), strings.ReplaceAll(german, "ROOT", w.root))
			w.dir(w.path(where))
			if err := os.Symlink(w.path("~/dotfiles/dirs"), w.path(where)+"/user-dirs.dirs"); err != nil {
				t.Fatal(err)
			}
			if where != "~/.config" {
				w.o.Environ = append(w.o.Environ, "XDG_CONFIG_HOME="+w.path(where))
			}
			w.make(c.there...)
			w.o.Cwd = w.dir(w.path(c.cwd))
			if got, want := w.answer(w.look()), c.want+", new ~/my-workspace 0 -"; got != want {
				t.Errorf("in %s\n got %s\nwant %s", c.cwd, got, want)
			}
		}
	}
}

// The same with what git itself writes: worktrees, submodules, a bare repository in a folder with its worktrees.
func TestWhatGitWrites(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git here")
	}
	w := newWorld(t, "darwin")
	git := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "protocol.file.allow=always", "-c", "user.name=Sam", "-c", "user.email=sam@example.com"}, args...)...)
		cmd.Dir = w.dir(w.path(dir))
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	for _, repo := range []string{"~/dev/app", "~/lib/ui"} {
		git(repo, "init", "-q")
		git(repo, "commit", "-q", "--allow-empty", "-m", "first")
	}
	git("~/dev/app", "worktree", "add", "-q", "../app-fix")
	git("~/dev/app", "worktree", "add", "-q", ".trees/in")
	git("~/dev/app", "submodule", "--quiet", "add", w.path("~/lib/ui"), "libs/ui")
	git("~/dev/app/libs/ui", "worktree", "add", "-q", w.path("~/dev/ui-fix"))
	git("~/bare", "clone", "-q", "--bare", w.path("~/dev/app"), ".bare")
	w.file(w.path("~/bare/.git"), "gitdir: ./.bare\n")
	git("~/bare", "worktree", "add", "-q", "topic")
	git("~/git", "clone", "-q", "--bare", w.path("~/dev/app"), "app.git")
	git("~/git/app.git", "worktree", "add", "-q", w.path("~/git/app-topic"))
	git("~/apart", "init", "-q", "--separate-git-dir", w.path("~/apart.git"))
	git("~/dev/moved", "init", "-q")
	git("~/dev/moved", "commit", "-q", "--allow-empty", "-m", "first")
	git("~/dev/moved", "worktree", "add", "-q", "../left")
	os.RemoveAll(w.path("~/dev/moved"))

	w.o.Cwd = w.home
	f := newFinder(w.o)
	for _, c := range []struct{ at, root, folder string }{
		{"~/dev/app", "~/dev/app", "~/dev/app"},
		{"~/dev/app-fix", "~/dev/app", "~/dev"},
		{"~/dev/app/.trees/in", "~/dev/app", "~/dev/app"},
		{"~/dev/app/libs/ui", "~/dev/app", "~/dev/app"},
		{"~/dev/ui-fix", "~/dev/app", "~/dev"},
		{"~/bare", "~/bare", "~/bare"},
		{"~/bare/topic", "~/bare", "~/bare"},
		{"~/git/app-topic", "~/git/app.git", "~/git"},
		{"~/apart", "~/apart", "~/apart"},
		{"~/dev/left", "~/dev/left", "~/dev/left"},
	} {
		p, ok := f.repository(w.dir(w.path(c.at) + "/a/b"))
		if got := w.short(p.root + " " + p.folder); !ok || got != c.root+" "+c.folder {
			t.Errorf("%s: %s, want %s %s", c.at, got, c.root, c.folder)
		}
	}
	if p, ok := f.repository(w.dir(w.path("~/lib"))); ok {
		t.Errorf("a folder above a repository is in one: %+v", p)
	}
	// The walk does not know a bare repository, but its worktree does.
	git("~/git/deep", "clone", "-q", "--bare", w.path("~/dev/app"), "lib.git")
	git("~/git/deep/lib.git", "worktree", "add", "-q", w.path("~/git/lib-topic"))
	w.make("S ~/git/lib-topic")
	w.o.Folder = w.path("~/git/deep")
	if got, want := w.answer(w.look()), "named ~/git/deep 1 ~/git/deep/lib.git"; got != want {
		t.Errorf("the folder of a bare repository: %s, want %s", got, want)
	}
}

// A .git file is a file like any other: what it names must not lead the look astray.
func TestGitFiles(t *testing.T) {
	w := newWorld(t, "darwin")
	w.make("R ~/dev/other")
	f := newFinder(w.o)
	for name, text := range map[string]string{
		"empty":    "",
		"nonsense": "hello\n",
		"nowhere":  "gitdir: /nowhere/at/all\n",
		"itself":   "gitdir: .\n",
		"a NUL":    "gitdir: a\x00b\n",
		"long":     "gitdir: " + strings.Repeat("a/", 5000) + "\n",
		"no line":  "gitdir:",
	} {
		dir := w.path("~/dev/" + strings.ReplaceAll(name, " ", "-"))
		w.file(dir+"/.git", text)
		if p, ok := f.repository(dir); !ok || p.root != dir || p.folder != dir {
			t.Errorf("%s: %+v", name, p)
		}
	}
	// A submodule without a repository around it stands for itself, with those in it.
	w.file(w.path("~/ui/.git"), "gitdir: ../.git/modules/ui\n")
	w.file(w.path("~/ui/deep/.git"), "gitdir: ../../.git/modules/ui/modules/deep\n")
	if p, ok := f.repository(w.path("~/ui/deep")); !ok || p.root != w.path("~/ui") {
		t.Errorf("a submodule of a submodule: %+v", p)
	}
	// A repository that keeps its .git elsewhere is no part of the one around it.
	w.file(w.path("~/dev/other/apart/.git"), "gitdir: ../../apart.git\n")
	if p, ok := f.repository(w.path("~/dev/other/apart")); !ok || p.root != w.path("~/dev/other/apart") {
		t.Errorf("a repository with its .git elsewhere: %+v", p)
	}
	// The folder that its shared folder names decides where a worktree belongs, and that can be any.
	for shared, folder := range map[string]string{"/.git": "~/dev/fix", "/.git/worktrees/x": "~/dev/fix", "ROOT~/.git": "~/dev/fix", "ROOT~/dev/\x1b[2Jred/.git": "~/dev/fix",
		"ROOT~/dev/other/.git": "~/dev", "ROOT/srv/x/.git": "~/dev/fix", "ROOT~/Documents/.git": "~/dev/fix"} {
		if rest, ok := strings.CutPrefix(shared, "ROOT"); ok {
			shared = w.path(rest)
		}
		w.file(w.path("~/dev/fix/.git"), "gitdir: meta\n")
		w.file(w.path("~/dev/fix/meta/commondir"), shared+"\n")
		if p, ok := f.repository(w.path("~/dev/fix")); !ok || w.short(p.folder) != folder {
			t.Errorf("%s: %+v, want the folder %s", w.short(shared), p, folder)
		}
	}
	// A pipe with such a name holds nobody up.
	os.Remove(w.path("~/dev/fix/meta/commondir"))
	pipe(t, w.path("~/dev/fix/meta/commondir"))
	if p, ok := f.repository(w.path("~/dev/fix")); !ok || p.root != w.path("~/dev/fix") {
		t.Errorf("a pipe in the place of commondir: %+v", p)
	}
	w.dir(w.path("~/dev/pipe"))
	pipe(t, w.path("~/dev/pipe/.git"))
	if p, ok := f.repository(w.path("~/dev/pipe")); ok {
		t.Errorf("a pipe is a repository: %+v", p)
	}
}

// A home folder can be a link. What is above the place that it leads to is never linked either.
func TestAboveALinkedHome(t *testing.T) {
	w := newWorld(t, "darwin")
	os.Remove(w.home)
	w.make("L ~ -> /Volumes/Data/sam")
	w.o.Cwd, w.o.Folder = w.home, w.path("/Volumes/Data")
	if got, want := w.answer(w.look()), "refused /Volumes/Data home"; got != want {
		t.Errorf("%s, want %s", got, want)
	}
}

// Folders that belong to another user, or lie on another disk, count only for one who is in them or names them.
func TestFoundFoldersAreYours(t *testing.T) {
	w := newWorld(t, "darwin")
	w.make("RS ~/dev/app", "RS ~/dev/site")
	w.o.Cwd = w.path("~/dev/app")
	f := newFinder(w.o)
	f.uid++
	if got, want := w.answer(f.find(t.Context())), "repository ~/dev/app 1 -, new ~/my-workspace 0 -"; got != want {
		t.Errorf("all belongs to another user: %s, want %s", got, want)
	}
	w.o.Folder = w.path("~/dev")
	f = newFinder(w.o)
	f.uid++
	if got, want := w.answer(f.find(t.Context())), "named ~/dev 2 -"; got != want {
		t.Errorf("another user's folder is named: %s, want %s", got, want)
	}
	w.o.Folder = ""
	f = newFinder(w.o)
	if info, err := os.Stat("/dev"); err != nil || disk("/dev", info) == disk(f.above[0].path, f.above[0].info) {
		t.Skip("/dev is no disk of its own here")
	} else {
		f.above[0].info = info
	}
	if got, want := w.answer(f.find(t.Context())), "repository ~/dev/app 1 -, usual_name ~/dev 2 -, new ~/my-workspace 0 -"; got != want {
		t.Errorf("the sessions were on another disk: %s, want %s", got, want)
	}
}

// A disk that folds names opens a folder under more than one name. It is offered under its own, and refused under each.
func TestNamesThatFold(t *testing.T) {
	w := newWorld(t, "darwin")
	w.make("RS ~/Dev/app", "RS ~/Dev/site", "R ~/code/x", "D ~/Library/Mail", "D ~/.ssh", "D ~/Documents")
	if _, err := os.Stat(w.path("~/dEV")); err != nil {
		t.Skip("this disk does not fold names")
	}
	w.o.Cwd = w.home
	if got, want := w.answer(w.look()), "refused ~ home, most_used ~/Dev 2 ~/Dev/site, new ~/my-workspace 0 -"; got != want {
		t.Errorf("found: %s, want %s", got, want)
	}
	for folder, want := range map[string]string{
		"~/dev":                "named ~/Dev 2 ~/Dev/site",
		"~/dEV/APP":            "named ~/Dev/app 1 ~/Dev/app",
		"~/LIBRARY/mail":       "refused ~/Library/Mail library",
		"~/documents":          "refused ~/Documents whole",
		"/uSERS/SAM":           "refused ~ home",
		"/users/sam/dev":       "named ~/Dev 2 ~/Dev/site",
		"/users/sam/.SSH/keys": "refused ~/.ssh/keys missing",
	} {
		p := w.path(folder)
		if strings.HasPrefix(folder, "/") {
			p = w.root + folder
		}
		w.o.Folder = p
		if got := w.answer(w.look()); got != want {
			t.Errorf("%s: %s, want %s", folder, got, want)
		}
	}
	// A session file can name what it likes.
	w.o.Folder = ""
	os.RemoveAll(w.path("~/Dev"))
	w.make("S= "+w.path("~/library/mail"), "S= "+w.path("~/documents"), "S= "+w.path("~/DEV"))
	if got, want := w.answer(w.look()), "refused ~ home, usual_name ~/code 1 -, new ~/my-workspace 0 -"; got != want {
		t.Errorf("sessions under other names: %s, want %s", got, want)
	}
	w.make("RS ~/code/x", "S= "+w.path("~/CODE/X"), "S= "+w.path("~/Code/x"))
	if got, want := w.answer(w.look()), "refused ~ home, most_used ~/code/x 1 ~/code/x, usual_name ~/code 1 ~/code/x, new ~/my-workspace 0 -"; got != want {
		t.Errorf("one project under three names: %s, want %s", got, want)
	}
}

// The system asks the person before a program opens ~/Documents, ~/Desktop or ~/Downloads. So the look opens nothing there,
// but for one who is there or used an agent there.
func TestOpensNoPrivateFolder(t *testing.T) {
	private := []string{"~/Documents", "~/Desktop", "~/Downloads"}
	for _, c := range []struct{ cwd, session, opens string }{
		{cwd: "~"},
		{cwd: "~/dev/app"},
		{cwd: "~/dev", session: "~/play"},
		{cwd: "~/Documents/code", opens: "~/Documents"},
		{cwd: "~", session: "~/Desktop/code", opens: "~/Desktop"},
	} {
		w := newWorld(t, "darwin")
		w.make("RS ~/dev/app", "D ~/Library/Mail", "L ~/work -> ~/Downloads")
		for _, dir := range private {
			w.make("R "+dir+"/code/app", "R "+dir+"/x")
		}
		if c.session != "" {
			w.make("S " + c.session)
		}
		w.o.Cwd = w.path(c.cwd)
		f := newFinder(w.o)
		var mu sync.Mutex
		var opened []string
		f.open = func(dir string) (*os.File, error) {
			mu.Lock()
			defer mu.Unlock()
			opened = append(opened, dir)
			return os.Open(dir)
		}
		f.find(t.Context())
		if !slices.Contains(opened, w.path("~/dev")) {
			t.Fatalf("in %s: the test sees nothing: %q", c.cwd, opened)
		}
		for _, dir := range append(private, "~/Library") {
			n := slices.IndexFunc(opened, func(p string) bool { return within(p, w.path(dir)) })
			if (n >= 0) != (dir == c.opens) {
				t.Errorf("in %s, used in %q: opened %s: %v", c.cwd, c.session, dir, n >= 0)
			}
		}
	}
}

// A folder that is gone while you are in it.
func TestCwdIsGone(t *testing.T) {
	w := newWorld(t, "darwin")
	w.o.Cwd = w.path("~/dev/gone")
	if got, want := w.answer(w.look()), "refused ~/dev/gone missing, new ~/my-workspace 0 -"; got != want {
		t.Errorf("%s, want %s", got, want)
	}
	// The command line lets no such path through. The look ends all the same.
	for _, cwd := range []string{"", ".", "dev", "../dev"} {
		w.o.Cwd = cwd
		w.look()
	}
}

// Without the sessions of an agent (contracts/launch.md) the folder is found by its projects alone, and no project counts as used.
func TestNoSessionsAreRead(t *testing.T) {
	w := newWorld(t, "darwin")
	w.make("RS ~/dev/app", "RS ~/dev/site", "S ~/notes")
	w.o.Cwd = w.path("~/dev/app")
	const last = ", new ~/my-workspace 0 -"
	for no, want := range map[bool]string{false: "around ~/dev 2 ~/dev/site, repository ~/dev/app 1 ~/dev/app, most_used ~/notes 0 ~/notes", true: "repository ~/dev/app 1 -, usual_name ~/dev 2 -"} {
		w.o.NoSessions = no
		if got := w.answer(newFinder(w.o).find(t.Context())); got != want+last {
			t.Errorf("NoSessions %v: %s, want %s", no, got, want+last)
		}
	}
}
