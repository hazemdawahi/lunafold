//go:build !windows

package values

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
)

// values.md §6: nothing before the yes, then the project's own file, and what the computer changes later.
func TestAFileComesAfterTheYes(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	h.seal(t, "dev_box", fileRef("shop", ".env"), "# shop\nKEY=s3cret-1\n")
	s.ask(t)
	s.has(t, "before the yes", "shop/.env", "-")

	h.allow("shop", "dev_box")
	s.ask(t)
	s.has(t, "after the yes", "shop/.env", "# shop\nKEY=s3cret-1\n")
	if st, err := os.Stat(filepath.Join(s.space, "shop/.env")); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v %v", st.Mode(), err)
	}

	h.seal(t, "dev_box", fileRef("shop", ".env"), "# shop\nKEY=s3cret-2\nMORE=s3cret-3\n")
	s.ask(t)
	s.has(t, "a change on the computer", "shop/.env", "# shop\nKEY=s3cret-2\nMORE=s3cret-3\n")

	// Its records are root's alone.
	err := filepath.WalkDir(s.d.Dir, func(p string, e os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if st, err := e.Info(); err != nil || st.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s has mode %v %v", p, st.Mode(), err)
		}
		return nil
	})
	if err != nil {
		t.Error(err)
	}
}

// The file on the disk is the truth and the machine's own values win, also when the file is deleted (values.md §6.2).
func TestTheMachinesOwnValuesWin(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	h.allow("*", "*")
	s.put(t, "shop/.env", "A=s3cret-a\nDB=s3cret-local\nEMPTY=\nONLY=s3cret-here\n") // copied there by hand
	h.seal(t, "dev_box", fileRef("shop", ".env"), "A=s3cret-a\nDB=s3cret-computer\nEMPTY=s3cret-e\nGONE=s3cret-g\n")
	s.ask(t)
	s.has(t, "over a file that was there", "shop/.env", "A=s3cret-a\nDB=s3cret-local\nEMPTY=s3cret-e\nGONE=s3cret-g\nONLY=s3cret-here\n")

	made, _, err := envfile.Make([]byte("A=s3cret-a\nDB=s3cret-local\nEMPTY=s3cret-e\nONLY=s3cret-here\n"), []string{"PASSWORD"}, true)
	if err != nil {
		t.Fatal(err)
	}
	own := string(made[strings.Index(string(made), envfile.Mark):])
	s.put(t, "shop/.env", string(made)) // GONE taken out, PASSWORD made
	s.look(t)
	s.has(t, "a look changes nothing", "shop/.env", string(made))

	h.seal(t, "dev_box", fileRef("shop", ".env"), "GONE=s3cret-g2\nA=s3cret-a2\nDB=s3cret-computer2\n")
	s.ask(t)
	want := "A=s3cret-a2\nDB=s3cret-local\nONLY=s3cret-here\n" + own
	s.has(t, "the next text", "shop/.env", want)

	if err := os.Remove(filepath.Join(s.space, "shop/.env")); err != nil {
		t.Fatal(err)
	}
	s.restart(s.d.Dir)
	s.look(t)
	s.has(t, "after it was deleted", "shop/.env", want)

	// Its folder went, as when the owner deletes the project: nothing makes it again.
	if err := os.RemoveAll(filepath.Join(s.space, "shop")); err != nil {
		t.Fatal(err)
	}
	s.look(t)
	s.has(t, "without its folder", "shop", "-")
	s.mkdir(t, "shop")
	s.look(t)
	s.has(t, "its folder is back", "shop/.env", want)
}

// A program that writes the file empties it first, as in "tool > .env", and may take its time. A text that comes meanwhile
// waits: else what the program writes would be lost, and every given name would pass for one that was taken out there. A
// file that stays empty counts as it is (values.md §6.2).
func TestAFileThatIsEmpty(t *testing.T) {
	h, ref := newHub(), fileRef("shop", ".env")
	s := newServer(t, h, "dev_box")
	h.allow("*", "*")
	for _, c := range []struct{ what, comes, written, want string }{
		{"the first text", "A=s3cret-1\nB=s3cret-2\n", "B=s3cret-mine\n", "A=s3cret-1\nB=s3cret-mine\n"},
		{"a later one", "A=s3cret-3\nB=s3cret-2\n", "A=s3cret-1\nB=s3cret-new\n", "A=s3cret-3\nB=s3cret-new\n"},
	} {
		s.put(t, "shop/.env", "")
		h.seal(t, "dev_box", ref, c.comes)
		s.ask(t)
		s.has(t, c.what+" while a program writes the file", "shop/.env", "")
		s.put(t, "shop/.env", c.written)
		s.look(t)
		s.has(t, c.what+" when the program is done", "shop/.env", c.want)
	}
	since := func(ago time.Duration) {
		t.Helper()
		at := time.Now().Add(-ago)
		if err := os.Chtimes(filepath.Join(s.space, "shop/.env"), at, at); err != nil {
			t.Fatal(err)
		}
	}
	s.put(t, "shop/.env", "")
	since(time.Hour)
	h.seal(t, "dev_box", ref, "A=s3cret-4\nC=s3cret-c\n")
	s.ask(t)
	s.has(t, "emptied an hour ago", "shop/.env", "C=s3cret-c\n")

	h.seal(t, "dev_box", ref, "") // the computer's own file is empty
	s.ask(t)
	s.has(t, "an empty text", "shop/.env", "")
	s.restart(s.d.Dir)
	h.seal(t, "dev_box", ref, "D=s3cret-d\n")
	since(time.Hour)
	s.ask(t)
	s.has(t, "after an empty text", "shop/.env", "D=s3cret-d\n")
}

