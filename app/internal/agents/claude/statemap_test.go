package claude

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Claude's memory syncs per repository, and outside of one per folder that a session was started in. The walk for the
// repositories runs once an hour; the sessions on this device lead to theirs at once.
func TestMemoryFoldersOfALinkedFolder(t *testing.T) {
	e := newEnv(t, contract.DeviceLaptop, nil)
	link := filepath.Join(e.home, "linked") // the owner linked the folder by another name than the one Claude records
	if err := os.Symlink(e.space, link); err != nil {
		t.Fatal(err)
	}
	remember := func(dir string) {
		if err := os.MkdirAll(filepath.Join(e.space, dir), 0o700); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(e.cfg, "projects", e.a.ProjectDirName(filepath.Join(e.space, dir)), "memory", "MEMORY.md"), dir)
	}
	repo := func(dir string) {
		writeFile(t, filepath.Join(e.space, dir, ".git", "HEAD"), "ref: refs/heads/main\n")
		remember(dir)
	}
	n := 0
	session := func(cwds ...string) {
		n++
		lines := []string{}
		for i, dir := range cwds {
			lines = append(lines, userPrompt(t, fmt.Sprint("u", i), filepath.Join(e.space, dir), "go", i))
		}
		e.writeTranscript(t, fmt.Sprintf("0b6a8f0e-1c2d-4e5f-8a9b-%012d", n), filepath.Join(e.space, cwds[0]), lines...)
	}
	pass := func(ctx context.Context) []contract.StateFile {
		t.Helper()
		if _, err := e.a.ListLocal(context.Background()); err != nil { // each pass lists the sessions first
			t.Fatal(err)
		}
		files, err := e.a.SharedAndConfigMap(ctx, []contract.LocalSpace{{SpaceID: "spc_a", Path: link, Name: "dev"}})
		if err != nil {
			t.Fatal(err)
		}
		return files
	}
	want := func(when string, dirs ...string) {
		t.Helper()
		var got []string
		for _, f := range pass(context.Background()) {
			if rest, ok := strings.CutPrefix(f.LogicalPath, "memory/spc_a/"); ok {
				key, _, _ := strings.Cut(rest, "/")
				got = append(got, key)
			}
		}
		slices.Sort(dirs)
		if !slices.Equal(got, dirs) {
			t.Errorf("%s: memory of %q, want %q", when, got, dirs)
		}
	}

	repo("one")
	remember("notes")
	want("the first pass walks", "one")
	repo("two")
	repo("three")
	repo("shop")
	worktree(t, filepath.Join(e.space, "shop"), filepath.Join(e.space, "shop-fix"))
	repo("node_modules/dep")
	want("the next one does not", "one")
	session("three/src")
	session("shop-fix")
	session("node_modules/dep")
	session("notes", "notes/2026", "one") // Claude went on into other folders
	session("../elsewhere")
	want("sessions lead to their own", "node_modules%2Fdep", "notes", "one", "shop", "three")
	e.clock.Advance(contract.FullRescanIntervalS*time.Second + time.Second)
	want("the walk an hour later", "node_modules%2Fdep", "notes", "one", "shop", "three", "two")
	repo("four")
	session("four")
	pass(&stoppedPass{Context: context.Background()})
	want("after a pass that was stopped", "four", "node_modules%2Fdep", "notes", "one", "shop", "three", "two")
}

// stoppedPass is a context that ends once it was looked at.
type stoppedPass struct {
	context.Context
	looked bool
}

func (c *stoppedPass) Err() error {
	if c.looked {
		return context.Canceled
	}
	c.looked = true
	return nil
}
