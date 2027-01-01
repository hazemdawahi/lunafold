package sync

import (
	"context"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// goOn has each of them look, send and take for some rounds and two hours, and says what failed last.
func taleGoOn(t *testing.T, clk *laterClock, ds ...*device) map[string]error {
	last := map[string]error{}
	for i := range 5 {
		clk.by.Store(int64(i) * int64(30*time.Minute))
		for _, d := range ds {
			ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
			_ = d.s.Rescan(ctx, testNS)
			_, last[d.name] = d.s.Flush(ctx, testNS)
			_, _ = d.s.Apply(ctx, testNS)
			stop()
		}
	}
	return last
}

// A project goes on the Mac while the other computer has an edit of its own in it. What git ignored there stays there (D-1665).
func TestTaleHandIgnoredFilesOfAFolderThatIsKept(t *testing.T) {
	eachKind(t, func(t *testing.T, kind contract.DeviceKind) {
		for _, goes := range []string{"deleted", "renamed"} {
			for _, own := range []string{"none", "new and sent", "new", "edit", "edit and sent"} {
				t.Run(goes+", own file: "+own, func(t *testing.T) {
					clk := &laterClock{Clock: contract.SystemClock}
					c, mac, pc := leftHome(t, kind, withClock(clk))
					file := map[bool]string{true: "p/new.py", false: "p/main.py"}[strings.HasPrefix(own, "new")]
					if own != "none" {
						pc.write(file, "made on the PC")
					}
					if strings.HasSuffix(own, "sent") {
						pc.rescan()
						pc.flush()
					}
					mac.goes(goes)
					for d, err := range taleGoOn(t, clk, pc, mac) {
						if err != nil {
							t.Errorf("%s: %v", d, err)
						}
					}
					c.noneLeft(pc)
					for p := range leftFiles {
						if mac.exists(p) {
							t.Errorf("the Mac has %s of the PC", p)
						}
					}
					t.Logf("the hub: %q; the PC: %q", c.remotePaths(""), pc.taleTree())
				})
			}
		}
	})
}

// Two computers make a folder, or a file, of one name in other capitals before they hear of each other. Nothing holds up the other files.
func TestTaleHandOneNameInOtherCapitals(t *testing.T) {
	type side map[string]string
	for name, x := range map[string]struct{ first, own side }{
		"two folders":                            {side{"Lib/b.txt": "b"}, side{"lib/a.txt": "a"}},
		"two folders with one file":              {side{"Lib/a.txt": "b"}, side{"lib/a.txt": "a"}},
		"a folder in a folder":                   {side{"work/Docs/b.txt": "b"}, side{"work/docs/a.txt": "a"}},
		"a folder with a folder":                 {side{"Lib/Deep/b.txt": "b"}, side{"lib/deep/a.txt": "a"}},
		"two files":                              {side{"README.md": "b"}, side{"readme.md": "a"}},
		"two files of one text":                  {side{"README.md": "b"}, side{"readme.md": "b"}},
		"a file, and a folder here":              {side{"Lib": "b"}, side{"lib/a.txt": "a"}},
		"a folder, and a file here":              {side{"Lib/b.txt": "b"}, side{"lib": "a"}},
		"a folder that has only what is ignored": {side{"Proj/deep/b.txt": "b"}, side{"proj/node_modules/m/x.js": "x"}},
	} {
		for _, off := range []bool{false, true} {
			t.Run(name+map[bool]string{true: ", it was off", false: ""}[off], func(t *testing.T) {
				clk := &laterClock{Clock: contract.SystemClock}
				c := newCluster(t)
				one := c.device("One", contract.DeviceLaptop, withClock(clk))
				two := c.device("Two", contract.DeviceLaptop, withClock(clk))
				one.write("start.txt", "s")
				one.write("work/w.txt", "w")
				one.flush()
				two.apply()
				if off {
					two.stop()
				}
				for p, text := range x.first {
					one.write(p, text)
				}
				one.rescan()
				one.flush()
				for p, text := range x.own {
					two.write(p, text)
				}
				two.write("zzz.txt", "another file of this computer")
				if off {
					two.start()
				}
				errs := taleGoOn(t, clk, two, one)
				for d, err := range errs {
					if err != nil {
						t.Errorf("%s: %v", d, err)
					}
				}
				if _, there := c.entry("zzz.txt"); !there {
					t.Errorf("BLOCKED: zzz.txt never went up")
				}
				hub := map[string]bool{}
				for _, p := range c.remotePaths("") {
					if en := c.mustEntry(p); en.Kind == contract.EntryFile {
						hub[one.taleRead(p)] = true
					}
				}
				for p, text := range x.own {
					if !hub[text] && !strings.Contains(p, "node_modules") {
						t.Errorf("%s (%q) never went up", p, text)
					}
				}
				r := two.report()
				t.Logf("%s, %d up, %v; named %v; the hub: %q; here: %q", r.State, r.PendingUploads, r.LastError, r.Warnings, c.remotePaths(""), two.taleTree())
			})
		}
	}
}

func (d *device) taleTree() (out []string) {
	_ = filepath.WalkDir(d.root, func(p string, e fs.DirEntry, err error) error {
		if err == nil && p != d.root {
			rel, _ := filepath.Rel(d.root, p)
			text := "/"
			if !e.IsDir() {
				text = " = " + d.taleRead(filepath.ToSlash(rel))
			}
			out = append(out, filepath.ToSlash(rel)+text)
		}
		return nil
	})
	return out
}

func (d *device) taleRead(p string) string { s, _ := d.read(p); return s }

// A computer whose disk tells capitals apart was off, and edited a file that got another spelling meanwhile.
func TestTaleHandEditOfAFileThatGotOtherCapitals(t *testing.T) {
	for _, how := range []string{"edited while off", "edited before it heard", "edited, and the change comes first", "made anew", "not edited"} {
		for _, what := range []string{"file", "folder"} {
			t.Run(what+", "+how, func(t *testing.T) {
				clk := &laterClock{Clock: contract.SystemClock}
				c := newCluster(t)
				one := c.device("One", contract.DeviceLaptop, withClock(clk))
				two := c.device("Two", contract.DeviceLaptop, withClock(clk))
				one.write("proj/a.txt", "first")
				one.write("proj/z.txt", "z")
				one.flush()
				two.apply()
				if how == "edited while off" {
					two.stop()
				}
				from, to, file := "proj/a.txt", "proj/A.txt", "proj/a.txt"
				if what == "folder" {
					from, to = "proj", "Proj"
				}
				if err := renameDir(one.abs(from), one.abs(to)); err != nil {
					t.Fatal(err)
				}
				one.rescan()
				one.flush()
				if how == "made anew" {
					two.apply()
				}
				if how != "not edited" {
					two.write(file, "first, and an edit of Two")
				}
				if how == "edited, and the change comes first" {
					two.apply()
				}
				if how == "edited while off" {
					two.start()
				}
				for d, err := range taleGoOn(t, clk, two, one) {
					if err != nil {
						t.Errorf("%s: %v", d, err)
					}
				}
				at := ""
				for _, p := range c.remotePaths("") {
					if strings.Contains(one.taleRead(p), "an edit of Two") {
						at = p
					}
				}
				r := two.report()
				named := slices.ContainsFunc(r.Warnings, func(w contract.Warning) bool { p, _ := w.Details["path"].(string); return strings.EqualFold(p, file) })
				if at == "" && how != "not edited" && !named {
					t.Errorf("SILENT: the edit is not at the hub, and nothing names it")
				}
				t.Logf("the edit is at %q; %s, %d up, %v; named %v; the hub: %q; Two: %q", at, r.State, r.PendingUploads, r.LastError, r.Warnings, c.remotePaths(""), two.taleTree())
			})
		}
	}
}