// A power cut between any two steps ends with the right file at the next start, without the router (values.md §6.2).
func TestACutBetweenTwoSteps(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes into a folder that allows nobody")
	}
	ref := fileRef("shop", ".env")
	for name, first := range map[string]bool{"the first text": true, "a later one": false} {
		t.Run(name, func(t *testing.T) {
			h := newHub()
			s := newServer(t, h, "dev_box")
			h.allow("*", "*")
			before, want := "-", "A=s3cret-2\nNEW=s3cret-n\n"
			if !first {
				h.seal(t, "dev_box", ref, "A=s3cret-1\nOLD=s3cret-o\nGONE=s3cret-g\n")
				s.ask(t)
				before, want = "A=s3cret-1\nOLD=s3cret-o\nOWN=s3cret-mine\n", "A=s3cret-2\nNEW=s3cret-n\nOWN=s3cret-mine\n"
				s.put(t, "shop/.env", before)
				s.look(t)
			}
			h.seal(t, "dev_box", ref, "A=s3cret-2\nNEW=s3cret-n\n")
			record := records{filepath.Join(s.d.Dir, trustDep)}.file(ref)
			shop := filepath.Join(s.space, "shop")
			again := func(step string) {
				t.Helper()
				s.restart(s.d.Dir)
				h.err = contract.NewError(contract.CodeUnavailable, "away")
				s.look(t)
				h.err = nil
				s.has(t, "cut after "+step, "shop/.env", want)
				s.look(t)
				s.has(t, "one more look after "+step, "shop/.env", want)
			}

			// The disk takes the record and not the file: the text is known and not written.
			if err := os.Chmod(shop, 0o500); err != nil {
				t.Fatal(err)
			}
			s.ask(t)
			if err := os.Chmod(shop, 0o700); err != nil {
				t.Fatal(err)
			}
			s.has(t, "nothing written yet", "shop/.env", before)
			known, err := os.ReadFile(record)
			if err != nil {
				t.Fatal(err)
			}
			again("the record knows the text")

			// The file is on the disk, and the record does not say so. It is not written again: a server that watches
			// it would start anew.
			if err := os.WriteFile(record, known, 0o600); err != nil {
				t.Fatal(err)
			}
			written, err := os.Stat(filepath.Join(shop, ".env"))
			if err != nil {
				t.Fatal(err)
			}
			again("the file was written")
			if now, err := os.Stat(filepath.Join(shop, ".env")); err != nil || !os.SameFile(written, now) {
				t.Errorf("it was written a second time: %v", err)
			}

			// The same, and a newer text comes first. The machine was away for a minute.
			at := time.Now().Add(-time.Minute)
			if err := errors.Join(os.WriteFile(record, known, 0o600), os.Chtimes(filepath.Join(shop, ".env"), at, at)); err != nil {
				t.Fatal(err)
			}
			h.seal(t, "dev_box", ref, "A=s3cret-3\nNEW=s3cret-n\n")
			want = strings.Replace(want, "s3cret-2", "s3cret-3", 1)
			s.restart(s.d.Dir)
			s.ask(t)
			s.has(t, "a newer text after the cut", "shop/.env", want)

			// Files that a cut left beside the records go.
			left := filepath.Join(filepath.Dir(record), ".x.json.tmp-1")
			if err := os.WriteFile(left, []byte("s3cret"), 0o600); err != nil {
				t.Fatal(err)
			}
			s.look(t)
			if _, err := os.Stat(left); !os.IsNotExist(err) {
				t.Errorf("%s stayed: %v", left, err)
			}
		})
	}
}

// What a machine does not take, whatever the router says (values.md §6.1, §8).
func TestWhatAMachineDoesNotTake(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	other := newServer(t, h, "dev_other")
	h.allow("shop", "dev_box")
	ref := fileRef("shop", ".env")
	h.seal(t, "dev_box", ref, "A=s3cret-1\n")
	old := h.sealed[copyOf{ref, "dev_box"}]
	h.seal(t, "dev_box", ref, "A=s3cret-2\n")
	s.ask(t)
	s.has(t, "taken", "shop/.env", "A=s3cret-2\n")
	stays := func(what string) {
		t.Helper()
		s.ask(t)
		s.has(t, what, "shop/.env", "A=s3cret-2\n")
	}

	stays("nothing new")
	if h.fetches != 1 {
		t.Errorf("%d fetches of one copy", h.fetches)
	}
	// The list says that there is more, and the bytes are the old ones with their own version.
	l, d := &lying{yeses: h.yeses, ref: ref, copy: contract.MyValuesCopy{Version: 1, Sealed: old}}, s.d
	d.API = l
	m := NewMachine(d)
	m.PublicKey()
	if err := m.Pass(t.Context(), true); err != nil || l.fetched != 1 {
		t.Errorf("%d fetches, %v", l.fetched, err)
	}
	s.has(t, "old bytes behind a new version", "shop/.env", "A=s3cret-2\n")

	// An old copy again, under its own version and under a new one.
	held := &h.files[0].Copies[0]
	h.sealed[copyOf{ref, "dev_box"}], held.Version = old, 1
	stays("an old copy")
	held.Version = 3
	stays("an old copy with a higher version")

	// Bytes for another machine, project, file, hub and kind.
	seal := func(c contract.SealContext) {
		t.Helper()
		held.Version++
		c.Version = held.Version
		sealed, err := contract.Seal(s.PublicKey(), c, []byte("A=s3cret-wrong\n"))
		if err != nil {
			t.Fatal(err)
		}
		h.sealed[copyOf{ref, "dev_box"}] = sealed
	}
	for what, change := range map[string]func(*contract.SealContext){
		"another machine's":  func(c *contract.SealContext) { c.To = "dev_other" },
		"another project's":  func(c *contract.SealContext) { c.Root = "bank" },
		"another file's":     func(c *contract.SealContext) { c.Name = ".env.local" },
		"another hub's":      func(c *contract.SealContext) { c.DeploymentID = "dep_other" },
		"of another kind":    func(c *contract.SealContext) { c.Kind = "agent" },
		"larger than a file": nil,
	} {
		c := contract.EnvSealContext(trustDep, "dev_box", ref, 0)
		if change == nil {
			held.Version++
			c.Version = held.Version
			sealed, err := contract.Seal(s.PublicKey(), c, []byte("A="+strings.Repeat("s3cret", contract.ValueFileMaxBytes/6+1)+"\n"))
			if err != nil {
				t.Fatal(err)
			}
			h.sealed[copyOf{ref, "dev_box"}] = sealed
		} else {
			change(&c)
			seal(c)
		}
		stays("a copy that is " + what)
	}

	// Places that are none, though a yes for everything covers them.
	h.allow("*", "*")
	for _, bad := range []contract.ValuesFileRef{fileRef("..", ".env"), fileRef("shop", "../../.env"), fileRef("/etc", ".env"), fileRef("shop", "run.sh"), fileRef("shop", ".envrc"),
		fileRef("shop/", ".env"), fileRef("", ""), {ValuesProject: contract.ValuesProject{SpaceID: "spc_other", Root: "shop"}, Name: ".env"}} {
		h.seal(t, "dev_box", bad, "A=s3cret-wrong\n")
	}
	stays("places that are none")
	for _, p := range []string{"shop/run.sh", "shop/.envrc", "../.env", "../../.env"} {
		s.has(t, "a place that is none", p, "-")
	}

	// A yes for another machine, key or hub, as a router that somebody took over could name them.
	h.yeses = nil
	h.allow("shop", "dev_other")
	h.seal(t, "dev_other", ref, "A=s3cret-for-other\n")
	other.ask(t)
	other.has(t, "the other machine's yes", "shop/.env", "A=s3cret-for-other\n")
	if s.asksFor(t, h.yeses, ref) {
		t.Error("another machine's yes was taken")
	}
	y := h.yeses[0]
	y.Statement = strings.Replace(y.Statement, trustDep, "dep_other", 1)
	if other.asksFor(t, []contract.ValuesYes{y}, ref) {
		t.Error("another hub's yes was taken")
	}
	other.d.Check = func(contract.ValuesYes) error { return errors.New("not signed by the owner") }
	if other.asksFor(t, h.yeses, ref) {
		t.Error("a yes that the owner did not sign was taken")
	}
}

// lying is a router that names a file and these yeses, whatever they cover, and counts who fetches it.
type lying struct {
	yeses   []contract.ValuesYes
	ref     contract.ValuesFileRef
	copy    contract.MyValuesCopy // the zero value: 404
	fetched int
}

func (l *lying) MyValues(context.Context, map[string][]string) (contract.MyValuesResponse, error) {
	return contract.MyValuesResponse{Files: []contract.MyValuesFile{{ValuesFileRef: l.ref, Version: 99}}, Yeses: l.yeses}, nil
}

