package values

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

func thirdCount(calls []string, what string) (n int) {
	for _, c := range calls {
		if strings.HasPrefix(c, what) {
			n++
		}
	}
	return n
}

// T1: GET /v1/projects fails for an hour, while git has let go of a file, and as a control after an ordinary edit.
func TestThirdAHubThatFails(t *testing.T) {
	for _, c := range []string{"edit", "git rm --cached"} {
		t.Run(c, func(t *testing.T) {
			d := newDesk(t, newHub(), "dev_mac")
			d.settled(t, "shop/.env", "KEY=s3cret-one\n")
			d.settled(t, "shop/.env.local", "KEY=s3cret-loc\n")
			git := d.repository(t, ".env")
			d.ticks(t, 1)
			d.welcome(t)
			d.ticks(t, 4)
			if c == "edit" {
				d.edit(t, "shop/.env.local", "KEY=s3cret-two\n")
			} else {
				git("rm", "-q", "--cached", ".env")
			}
			d.hub.calls = nil
			d.hub.before = func(what string) error { return contract.NewError(contract.CodeUnavailable, "down") }
			d.ticks(t, searchTicks*2)
			n := len(d.hub.calls)
			d.hub.before = nil
			t.Logf("%s: %d requests in an hour while the hub fails", c, n)
			if n > 20 {
				t.Errorf("%d requests in an hour: no pause", n)
			}
		})
	}
}

// T2, T6: two folders whose names differ in the form of Unicode alone.
func TestThirdTwins(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("one folder here")
	}
	for _, c := range []struct{ name, nfd, nfc string }{
		{"only the decomposed one has it", "shop/Cafe\u0301/.env", "shop/Caf\u00e9/readme"},
		{"only the composed one has it", "shop/Cafe\u0301/readme", "shop/Caf\u00e9/.env"},
		{"both have it", "shop/Cafe\u0301/.env", "shop/Caf\u00e9/.env"},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := newDesk(t, newHub(), "dev_mac")
			d.settled(t, c.nfd, "KEY=s3cret-decomposed\n")
			d.settled(t, c.nfc, "KEY=s3cret-composed\n")
			d.welcome(t)
			d.ticks(t, 4)
			d.hub.calls = nil
			d.ticks(t, searchTicks*2)
			n := len(d.hub.calls)
			t.Logf("%s: sent %v, %d requests in an hour (%d a day), status %q", c.name, d.sent("shop/Caf\u00e9/.env"), n, n*24, d.w.Lines())
			if n > 4 || !d.sent("shop/Caf\u00e9/.env") {
				t.Errorf("no rest, or not sent")
			}
			if d.reads(c.nfd) != "KEY=s3cret-decomposed\n" || d.reads(c.nfc) != "KEY=s3cret-composed\n" {
				t.Errorf("a file changed: %q %q", d.reads(c.nfd), d.reads(c.nfc))
			}
		})
	}
}

// T5: a project gets private while a file of another computer comes: what the hub hears of it then.
func TestThirdPrivateWhileItComes(t *testing.T) {
	for _, at := range []string{"values", "copy"} {
		t.Run(at, func(t *testing.T) {
			o := newHome(t)
			d, other := o.add(t, "dev_pro", "MacBook-Pro"), o.add(t, "dev_air", "MacBook-Air")
			kept := &fakes.Kept{}
			d.w.Spaces = keptIn(d.space, kept)
			d.settled(t, "shop/.env", "KEY=s3cret-one\nMINE=s3cret-mine\n")
			other.settled(t, "shop/.env", "KEY=s3cret-one\nTHEIRS=s3cret-theirs\n")
			other.welcome(t)
			d.hub.calls = nil
			d.at(at, func() { kept.Set("shop", contract.KeepKept) })
			d.welcome(t)
			t.Logf("private at %q: asked %q; the hub knows here %q; the file here: %q", at, d.hub.calls, o.file("shop", ".env").Names, d.reads("shop/.env"))
			i := slices.Index(d.hub.calls, at)
			for _, c := range d.hub.calls[i+1:] {
				if c != "projects" && c != "values" {
					t.Errorf("after the project was private the hub was asked %q", c)
				}
			}
		})
	}
}

