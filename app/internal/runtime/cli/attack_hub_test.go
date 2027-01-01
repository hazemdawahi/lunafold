package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/hubtest"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
)

// refusesOnce is a hub that has no answer to the first question about one file.
type refusesOnce struct {
	*fakes.Storage
	path string
	left int
}

func (h *refusesOnce) EntryAt(ctx context.Context, ns, p string, seq int64) (contract.Entry, error) {
	if p == h.path && h.left > 0 {
		h.left--
		return contract.Entry{}, contract.NewError(contract.CodeForbidden, "not now")
	}
	return h.Storage.EntryAt(ctx, ns, p, seq)
}

// The hub names a computer for a file that a server signed, and does not answer when the program looks who signed it.
func TestAttackTheQuestionBeforeAServersFile(t *testing.T) {
	for _, left := range []int{0, 1} {
		r, w := signedPast(t)
		const tasks = "demo/.vscode/tasks.json"
		r.signs(w.M[1], "PC", r.file("demo/a.txt", "one"))
		ch := r.file(tasks, "{}")
		r.signs(w.M[2], "PC", ch)
		r.signs(w.M[1], "PC", r.gone("demo/a.txt"), r.gone(tasks))
		hub := &refusesOnce{Storage: r.hub, path: tasks, left: left}
		e, out, errOut := r.env("n\n", "restore", r.at("demo"))
		e.Interactive = true
		e.Environ = []string{"LUNAFOLD_TEST_HOOKS=1"}
		e.Components.Storage = func(node.StorageOptions) (contract.Storage, error) { return sayingPC{hub, "dev_pc"}, nil }
		code := Run(context.Background(), e)
		all := out.String() + errOut.String()
		t.Logf("no answer %d times: code %d\n%s", left, code, all)
		if !strings.Contains(all, "can run programs on this computer") {
			t.Errorf("SILENT with %d refusals: nobody was asked about a server's file that can run programs", left)
		}
	}
}

// sayingPC has every deleted file made by the computer pc.
type sayingPC struct {
	*refusesOnce
	pc string
}

func (s sayingPC) Deleted(ctx context.Context, ns string, o contract.DeletedOptions) (contract.DeletedPage, error) {
	page, err := s.refusesOnce.Deleted(ctx, ns, o)
	for i := range page.Items {
		page.Items[i].LastEntry.DeviceID, page.Items[i].LastEntry.BytesFrom = s.pc, ""
	}
	return page, err
}

// oldLast has an older version in the place of the last one before a delete.
type oldLast struct {
	*fakes.Storage
	path string
	last contract.Entry
}

func (s oldLast) Deleted(ctx context.Context, ns string, o contract.DeletedOptions) (contract.DeletedPage, error) {
	page, err := s.Storage.Deleted(ctx, ns, o)
	for i := range page.Items {
		if page.Items[i].Path == s.path {
			page.Items[i].LastEntry = s.last
		}
	}
	return page, err
}

func (s oldLast) EntryAt(ctx context.Context, ns, p string, seq int64) (contract.Entry, error) {
	if p == s.path {
		return s.last, nil
	}
	return s.Storage.EntryAt(ctx, ns, p, seq)
}

// The signed delete names the stamp of the version that it took away. The hub shows an older signed one as the last.
func TestAttackAnOlderTextAsTheLastOne(t *testing.T) {
	r, w := signedPast(t)
	stamp := func(before, at int64, c contract.Change) {
		c.Recursive = nil
		s, err := w.M[1].SignChangeAt(r.spaceID, hubtest.EntryOf(c), before, at)
		if err != nil {
			t.Fatal(err)
		}
		c.Signed = &s
		r.commit(w.M[1].ID, "PC", c)
	}
	at := r.now.UnixMilli()
	stamp(0, at, r.file("demo/a.txt", "of last week"))
	first, err := r.hub.Entry(r.spaceID, "demo/a.txt")
	if !err {
		t.Fatal("no entry")
	}
	stamp(at, at+1000, r.file("demo/a.txt", "of today"))
	stamp(at+1000, at+2000, r.gone("demo/a.txt"))
	e, out, errOut := r.env("y\n", "restore", r.at("demo"))
	e.Interactive = true
	e.Environ = []string{"LUNAFOLD_TEST_HOOKS=1"}
	e.Components.Storage = func(node.StorageOptions) (contract.Storage, error) { return oldLast{r.hub, "demo/a.txt", first}, nil }
	code := Run(context.Background(), e)
	all := filepath.ToSlash(out.String() + errOut.String())
	got, _ := os.ReadFile(r.at("demo/a.txt"))
	t.Logf("code %d, a.txt %q\n%s", code, got, all)
	if code != 0 || string(got) != "of last week" || !strings.Contains(all, "does not show the newest version of demo/a.txt") && !strings.Contains(all, "does not show the newest version of "+filepath.ToSlash(r.at("demo/a.txt"))) {
		t.Error("an older text is back as if it was the last one")
	}
}