func (l *lying) MyValuesCopy(context.Context, contract.ValuesFileRef) (contract.MyValuesCopy, error) {
	if l.fetched++; l.copy.Version > 0 {
		return l.copy, nil
	}
	return contract.MyValuesCopy{}, contract.NewError(contract.CodeNotFound, "")
}

// asksFor reports whether the machine would fetch the file on the word of these yeses.
func (s *server) asksFor(t *testing.T, yeses []contract.ValuesYes, ref contract.ValuesFileRef) bool {
	t.Helper()
	l, d := &lying{yeses: yeses, ref: ref}, s.d
	d.API = l
	m := NewMachine(d)
	m.PublicKey()
	_ = m.Pass(t.Context(), true)
	return l.fetched > 0
}

// Never through a link, wherever it stands, and never over a file that git tracks or that is too large (values.md §6.2).
func TestWhereNothingIsWritten(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	h.allow("*", "*")
	outside := t.TempDir()
	for p, to := range map[string]string{"a/.env": "../target/.env", "b": "target", "c": outside, "d/web": "../target"} {
		s.mkdir(t, filepath.Dir(p))
		s.mkdir(t, "target")
		if err := os.Symlink(to, filepath.Join(s.space, p)); err != nil {
			t.Fatal(err)
		}
	}
	s.put(t, "target/.env", "T=s3cret-target\n")
	s.mkdir(t, "hard")
	if err := os.Link(filepath.Join(s.space, "target/.env"), filepath.Join(s.space, "hard/.env")); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q", "tracked"}, {"-C", "tracked", "add", "-f", ".env"}} {
		s.mkdir(t, "tracked")
		s.put(t, "tracked/.env", "T=s3cret-tracked\n")
		cmd := exec.Command("git", args...)
		cmd.Dir, cmd.Env = s.space, append(os.Environ(), "HOME="+outside, "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	large := strings.Repeat("# own\n", contract.ValueFileMaxBytes/3+1)
	s.mkdir(t, "large")
	s.put(t, "large/.env", large)
	for _, root := range []string{"a", "b", "c", "hard", "tracked", "large"} {
		h.seal(t, "dev_box", fileRef(root, ".env"), "A=s3cret-1\n")
	}
	h.seal(t, "dev_box", fileRef("d", "web/.env"), "A=s3cret-1\n")
	h.seal(t, "dev_box", fileRef("shop", ".env"), "A=s3cret-1\n")
	s.ask(t)
	s.has(t, "the others go on", "shop/.env", "A=s3cret-1\n")
	s.has(t, "through a link", "target/.env", "T=s3cret-target\n")
	s.has(t, "over a hard link", "hard/.env", "T=s3cret-target\n")
	s.has(t, "a tracked file", "tracked/.env", "T=s3cret-tracked\n")
	s.has(t, "a file that is too large", "large/.env", large)
	if left, _ := os.ReadDir(outside); len(left) > 1 { // git's HOME
		t.Errorf("written outside the space: %v", left)
	}
	n := strings.Count(s.logs.String(), "left as it is")
	s.look(t)
	if again := strings.Count(s.logs.String(), "left as it is"); n == 0 || again != n {
		t.Errorf("%d lines, and %d after the same failures again", n, again)
	}

	// What stood in the way is gone: the text that waited comes.
	for _, p := range []string{"a/.env", "tracked/.git", "tracked/.env"} {
		if err := os.RemoveAll(filepath.Join(s.space, p)); err != nil {
			t.Fatal(err)
		}
	}
	s.look(t)
	s.has(t, "the link is gone", "a/.env", "A=s3cret-1\n")
	s.has(t, "git tracks it no more", "tracked/.env", "A=s3cret-1\n")
}

// The owner takes the yes back: what was given goes, the machine's own values stay (values.md §5.4, §6.4). Nothing else
// takes anything away.
func TestTakingTheYesBack(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	s.mkdir(t, "blog")
	takeBack := h.allow("shop", "dev_box")
	h.allow("blog", "dev_box")
	for _, root := range []string{"shop", "blog"} {
		h.seal(t, "dev_box", fileRef(root, ".env"), "# s3cret note\nA=s3cret-1\nB=s3cret-2\n")
	}
	h.seal(t, "dev_box", fileRef("shop", ".env.local"), "C=s3cret-3\n")
	h.seal(t, "dev_box", fileRef("shop", ".env.test"), "D=s3cret-4\n")
	s.ask(t)
	s.put(t, "shop/.env", "# s3cret note\nA=s3cret-1\nB=s3cret-mine\nZ=s3cret-z\n")
	s.put(t, "shop/.env.test", "D=s3cret-mine\n")
	whole, err := os.Stat(filepath.Join(s.space, "shop/.env.test"))
	if err != nil {
		t.Fatal(err)
	}

	// None of these is the owner's word.
	files := h.files
	for what, away := range map[string]error{
		"a wrong token":                 contract.NewError(contract.CodeUnauthorized, ""),
		"an expired token":              contract.NewError(contract.CodeUnauthorized, "").WithDetails(map[string]any{"reason": "expired"}),
		"an older router":               contract.NewError(contract.CodeNotFound, ""),
		"a network is away":             errors.New("no route"),
		"a router that lost its tables": nil,
	} {
		if h.err = away; away == nil {
			h.files = nil
		}
		_ = s.Pass(t.Context(), true)
		if err := s.Removed(t.Context()); err != nil {
			t.Errorf("%s: %v", what, err)
		}
		s.has(t, what, "shop/.env", "# s3cret note\nA=s3cret-1\nB=s3cret-mine\nZ=s3cret-z\n")
		s.has(t, what, "blog/.env", "# s3cret note\nA=s3cret-1\nB=s3cret-2\n")
		h.err, h.files = nil, files
	}

	takeBack()
	s.ask(t)
	s.has(t, "taken back", "shop/.env", "B=s3cret-mine\nZ=s3cret-z\n")
	s.has(t, "taken back, and nothing of its own", "shop/.env.local", "-")
	s.has(t, "taken back, and all of it its own", "shop/.env.test", "D=s3cret-mine\n")
	if now, err := os.Stat(filepath.Join(s.space, "shop/.env.test")); err != nil || !os.SameFile(whole, now) {
		t.Errorf("a file without any given value was written again: %v", err)
	}
	s.has(t, "another project", "blog/.env", "# s3cret note\nA=s3cret-1\nB=s3cret-2\n")
	// Of what was taken back only the versions are left.
	recs, err := (records{filepath.Join(s.d.Dir, trustDep)}).load()
	if err != nil || len(recs) != 4 {
		t.Errorf("%d records are left %v", len(recs), err)
	}
	for f, r := range recs {
		if f.Root == "shop" && (r.holds() || r.Seen != nil || r.Folder != "" || r.Taken["dev_box"] != 1) || f.Root == "blog" && !r.holds() {
			t.Errorf("the record of %s in %s holds %d texts, versions %v", f.Name, f.Root, len(r.Given), r.Taken)
		}
	}
	s.ask(t) // the router names it as ended again and again
	s.has(t, "taken back, asked again", "shop/.env", "B=s3cret-mine\nZ=s3cret-z\n")

	h.allow("shop", "dev_box")
	s.ask(t)
	s.has(t, "allowed again", "shop/.env", "# s3cret note\nA=s3cret-1\nB=s3cret-mine\nZ=s3cret-z\n")
	s.has(t, "allowed again", "shop/.env.local", "C=s3cret-3\n")
}

// The project left its folder and another one has it by now (values.md §5.4): what ended for the first one is not written
// there once more, not even until the router's answer is there.
func TestWhatEndedIsNotWrittenOnceMore(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	ended := h.allow("shop", "dev_box")
	h.seal(t, "dev_box", fileRef("shop", ".env"), "A=s3cret-1\n")
	s.ask(t)
	if err := os.RemoveAll(filepath.Join(s.space, "shop")); err != nil {
		t.Fatal(err)
	}
	s.mkdir(t, "shop")
	ended()
	h.asked = func() { s.has(t, "while it asks", "shop/.env", "-") }
	s.ask(t)
	s.look(t)
	s.has(t, "ended", "shop/.env", "-")
}

// A text was written and the record does not say so, then the file changed and cannot be written. The yes is taken back:
// the values of that text go too, also when a newer one came in between.
func TestTakingBackAfterACut(t *testing.T) {
	for name, newer := range map[string]bool{"at once": false, "after a newer text": true} {
		t.Run(name, func(t *testing.T) {
			h, ref := newHub(), fileRef("shop", ".env")
			s := newServer(t, h, "dev_box")
			takeBack := h.allow("*", "*")
			h.seal(t, "dev_box", ref, "A=s3cret-1\n")
			s.ask(t)
			store := records{filepath.Join(s.d.Dir, trustDep)}
			recs, err := store.load()
			if err != nil {
				t.Fatal(err)
			}
			cut := recs[ref]
			cut.Next, cut.Taken = []byte("A=s3cret-2\n"), map[string]int64{"dev_box": 2}
			h.seal(t, "dev_box", ref, "A=s3cret-2\n")
			h.given[copyOf{ref, "dev_box"}] = true
			if err := store.save(cut); err != nil {
				t.Fatal(err)
			}
			s.put(t, "shop/.env", "OWN=s3cret-own\nA=s3cret-2\n")
			for _, args := range [][]string{{"init", "-q"}, {"add", "-f", ".env"}} {
				cmd := exec.Command("git", args...)
				cmd.Dir, cmd.Env = filepath.Join(s.space, "shop"), append(os.Environ(), "HOME="+t.TempDir(), "GIT_CONFIG_NOSYSTEM=1")
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v %s", args, err, out)
				}
			}
			if newer {
				h.seal(t, "dev_box", ref, "A=s3cret-3\n")
			}
			s.ask(t)
			s.has(t, "git tracks it", "shop/.env", "OWN=s3cret-own\nA=s3cret-2\n")
			takeBack()
			s.ask(t)
			s.has(t, "taken back", "shop/.env", "OWN=s3cret-own\n")
		})
	}
}

