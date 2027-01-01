package sync

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	gosync "sync"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// More of what people do on an ordinary day than TestCapitalsInAnyOrder has: git's lock that stays for a while, files that stay in a folder, a
// checkout that spells a folder in another way, a.txt to A.txt to b.txt, a save under a spelling that somebody typed, whole folders that go, a full
// disk, a program that holds a file (on a PC), a command in a folder of the server, and a server whose disk keeps the two names apart
// (NAMES_A_APART: a folder there). NAMES_A_FROM is the first story, NAMES_A_SEEDS how many.
func TestNamesA(t *testing.T) {
	onOnePlace(t)
	seeds, first := 40, int64(1)
	if n, err := strconv.Atoi(os.Getenv("NAMES_A_SEEDS")); err == nil {
		seeds = n
	}
	if n, err := strconv.ParseInt(os.Getenv("NAMES_A_FROM"), 10, 64); err == nil {
		first = n
	}
	for seed := first; seed < first+int64(seeds); seed++ {
		t.Run(fmt.Sprintf("s%de", seed), func(t *testing.T) {
			t.Parallel()
			namesStory(t, rand.New(rand.NewSource(seed)), seed)
		})
	}
}

// otherCase gives the first letter of n the other size.
func otherCase(n string) string {
	if n == "" {
		return n
	}
	if up := strings.ToUpper(n[:1]) + n[1:]; up != n {
		return up
	}
	return strings.ToLower(n[:1]) + n[1:]
}

// aside reports what the story does not compare: git's own files, and what stays in a folder.
func asideOf(p string) (git, left bool) {
	for _, n := range strings.Split(strings.ToLower(p), "/") {
		git, left = git || n == ".git", left || n == "build"
	}
	return git, left
}

// has are the files and folders of d without git's and without what stays.
func (d *device) namesHere() (files, folders []string) {
	for p, text := range d.contents() {
		if git, left := asideOf(p); git || left || baseOf(p) == ".gitignore" {
			continue
		}
		if text == "/" {
			folders = append(folders, p)
		} else {
			files = append(files, p)
		}
	}
	slices.Sort(files)
	slices.Sort(folders)
	return files, folders
}

