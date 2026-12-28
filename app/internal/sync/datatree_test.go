//go:build darwin || linux

package sync

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const mib = int64(1 << 20)

// overLimit is one byte more than an ordinary file may have. Files of a test are holes: they take no room.
const overLimit = contract.MaxFileBytes + 1

// TestGitLFSStandIn is git-lfs for these tests, which is not on every computer: git runs it to get the pointer of a file.
func TestGitLFSStandIn(t *testing.T) {
	if os.Getenv("LUNAFOLD_TEST_LFS") == "" {
		t.Skip("git runs this one")
	}
	b, err := io.ReadAll(os.Stdin)
	if err != nil {
		os.Exit(1)
	}
	fmt.Printf("version https://git-lfs.github.com/spec/v1\noid sha256:%s\nsize %d\n", contract.SHA256Hex(b), len(b))
	os.Exit(0)
}

// walk returns what the walk says of each file it names: the class and the data folder, the broken rule, or unknown.
func (d *dataSpace) walk() map[string]string {
	d.t.Helper()
	tree, err := OpenDataTree(d.o)
	if err != nil {
		d.t.Fatal(err)
	}
	defer tree.Close()
	return d.walkTree(tree)
}

func (d *dataSpace) walkTree(tree *DataTree) map[string]string {
	d.t.Helper()
	got, last := map[string]string{}, ""
	err := tree.Walk(context.Background(), func(p string) bool { return slices.Contains(d.known, p) }, func(e DataEntry) error {
		switch {
		case e.Unknown:
			if got[e.Path] = "unknown"; e.CtimeNs != 0 {
				got[e.Path] = "shut"
			}
			return nil
		case e.Rule != "":
			got[e.Path] = "left: " + e.Rule
			if e.Rule == contract.DataLeftDatabase {
				return nil // a folder
			}
		case e.Folder != "":
			got[e.Path] = string(e.Class) + " in " + e.Folder
		default:
			got[e.Path] = string(e.Class)
		}
		if e.Path <= last {
			d.t.Errorf("%q comes after %q", e.Path, last)
		}
		last = e.Path
		if st, err := os.Lstat(d.path(e.Path)); err != nil || st.Size() != e.Stat.Size || st.ModTime().UnixNano() != e.Stat.MtimeNs || e.Stat.Ino == 0 {
			d.t.Errorf("%s: stat %+v, %v", e.Path, e.Stat, err)
		}
		return nil
	})
	if err != nil {
		d.t.Fatal(err)
	}
	return got
}

func (d *dataSpace) want(name string, want map[string]string) {
	d.t.Helper()
	d.wantOf(name, d.walk(), want)
	d.ownRulesAgree(name)
}

// ownRulesAgree fails unless OwnRules takes the files that a walk calls data when it is told that they are data already, and
// no other one, whether the file is there or not.
func (d *dataSpace) ownRulesAgree(name string) {
	d.t.Helper()
	files := map[string]int64{}
	if err := filepath.WalkDir(d.root, func(p string, e fs.DirEntry, err error) error {
		if err == nil && e.Type().IsRegular() {
			var info fs.FileInfo
			if info, err = e.Info(); err == nil {
				files[strings.TrimPrefix(p, d.root+"/")] = info.Size()
			}
		}
		return err
	}); err != nil {
		d.t.Fatal(err)
	}
	tree, err := OpenDataTree(d.o)
	if err != nil {
		d.t.Fatal(err)
	}
	defer tree.Close()
	data := map[string]bool{} // a Git LFS pointer too: the content may come to its place
	if err := tree.Walk(context.Background(), func(string) bool { return true }, func(e DataEntry) error {
		if _, isFile := files[e.Path]; e.Unknown && !isFile {
			maps.DeleteFunc(files, func(p string, _ int64) bool { return isUnder(p, e.Path) }) // nobody can say
		}
		data[e.Path] = true
		return nil
	}); err != nil {
		d.t.Fatal(err)
	}
	own, err := OpenOwnRules(context.Background(), d.o)
	if err != nil {
		d.t.Fatal(err)
	}
	defer own.Close()
	for _, p := range slices.Sorted(maps.Keys(files)) {
		if ok, err := own.Takes(p, files[p]); err != nil || ok != data[p] {
			d.t.Errorf("%s: the own rules take %s: %v, %v; a walk: %v", name, p, ok, err, data[p])
		}
	}
	// The rules do not need the file: they are asked before it comes.
	for _, p := range slices.Sorted(maps.Keys(files)) {
		if strings.Contains(p, ".git") || baseOf(p) == lunafoldignoreName {
			continue // these say what the others are
		}
		if err := os.Remove(d.path(p)); err != nil {
			d.t.Fatal(err)
		}
		if ok, err := own.Takes(p, files[p]); err != nil || ok != data[p] {
			d.t.Errorf("%s: without the file the own rules take %s: %v, %v; a walk: %v", name, p, ok, err, data[p])
		}
		d.file(p, files[p])
	}
}