// The yes is taken back while the file cannot be written, and the owner allows it again before the values are out. What
// was given is still known: a value that he changed meanwhile follows him, the machine's own stays, nothing is fetched
// twice, and the next no takes out all that was given (values.md §6.1, §6.4).
func TestAllowedAgainBeforeTheValuesAreOut(t *testing.T) {
	for name, newer := range map[string]bool{"the same text": false, "a newer text": true} {
		t.Run(name, func(t *testing.T) {
			h, ref := newHub(), fileRef("shop", ".env")
			s := newServer(t, h, "dev_box")
			takeBack := h.allow("shop", "dev_box")
			h.seal(t, "dev_box", ref, "A=s3cret-1\nB=s3cret-2\n")
			s.ask(t)
			s.put(t, "shop/.env", "A=s3cret-1\nB=s3cret-mine\n")
			other := filepath.Join(s.space, "shop", "other")
			if err := os.Link(filepath.Join(s.space, "shop/.env"), other); err != nil { // a file with two names is left alone
				t.Fatal(err)
			}
			takeBack()
			s.ask(t)
			s.has(t, "taken back, and in the way", "shop/.env", "A=s3cret-1\nB=s3cret-mine\n")

			takeBack = h.allow("shop", "dev_box")
			want, fetches := "A=s3cret-1\nB=s3cret-mine\n", 1
			if newer {
				h.seal(t, "dev_box", ref, "A=s3cret-9\nB=s3cret-2\n")
				want, fetches = "A=s3cret-9\nB=s3cret-mine\n", 2
			}
			s.ask(t)
			if err := os.Remove(other); err != nil {
				t.Fatal(err)
			}
			s.look(t)
			s.has(t, "allowed again", "shop/.env", want)
			if h.fetches != fetches {
				t.Errorf("fetched %d times, want %d", h.fetches, fetches)
			}
			takeBack()
			s.ask(t)
			s.has(t, "taken back", "shop/.env", "B=s3cret-mine\n")
		})
	}
}