// T7: a .env in a folder without git, and right in the linked folder.
func TestThirdWithoutGit(t *testing.T) {
	d := newDesk(t, newHub(), "dev_mac")
	d.projects = []contract.Project{listed("shop"), {SpaceID: spc, Root: "", Kind: contract.ProjectWorkspace, State: contract.ProjectPresent}}
	d.settled(t, "shop/.env", "KEY=s3cret-one\n")
	d.settled(t, "tools/.env", "KEY=s3cret-two\n")
	d.settled(t, ".env", "KEY=s3cret-three\n")
	d.welcome(t)
	d.ticks(t, 4*searchTicks)
	d.welcome(t)
	for _, f := range d.hub.files {
		t.Logf("the hub has %s/%s %q", f.Root, f.Name, f.Names)
	}
	t.Logf("status %q", d.w.Lines())
	if len(d.hub.files) < 3 && len(d.w.Lines()) == 0 {
		t.Errorf("%d of 3 files are at the hub, and no line names the others", len(d.hub.files))
	}
}

// T8: what the last look passed by, private or left out by a rule, syncs again. No welcome comes.
func TestThirdSyncsAgain(t *testing.T) {
	for _, how := range []string{"private", "rule"} {
		for _, what := range []string{"edited", "new"} {
			t.Run(how+"/"+what, func(t *testing.T) {
				d := newDesk(t, newHub(), "dev_mac")
				kept := &fakes.Kept{}
				d.w.Spaces = keptIn(d.space, kept)
				d.settled(t, "shop/.env", "KEY=s3cret-one\n")
				d.settled(t, "shop/readme", "x")
				d.welcome(t)
				d.ticks(t, 4)
				if how == "private" {
					kept.Set("shop", contract.KeepKept)
				} else {
					d.write(t, ".lunafoldignore", "shop/\n")
					d.touch(t, ".", -2*time.Hour)
				}
				d.ticks(t, 4)
				d.welcome(t)
				d.ticks(t, 4)
				name := "shop/.env"
				if what == "new" {
					name = "shop/.env.local"
				}
				d.edit(t, name, "KEY=s3cret-two\n")
				d.ticks(t, 4)
				d.hub.calls = nil
				if how == "private" {
					kept.Set("shop", contract.KeepNone) // "Sync again"
				} else {
					d.remove(t, ".lunafoldignore")
					d.touch(t, ".", -time.Hour)
				}
				d.ticks(t, 24*2*searchTicks) // a day
				put := thirdCount(d.hub.calls, "put "+name)
				t.Logf("%s, %s: a day later the hub got it %d times, asked %d times; status %q", how, what, put, len(d.hub.calls), d.w.Lines())
				if put == 0 {
					t.Errorf("%s did not go in a day", name)
				}
				d.hub.calls = nil
				d.welcome(t)
				if put == 0 {
					t.Logf("at the next welcome: %q", d.hub.calls)
				}
			})
		}
	}
}

// What a search costs in projects as people have them: many folders.
func TestThirdCostOfASearch(t *testing.T) {
	if os.Getenv("THIRD_COST") == "" {
		t.Skip()
	}
	d := newDesk(t, newHub(), "dev_mac")
	d.projects = nil
	files := 0
	for i := range 100 {
		root := fmt.Sprintf("p%03d", i)
		d.write(t, root+"/.git/HEAD", "x")
		d.settled(t, root+"/.env", "A=s3cret-1\n")
		for j := range 200 {
			for k := range 10 {
				d.write(t, fmt.Sprintf("%s/src/m%02d/s%02d/f%d.ts", root, j/20, j%20, k), "x")
				files++
			}
		}
		for j := range 20 { // none of it is looked at
			d.write(t, fmt.Sprintf("%s/node_modules/m%d/.env", root, j), "A=s3cret-never\n")
		}
		d.projects = append(d.projects, listed(root))
	}
	took := func(what string, f func()) {
		at := time.Now()
		f()
		t.Logf("%s: %v", what, time.Since(at).Round(time.Millisecond))
	}
	t.Logf("100 projects, %d files in 20,000 folders", files)
	took("the first look", func() { d.welcome(t) })
	took("a second look", func() { d.welcome(t) })
	d.ticks(t, 2)
	d.hub.calls = nil
	took("a tick at rest", func() { d.ticks(t, 1) })
	d.w.searched = time.Time{}
	took("a search", func() { d.ticks(t, 1) })
	d.asked(t, "the search")
	if slices.Contains(d.secrets, "s3cret-never") || slices.ContainsFunc(d.hub.files, func(f contract.ValuesFile) bool { return strings.Contains(f.Name, "node_modules") }) {
		t.Error("a file in node_modules was read")
	}
}