func (d *dataSpace) wantOf(name string, got, want map[string]string) {
	d.t.Helper()
	for p := range maps.Keys(want) {
		if got[p] != want[p] {
			d.t.Errorf("%s: %s is %q, want %q", name, p, got[p], want[p])
		}
	}
	for p := range maps.Keys(got) {
		if _, ok := want[p]; !ok {
			d.t.Errorf("%s: %s is %q, want nothing", name, p, got[p])
		}
	}
}

// data.md §2.1: every row, on a repository that the real git made, in every form of its index.
func TestDataTreeRows(t *testing.T) {
	for _, c := range []struct {
		name  string
		init  []string
		after [][]string // git commands once the files are there
	}{
		{"sha1, version 2", []string{"init"}, [][]string{{"update-index", "--index-version", "2"}}},
		{"version 3", []string{"init"}, [][]string{{"update-index", "--index-version", "3"}, {"update-index", "--skip-worktree", "tracked.pt"}}},
		{"version 4", []string{"init"}, [][]string{{"update-index", "--index-version", "4"}}},
		{"sha256", []string{"init", "--object-format=sha256"}, nil},
		{"sha256, version 4", []string{"init", "--object-format=sha256"}, [][]string{{"update-index", "--index-version", "4"}}},
		{"no checksum", []string{"init"}, [][]string{{"-c", "index.skipHash=true", "update-index", "--force-write-index"}}},
		{"sha256, no checksum", []string{"init", "--object-format=sha256"}, [][]string{{"-c", "index.skipHash=true", "update-index", "--force-write-index"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := newDataSpace(t)
			d.git("app", c.init...)
			d.write("app/.gitignore", "data/\n*.pt\n*.log\nenv/\nexp3/\n")
			d.write("app/.gitattributes", "*.psd filter=lfs diff=lfs merge=lfs -text\n")
			d.write("app/.lunafoldignore", "private/\ndata/scratch/\n")
			d.write("app/.git/info/exclude", "weights/\n")

			// 4, 5 and 6: tracked. A file grows after git has it, so that git need not read 5 GiB. What git ignores all the same is
			// judged by its folder and its name (7 and 8).
			d.write("app/art/a b.psd", "a picture")
			d.write("app/disk.img", "small")
			d.write("app/tracked.pt", "small")
			d.write("app/data/forced.csv", "a,b\n")
			d.write("app/forced.log", "a line")
			d.write("app/src/models/user.py", "class User: pass\n")
			d.git("app", "add", "-f", "art", "disk.img", "tracked.pt", "data/forced.csv", "forced.log", "src", ".gitignore", ".gitattributes")
			for _, args := range c.after {
				d.git("app", args...)
			}
			d.file("app/disk.img", overLimit)
			d.file("app/tracked.pt", 200*mib)

			// 1: secrets, caches and what the owner leaves out, whatever their size and folder.
			for _, p := range []string{"data/.env", "data/.ENV", "data/server.pem", "data/.ssh/known", "data/ids/id_ed25519.bin", "data/credentials.json",
				"node_modules/a/model.onnx", "data/__pycache__/x.pyc", "private/x.bin", "data/scratch/x.bin", "data/._labels.txt", ".git/hooks/pre-commit"} {
				d.file("app/"+p, 100*mib)
			}
			// 2 and 3: git's own files, and what steers a program.
			lfsFile, pack := "app/.git/lfs/objects/4d/7a/4d7a"+strings.Repeat("0", 60), "app/.git/objects/pack/pack-"+strings.Repeat("1", 40)
			d.file(lfsFile, 10)
			d.file("app/.git/lfs/objects/4d/7a/notes.txt", 10) // no name that Git LFS gives
			d.file(pack+".pack", overLimit)
			d.file(pack[:len(pack)-1]+"2.pack", contract.MaxFileBytes)
			d.file("app/.git/objects/pack/mine.pack", overLimit)
			for _, p := range []string{".git/config.bin", ".claude/models/m.pt", ".lunafold/data/x.bin", "data/CLAUDE.md", "data/.gitignore",
				"data/.lunafoldignore", "data/.vscode/x.bin"} {
				d.file("app/"+p, 100*mib)
			}
			// 7 and 8: ignored.
			d.file("app/data/labels.txt", 3)
			d.file("app/data/deep/er/train.bin", 200*mib)
			d.file("app/weights/config.json", 3)
			d.file("app/out/ckpt.pt", mib+1)
			d.file("app/out/small.pt", mib)
			d.file("app/core.log", overLimit)
			d.file("app/env/lib/python3.13/site-packages/torchvision/models/x.pth", 100*mib)
			d.file("app/exp3/model.pt", 100*mib)
			// 9 and 10: neither tracked nor ignored.
			d.file("app/movie.mp4", contract.DataMinBytes)
			d.file("app/last.safetensors", mib+1)
			d.file("app/shrank.mp4", 1)
			d.known = []string{"app/shrank.mp4"}
			d.file("app/clip.mp4", contract.DataMinBytes-1)
			d.file("app/src/models/table.csv", 3*mib)
			d.write("app/notes.txt", "hello")

			d.want("rows", map[string]string{
				lfsFile:                      "data in app/.git/lfs/objects",
				pack + ".pack":               "needed",
				"app/art/a b.psd":            "data",
				"app/disk.img":               "needed",
				"app/tracked.pt":             "data",
				"app/data/forced.csv":        "data in app/data",
				"app/data/labels.txt":        "data in app/data",
				"app/data/deep/er/train.bin": "data in app/data",
				"app/weights/config.json":    "data in app/weights",
				"app/out/ckpt.pt":            "data",
				"app/movie.mp4":              "data",
				"app/last.safetensors":       "data",
				"app/shrank.mp4":             "data",
			})
		})
	}
}

// data.md §2.1: which folders that git ignores are entered. A folder is taken by its name, or for the data folder it is in.
func TestDataTreeIgnoredFolders(t *testing.T) {
	for name, c := range map[string]struct {
		rules map[string]string // rule files
		files []string
		want  map[string]string
	}{
		"a virtual environment": {map[string]string{"p/.gitignore": "env/\n"}, []string{"p/env/lib/site-packages/sklearn/datasets/data/iris.csv"}, nil},
		"by its name": {map[string]string{"p/.gitignore": "Checkpoints/\n"}, []string{"p/Checkpoints/a/b.txt"},
			map[string]string{"p/Checkpoints/a/b.txt": "data in p/Checkpoints"}},
		"all of a data folder": {map[string]string{"p/.gitignore": "data/*\n!data/.gitkeep\n"}, []string{"p/data/.gitkeep", "p/data/raw/a.csv", "p/data/b.csv"},
			map[string]string{"p/data/raw/a.csv": "data in p/data", "p/data/b.csv": "data in p/data"}},
		"a folder that a line names": {map[string]string{"p/.gitignore": "/data/raw/\n"}, []string{"p/data/raw/x/a.csv", "p/data/README.md"},
			map[string]string{"p/data/raw/x/a.csv": "data in p/data"}},
		"a line in the data folder": {map[string]string{"p/data/.gitignore": "/images\n"}, []string{"p/data/images/1.png", "p/data/images.dvc"},
			map[string]string{"p/data/images/1.png": "data in p/data"}},
		"everything, by a file in it": {map[string]string{"p/runs/.gitignore": "*\n"}, []string{"p/runs/a/b/events.txt"},
			map[string]string{"p/runs/a/b/events.txt": "data in p/runs"}},
		"a line about every folder of the name": {map[string]string{"p/.gitignore": "logs/\n"}, []string{"p/data/logs/a.txt"}, nil},
		"what a tool built":                     {map[string]string{"p/packages/models/.gitignore": "dist\n"}, []string{"p/packages/models/dist/index.js"}, nil},
		"files by their ending": {map[string]string{"p/.gitignore": "*.bin\n"}, []string{"p/data/shakespeare/train.bin", "p/data/shakespeare/prepare.py"},
			map[string]string{"p/data/shakespeare/train.bin": "data in p/data"}},
		"brought back by the owner": {map[string]string{"p/.gitignore": "data/\n", "p/.lunafoldignore": "!data/\n"}, []string{"p/data/a.csv"}, nil},
		"left out by the owner":     {map[string]string{"p/.gitignore": "data/\n", ".lunafoldignore": "data/\n"}, []string{"p/data/a.csv"}, nil},
		"left out in the data folder": {map[string]string{"p/.gitignore": "data/\n", "p/data/.lunafoldignore": "tmp/\n"}, []string{"p/data/a.csv", "p/data/tmp/b.csv"},
			map[string]string{"p/data/a.csv": "data in p/data"}},
		"git's lines end at an ignored folder": {map[string]string{"p/.gitignore": "data/\n", "p/data/.gitignore": "!a.csv\n"}, []string{"p/data/a.csv"},
			map[string]string{"p/data/a.csv": "data in p/data"}},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDataSpace(t)
			for p, text := range c.rules {
				d.write(p, text)
			}
			for _, p := range c.files {
				d.write(p, "x")
			}
			d.want(name, c.want)
		})
	}
}