// The owner removed the machine, which learns it at a start, before any welcome (values.md §6.4).
func TestARemovedMachineEmptiesItsFiles(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	h.allow("*", "*")
	h.seal(t, "dev_box", fileRef("shop", ".env"), "A=s3cret-1\n")
	h.seal(t, "dev_box", fileRef("shop", ".env.local"), "B=s3cret-2\n")
	s.mkdir(t, "gone")
	h.seal(t, "dev_box", fileRef("gone", ".env"), "C=s3cret-3\n")
	h.seal(t, "dev_box", fileRef("never-came", ".env"), "D=s3cret-4\n")
	s.ask(t)
	s.put(t, "shop/.env", "A=s3cret-1\nOWN=s3cret-own\n")
	s.has(t, "before its folder goes", "gone/.env", "C=s3cret-3\n")
	if err := os.RemoveAll(filepath.Join(s.space, "gone")); err != nil {
		t.Fatal(err)
	}
	key := s.PublicKey()
	// What a hub gave that this machine had before, and a file that a cut write left.
	s.mkdir(t, "blog")
	s.put(t, "blog/.env", "E=s3cret-5\nOWN=s3cret-own\n")
	if err := (records{filepath.Join(s.d.Dir, "dep_earlier")}).save(&record{ValuesFileRef: fileRef("blog", ".env"), Taken: map[string]int64{"dev_1": 1},
		Given: [][]byte{[]byte("E=s3cret-5\n")}, Folder: s.space}); err != nil {
		t.Fatal(err)
	}
	s.put(t, "blog/.lunafold-tmp-1", "E=s3cret-5\n")

	h.err = contract.NewError(contract.CodeUnauthorized, "removed").WithDetails(map[string]any{"reason": "revoked"})
	if os.Getuid() != 0 { // one file cannot be written now: what is left is said, and the next start goes on
		shop := filepath.Join(s.space, "shop")
		if err := os.Chmod(shop, 0o500); err != nil {
			t.Fatal(err)
		}
		if err := s.Removed(t.Context()); err == nil {
			t.Error("nothing says that values are left")
		}
		if err := os.Chmod(shop, 0o700); err != nil {
			t.Fatal(err)
		}
		s.has(t, "it could not be written", "shop/.env.local", "B=s3cret-2\n")
	}
	s.restart(s.d.Dir)
	if err := s.Removed(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.has(t, "removed", "shop/.env", "OWN=s3cret-own\n")
	s.has(t, "removed", "shop/.env.local", "-")
	s.has(t, "removed, and an earlier hub's", "blog/.env", "OWN=s3cret-own\n")
	s.has(t, "removed, and after a cut write", "blog/.lunafold-tmp-1", "-")
	_ = s.Pass(t.Context(), true) // an ask that was on its way makes no new key
	if left, err := os.ReadDir(s.d.Dir); err != nil || len(left) != 0 {
		t.Errorf("the records or the key are left: %v %v", left, err)
	}
	if s.PublicKey() == key {
		t.Error("a removed machine keeps its key")
	}
}

// A machine that runs on a copy of another one's disk becomes one of its own (machine.md §1.4): the values that came with
// the disk leave its files, and it joins with a key of its own, for which no yes for the first one counts.
func TestACopyOfAMachine(t *testing.T) {
	h, ref := newHub(), fileRef("shop", ".env")
	s := newServer(t, h, "dev_box")
	h.allow("shop", "dev_box")
	h.seal(t, "dev_box", ref, "A=s3cret-1\n")
	h.seal(t, "dev_box", ref, "A=s3cret-1\nB=s3cret-2\n")
	h.seal(t, "dev_box", fileRef("shop", ".env.local"), "C=s3cret-3\n")
	s.ask(t)
	s.put(t, "shop/.env", "A=s3cret-1\nB=s3cret-2\nOWN=s3cret-own\n")
	s.mkdir(t, "blog") // what a hub gave that the first machine had before
	s.put(t, "blog/.env", "E=s3cret-5\n")
	if err := (records{filepath.Join(s.d.Dir, "dep_earlier")}).save(&record{ValuesFileRef: fileRef("blog", ".env"), Taken: map[string]int64{"dev_1": 1},
		Given: [][]byte{[]byte("E=s3cret-5\n")}, Folder: s.space}); err != nil {
		t.Fatal(err)
	}
	first, local, second := s.PublicKey(), filepath.Join(s.space, "shop/.env.local"), filepath.Join(s.space, "shop/second-name")
	if err := os.Link(local, second); err != nil { // a file with two names is left alone
		t.Fatal(err)
	}

	s.restart(s.d.Dir) // the process on the copied disk, which has heard no welcome
	if err := s.Copied(); err != nil {
		t.Fatal(err)
	}
	s.has(t, "a copy", "shop/.env", "OWN=s3cret-own\n")
	s.has(t, "a copy, and an earlier hub's", "blog/.env", "-")
	s.has(t, "a copy, and in the way", "shop/.env.local", "C=s3cret-3\n")
	if s.PublicKey() == first || s.PublicKey() == "" {
		t.Fatal("two machines have one key")
	}

	// It joined, and the hub lists it beside the first one.
	s.id = "dev_copy"
	h.devices = append(h.devices, contract.Device{DeviceID: s.id, Kind: contract.DeviceMachine, Name: "box 2", SealKey: s.PublicKey()})
	s.restart(s.d.Dir)
	if err := os.Remove(second); err != nil {
		t.Fatal(err)
	}
	s.ask(t)
	s.has(t, "nothing in the way any more", "shop/.env.local", "-")
	s.has(t, "the yes for the first machine", "shop/.env", "OWN=s3cret-own\n")

	h.allow("shop", s.id)
	h.seal(t, s.id, ref, "A=s3cret-9\n") // its first copy: which versions the first machine took says nothing here
	s.ask(t)
	s.has(t, "a yes of its own", "shop/.env", "A=s3cret-9\nOWN=s3cret-own\n")

	if os.Getuid() == 0 {
		return // root deletes it all the same
	}
	if err := os.Chmod(s.d.Dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(s.d.Dir, 0o700) }()
	if err := s.Copied(); err == nil {
		t.Error("nothing says that the first machine's key is still here")
	}
}

// The space moves to another folder on the machine (machine.md §1.3): the values go along and none stays behind.
func TestTheSpaceMoves(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	h.allow("*", "*")
	h.seal(t, "dev_box", fileRef("shop", ".env"), "A=s3cret-1\nB=s3cret-2\n")
	s.ask(t)
	s.put(t, "shop/.env", "A=s3cret-1\nB=s3cret-mine\n")
	s.look(t)
	old := s.space
	s.space = filepath.Join(filepath.Dir(old), "moved")
	s.look(t)
	s.has(t, "the project is not there yet", "shop", "-")
	s.mkdir(t, "shop")
	s.look(t)
	s.has(t, "in the new folder", "shop/.env", "A=s3cret-1\nB=s3cret-mine\n")
	if data, err := os.ReadFile(filepath.Join(old, "shop/.env")); err != nil || string(data) != "B=s3cret-mine\n" {
		t.Errorf("in the old folder: %q %v", data, err)
	}

	// Somebody put a file there before: it gets the values too, and keeps what is its own.
	s.space = filepath.Join(filepath.Dir(old), "third")
	s.mkdir(t, "shop")
	s.put(t, "shop/.env", "A=s3cret-1\nC=s3cret-there\n")
	s.look(t)
	s.has(t, "over a file in the new folder", "shop/.env", "A=s3cret-1\nB=s3cret-2\nC=s3cret-there\n")
}

// Two projects name one path: the longer root counts, and what the other gave does not pass for the machine's own value.
func TestTwoProjectsNameOneFile(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	s.mkdir(t, "shop/api")
	h.allow("shop", "dev_box")
	h.seal(t, "dev_box", fileRef("shop", "api/.env"), "A=s3cret-outer\nONLY=s3cret-outer\n")
	s.ask(t)
	s.has(t, "the outer project", "shop/api/.env", "A=s3cret-outer\nONLY=s3cret-outer\n")
	s.put(t, "shop/api/.env", "A=s3cret-outer\nONLY=s3cret-outer\nOWN=s3cret-own\n")

	takeBack := h.allow("shop/api", "dev_box")
	h.seal(t, "dev_box", fileRef("shop/api", ".env"), "A=s3cret-inner\n")
	s.ask(t)
	s.has(t, "the inner project counts", "shop/api/.env", "A=s3cret-inner\nOWN=s3cret-own\n")
	h.seal(t, "dev_box", fileRef("shop", "api/.env"), "A=s3cret-outer-2\n")
	s.ask(t)
	s.has(t, "a new text of the outer one", "shop/api/.env", "A=s3cret-inner\nOWN=s3cret-own\n")

	takeBack()
	s.ask(t)
	s.has(t, "the inner yes is taken back", "shop/api/.env", "A=s3cret-outer-2\nOWN=s3cret-own\n")
}

// A machine that was added again on the same disk is another device, whose copies count from 1.
func TestAddedAgainAsAnotherDevice(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	h.allow("*", "*")
	for i := range 3 {
		h.seal(t, "dev_box", fileRef("shop", ".env"), fmt.Sprintf("A=s3cret-%d\n", i))
	}
	s.ask(t)
	h.devices[0].DeviceID, s.id = "dev_again", "dev_again"
	h.allow("*", "*")
	h.seal(t, "dev_again", fileRef("shop", ".env"), "A=s3cret-again\n")
	s.restart(s.d.Dir)
	s.ask(t)
	s.has(t, "its first copy", "shop/.env", "A=s3cret-again\n")
}

// A router can keep an old copy and hand it out again. The machine takes none that is older than one it took: not while the
// file is there, not after its values went out, and not after a time as another device (values.md §6.1, §6.4).
func TestAnOldCopyNeverComesBack(t *testing.T) {
	h, ref := newHub(), fileRef("shop", ".env")
	s := newServer(t, h, "dev_box")
	takeBack := h.allow("shop", "dev_box")
	h.seal(t, "dev_box", ref, "A=s3cret-old\n")
	old := h.sealed[copyOf{ref, "dev_box"}]
	h.seal(t, "dev_box", ref, "A=s3cret-new\n")
	last := h.sealed[copyOf{ref, "dev_box"}]
	names := func(version int64, sealed string) {
		h.files[0].Copies[0].Version, h.sealed[copyOf{ref, "dev_box"}] = version, sealed
	}
	s.ask(t)
	s.has(t, "the last copy", "shop/.env", "A=s3cret-new\n")
	takeBack()
	s.ask(t)
	s.has(t, "taken back", "shop/.env", "-")

	h.allow("shop", "dev_box")
	names(1, old)
	s.ask(t)
	s.has(t, "allowed again, and the old copy", "shop/.env", "-")
	if n := strings.Count(s.logs.String(), "names an older version"); n != 1 {
		t.Errorf("the log says it %d times", n)
	}
	names(2, last)
	s.ask(t)
	s.has(t, "allowed again, and the last copy", "shop/.env", "A=s3cret-new\n")

	as := func(id string) {
		h.devices[0].DeviceID, s.id = id, id
		s.restart(s.d.Dir)
	}
	as("dev_again")
	h.allow("shop", "dev_again")
	h.seal(t, "dev_again", ref, "A=s3cret-again\n")
	s.ask(t)
	s.has(t, "as another device", "shop/.env", "A=s3cret-again\n")
	as("dev_box")
	names(1, old)
	s.ask(t)
	s.has(t, "as the first device again, and the old copy", "shop/.env", "A=s3cret-again\n")
}

// A file that the router does not hand over keeps no other one away, and is asked for again when that can help
// (values.md §6.1).
func TestOneFileIsNotHandedOver(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	h.allow("*", "*")
	gone, busy := contract.NewError(contract.CodeNotFound, ""), contract.NewError(contract.CodeUnavailable, "")
	h.away = map[string]error{".env.a": gone, ".env.b": busy, ".env.c": gone}
	names := []string{".env.a", ".env.b", ".env.c", ".env.d"}
	for _, name := range names {
		h.seal(t, "dev_box", fileRef("shop", name), "A=s3cret-1\n")
	}
	if err := s.Pass(t.Context(), true); !contract.IsCode(err, contract.CodeUnavailable) || !passing(err) {
		t.Errorf("the pass says %v: no new ask would follow", err)
	}
	for i, want := range []string{"-", "-", "-", "A=s3cret-1\n"} {
		s.has(t, "while three of them stay away", "shop/"+names[i], want)
	}
	h.away = nil
	s.ask(t)
	for _, name := range names {
		s.has(t, "asked again", "shop/"+name, "A=s3cret-1\n")
	}
}

// Every question has the lists of the machine's projects as they are then, the one after a 401 too (values.md §6.1).
func TestEachQuestionHasTheMachinesProjects(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	s.ask(t) // without Projects it has everything
	var now map[string][]string
	d := s.d
	d.Projects = func() map[string][]string { return now }
	s.Machine = NewMachine(d)
	s.PublicKey() // as its hello does
	want := []map[string][]string{nil, nil, {}, {spc: {}}, {spc: {"shop"}}}
	for _, now = range want[1:] {
		s.ask(t)
	}
	if err := s.Removed(t.Context()); err != nil {
		t.Fatal(err)
	}
	if want = append(want, now); !reflect.DeepEqual(h.lists, want) {
		t.Errorf("asked with %q, want %q", h.lists, want)
	}
}

// A key that cannot be read stays where it is, and without one nothing is asked (values.md §3.1).
func TestWithoutAKeyNothingIsAsked(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, keyFile), 0o700); err != nil { // no file, so that root cannot read it either
		t.Fatal(err)
	}
	s.restart(dir)
	s.ask(t)
	if key := s.PublicKey(); key != "" || h.asks != 0 {
		t.Errorf("the key %q and %d asks", key, h.asks)
	}
	if st, err := os.Stat(filepath.Join(dir, keyFile)); err != nil || !st.IsDir() {
		t.Errorf("what stood in the key's place: %v %v", st, err)
	}
}