// A random day: files, stubs, folders, links, repositories, rules and private folders come and go, at rest and while a look runs, with a hub
// that fails now and then. No step may panic (no guard here), nothing private goes, and at rest the hub has the newest text of each file that
// may go, nothing of those that stay, and hears no more.
func TestThirdStories(t *testing.T) {
	n, _ := strconv.Atoi(os.Getenv("THIRD_SEEDS"))
	from, _ := strconv.Atoi(os.Getenv("THIRD_FROM"))
	for seed := from; seed < from+max(n, 20); seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			thirdStory(t, uint64(seed))
		})
	}
}

func thirdStory(t *testing.T, seed uint64) {
	r := rand.New(rand.NewPCG(seed, 9))
	o := newHome(t)
	d := o.add(t, "dev_mac", "MacBook")
	kept, private := &fakes.Kept{}, map[string]bool{}
	d.w.Spaces = keptIn(d.space, kept)
	d.write(t, "real.txt", "KEY=s3cret-link\n")
	d.write(t, "shop/readme", "x")
	dirs := []string{"shop", "shop", "shop/api", "shop/apps/web", "shop/vendor/lib", "tool", "shop/Cafe\u0301", "shop/node_modules/x", "shop/dist/y"}
	names := []string{".env", ".env", ".env.local"}
	var story []string
	count := 0
	abs := func(rel string) string { return filepath.Join(d.space, filepath.FromSlash(rel)) }
	stampDirs := func(rel string) { // each change gives its folder another time
		for p := rel; ; p = path.Dir(p) {
			if _, err := os.Stat(abs(p)); err == nil {
				count++
				at := d.clock.Now().Add(time.Duration(count) * time.Microsecond)
				_ = os.Chtimes(abs(p), at, at)
			}
			if p == "." || p == path.Dir(p) {
				return
			}
			p2 := path.Dir(p)
			if _, err := os.Stat(abs(p2)); err != nil {
				continue
			}
			if p2 != path.Dir(rel) { // only the folder in which something changed
				return
			}
		}
	}
	listedNow := func() {
		d.projects = []contract.Project{listed("shop"), {SpaceID: spc, Root: "", Kind: contract.ProjectWorkspace, State: contract.ProjectPresent}}
		for _, p := range []string{"tool", "shop/vendor/lib"} {
			if _, err := os.Stat(abs(p + "/.git")); err == nil {
				d.projects = append(d.projects, listed(p))
			}
		}
	}
	newProject := false
	op := func() {
		dir, name := dirs[r.IntN(len(dirs))], names[r.IntN(len(names))]
		rel := dir + "/" + name
		say := func(f string, a ...any) { story = append(story, fmt.Sprintf(f, a...)) }
		if _, err := os.Lstat(abs(rel)); err == nil && r.IntN(4) == 0 {
			_ = os.Remove(abs(rel))
			stampDirs(rel)
			say("rm %s", rel)
			return
		}
		switch k := r.IntN(20); {
		case k < 8:
			count++
			text := fmt.Sprintf("KEY=s3cret-%d-%d\n", seed, count)
			switch r.IntN(8) {
			case 0:
				text = "KEY=\n"
			case 1:
				text = ""
			case 2:
				text = "K\x00E\x00Y"
			}
			if st, err := os.Lstat(abs(rel)); err == nil && !st.Mode().IsRegular() {
				_ = os.Remove(abs(rel))
			}
			d.edit(t, rel, text)
			stampDirs(rel)
			say("write %s %q", rel, text)
		case k == 8: // moved in with an old time
			count++
			d.write(t, "tmp.txt", fmt.Sprintf("KEY=s3cret-%d-%d\n", seed, count))
			d.touch(t, "tmp.txt", -time.Duration(r.IntN(1000))*time.Hour)
			_ = os.MkdirAll(filepath.Dir(abs(rel)), 0o755)
			_ = os.Remove(abs(rel))
			d.move(t, "tmp.txt", rel)
			stampDirs(rel)
			say("old file to %s", rel)
		case k == 9:
			to := dir + "/" + names[r.IntN(len(names))]
			if _, err := os.Lstat(abs(rel)); err == nil && to != rel {
				_ = os.Remove(abs(to))
				d.move(t, rel, to)
				stampDirs(rel)
				say("mv %s %s", rel, to)
			}
		case k == 10:
			for _, p := range [][2]string{{"shop/api", "shop/apps/api"}, {"shop/apps/api", "shop/api"}} {
				if _, err := os.Stat(abs(p[0])); err == nil {
					_ = os.RemoveAll(abs(p[1]))
					_ = os.MkdirAll(filepath.Dir(abs(p[1])), 0o755)
					d.move(t, p[0], p[1])
					stampDirs(p[0])
					stampDirs(p[1])
					say("mv %s %s", p[0], p[1])
					break
				}
			}
		case k == 11:
			p := []string{"shop/api", "shop/apps/web", "shop/apps", "shop/Cafe\u0301"}[r.IntN(4)]
			_ = os.RemoveAll(abs(p))
			stampDirs(p)
			say("rm -r %s", p)
		case k == 12 || k == 13:
			p := []string{".lunafoldignore", "shop/.lunafoldignore", "shop/.gitignore", "shop/apps/.lunafoldignore"}[r.IntN(4)]
			text := []string{".env.local\n", "dist/\n", "other\n", "api/\n"}[r.IntN(4)]
			if _, err := os.Stat(abs(p)); err == nil && r.IntN(2) == 0 {
				_ = os.Remove(abs(p))
				stampDirs(p)
				say("rm %s", p)
			} else {
				d.edit(t, p, text)
				if err != nil {
					stampDirs(p)
				}
				say("rule %s %q", p, text)
			}
		case k == 14:
			p := []string{"tool", "shop/vendor/lib"}[r.IntN(2)]
			if _, err := os.Stat(abs(p + "/.git")); err != nil {
				d.write(t, p+"/.git/HEAD", "x")
				stampDirs(p + "/.git")
				newProject = true
				say("git init %s", p)
			}
		case k == 15:
			_ = os.MkdirAll(filepath.Dir(abs(rel)), 0o755)
			_ = os.Remove(abs(rel))
			if symlink(t, abs("real.txt"), abs(rel)) {
				say("link %s", rel)
			}
			stampDirs(rel)
		case k == 16 && os.Getenv("THIRD_PRIVATE") != "0":
			p := []string{"tool", "shop/api"}[r.IntN(2)]
			if private[p] = !private[p]; private[p] {
				kept.Set(p, contract.KeepKept)
			} else {
				kept.Set(p, contract.KeepNone)
				newProject = true // what the daemon should do, and does not (TestThirdSyncsAgain)
			}
			say("private %s %v", p, private[p])
		case k == 17:
			if data, err := os.ReadFile(abs(rel)); err == nil {
				d.edit(t, rel, string(data))
				say("same text %s", rel)
			}
		}
	}
	failing := false
	check := func(what string) {
		for p, is := range private {
			if is && (strings.HasPrefix(what, "put "+p+"/") || p == "shop/api" && strings.HasPrefix(what, "put shop/api/")) {
				t.Errorf("seed %d: %q while it was private", seed, what)
			}
		}
	}
	during := 0
	d.hub.before = func(what string) error {
		check(what)
		if during > 0 {
			if during--; during == 0 {
				story = append(story, "  during "+what+":")
				op()
				op()
			}
		}
		if failing && r.IntN(4) == 0 {
			story = append(story, "  fails "+what)
			return contract.NewError(contract.CodeUnavailable, "down")
		}
		return nil
	}
	tick := func(n int) {
		for range n {
			listedNow()
			if newProject { // values.changed
				newProject = false
				d.welcome(t)
			}
			d.ticks(t, 1)
		}
	}
	listedNow()
	d.welcome(t)
	for range 40 {
		switch r.IntN(12) {
		case 0:
			during = 1 + r.IntN(4)
			d.welcome(t)
			during = 0
		case 1:
			failing = !failing
		case 2:
			spaces := d.w.Spaces
			story = append(story, "restart")
			d.restart()
			d.w.Spaces = spaces
			d.welcome(t)
		case 3:
			d.w.wait = 0
			if d.w.changed() || d.w.rest > 0 {
				d.w.look(t.Context())
			}
			d.w.wait = lookInterval
			story = append(story, "flush")
		default:
			if r.IntN(4) == 0 {
				during = 1 + r.IntN(4)
			}
			op()
		}
		tick(r.IntN(4))
	}
	during, failing = 0, false
	tick(3*searchTicks + 10)
	before := len(d.hub.calls)
	tick(2 * searchTicks)
	if after := d.hub.calls[before:]; len(after) > 0 {
		t.Errorf("seed %d: at rest the hub was asked %d times in an hour: %q", seed, len(after), after[:min(len(after), 12)])
	}
	// What has to be there, by the disk alone.
	rules := func(rel string) bool { // whether a rule leaves it out
		out := false
		parts := strings.Split(rel, "/")
		for i := range parts {
			in := strings.Join(parts[:i], "/")
			for _, f := range []string{".gitignore", ".lunafoldignore"} {
				data, err := os.ReadFile(filepath.Join(abs("."), filepath.FromSlash(in), f))
				if err != nil {
					continue
				}
				for _, line := range strings.Fields(string(data)) {
					if strings.HasSuffix(line, "/") {
						out = out || slices.Contains(parts[i:len(parts)-1], strings.TrimSuffix(line, "/"))
					} else if f == ".lunafoldignore" {
						out = out || slices.Contains(parts[i:], line)
					}
				}
			}
		}
		return out || slices.Contains(parts, "node_modules")
	}
	want := map[string]string{}
	_ = filepath.WalkDir(d.space, func(p string, e os.DirEntry, err error) error {
		if err != nil || e.IsDir() || !contract.IsValuesFile(e.Name()) || !e.Type().IsRegular() {
			return nil
		}
		rel, _ := filepath.Rel(d.space, p)
		rel = filepath.ToSlash(rel)
		root := ""
		for q := path.Dir(rel); q != "."; q = path.Dir(q) {
			if _, err := os.Stat(abs(q + "/.git")); err == nil {
				root = q
				break
			}
		}
		data, _ := os.ReadFile(p)
		if root == "" || rules(rel) || !strings.Contains(string(data), "s3cret") || private["shop/api"] && strings.HasPrefix(rel, "shop/api/") || private["tool"] && strings.HasPrefix(rel, "tool/") {
			return nil
		}
		want[norm.NFC.String(root+"\x00"+strings.TrimPrefix(rel, root+"/"))] = string(data)
		return nil
	})
	for at, text := range want {
		root, name, _ := strings.Cut(at, "\x00")
		if has := o.recoverable(t, root, name); has != text {
			t.Errorf("seed %d: the hub has %q of %s/%s, and the disk %q; status %q", seed, has, root, name, text, d.w.Lines())
		}
	}
	for _, f := range d.hub.files {
		if data, err := os.ReadFile(onDisk(d.w.Spaces()[0], f.ValuesFileRef)); err == nil && !strings.Contains(string(data), "s3cret") && !strings.Contains(string(data), "\x00") {
			continue // a file without a value takes nothing from the copies
		}
		if at := f.Root + "\x00" + f.Name; want[at] == "" && len(f.Names) > 0 && !private[f.Root] && !strings.HasPrefix(f.Root+"/"+f.Name, "shop/api/") {
			t.Errorf("seed %d: the hub still has the names %q of %s/%s, which has none that may go", seed, f.Names, f.Root, f.Name)
		}
	}
	for _, l := range d.w.Lines() {
		if strings.Contains(l, "wait to go up") || l == faultLine {
			t.Errorf("seed %d: at rest the status says %q", seed, l)
		}
	}
	if t.Failed() {
		t.Logf("seed %d:\n%s", seed, strings.Join(story, "\n"))
	}
}
