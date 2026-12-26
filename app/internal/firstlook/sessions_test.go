//go:build !windows

package firstlook

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func pipe(t *testing.T, p string) {
	t.Helper()
	if err := syscall.Mkfifo(p, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestStartedIn(t *testing.T) {
	long := strings.Repeat("x", contract.SetupLookHeadBytes)
	for name, c := range map[string]struct{ head, want string }{
		"the first record":                    {`{"cwd":"/a","type":"user"}` + "\n" + `{"cwd":"/b"}`, "/a"},
		"the first one that names one":        {`{"type":"summary"}` + "\n" + `{"cwd":""}` + "\n" + `{"cwd":null}` + "\n" + `{"cwd":7}` + "\n" + `{"cwd":"/a"}`, "/a"},
		"nothing":                             {"", ""},
		"none names one":                      {`{"type":"user"}` + "\n", ""},
		"after lines that are no records":     {"\n\nhello\n[1]\n7\n{\"cwd\n{\"cwd\":\"/a\"}\n", "/a"},
		"only the record's own":               {`{"message":{"cwd":"/a","content":"{\"cwd\":\"/b\"}"},"cwd":"/c"}`, "/c"},
		"not one in what was said":            {`{"message":{"cwd":"/a"},"text":"\"cwd\":\"/b\""}`, ""},
		"cut off after it":                    {`{"cwd":"/a","message":{"content":"` + long, "/a"},
		"cut off in it":                       {`{"type":"user","cwd":"/a/very/lo`, ""},
		"cut off before it":                   {`{"message":{"content":"` + long, ""},
		"another case":                        {`{"CWD":"/a","Cwd":"/b"}`, ""},
		"bad UTF-8 beside it":                 {"{\"x\":\"\xff\xfe\",\"cwd\":\"/a\"}", "/a"},
		"deep":                                {strings.Repeat("[", 60000), ""},
		"deep in the record, and then a good": {`{"x":` + strings.Repeat("[", 20000) + "\n" + `{"cwd":"/a"}`, "/a"},
	} {
		if got := startedIn([]byte(c.head)); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// A session file is data: whatever it holds, the look offers only real folders of this user, and is not held up.
func TestHostileSessionFiles(t *testing.T) {
	w := newWorld(t, "darwin")
	w.make("R ~/play/x", "D ~/.ssh", "D ~/Library/Keychains", "D /Users/anna/dev", "D ~/dev/bad\x1b[31mred", "D /srv/out", "L ~/out -> /srv/out",
		"L ~/root -> /", "D "+sessionAgent(t).Home.Dir+"/skills", "D ~/Documents", "F ~/notes.txt", "D /tmp/x", "L /srv/in -> ~/play/x")
	for _, cwd := range []string{"/", "..", ".", "", "~", "~/play/x", "relative/path", "//", "/dev/null", "/etc", "file:///etc", "\x00", "~\x00/etc"} {
		w.session(cwd)
	}
	for _, p := range []string{"~", "~/", "~/.", "~/..", "/", "/Users", "~/.ssh", "~/.ssh/..", "~/play/../.ssh", "~/play/x/../../../anna/dev", "~//play/x", "/Users/anna/dev",
		"~/dev/bad\x1b[31mred", "~/dev/bad", "~/dev\x00", "~/dev/\xff\xfe", "~/dev\n~/play", "~/out", "/srv/in", "~/root", "~/root/etc", "~/Library/Keychains", "~/Documents",
		sessionAgent(t).Home.Dir + "/skills", "~/notes.txt", "~/gone", "/tmp/x", "~/" + strings.Repeat("a", 300), "~/" + strings.Repeat("a/", 3000) + "a"} {
		if strings.ContainsAny(p, "\xff") {
			// Not one that a JSON writer would make.
			file := w.session("")
			w.file(file, "{\"cwd\":\""+w.path(p)+"\"}\n")
			continue
		}
		w.session(w.path(p))
	}
	projects := filepath.Join(w.settings, "projects")
	pipe(t, filepath.Join(w.dir(projects+"/pipe"), "a.jsonl"))
	pipe(t, projects+"/b.jsonl")
	w.dir(projects + "/folder/c.jsonl")
	good := []byte(`{"cwd":"` + w.path("~/play/x") + `"}` + "\n")
	// Links are not followed: neither a file, nor a folder of sessions.
	w.file(w.path("/srv/out/d.jsonl"), string(good))
	os.Symlink(w.path("/srv/out/d.jsonl"), projects+"/folder/d.jsonl")
	os.Symlink(w.path("/srv/out"), projects+"/linked")
	os.Symlink("/dev/zero", projects+"/folder/e.jsonl")
	// Not where or how a session file is kept.
	w.file(projects+"/f.jsonl", string(good))
	w.file(projects+"/folder/deeper/g.jsonl", string(good))
	w.file(projects+"/folder/h.json", string(good))
	// One line of 200 MB, and the folder after it.
	big := projects + "/folder/i.jsonl"
	w.file(big, `{"message":"`)
	line, err := os.OpenFile(big, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer line.Close()
	for range 20 {
		if _, err := line.Write(bytes.Repeat([]byte("x"), 10<<20)); err != nil {
			t.Fatal(err)
		}
	}
	line.WriteString("\"}\n" + string(good))

	w.o.Cwd = w.home
	if got, want := w.answer(w.look()), "refused ~ home, new ~/my-workspace 0 -"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	f := newFinder(w.o)
	if f.sessions(t.Context()); len(f.used) > 0 {
		t.Errorf("these count as used: %+v", f.used)
	}

	// The same folder counts from a file of the right kind.
	w.session(w.path("~/play/x"))
	if got, want := w.answer(w.look()), "refused ~ home, most_used ~/play/x 1 ~/play/x, new ~/my-workspace 0 -"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

// Only the newest setupLookSessions files are opened, and setupLookHeadBytes of each.
func TestSessionLimits(t *testing.T) {
	w := newWorld(t, "darwin")
	w.make("RS ~/old/a")
	w.dir(w.path("~/new/b"))
	for range contract.SetupLookSessions - 1 {
		w.session(w.path("~/new/b"))
	}
	used := func() string {
		w.o.Cwd = w.home
		f := newFinder(w.o)
		f.sessions(t.Context())
		var out []string
		for _, p := range f.used {
			out = append(out, w.short(p.root))
		}
		return strings.Join(out, " ")
	}
	if got := used(); got != "~/new/b ~/old/a" {
		t.Errorf("with %d files: %s", w.sessions, got)
	}
	w.session(w.path("~/new/b"))
	if got := used(); got != "~/new/b" {
		t.Errorf("with one more: %s", got)
	}

	w = newWorld(t, "darwin")
	w.dir(w.path("~/a"))
	record, file := `{"cwd":"`+w.path("~/a")+`"}`+"\n", w.session("")
	for _, c := range []struct {
		before int
		want   string
	}{{contract.SetupLookHeadBytes - len(record), "~/a"}, {contract.SetupLookHeadBytes - len(record) + 4, ""}} {
		w.file(file, strings.Repeat("\n", c.before)+record)
		if got := used(); got != c.want {
			t.Errorf("a record after %d bytes: %q, want %q", c.before, got, c.want)
		}
	}
}

// The settings folder can be moved, and then only the sessions there count.
func TestSessionsWhereTheSettingsAre(t *testing.T) {
	w := newWorld(t, "darwin")
	w.make("RS ~/old", "D ~/new")
	w.settings = w.path("~/elsewhere")
	w.make("S ~/new")
	w.o.Environ = append(w.o.Environ, sessionAgent(t).Home.DirEnv+"="+w.settings)
	w.o.Cwd = w.home
	if got, want := w.answer(w.look()), "refused ~ home, most_used ~/new 0 ~/new, new ~/my-workspace 0 -"; got != want {
		t.Errorf("%s, want %s", got, want)
	}
	// Neither an agent that is not on says where the person works, nor one that keeps no such files. A link is not followed.
	none := func(why string) {
		t.Helper()
		if got, want := w.answer(w.look()), "refused ~ home, new ~/my-workspace 0 -"; got != want {
			t.Errorf("%s: %s, want %s", why, got, want)
		}
	}
	for i := range w.o.Profiles {
		w.o.Profiles[i].Shown = false
	}
	none("no agent is on")
	for i := range w.o.Profiles {
		w.o.Profiles[i].Shown, w.o.Profiles[i].Level, w.o.Profiles[i].Sessions.Store = true, contract.AgentLevelFull, "database"
	}
	none("another store")
	w.o.Profiles = contract.AgentProfiles()
	if err := os.Rename(w.settings+"/projects", w.path("/srv")); err != nil {
		t.Fatal(err)
	}
	w.make("L ~/elsewhere/projects -> /srv")
	none("the folder of the sessions is a link")

	// Settings right in the home folder make all of that theirs, and nothing else.
	w.make("R /opt/app")
	w.o.Environ = append(w.o.Environ, sessionAgent(t).Home.DirEnv+"="+w.home)
	w.o.Cwd = w.path("/opt/app")
	if got, want := w.answer(w.look()), "repository /opt/app 1 -, new ~/my-workspace 0 -"; got != want {
		t.Errorf("settings right in the home folder: %s, want %s", got, want)
	}
}

// Only a regular file is read, whatever took its place since it was listed.
func TestHead(t *testing.T) {
	w := newWorld(t, "darwin")
	w.file(w.path("~/file"), "0123456789")
	if err := os.Symlink("file", w.path("~/link")); err != nil {
		t.Fatal(err)
	}
	pipe(t, w.path("~/pipe"))
	for name, want := range map[string]string{"file": "0123", "link": "", "pipe": "", "": "", "gone": ""} {
		if got := string(head(filepath.Join(w.home, name), 4)); got != want {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
	}
}

// A home folder with 50 repositories, 20,000 folders and 1,000 sessions. A slow computer may not see all of it, but it stops in
// time all the same, and knows the right folder.
func TestBigHome(t *testing.T) {
	w := newWorld(t, "darwin")
	for i := range 50 {
		w.make(fmt.Sprintf("R ~/dev/group%d/repo%d", i%5, i))
	}
	many := make([]string, 20_000)
	for i := range many {
		many[i] = w.path(fmt.Sprintf("~/work/%d/%d/%d", i%20, i%400, i))
	}
	each(t.Context(), many, func(dir string) error { return os.MkdirAll(dir, 0o755) }, func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	})
	for i := range 1000 {
		w.session(w.path(fmt.Sprintf("~/dev/group%d/repo%d", i%5, i%50)))
	}
	w.o.Cwd = w.path("~/dev/group0/repo0")
	want := "around ~/dev 50 ~/dev/group4/repo49, repository ~/dev/group0/repo0 1 ~/dev/group0/repo0, new ~/my-workspace 0 -"
	for try := 1; ; try++ { // a machine that stands still for a moment gets another chance
		start := time.Now()
		l, err := Look(t.Context(), w.o)
		took := time.Since(start)
		t.Logf("it took %v, complete %v, %v", took, l.Complete, err)
		if took > contract.SetupLookMs*time.Millisecond {
			t.Errorf("the look took %v", took)
		}
		if err != nil && took >= lookFor && try < 5 { // no answer in time at all
			continue
		}
		got := w.answer(l)
		if l.Complete && got == want || !l.Complete && took >= lookFor && strings.HasPrefix(got, "around ~/dev ") {
			return
		}
		if l.Complete || took < lookFor || try == 5 {
			t.Fatalf("%s after %v, want %s", got, took, want)
		}
	}
}

// When the time is over the best that was seen is the answer, and it says that it is not complete.
func TestTimeIsOver(t *testing.T) {
	w := newWorld(t, "darwin")
	w.make("RS ~/dev/app", "RS ~/dev/site", "D ~/dev/slow")
	w.o.Cwd = w.path("~/dev/app")
	f := newFinder(w.o)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	f.open = func(dir string) (*os.File, error) {
		if filepath.Base(dir) == "slow" {
			<-release
		}
		return os.Open(dir)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	want := "around ~/dev 2 ~/dev/site, repository ~/dev/app 1 ~/dev/app, new ~/my-workspace 0 -, not complete"
	if got := w.answer(f.find(ctx)); got != want {
		t.Errorf("a folder that hangs: %s, want %s", got, want)
	}

	// Nothing at all could be seen, but for the folder you are in.
	ctx, cancel = context.WithCancel(t.Context())
	cancel()
	want = "repository ~/dev/app 1 -, usual_name ~/dev 1 -, new ~/my-workspace 0 -, not complete"
	if got := w.answer(newFinder(w.o).find(ctx)); got != want {
		t.Errorf("no time: %s, want %s", got, want)
	}
}

// A disk that does not answer at all ends the look in time, without an answer: that of the folder you are in, and that of
// the one you named.
func TestDiskHangs(t *testing.T) {
	w := newWorld(t, "darwin")
	w.make("D ~/dev")
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	w.o.Disk = func(string) bool { <-release; return false }
	for _, at := range []struct{ cwd, folder string }{{w.path("~/dev"), ""}, {w.home, w.path("~/dev")}} {
		w.o.Cwd, w.o.Folder = at.cwd, at.folder
		start := time.Now()
		l, err := Look(t.Context(), w.o)
		if took := time.Since(start); err == nil || took > contract.SetupLookMs*time.Millisecond {
			t.Errorf("%+v: %+v, %v after %v", at, l, err, took)
		}
	}
}