// A write that never came about took nothing out of the file, and nor did the machine (values.md §6.2). The disk takes the
// record here and not the file, as when it is full or the power goes.
func TestTextsThatWereNeverWritten(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes into a folder that allows nobody")
	}
	ref := fileRef("shop", ".env")
	start := func(t *testing.T) (h *hub, s *server, unwritten func(text string)) {
		h = newHub()
		s = newServer(t, h, "dev_box")
		h.allow("*", "*")
		shop := filepath.Join(s.space, "shop")
		return h, s, func(text string) {
			t.Helper()
			h.seal(t, "dev_box", ref, text)
			if err := os.Chmod(shop, 0o500); err != nil {
				t.Fatal(err)
			}
			s.ask(t)
			if err := os.Chmod(shop, 0o700); err != nil {
				t.Fatal(err)
			}
			s.restart(s.d.Dir)
		}
	}
	t.Run("the first one", func(t *testing.T) {
		h, s, unwritten := start(t)
		s.put(t, "shop/.env", "A=s3cret-mine\n")
		unwritten("A=s3cret-1\nB=s3cret-1\nC=s3cret-1\n")
		h.seal(t, "dev_box", ref, "A=s3cret-1\nB=s3cret-2\nC=s3cret-1\n")
		s.ask(t)
		s.has(t, "the second one", "shop/.env", "A=s3cret-mine\nB=s3cret-2\nC=s3cret-1\n")
	})
	t.Run("two after a cut", func(t *testing.T) {
		h, s, unwritten := start(t)
		h.seal(t, "dev_box", ref, "A=s3cret-1\n")
		s.ask(t)
		unwritten("A=s3cret-2\n")
		s.put(t, "shop/.env", "A=s3cret-2\n") // it was written after all, and the record does not say so
		unwritten("A=s3cret-3\n")
		h.seal(t, "dev_box", ref, "A=s3cret-4\n")
		s.ask(t)
		s.has(t, "the fourth one", "shop/.env", "A=s3cret-4\n")
	})
	t.Run("the computer's values again", func(t *testing.T) {
		h, s, _ := start(t)
		h.seal(t, "dev_box", ref, "A=s3cret-1\nB=s3cret-1\nC=s3cret-1\n")
		s.ask(t)
		s.put(t, "shop/.env", "A=s3cret-wrong\nB=s3cret-1\n")
		s.look(t)
		record := records{filepath.Join(s.d.Dir, trustDep)}.file(ref)
		h.again = map[contract.ValuesFileRef]int64{ref: 100}
		if err := os.Chmod(filepath.Join(s.space, "shop"), 0o500); err != nil {
			t.Fatal(err)
		}
		s.ask(t)
		between, err := os.ReadFile(record)
		if err := errors.Join(err, os.Chmod(filepath.Join(s.space, "shop"), 0o700)); err != nil {
			t.Fatal(err)
		}
		s.look(t)
		s.has(t, "his values", "shop/.env", "A=s3cret-1\nB=s3cret-1\nC=s3cret-1\n")
		s.put(t, "shop/.env", "A=s3cret-1\nB=s3cret-mine\nC=s3cret-1\n")
		if err := os.WriteFile(record, between, 0o600); err != nil { // the record does not say that they were written
			t.Fatal(err)
		}
		s.restart(s.d.Dir)
		s.look(t)
		s.has(t, "an edit after a cut", "shop/.env", "A=s3cret-1\nB=s3cret-mine\nC=s3cret-1\n")
	})
}

