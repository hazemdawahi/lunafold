//go:build !windows

package sync

import (
	"context"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// synced is the size of what the devices of the cluster uploaded.
func (c *cluster) synced() contract.FolderSize {
	c.t.Helper()
	var s contract.FolderSize
	for _, p := range c.remotePaths("") {
		switch e := c.mustEntry(p); e.Kind {
		case contract.EntryDir:
			s.Folders++
		default:
			s.Files++
			s.Bytes += e.Size
		}
	}
	return s
}

func measured(t *testing.T, root string, max int64) contract.FolderSize {
	t.Helper()
	s, err := Measure(testCtx(t), root, max)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// The measure and a real sync of the same tree agree, kind of entry by kind of entry.
func TestMeasureIsWhatSyncs(t *testing.T) {
	cases := map[string]struct {
		files map[string]string
		more  func(d *device)
	}{
		"nothing":     {},
		"plain files": {files: map[string]string{"a.txt": "one", "src/b.txt": "two", "src/deep/er/c": "three"}},
		"gitignore": {files: map[string]string{
			".gitignore": "*.log\n!keep.log\n/build/\nsecrets/\nCLAUDE.md\n", "a.log": "no", "keep.log": "yes", "build/out": "no",
			"src/build/in": "yes", "src/secrets/x": "no", "src/.gitignore": "!a.log\n*.tmp\n", "src/a.log": "yes", "src/a.tmp": "no",
			"CLAUDE.md": "always", "src/a.txt": "yes",
		}},
		"lunafoldignore": {files: map[string]string{
			".gitignore": "data/\n*.bin\n", ".lunafoldignore": "!data/\nmovies/\n!node_modules/\n", "data/a": "back in", "movies/a": "no",
			"one.bin": "no", "node_modules/left/index.js": "back in", "sub/.lunafoldignore": "!two.bin\n", "sub/two.bin": "back in",
		}},
		"never synced": {files: map[string]string{
			".env": "A=1", "app/.env": "A=1", "app/.env.local": "A=1", "app/.env.example": "A=", "id_rsa": "key", "app/server.pem": "key",
			"app/main.go": "package main",
		}},
		"names that a disk folds": {files: map[string]string{
			".gitignore": "secrets/\nTemp/\n", "Secrets/a": "a", "temp/b": "b", "app/.ENV": "A=1", "Node_Modules/x": "x",
		}},
		"rebuilt things": {files: map[string]string{
			"node_modules/left/index.js": "no", "app/node_modules/right/index.js": "no", ".venv/bin/python": "no", "x/__pycache__/a.pyc": "no",
			".DS_Store": "no", "notes.txt~": "no", ".notes.swp": "no", "app/.next/cache/a": "no", "app/.next/server/a": "yes",
		}},
		"a repository": {files: map[string]string{
			"app/.git/HEAD": "ref: refs/heads/main\n", "app/.git/config": "[core]\n", "app/.git/objects/ab/cdef": "object",
			"app/.git/refs/heads/main": strings.Repeat("a", 40) + "\n", "app/" + objectPath(strings.Repeat("a", 40)): "a commit", "app/.git/hooks/pre-commit": "#!/bin/sh\n", "app/.git/HEAD.lock": "",
			"app/.git/objects/pack/tmp_pack_x": "half", "app/.git/info/exclude": "*.out\n/local/\n", "app/a.out": "no", "app/local/x": "no",
			"app/a.txt": "yes", "app/sub/local/x": "yes",
		}},
		"a worktree": {files: map[string]string{
			"app/.git/HEAD": "ref: refs/heads/main\n", "app/.git/worktrees/fix/HEAD": "ref: refs/heads/fix\n",
			"app/.git/worktrees/fix/commondir": "../..\n", "app/.git/worktrees/fix/gitdir": "../../../../fix/.git\n", "fix/.git": "gitdir: ../app/.git/worktrees/fix\n", "fix/a.txt": "yes",
			"fix/.gitignore": "*.log\n", "fix/a.log": "no",
			// The entries of those whose files stay here: outside, left out by a rule, half made.
			".gitignore": "out/\n", "app/.git/worktrees/far/gitdir": "/elsewhere/far/.git\n", "app/.git/worktrees/far/HEAD": "no",
			"app/.git/worktrees/ruled/gitdir": "../../../../out/ruled/.git\n", "app/.git/worktrees/ruled/logs/HEAD": "no",
			"app/.git/worktrees/half/HEAD": "no", "out/ruled/a.txt": "no",
			"app/.git/worktrees/long/gitdir": strings.Repeat("/long", contract.PathMaxBytes) + "/.git\n",
			// Of a repository with its refs in tables all of them sync.
			"web/.git/HEAD": "ref: refs/heads/.invalid\n", "web/.git/reftable/tables.list": "", "web/.git/worktrees/far/gitdir": "/elsewhere/web/.git\n",
		}},
		"links and other kinds": {files: map[string]string{"a/real": "bytes", ".gitignore": "gone-*\n"}, more: func(d *device) {
			d.symlink("to-file", "a/real")
			d.symlink("to-folder", "a")
			d.symlink("outside", "/usr")
			d.symlink("dangling", "nowhere")
			d.symlink("gone-link", "a")
			d.symlink("a/.gitignore", "../.gitignore")
			d.write("a/gone-1", "a rule file that is a link has no rules")
			d.mkdir("empty/er")
			d.mkdir("rules/.gitignore")
			d.write("rules/gone-2", "no")
			if err := unix.Mkfifo(d.abs("pipe"), 0o600); err != nil {
				d.t.Fatal(err)
			}
		}},
		"odd names": {files: map[string]string{
			"cafe\u0301/menu": "in NFD", "Yazılım/ı": "dotless", "back\\slash": "no", "new\nline": "no", "tab\t/inside": "no", "a b/ c ": "yes",
			"-rf": "yes", "$(x)": "yes",
		}},
		"folders of database servers": {files: map[string]string{
			"shop/pg/PG_VERSION": "17", "shop/pg/global/pg_control": "c", "shop/pg/base/1": "no", "shop/redis/appendonlydir/a.manifest": "no",
			"shop/a.txt": "yes", "ibdata1": "in the linked folder itself", "tests/pg/PG_VERSION": "git has it", "tests/pg/global/pg_control": "c",
		}, more: func(d *device) {
			d.gitIn("tests", "init", "-q", "-b", "main")
			d.gitIn("tests", "add", "-A")
		}},
		"a file that is too big": {files: map[string]string{"a": "yes"}, more: func(d *device) {
			d.write("huge", "")
			if err := os.Truncate(d.abs("huge"), contract.MaxFileBytes+1); err != nil {
				d.t.Fatal(err)
			}
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c := newCluster(t)
			opts := []deviceOption{withFiles(tc.files)}
			// A new workspace keeps names apart where its disk does.
			if !diskOpens(t, "a", "A") {
				c.base.SetCaseInsensitive(testNS, false)
				opts = append(opts, withCaseSensitiveSpace())
			}
			d := c.device("mac", contract.DeviceLaptop, opts...)
			if tc.more != nil {
				tc.more(d)
			}
			before := stamps(t, d.root)
			got := measured(t, d.root, math.MaxInt64)
			if after := stamps(t, d.root); after != before {
				t.Errorf("the measure changed the folder:\n%s\nwas\n%s", after, before)
			}
			d.rescan()
			d.flush()
			if want := c.synced(); got != want {
				t.Errorf("measured %+v, synced %+v:\n%s", got, want, strings.Join(c.remotePaths(""), "\n"))
			}
		})
	}
}

// stamps lists all that is below root with its kind and the time of its last change.
func stamps(t *testing.T, root string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		i, err := e.Info()
		if err == nil {
			b.WriteString(p + " " + i.Mode().String() + " " + i.ModTime().String() + "\n")
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestMeasureStopsAtTheLimit(t *testing.T) {
	root := t.TempDir()
	for _, p := range []string{"a", "b", "sub/c"} {
		os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0o755)
		if err := os.WriteFile(filepath.Join(root, p), []byte("ten bytes!"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := measured(t, root, 30), (contract.FolderSize{Files: 3, Folders: 1, Bytes: 30}); got != want {
		t.Errorf("at the limit: %+v, want %+v", got, want)
	}
	if got := measured(t, root, 29); !got.Over || got.Files != 3 {
		t.Errorf("one byte over: %+v", got)
	}
	if got := measured(t, root, 9); !got.Over || got.Files != 1 || got.Bytes != 10 {
		t.Errorf("it went on after the limit: %+v", got)
	}
	if got := measured(t, root, 0); !got.Over {
		t.Errorf("no bytes allowed: %+v", got)
	}
}

func TestMeasureRoot(t *testing.T) {
	dir := t.TempDir()
	root, link, file := filepath.Join(dir, "root"), filepath.Join(dir, "link"), filepath.Join(dir, "root", "a")
	os.MkdirAll(filepath.Join(root, "closed"), 0o755)
	os.WriteFile(file, []byte("abc"), 0o644)
	os.WriteFile(filepath.Join(root, "closed", "b"), []byte("abc"), 0o644)
	if err := os.Symlink("root", link); err != nil {
		t.Fatal(err)
	}
	want := contract.FolderSize{Files: 2, Folders: 1, Bytes: 6}
	if got := measured(t, link, 100); got != want {
		t.Errorf("through a link: %+v, want %+v", got, want)
	}
	for _, p := range []string{filepath.Join(dir, "missing"), file} {
		if got, err := Measure(testCtx(t), p, 100); err == nil {
			t.Errorf("%s: %+v without an error", p, got)
		}
	}
	ctx, cancel := context.WithCancel(testCtx(t))
	cancel()
	if got, err := Measure(ctx, root, 100); err == nil {
		t.Errorf("a stopped measure: %+v without an error", got)
	}
	if os.Geteuid() == 0 {
		return // no folder is closed to root
	}
	if err := os.Chmod(filepath.Join(root, "closed"), 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(filepath.Join(root, "closed"), 0o755)
	want = contract.FolderSize{Files: 1, Folders: 1, Bytes: 3}
	if got := measured(t, root, 100); got != want {
		t.Errorf("with a closed folder: %+v, want %+v", got, want)
	}
}

// entryFolds says what detectFold says, and makes no file for it.
func TestEntryFolds(t *testing.T) {
	root := t.TempDir()
	folds := func() bool {
		l, err := openRoot(root, false)
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		return entryFolds(l.fd)
	}
	if folds() {
		t.Error("an empty folder folds names")
	}
	os.WriteFile(filepath.Join(root, "123"), nil, 0o644)
	os.WriteFile(filepath.Join(root, "Readme"), nil, 0o644)
	before := stamps(t, root)
	got := folds()
	if after := stamps(t, root); after != before {
		t.Errorf("the folder changed:\n%s", after)
	}
	if want := detectFold(root); got != want {
		t.Errorf("folds %v, want %v", got, want)
	}
}