// data.md §2.2: a data folder is one of its project. A repository that is called datasets is not one, and projects in a
// folder called models keep their data apart. A repository inside an ignored data folder is plain data without its .git.
func TestDataTreeRepositories(t *testing.T) {
	d := newDataSpace(t)
	d.git("datasets", "init")
	d.write("datasets/.gitignore", "*.log\n")
	d.write("datasets/debug.log", "x")
	for _, p := range []string{"models/one", "models/two"} {
		d.git(p, "init")
		d.write(p+"/.gitignore", "data/\n")
		d.write(p+"/data/a.txt", "x")
	}
	d.git("models/one/data/cloned", "init")
	d.write("models/one/data/cloned/b.txt", "x")
	d.git("models/one/data/cloned", "add", "b.txt")
	d.file("models/one/data/cloned/.git/lfs/objects/aa/bb/aabb", 10)
	d.want("repositories", map[string]string{
		"models/one/data/a.txt":        "data in models/one/data",
		"models/one/data/cloned/b.txt": "data in models/one/data",
		"models/two/data/a.txt":        "data in models/two/data",
	})
}

// data.md §2.1: a worktree and a submodule keep their index elsewhere in the space. One whose repository is outside the
// space is not read at all.
func TestDataTreeLinkedRepositories(t *testing.T) {
	d := newDataSpace(t)
	d.git("lib", "init")
	d.file("lib/lib.bin", 2*mib)
	d.git("lib", "add", ".")
	d.git("lib", "commit", "-m", "one")
	d.git("main", "init")
	d.write("main/tracked.txt", "x")
	d.git("main", "add", ".")
	d.git("main", "commit", "-m", "one")
	d.git("main", "submodule", "add", d.path("lib"), "vendor/lib")
	d.git("main", "worktree", "add", d.path("tree"))
	d.file("tree/new.bin", 2*mib)
	d.file("main/vendor/lib/new.bin", 2*mib)
	d.file("main/tracked.txt", 100*mib)
	d.file("tree/tracked.txt", 100*mib)
	d.want("inside", map[string]string{"tree/new.bin": "data", "main/vendor/lib/new.bin": "data"})

	other := newDataSpace(t)
	if err := os.Rename(d.path("main"), other.path("main")); err != nil {
		t.Fatal(err)
	}
	d.want("outside", map[string]string{"tree": "unknown"})
}