// The values are taken out, the power goes before the record says so, and the owner says yes again: they come back.
func TestAllowedAgainAfterTheyAreOut(t *testing.T) {
	h, ref := newHub(), fileRef("shop", ".env")
	s := newServer(t, h, "dev_box")
	takeBack := h.allow("*", "*")
	h.seal(t, "dev_box", ref, "A=s3cret-1\nB=s3cret-1\nC=s3cret-1\n")
	s.ask(t)
	s.put(t, "shop/.env", "A=s3cret-1\nB=s3cret-mine\nC=s3cret-1\n")
	s.look(t)
	record := records{filepath.Join(s.d.Dir, trustDep)}.file(ref)
	takeBack()
	other := filepath.Join(s.space, "shop", "other") // a file with two names is left alone
	if err := os.Link(filepath.Join(s.space, "shop/.env"), other); err != nil {
		t.Fatal(err)
	}
	s.ask(t)
	between, err := os.ReadFile(record)
	if err := errors.Join(err, os.Remove(other)); err != nil {
		t.Fatal(err)
	}
	s.look(t)
	s.has(t, "taken back", "shop/.env", "B=s3cret-mine\n")
	if err := os.WriteFile(record, between, 0o600); err != nil {
		t.Fatal(err)
	}
	s.restart(s.d.Dir)
	h.allow("*", "*")
	s.ask(t)
	s.has(t, "allowed again", "shop/.env", "A=s3cret-1\nB=s3cret-mine\nC=s3cret-1\n")
}

// values.md §6.2: a new text waits for a program that writes the file in parts, and an empty file that is then deleted
// was none.
func TestAFileThatIsWrittenInParts(t *testing.T) {
	h, ref := newHub(), fileRef("shop", ".env")
	s := newServer(t, h, "dev_box")
	h.allow("*", "*")
	h.seal(t, "dev_box", ref, "A=s3cret-1\nB=s3cret-1\n")
	s.ask(t)
	file := filepath.Join(s.space, "shop/.env")
	if err := os.WriteFile(file, []byte("A=s3cret-1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.seal(t, "dev_box", ref, "A=s3cret-2\nB=s3cret-2\n")
	s.ask(t)
	s.has(t, "half of it", "shop/.env", "A=s3cret-1\n")
	s.put(t, "shop/.env", "A=s3cret-1\nB=s3cret-1\nOWN=s3cret-mine\n")
	s.look(t)
	s.has(t, "it stands still", "shop/.env", "A=s3cret-2\nB=s3cret-2\nOWN=s3cret-mine\n")

	s.put(t, "shop/.env", "")
	s.look(t)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	s.look(t)
	s.has(t, "emptied and deleted", "shop/.env", "A=s3cret-2\nB=s3cret-2\nOWN=s3cret-mine\n")
}

// values.md §6.2: a copy of the project's example, made before the first text came, is nobody's own value.
func TestACopyOfTheExample(t *testing.T) {
	h, ref := newHub(), fileRef("shop", ".env")
	s := newServer(t, h, "dev_box")
	h.allow("*", "*")
	s.put(t, "shop/.env.example", "KEY=changeme-s3cret\nPORT=3000\nGONE=s3cret-x\n")
	s.put(t, "shop/.env", "KEY=changeme-s3cret\nPORT=4000\nLOCAL=s3cret-here\n")
	h.seal(t, "dev_box", ref, "KEY=s3cret-real\nPORT=8080\nGONE=s3cret-1\n")
	s.ask(t)
	s.has(t, "the first text", "shop/.env", "KEY=s3cret-real\nPORT=4000\nGONE=s3cret-1\nLOCAL=s3cret-here\n")
	s.put(t, "shop/.env", "KEY=changeme-s3cret\nPORT=4000\n") // on purpose, later
	s.look(t)
	h.seal(t, "dev_box", ref, "KEY=s3cret-real2\nPORT=8080\n")
	s.ask(t)
	s.has(t, "the machine's own value", "shop/.env", "KEY=changeme-s3cret\nPORT=4000\n")
}

// values.md §6.2: the file of an old commit makes nothing the machine's own, and its warning goes with it.
func TestAnOldCommitWithAFile(t *testing.T) {
	h, ref := newHub(), fileRef("shop", ".env")
	s := newServer(t, h, "dev_box")
	h.allow("*", "*")
	shop := filepath.Join(s.space, "shop")
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		cmd.Dir, cmd.Env = shop, append(os.Environ(), "HOME="+t.TempDir(), "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	s.put(t, "shop/.env", "KEY=changeme-s3cret\n")
	git("add", "-f", ".env")
	git("commit", "-q", "-m", "with a file")
	git("rm", "-q", ".env")
	git("commit", "-q", "-m", "without it")
	h.seal(t, "dev_box", ref, "KEY=s3cret-1\nB=s3cret-1\n")
	s.ask(t)
	s.put(t, "shop/.env", "KEY=s3cret-1\nB=s3cret-mine\n")
	s.look(t)
	reasons := func() (out []any) {
		for _, w := range s.Warnings() {
			out = append(out, w.Details["reason"])
		}
		return out
	}

	git("checkout", "-q", "-f", "main~1")
	s.look(t)
	s.has(t, "the old commit", "shop/.env", "KEY=changeme-s3cret\n")
	if got := reasons(); !slices.Equal(got, []any{"tracked"}) {
		t.Errorf("warnings for %v", got)
	}
	git("checkout", "-q", "main")
	s.look(t)
	s.has(t, "back again", "shop/.env", "KEY=s3cret-1\nB=s3cret-mine\n")
	if got := reasons(); got != nil {
		t.Errorf("warnings for %v", got)
	}
}

// values.md §6.6: the owner asked for his values where the project's files were. A file whose first text comes later was not
// meant: its database here has its own password.
func TestAgainIsNotForLaterFiles(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	h.allow("*", "*")
	s.mkdir(t, "shop/api")
	h.seal(t, "dev_box", fileRef("shop", ".env"), "A=s3cret-1\n")
	s.ask(t)
	s.put(t, "shop/.env", "A=s3cret-mine\n")
	s.put(t, "shop/api/.env", "DB=s3cret-here\n")
	h.again = map[contract.ValuesFileRef]int64{fileRef("shop", ".env"): 100, fileRef("shop", "api/.env"): 100}
	s.ask(t)
	s.has(t, "the file that he meant", "shop/.env", "A=s3cret-1\n")
	h.seal(t, "dev_box", fileRef("shop", "api/.env"), "DB=s3cret-2\nNEW=s3cret-n\n")
	s.ask(t)
	s.has(t, "a later one", "shop/api/.env", "DB=s3cret-here\nNEW=s3cret-n\n")
	h.again[fileRef("shop", "api/.env")] = 200
	s.ask(t)
	s.has(t, "asked for once more", "shop/api/.env", "DB=s3cret-2\nNEW=s3cret-n\n")
}

// Run asks after a welcome and a change, once for many, and again by itself when the router did not answer.
func TestRunAsks(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	h.allow("*", "*")
	h.seal(t, "dev_box", fileRef("shop", ".env"), "A=s3cret-1\n")
	clock := &ticks{Clock: contract.SystemClock, c: make(chan time.Time)}
	d := s.d
	d.Clock, d.DeploymentID, d.DeviceID = clock, "", ""
	s.Machine = NewMachine(d)
	s.PublicKey()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	asks := func() int { h.mu.Lock(); defer h.mu.Unlock(); return h.asks }
	wait := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("still waiting: %s", what)
			}
		}
	}
	clock.tick() // before any welcome there is nothing to ask for
	if asks() != 0 {
		t.Error("asked before a welcome")
	}
	h.mu.Lock()
	h.err = contract.NewError(contract.CodeNotFound, "an older router")
	h.mu.Unlock()
	s.Welcome(trustDep, "dev_box")
	wait("the ask after the welcome", func() bool { return asks() == 1 })
	clock.tick()
	clock.tick()
	if n := asks(); n != 1 {
		t.Errorf("%d asks of an older router after one welcome", n)
	}
	h.mu.Lock()
	h.asks, h.err = 0, contract.NewError(contract.CodeUnavailable, "restarting")
	h.mu.Unlock()
	s.Changed()
	wait("the ask after a change", func() bool { return asks() == 1 })
	h.mu.Lock()
	h.err = nil
	h.mu.Unlock()
	clock.tick()
	wait("the file after the router answers again", func() bool { _, err := os.Stat(filepath.Join(s.space, "shop/.env")); return err == nil })
	clock.tick()
	clock.tick()
	if n := asks(); n != 2 {
		t.Errorf("%d asks, want 2: a look by itself asks nothing", n)
	}
	h.mu.Lock() // the next ask waits here
	s.Changed()
	time.Sleep(20 * time.Millisecond)
	for range 50 {
		s.Changed()
	}
	h.mu.Unlock()
	clock.tick()
	clock.tick()
	if n := asks(); n < 3 || n > 4 {
		t.Errorf("%d asks after 51 changes", n)
	}

	// A router that keeps failing is asked after a pause that doubles each time.
	h.mu.Lock()
	h.asks, h.err = 0, contract.NewError(contract.CodeUnavailable, "restarting")
	h.mu.Unlock()
	s.Changed()
	wait("the ask after a change", func() bool { return asks() == 1 })
	for range 15 {
		clock.tick()
	}
	clock.tick() // the last one is taken when the pass before it is over
	if n := asks(); n != 5 {
		t.Errorf("%d asks in 15 looks, want one each after 1, 2, 4 and 8", n)
	}
}