func namesStory(t *testing.T, r *rand.Rand, seed int64) {
	c := newCluster(t)
	clock := func() deviceOption {
		return withClock(skewed{contract.SystemClock, time.Duration(max(0, r.Intn(5)-2)) * 3 * time.Minute})
	}
	ds := []*device{c.device("Alpha", contract.DeviceLaptop, clock()), c.device("Beta", contract.DeviceLaptop, clock())}
	var box *device
	var cmd *jobsHere
	apart := false
	if seed%2 == 0 {
		opts := []deviceOption{clock()}
		if dir := os.Getenv("NAMES_A_APART"); dir != "" && seed%4 == 0 {
			apart = true
			root := filepath.Join(dir, fmt.Sprint("box", seed))
			if err := os.MkdirAll(root, 0o755); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(root) })
			opts = append(opts, withRoot(root))
		}
		box = c.device("Box", contract.DeviceMachine, opts...)
		ds = append(ds, box)
		if seed%3 == 0 {
			cmd = runs(box)
		}
	}
	var mu gosync.Mutex
	var told []string
	say := func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		told = append(told, fmt.Sprintf(format, args...))
	}
	n, over, wrote := 0, map[string]bool{}, map[string]bool{}
	write := func(d *device, p string) {
		if st, err := os.Stat(d.abs(p)); err == nil && st.IsDir() {
			return
		}
		if at, err := os.Stat(d.abs(parentOf(p))); err == nil && !at.IsDir() {
			return
		}
		n++
		text := fmt.Sprintf("text %d%s", n, strings.Repeat(".", n))
		was, there := d.read(p)
		if err := errors.Join(os.MkdirAll(filepath.Dir(d.abs(p)), 0o755), os.WriteFile(d.abs(p), []byte(text), 0o644)); err != nil {
			say("%s cannot write %s: %v", d.name, p, err)
			return
		}
		if there {
			over[was] = true
		}
		wrote[text] = true
		say("%s writes %q at %s", d.name, text, p)
	}
	for _, p := range []string{"c/f0.txt", "c/d/f1.txt", "c/d/e/f2.txt"} {
		write(ds[0], p)
	}
	ds[0].write("c/d/.gitignore", "build/\n")
	repository := seed%3 > 0
	if repository {
		id := objectID("base")
		ds[0].write("c/d/"+objectPath(id), "zlib bytes of "+id)
		for p, text := range map[string]string{"HEAD": "ref: refs/heads/main\n", "refs/heads/main": id + "\n", "refs/tags/v1": id + "\n"} {
			ds[0].write("c/d/.git/"+p, text)
		}
	}
	rounds(2, ds...)
	for _, d := range ds {
		d.hook(func(st *testStorage) {
			st.onCommitted = func(req contract.CommitRequest, res contract.CommitResult) {
				var what []string
				for _, ch := range req.Changes {
					what = append(what, string(ch.Op)+" "+ch.Path)
				}
				say("   %s commits %d: %q", d.name, res.Seq, what)
			}
		})
	}
	cut, full, locks, held := map[*device]bool{}, map[*device]bool{}, map[*device]bool{}, map[*device][]*os.File{}
	line := func(d *device, off bool) {
		cut[d] = off
		d.hook(func(st *testStorage) {
			if st.onAsk = nil; off {
				st.onAsk = func() error { return contract.NewError(contract.CodeUnavailable, "the line is cut") }
			}
		})
	}
	disk := func(d *device, no bool) {
		full[d] = no
		d.hook(func(st *testStorage) {
			if st.onGetBlob = nil; no {
				st.onGetBlob = func(string) error { return syscall.ENOSPC }
			}
		})
	}
	lock := func(d *device, on bool) {
		at := d.spelled("c/d/.git")
		if !on {
			_ = filepath.WalkDir(d.root, func(p string, e fs.DirEntry, _ error) error {
				if e != nil && e.Name() == "index.lock" {
					_ = os.Remove(p)
				}
				return nil
			})
		} else if at == "" || os.WriteFile(d.abs(at+"/index.lock"), nil, 0o644) != nil {
			return
		}
		locks[d] = on
		say("%s has git's lock: %v", d.name, on)
	}
	move := func(d *device, p, to string) bool {
		if _, err := os.Lstat(d.abs(to)); err == nil && !strings.EqualFold(p, to) {
			return false
		} else if err == nil && apart && d == box {
			return false // the two are there beside each other
		}
		if err := renameDir(d.abs(p), d.abs(to)); err != nil {
			say("%s cannot rename %s: %v", d.name, p, err)
			return false
		}
		say("%s renames %s to %s", d.name, p, to)
		return true
	}
	step := func(d *device, what int) {
		files, folders := d.namesHere()
		pick := func(of []string) string {
			if len(of) == 0 {
				return ""
			}
			return of[r.Intn(len(of))]
		}
		switch {
		case what < 5: // a folder or a file gets other capitals
			of := folders
			if what > 2 {
				of = files
			}
			if p := pick(of); p != "" {
				move(d, p, joinPath(parentOf(p), otherCase(baseOf(p))))
			}
		case what < 8: // a save
			if p := pick(files); p != "" {
				write(d, p)
			}
		case what < 10: // a save under a spelling that somebody typed
			segs := strings.Split([]string{"c/f0.txt", "c/d/f1.txt", "c/d/e/f2.txt", "c/d/e/f3.txt", "c/g/f4.txt"}[r.Intn(5)], "/")
			for i := range segs {
				if r.Intn(3) == 0 {
					segs[i] = otherCase(segs[i])
				}
			}
			write(d, strings.Join(segs, "/"))
		case what == 10:
			if p := pick(files); p != "" {
				text := d.mustText(p)
				if err := os.Remove(d.abs(p)); err != nil {
					say("%s cannot delete %s: %v", d.name, p, err)
					return
				}
				over[text] = true
				say("%s deletes %s", d.name, p)
			}
		case what == 11: // a whole folder goes
			if p := pick(folders); strings.Contains(p, "/") { // never all: the guard for many deletes would ask
				for text := range textsIn(t, d.abs(p)) {
					over[text] = true
				}
				err := os.RemoveAll(d.abs(p))
				say("%s deletes the folder %s: %v", d.name, p, err)
			}
		case what < 14: // a checkout of a branch that spells the folder in another way, with other texts or the same
			p := pick(folders)
			if p == "" {
				return
			}
			to, other := joinPath(parentOf(p), otherCase(baseOf(p))), r.Intn(2) == 0
			if _, err := os.Lstat(d.abs(to)); err == nil && apart && d == box {
				return
			}
			say("%s checks out a branch where %s is %s, with other texts: %v", d.name, p, to, other)
			texts := map[string]string{}
			for _, f := range files {
				if isUnder(f, p) {
					text := d.mustText(f)
					if os.Remove(d.abs(f)) != nil {
						continue
					}
					texts[strings.TrimPrefix(f, p)] = text
				}
			}
			for _, f := range slices.Backward(folders) {
				if isUnder(f, p) {
					_ = os.Remove(d.abs(f)) // what is not empty stays
				}
			}
			for _, f := range slices.Sorted(maps.Keys(texts)) {
				if other {
					over[texts[f]] = true
					write(d, to+f)
					continue
				}
				if err := errors.Join(os.MkdirAll(filepath.Dir(d.abs(to+f)), 0o755), os.WriteFile(d.abs(to+f), []byte(texts[f]), 0o644)); err != nil {
					t.Fatal(err)
				}
			}
		case what == 14: // a.txt to A.txt to b.txt
			if p := pick(files); p != "" {
				mid := joinPath(parentOf(p), otherCase(baseOf(p)))
				if move(d, p, mid) {
					if r.Intn(3) == 0 {
						write(d, mid)
					}
					n++
					last := joinPath(parentOf(p), fmt.Sprintf("b%d.txt", n))
					if r.Intn(2) == 0 {
						last = joinPath(parentOf(p), fmt.Sprintf("f%d.txt", r.Intn(5)))
					}
					move(d, mid, last)
				}
			}
		case what == 15:
			if repository {
				lock(d, !locks[d])
			}
		case what == 16: // what stays in the folder
			if at := d.spelled("c/d"); at != "" {
				n++
				d.write(fmt.Sprintf("%s/build/out%d.bin", at, n), fmt.Sprintf("made here %d", n))
				say("%s makes something in %s/build", d.name, at)
			}
		case what == 17:
			if p := pick(files); p != "" {
				if f, err := os.Open(d.abs(p)); err == nil {
					held[d] = append(held[d], f)
					say("a program on %s has %s open", d.name, p)
				}
			}
		case what == 18:
			for _, f := range held[d] {
				_ = f.Close()
			}
			held[d] = nil
			say("the programs on %s end", d.name)
		case what == 19 && cmd != nil:
			cmd.mu.Lock()
			in := slices.Clone(cmd.in)
			cmd.mu.Unlock()
			if len(in) > 0 {
				cmd.end(in[0])
				say("the command in %s ends", in[0])
			} else if at := box.spelled("c/d"); at != "" {
				say("a command begins in %s: %v", at, cmd.ask(at))
			}
		}
	}
	for range 8 + r.Intn(20) {
		d := ds[r.Intn(len(ds))]
		switch what := r.Intn(44); {
		case what < 20:
			step(d, what)
		case what < 23:
			line(d, !cut[d])
			say("%s is offline: %v", d.name, cut[d])
		case what == 23:
			d.restart()
			say("%s starts again", d.name)
		case what < 26:
			disk(d, !full[d])
			say("the disk of %s is full: %v", d.name, full[d])
		case what == 26:
			d.lie(func(l *lies) { l.expired = true })
			_, err := d.s.Apply(testCtx(t), testNS)
			say("%s lists the index: %v", d.name, err)
		default:
			if o := ds[r.Intn(len(ds))]; what > 36 && o != d {
				n := 1 + r.Intn(2)
				d.whileItSends(o, func() {
					say("%s sends, and meanwhile:", d.name)
					for range n {
						step(o, r.Intn(17))
					}
				})
			}
			_, err := d.s.Flush(testCtx(t), testNS)
			d.onCommit(nil)
			_, err2 := d.s.Apply(testCtx(t), testNS)
			say("%s sends and takes: %v", d.name, errors.Join(err, err2))
		}
	}
	for _, d := range ds {
		line(d, false)
		disk(d, false)
		lock(d, false)
		step(d, 18)
	}
	if cmd != nil {
		cmd.mu.Lock()
		cmd.in = nil
		cmd.mu.Unlock()
	}
	say("all is well again")
	waits, err := untilCalm(t, ds...)
	if err != nil {
		t.Errorf("STUCK: %v", err)
	}
	if len(waits) > 0 {
		t.Errorf("WAITS: %q", waits)
	}
	if os.Getenv("NAMES_A_HASTE") == "" {
		time.Sleep(gitRetry + gitRetry/4) // what a program refused is tried again after that
	}
	if waits, err = untilCalm(t, ds...); err != nil || len(waits) > 0 {
		t.Errorf("WAITS after the next try: %q, %v", waits, err)
	}
	head := c.base.Head(testNS)
	for range 3 {
		for _, d := range ds {
			_, err1 := d.s.Apply(testCtx(t), testNS)
			err2 := d.s.Rescan(testCtx(t), testNS)
			_, err3 := d.s.Flush(testCtx(t), testNS)
			if err := errors.Join(err1, err2, err3); err != nil {
				t.Errorf("STUCK at rest: %s: %v", d.name, err)
			}
		}
	}
	if now := c.base.Head(testNS); now != head {
		t.Errorf("ENDLESS: the hub still gets changes at rest: %d, then %d", head, now)
	}
	files := func(all map[string]string) (out, git map[string]string) {
		out, git = map[string]string{}, map[string]string{}
		for p, text := range all {
			g, left := asideOf(p)
			switch {
			case text == "/" || left:
			case g:
				git[p] = text
			default:
				out[p] = text
			}
		}
		return out, git
	}
	hub, hubGit := files(c.tree())
	all := map[string]bool{}
	for _, d := range ds {
		got, git := files(d.contents())
		named := func(p string) bool {
			for _, w := range d.report().Warnings {
				if at, _ := w.Details["path"].(string); at != "" && isUnder(p, at) {
					return true
				}
			}
			return false
		}
		if apart && d == box { // what it has beside the others under another spelling stays there, and is named
			for p := range got {
				if _, there := hub[p]; !there && named(p) {
					delete(got, p)
				}
			}
			for p := range git {
				if _, there := hubGit[p]; !there && named(p) {
					delete(git, p)
				}
			}
		}
		if !maps.Equal(got, hub) {
			d.inEngine(func(e *engine) {
				for q, it := range e.deferred {
					t.Logf("WAITING at rest on %s: %s %s, tries %d, next look in %v", d.name, it.op, q, it.tries, e.deferAt.Sub(e.clock().Now()))
				}
			})
			t.Errorf("SIDES: %s has\n  %v\nand the hub\n  %v", d.name, got, hub)
		}
		if !maps.Equal(git, hubGit) {
			t.Errorf("GIT: %s has\n  %v\nand the hub\n  %v", d.name, slices.Sorted(maps.Keys(git)), slices.Sorted(maps.Keys(hubGit)))
		}
		for text := range textsIn(t, d.root) {
			all[text] = true
		}
		for text := range d.keptTexts() {
			all[text] = true
		}
		for _, w := range d.report().Warnings {
			if w.Code == contract.WarnUnsafePath && !(apart && d == box) {
				t.Errorf("WARN: %s says at rest: %s %v", d.name, w.Message, w.Details)
			}
		}
	}
	for _, text := range slices.Sorted(maps.Keys(wrote)) {
		if !over[text] && !all[text] {
			t.Errorf("LOST: %q", text)
		}
	}
	if t.Failed() {
		mu.Lock()
		defer mu.Unlock()
		t.Logf("%d lines of the story (a disk apart: %v):\n  %s", len(told), apart, strings.Join(told, "\n  "))
	}
}