// data.md §2.1, row 6: when the index does not say for certain what git tracks, nothing of the repository is data, and the
// layer hears that nobody knows. A repository that git init just made tracks nothing for certain.
func TestDataTreeUnsureIndex(t *testing.T) {
	index := func(d *dataSpace, change func(b []byte) []byte) {
		b, err := os.ReadFile(d.path("p/.git/index"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(d.path("p/.git/index"), change(b), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, spoil := range map[string]func(d *dataSpace){
		"cut short":   func(d *dataSpace) { index(d, func(b []byte) []byte { return b[:len(b)-30] }) },
		"a wrong bit": func(d *dataSpace) { index(d, func(b []byte) []byte { b[70] ^= 1; return b }) },
		"empty":       func(d *dataSpace) { index(d, func(b []byte) []byte { return nil }) },
		"split":       func(d *dataSpace) { d.git("p", "update-index", "--split-index") },
		"missing beside objects": func(d *dataSpace) {
			if err := os.Remove(d.path("p/.git/index")); err != nil {
				t.Fatal(err)
			}
		},
		"a clone on its way: its folders are here, and no file": func(d *dataSpace) {
			if os.RemoveAll(d.path("p/.git")) != nil || os.MkdirAll(d.path("p/.git/objects/info"), 0o755) != nil || os.Mkdir(d.path("p/.git/objects/pack"), 0o755) != nil {
				t.Fatal("cannot make .git")
			}
		},
		"behind a link": func(d *dataSpace) {
			if os.Rename(d.path("p/.git"), d.path("moved")) != nil || os.Symlink("../moved", d.path("p/.git")) != nil {
				t.Fatal("cannot link .git")
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDataSpace(t)
			d.git("p", "init")
			d.write("p/a.txt", "x")
			d.git("p", "add", "a.txt")
			d.file("p/movie.mp4", 100*mib)
			d.file("p/data/a.csv", 100*mib)
			d.want("before", map[string]string{"p/movie.mp4": "data", "p/data/a.csv": "data in p/data"})
			spoil(d)
			d.want("after", map[string]string{"p": "unknown"})
			// What another device says is data may come all the same, but for what the other rules keep away.
			own, err := OpenOwnRules(context.Background(), d.o)
			if err != nil {
				t.Fatal(err)
			}
			defer own.Close()
			for p, want := range map[string]bool{"p/movie.mp4": true, "p/data/a.csv": true, "p/.env": false, "p/node_modules/x.bin": false} {
				if ok, err := own.Takes(p, 100*mib); err != nil || ok != want {
					t.Errorf("%s: %v, %v, want %v", p, ok, err, want)
				}
			}
		})
	}
	d := newDataSpace(t)
	d.git("p", "init")
	d.file("p/movie.mp4", 100*mib)
	d.want("git init", map[string]string{"p/movie.mp4": "data"})
}

// data.md §2.1: what another writer can put into .git/index and .gitattributes never sends out a file that git ignores.
func TestDataTreeIndexAloneSendsNothing(t *testing.T) {
	d := newDataSpace(t)
	d.git("p", "init")
	d.write("p/.gitignore", "*.mov\n*.bin\n")
	d.write("p/.gitattributes", "*.mov filter=lfs\n*.bin filter=lfs\n")
	for _, p := range []string{"p/private.mov", "p/huge.mov", "p/weights.bin"} {
		d.write(p, "small")
	}
	d.git("p", "add", "-f", ".")
	d.file("p/private.mov", 100*mib)
	d.file("p/huge.mov", overLimit)
	d.file("p/weights.bin", 2*mib)
	d.want("ignored and tracked", map[string]string{"p/weights.bin": "data"}) // data by its name too
}

// data.md §2.1: a Git LFS file whose content is not here has the pointer that git keeps in its place. That is not the file.
func TestDataTreeLFSPointers(t *testing.T) {
	d := newDataSpace(t)
	d.git("p", "init")
	d.write("p/.gitattributes", "[attr]big filter=lfs -text\n*.psd big\n*.tif filter=lfs\nraw/* -filter\n\"with space.dat\" filter=lfs\nodd[[:space:]]name.* filter=lfs\n")
	d.write("p/sub/.gitattributes", "*.tif !filter\nkeep.tif filter=lfs\n")
	d.write("p/.git/info/attributes", "never.psd filter=other\n")
	for _, f := range []string{"a.psd", "raw/a.psd", "never.psd", "with space.dat", "odd name.xyz", "sub/a.tif", "sub/keep.tif", "plain.txt"} {
		d.write("p/"+f, "the content of "+f)
	}
	d.git("p", "add", ".")
	d.git("p", "commit", "-m", "one")
	want := map[string]string{"a.psd": "", "with space.dat": "", "odd name.xyz": "", "sub/keep.tif": ""}
	here, clone := map[string]string{}, map[string]string{}
	for f := range want {
		here["p/"+f], clone["clone/"+f] = "data", "unknown"
	}
	d.want("the content is here", here)
	clone["clone/never.psd"] = "data" // a clone has no info/attributes of its own, and git has this one whole
	d.git("", "clone", "p", "clone")
	if err := os.RemoveAll(d.path("p")); err != nil {
		t.Fatal(err)
	}
	d.want("pointers", clone)
}

// data.md §2.1: a laptop reads its own copy of a rule file that another writer changed.
func TestDataTreeOwnRules(t *testing.T) {
	d := newDataSpace(t)
	d.write(".gitignore", "nothing\n")
	d.file("private.mp4", 100*mib)
	d.write("data/a.csv", "x")
	d.want("the rules on the disk", map[string]string{"private.mp4": "data"})
	d.o.OwnRule = func(p string) ([]byte, bool) { return []byte("*.mp4\n"), p == ".gitignore" }
	d.want("the laptop's own", nil)
	d.write(".gitignore", "*.mp4\ndata/\n")
	d.o.OwnRule = func(p string) ([]byte, bool) { return nil, p == ".gitignore" }
	d.want("the laptop had none", map[string]string{"private.mp4": "data"})
}

// data.md §2.1: a link is never followed, neither a file nor a folder.
func TestDataTreeLinks(t *testing.T) {
	d, outside := newDataSpace(t), newDataSpace(t)
	outside.write("secret/id", "x")
	outside.write("data/a.csv", "x")
	d.write(".gitignore", "data/\ncheckpoints\n")
	d.write("data/a.csv", "x")
	for link, to := range map[string]string{"data/k": outside.path("secret/id"), "data/dir": outside.path("data"), "checkpoints": outside.path("data")} {
		if err := os.Symlink(to, d.path(link)); err != nil {
			t.Fatal(err)
		}
	}
	d.want("links", map[string]string{"data/a.csv": "data in data"})
}

// data.md §3: a pack keeps the names of the disk, and a name that breaks a rule stays here. A data set of one file has a space
// path, which has to open the file.
func TestDataTreeNames(t *testing.T) {
	d := newDataSpace(t)
	d.write(".gitignore", "data/\n*.bin\n")
	nfd := "data/cafe\u0301.csv"
	d.write(nfd, "x")
	d.write("data/a\\b.csv", "x")
	d.write("data/a\nb.csv", "x")
	tree, err := OpenDataTree(d.o)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	got := map[string]DataEntry{}
	if err := tree.Walk(context.Background(), func(string) bool { return false }, func(e DataEntry) error { got[e.Path] = e; return nil }); err != nil {
		t.Fatal(err)
	}
	own := ""
	if _, err := os.Lstat(d.path(nfc(nfd))); err == nil {
		own = nfc(nfd)
	}
	if e := got[nfd]; e.Rule != "" || e.Own != own || nfc(nfd) == nfd {
		t.Errorf("%+v, want it under %q", e, own)
	}
	for p, want := range map[string]string{"data/a\\b.csv": "backslash", "data/a\nb.csv": "control_character"} {
		if got[p].Rule != want {
			t.Errorf("%q: rule %q, want %q", p, got[p].Rule, want)
		}
	}
	for p, want := range map[string]string{strings.Repeat("a", 256): "segmentMaxBytes", strings.Repeat("abc/", 256) + "d": "pathMaxBytes",
		"data/\xff": "utf8", nfd: ""} {
		if got := dataPathRule(p); got != want {
			t.Errorf("%q: rule %q, want %q", p, got, want)
		}
	}
}

// data.md §4.3: a disk can give the inode of a file that is gone to the next one, and the files of an archive have its times and can
// have one size. So the time of birth counts too. A rename and a new time are no new file.
func TestDataStatBirth(t *testing.T) {
	d := newDataSpace(t)
	then := time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)
	if runtime.GOOS == "darwin" { // it takes the birth back with an older time, but APFS gives no inode twice
		then = time.Now().Add(time.Hour)
	}
	stat := func(p string) contract.DataStat {
		t.Helper()
		if err := os.Chtimes(d.path(p), then, then); err != nil {
			t.Fatal(err)
		}
		st, err := DataStatAt(d.path(p))
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	d.write("shard-1", "one")
	first := stat("shard-1")
	if first.BirthNs == 0 {
		t.Skip("this disk has no time of birth")
	}
	if err := os.Rename(d.path("shard-1"), d.path("moved")); err != nil || !stat("moved").SameFile(first) {
		t.Errorf("a renamed file is another one: %+v, %+v, %v", stat("moved"), first, err)
	}
	if err := os.Remove(d.path("moved")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond) // a file system can count its time in ticks
	d.write("shard-1", "two")
	next := stat("shard-1")
	if next.Ino = first.Ino; next.SameFile(first) || next.Size != first.Size || next.MtimeNs != first.MtimeNs {
		t.Errorf("the next file passes for the one before: %+v, %+v", next, first)
	}
}

// data.md §5.2: after a command on a Windows PC, a file that git ignores counts when the disk changed it since the command began, or
// when it was at another path before.
func TestDataTreeAfterACommand(t *testing.T) {
	d := newDataSpace(t)
	d.write(".gitignore", "data/\nruns/\n")
	for _, p := range []string{"data/old.bin", "data/moved.bin", "runs/closed.bin"} {
		d.file(p, mib)
	}
	d.file("film.mov", overLimit)
	time.Sleep(20 * time.Millisecond)
	since := time.Now().UnixNano()
	time.Sleep(20 * time.Millisecond)
	d.file("data/new.bin", mib)
	tree, err := OpenDataTree(d.o)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	tree.May = func(path string, ignored bool) (int64, bool) {
		if !ignored {
			return 0, true
		}
		return since, path != "runs"
	}
	want := map[string]string{"film.mov": "data", "data/new.bin": "data in data", "data/moved.bin": "unknown", "data/old.bin": "unknown", "runs": "unknown"}
	d.wantOf("nobody knows where they were", d.walkTree(tree), want)
	st, err := os.Stat(d.path("data/moved.bin"))
	if err != nil {
		t.Fatal(err)
	}
	tree.Moved = func(path string, is contract.DataStat) bool {
		return path == "data/moved.bin" && is.Size == mib && is.MtimeNs == st.ModTime().UnixNano() && is.Ino != 0
	}
	want["data/moved.bin"] = "data in data"
	d.wantOf("one was at another path", d.walkTree(tree), want)
}

// data.md §4.3: a file is gone when nothing is at its path, or a folder. Nobody can say it for a disk that is not there or a
// folder behind a link.
func TestDataTreeGone(t *testing.T) {
	d := newDataSpace(t)
	d.file("data/deep/a.bin", 2*mib)
	d.file("data/b.bin", 2*mib)
	d.file("c.bin", 2*mib)
	tree, err := OpenDataTree(d.o)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	stats := map[string]contract.DataStat{}
	walk := func() {
		if err := tree.Walk(context.Background(), func(string) bool { return false }, func(e DataEntry) error { stats[e.Path] = e.Stat; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	walk()
	was := stats["data/deep/a.bin"]
	check := func(name, p string, was contract.DataStat, want bool, fails bool) {
		t.Helper()
		if gone, err := tree.Gone(p, was); gone != want || (err != nil) != fails {
			t.Errorf("%s: %v, %v", name, gone, err)
		}
	}
	check("there", "data/deep/a.bin", was, false, false)
	for _, p := range []string{"data/deep", "c.bin"} {
		if err := os.RemoveAll(d.path(p)); err != nil {
			t.Fatal(err)
		}
	}
	check("its folder went too", "data/deep/a.bin", was, true, false)
	elsewhere := was
	elsewhere.Mounted = true
	check("it was on another disk", "data/deep/a.bin", elsewhere, false, true)
	d.dir("c.bin")
	check("a folder has its name", "c.bin", stats["c.bin"], true, false)
	if err := os.Rename(d.path("data"), d.path("moved")); err != nil || os.Symlink("moved", d.path("data")) != nil {
		t.Fatal(err)
	}
	check("behind a link", "data/b.bin", stats["data/b.bin"], false, true)
	for _, p := range []string{"data", "moved", "c.bin"} {
		if err := os.RemoveAll(d.path(p)); err != nil {
			t.Fatal(err)
		}
	}
	if tree.Empty() {
		t.Error("empty before it is")
	}
	if walk(); !tree.Empty() {
		t.Error("an empty root is not told")
	}
}

// server-projects.md §4: what is no part of a server's projects is not told, and what a program moved there was neither deleted nor
// moved.
func TestDataTreeElsewhere(t *testing.T) {
	d := newDataSpace(t)
	list := contract.NewWithin([]string{"work/api"}, false)
	d.o.Elsewhere = func(p string, dir bool) bool { return !list.Has(p, dir) }
	big := int64(contract.DataMinBytes + 1)
	for _, p := range []string{"work/api/data/kept", "work/api/data/moved", "work/api/data/loose", "work/api/data/gone", "work/api/data/linked", "work/api/deep/moved",
		"work/lib/data/own", "work/own", "lib/deep/own", "own"} {
		d.file(p, big)
	}
	tree, err := OpenDataTree(d.o)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	stats := map[string]contract.DataStat{}
	walk := func() (names []string) {
		t.Helper()
		if err := tree.Walk(context.Background(), func(string) bool { return true }, func(e DataEntry) error {
			stats[e.Path], names = e.Stat, append(names, e.Path)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return names
	}
	want := func(name string, want ...string) {
		t.Helper()
		if got := walk(); !slices.Equal(got, want) {
			t.Errorf("%s: a walk tells %q", name, got)
		}
	}
	gone := func(name, p string, want, fails bool) {
		t.Helper()
		if is, err := tree.Gone(p, stats[p]); is != want || (err != nil) != fails {
			t.Errorf("%s: %v, %v", name, is, err)
		}
	}
	want("at first", "work/api/data/gone", "work/api/data/kept", "work/api/data/linked", "work/api/data/loose", "work/api/data/moved", "work/api/deep/moved")
	move := func(from, to string) {
		t.Helper()
		d.dir(parentOf(to))
		if err := os.Rename(d.path(from), d.path(to)); err != nil {
			t.Fatal(err)
		}
	}
	move("work/api/data/moved", "work/lib/data/moved")
	move("work/api/deep", "other/deep") // with its folder
	move("work/api/data/loose", "loose")
	move("work/api/data/gone", "work/gone")
	if err := errors.Join(os.Remove(d.path("work/gone")), os.Link(d.path("work/api/data/linked"), d.path("other/linked")), os.Remove(d.path("work/api/data/linked")),
		os.Symlink("kept", d.path("work/api/data/linked"))); err != nil {
		t.Fatal(err)
	}
	want("after the moves", "work/api/data/kept")
	gone("in a folder", "work/api/data/moved", false, true)
	gone("with its folder", "work/api/deep/moved", false, true)
	gone("a loose file", "work/api/data/loose", false, true)
	gone("moved and then deleted", "work/api/data/gone", true, false)
	gone("a link has its place", "work/api/data/linked", false, false)
	move("work/lib/data/moved", "work/api/data/back")
	want("after one came back", "work/api/data/back", "work/api/data/kept")
	gone("its old path", "work/api/data/moved", true, false)

	// A program took a folder of the project away, wrote its files anew, and made another one in its place.
	waits := ""
	tree.o.Waits = func(p string) bool { return waits != "" && isUnder(p, waits) }
	waits = "work/api/data"
	want("a folder that waits")
	gone("a file in its place", "work/api/data/kept", false, true)
	gone("what is nowhere", "work/api/data/gone", false, true)
	waits = ""
	gone("what is nowhere, and nothing waits", "work/api/data/gone", true, false)

	// The project is on the list no more. What git ignores is still in its place, and nobody deleted that.
	list = contract.NewWithin([]string{"work"}, false)
	want("another list", "work/api/data/back", "work/api/data/kept", "work/lib/data/own", "work/own")
	list = contract.NewWithin([]string{}, false)
	want("an empty list")
	gone("in its place", "work/api/data/kept", false, true)
	if err := os.Remove(d.path("work/api/data/kept")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond) // a file system can count its time in ticks
	d.file("work/api/data/kept", big)
	want("an empty list, later")
	gone("another file in its place", "work/api/data/kept", true, false)

	list = contract.NewWithin([]string{"work/api"}, false)
	d.want("the own rules agree", map[string]string{"work/api/data/back": "data in work/api/data", "work/api/data/kept": "data in work/api/data"})
}

// A folder that cannot be read is told as one, and the rest of the walk goes on. An index is read again only when it changed.
func TestDataTreeUnreadableFolderAndIndexCache(t *testing.T) {
	d := newDataSpace(t)
	d.git("p", "init")
	d.write("p/a.txt", "x")
	d.git("p", "add", "a.txt")
	d.file("p/closed/x.bin", 2*mib)
	d.file("p/open.bin", 2*mib)
	if err := os.Chmod(d.path("p/closed"), 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(d.path("p/closed"), 0o755)
	tree, err := OpenDataTree(d.o)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	want := map[string]string{"p/closed": "shut", "p/open.bin": "data"}
	if os.Geteuid() == 0 {
		want = map[string]string{"p/closed/x.bin": "data", "p/open.bin": "data"}
	}
	d.wantOf("first", d.walkTree(tree), want)
	first := tree.indexes["p/.git/index"].index
	d.wantOf("again", d.walkTree(tree), want)
	if first == nil || tree.indexes["p/.git/index"].index != first {
		t.Error("an index that did not change was read again")
	}
	d.git("p", "add", "open.bin")
	delete(want, "p/open.bin")
	d.wantOf("git took the file", d.walkTree(tree), want)
	if len(first.files) != 1 || len(tree.indexes["p/.git/index"].index.files) != 2 {
		t.Error("an index that changed was not read")
	}
}

// On Windows each of these folders is .git, and a device that wrote there would steer git. İ is the letter that some folds make
// an i of.
func TestDataTreeTakesNothingInAFolderThatIsGitElsewhere(t *testing.T) {
	d := newDataSpace(t)
	d.write(".gitignore", "data/\n")
	d.write("data/fine/x.bin", "x")
	odd := []string{".git.", ".git ", ".git. .", "git~1", "GIT~1", "git~1.", ".git::$INDEX_ALLOCATION", ".Git:x"}
	for _, name := range append(odd, ".gİt") {
		d.write("data/"+name+"/hooks/x.bin", "x")
	}
	got := slices.Collect(maps.Keys(d.walk()))
	own, err := OpenOwnRules(context.Background(), d.o)
	if err != nil {
		t.Fatal(err)
	}
	defer own.Close()
	for _, name := range odd {
		p := "data/" + name + "/hooks/x.bin"
		if ok, err := own.Takes(p, 1); ok || err != nil || slices.Contains(got, p) {
			t.Errorf("%s is data: %v, %v", p, ok, err)
		}
	}
	if !slices.Contains(got, "data/fine/x.bin") {
		t.Errorf("found %q", got)
	}
	// The disks that fold most take İ for i, so it is git's there too (contract.WideKey).
	if p := "data/.gİt/hooks/x.bin"; slices.Contains(got, p) {
		t.Errorf("%s is data", p)
	}
}

// The folder of a stopped database travels as any other data, or stays on its computer: one switch decides.
func TestDataTreeOfAStoppedDatabase(t *testing.T) {
	d := newDataSpace(t)
	d.git("", "init", "-q", "p")
	d.write("p/.gitignore", "data/\n")
	d.write("p/data/db/PG_VERSION", "18")
	d.write("p/data/db/base/1/112", "rows")
	d.write("p/data/set/a.csv", "a")
	db := []string{"p/data/db/PG_VERSION", "p/data/db/base/1/112"}
	for _, travels := range []bool{true, false} {
		databasesTravel = travels
		t.Cleanup(func() { databasesTravel = contract.DataStoppedDatabasesTravel })
		got := d.walk()
		if got["p/data/set/a.csv"] == "" {
			t.Errorf("travels %v: the dataset beside it is no data: %v", travels, got)
		}
		for _, p := range db {
			if _, is := got[p]; is != travels {
				t.Errorf("travels %v: %s is data %v", travels, p, is)
			}
		}
		if left := got["p/data/db"] != ""; left == travels {
			t.Errorf("travels %v: the folder is named: %v", travels, left)
		}
		own, err := OpenOwnRules(context.Background(), d.o)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range db { // the file sync asks the same rule for a file that is there
			if is, err := own.Takes(p, 4); err != nil || is != travels {
				t.Errorf("travels %v: the own rules take %s: %v, %v", travels, p, is, err)
			}
		}
		_ = own.Close()
	}
}