// A wake-up can come late, when its ask went out with the one before. It ends no pause: a router that failed is asked again.
func TestALateWakeUpEndsNoPause(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	clock := &ticks{Clock: contract.SystemClock, c: make(chan time.Time)}
	s.clock = clock
	s.restart(s.d.Dir)
	s.run(t)
	h.set(func() { h.err = contract.NewError(contract.CodeUnavailable, "restarting") })
	over(t, "the ask that fails", s.step())
	s.wake <- struct{}{}
	s.wake <- struct{}{} // when the first one was taken
	for range 4 {
		clock.tick()
	}
	h.set(func() {
		if h.asks != 3 {
			t.Errorf("%d asks in 3 looks, want one each after 1 and 2 more", h.asks)
		}
	})
}

// ticks is a clock whose ticker ticks when told to; tick returns when the tick was taken.
type ticks struct {
	contract.Clock
	c chan time.Time
}

func (k *ticks) tick() { k.c <- time.Now() }

func (k *ticks) NewTicker(d time.Duration) contract.Ticker {
	if d != contract.ValuesPassIntervalMs*time.Millisecond {
		panic(d)
	}
	return ticker{k.c}
}

type ticker struct{ c chan time.Time }

func (t ticker) C() <-chan time.Time { return t.c }
func (ticker) Stop()                 {}
func (ticker) Reset(time.Duration)   {}

// A cut write leaves nothing that the file sync would upload: every file that ever holds a value on its way has the name
// that the sync ignores (state.md §10.2).
func TestTempFilesHaveTheNameThatNeverSyncs(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	h.allow("*", "*")
	var stop atomic.Bool
	names, done := map[string]bool{}, make(chan struct{})
	go func() {
		defer close(done)
		for !stop.Load() {
			entries, _ := os.ReadDir(filepath.Join(s.space, "shop"))
			for _, e := range entries {
				names[e.Name()] = true
			}
		}
	}()
	for i := range 40 {
		h.seal(t, "dev_box", fileRef("shop", ".env"), fmt.Sprintf("A=s3cret-%d\n", i))
		s.ask(t)
	}
	stop.Store(true)
	<-done
	for n := range names {
		if n != ".env" && !strings.HasPrefix(n, ".lunafold-tmp-") {
			t.Errorf("a file named %q stood beside it", n)
		}
	}
}

// The runner is root and the agents are not: every file it writes is the agents' user's and nobody else's (machine.md
// §1.2). Without root another group of this user stands in for him.
func TestFilesBelongToTheAgentsUser(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	owner := &contract.FileOwner{UID: 1000, GID: 1000}
	if os.Getuid() != 0 {
		groups, err := os.Getgroups()
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(groups, func(g int) bool { return g != os.Getgid() && g != groupOf(t, s.space) })
		if i < 0 {
			t.Skip("needs root or a second group")
		}
		owner = &contract.FileOwner{UID: os.Getuid(), GID: groups[i]}
	}
	s.d.Owner = owner
	is := func(what string) {
		t.Helper()
		st, err := os.Stat(filepath.Join(s.space, "shop/.env"))
		if err != nil {
			t.Fatal(err)
		}
		if sys := st.Sys().(*syscall.Stat_t); int(sys.Uid) != owner.UID || int(sys.Gid) != owner.GID || st.Mode().Perm() != 0o600 {
			t.Errorf("%s: owner %d:%d, mode %v", what, sys.Uid, sys.Gid, st.Mode())
		}
	}
	takeBack := h.allow("*", "*")
	s.put(t, "shop/.env", "A=s3cret-1\nOWN=s3cret-own\n") // by somebody else, and readable for all
	if err := os.Chmod(filepath.Join(s.space, "shop/.env"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.seal(t, "dev_box", fileRef("shop", ".env"), "A=s3cret-1\nOWN=s3cret-c\n")
	s.ask(t)
	is("given, with the text that stood there")
	takeBack()
	s.ask(t)
	s.has(t, "taken back", "shop/.env", "OWN=s3cret-own\n")
	is("taken back")
}

func groupOf(t *testing.T, p string) int {
	t.Helper()
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return int(st.Sys().(*syscall.Stat_t).Gid)
}