// Both wrote a file, and Alpha gave it or its folder other capitals. The first of the two steps of the old name has no room on Beta, is missing at the
// hub, or Beta starts again in between. The new name waits for it, nothing else does, Beta says why, and in the end all is there once.
func TestNamesADirect(t *testing.T) {
	onOnePlace(t)
	for _, way := range []struct {
		name string
		then func(a *device)
		at   string
		last string
	}{
		{"file", func(a *device) { a.rename("work/notes.txt", "work/Notes.txt") }, "work/Notes.txt", "alpha"},
		{"folder", func(a *device) { a.rename("work", "Work") }, "Work/notes.txt", "alpha"},
		{"file and text", func(a *device) { a.write("work/notes.txt", "alpha 2"); a.rename("work/notes.txt", "work/Notes.txt") }, "work/Notes.txt", "alpha 2"},
		{"folder and text", func(a *device) { a.write("work/notes.txt", "alpha 2"); a.rename("work", "Work") }, "Work/notes.txt", "alpha 2"},
	} {
		for _, what := range []string{"well", "no room", "missing", "restart", "line"} {
			t.Run(way.name+", "+what, func(t *testing.T) {
				t.Parallel()
				c, a, b := two(t, map[string]string{"work/notes.txt": "one", "work/keep.txt": "keep"})
				b.write("work/notes.txt", "beta")
				a.write("work/notes.txt", "alpha")
				a.flush()
				en := c.mustEntry("work/notes.txt")
				sha := en.Chunks[0].SHA256
				way.then(a)
				a.write("else/other.txt", "else")
				a.flush()
				asked := 0
				bad := map[string]error{"no room": syscall.ENOSPC, "missing": contract.NewError(contract.CodeNotFound, "it is gone"),
					"restart": syscall.ENOSPC, "line": contract.NewError(contract.CodeUnavailable, "away")}[what]
				var mu gosync.Mutex
				b.onGetBlob(func(s string) error {
					mu.Lock()
					defer mu.Unlock()
					if s == sha && bad != nil {
						asked++
						return bad
					}
					return nil
				})
				say := func(when string) {
					var warns []string
					for _, w := range b.report().Warnings {
						warns = append(warns, fmt.Sprint(w.Code, " ", w.Details))
					}
					st := b.s.Status()[0]
					t.Logf("SAYS %s: Beta has %v, the hub %q, asked %d times, last error %v, %d to come, %q", when, b.contents(), c.remotePaths(""), asked, st.LastError, st.PendingDownloads, warns)
				}
				for range 2 {
					_, err1 := b.s.Apply(testCtx(t), testNS)
					_, err2 := b.s.Flush(testCtx(t), testNS)
					t.Logf("SAYS round: %v", errors.Join(err1, err2))
				}
				say("first")
				if got := b.mustText("else/other.txt"); got != "else" && what != "line" {
					t.Errorf("HELD UP: the other file is %q", got)
				}
				if _, there := c.entry(way.at); !there {
					t.Errorf("the hub lost %s: %q", way.at, c.remotePaths(""))
				}
				if what == "missing" {
					for end := time.Now().Add(60 * time.Second); b.mustText(way.at) != way.last && time.Now().Before(end); time.Sleep(300 * time.Millisecond) {
						_, _ = b.s.Apply(testCtx(t), testNS)
						_, _ = b.s.Flush(testCtx(t), testNS)
					}
					say("after the tries")
				}
				if what == "restart" {
					b.restart()
					say("started again")
				}
				mu.Lock()
				bad = nil
				mu.Unlock()
				if waits, err := untilCalm(t, b, a); len(waits) > 0 || err != nil {
					t.Errorf("STUCK: %q, %v", waits, err)
				}
				say("last")
				for _, d := range []*device{a, b} {
					got := textsIn(t, d.root)
					for _, text := range []string{way.last, "beta", "keep", "else"} {
						if got[text] != 1 {
							t.Errorf("COUNT: %s has %q %d times: %v", d.name, text, got[text], d.contents())
						}
					}
					if got["alpha"] > 0 && way.last != "alpha" {
						t.Logf("SAYS %s has the text in between as well: %v", d.name, d.contents())
					}
					if at := d.spelled(way.at); at != way.at {
						t.Errorf("SPELLED: %s has %q", d.name, at)
					}
				}
				if x, y := a.contents(), b.contents(); !maps.Equal(x, y) {
					t.Errorf("SIDES: %v and %v", x, y)
				}
			})
		}
	}
}
