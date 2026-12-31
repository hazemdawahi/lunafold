package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/hubtest"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// signedPast is a pastRig as the program starts: M[0] is this computer, M[1] another one and M[2] a server.
func signedPast(t *testing.T) (*pastRig, *signtest.World) {
	on, w := valuesRig(t, contract.KindComputer, contract.KindComputer, contract.KindServer)
	r := pastRigOn(t, on)
	r.launch = true
	return r, w
}

// signs commits what m signed, under any name that the hub likes.
func (r *pastRig) signs(m *signtest.Machine, name string, changes ...contract.Change) {
	r.t.Helper()
	for i := range changes {
		changes[i].Recursive = nil
		s, err := m.SignChangeAt(r.spaceID, hubtest.EntryOf(changes[i]), 0, r.now.UnixMilli())
		if err != nil {
			r.t.Fatal(err)
		}
		changes[i].Signed = &s
	}
	r.commit(m.ID, name, changes...)
}

// keptText is the text of the one file below kept/files/ whose name ends with end.
func (r *pastRig) keptText(end string) string {
	r.t.Helper()
	var found []string
	_ = filepath.WalkDir(filepath.Join(r.home, ".lunafold", "kept", "files"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(filepath.ToSlash(p), end) {
			found = append(found, p)
		}
		return nil
	})
	if len(found) != 1 {
		r.t.Fatalf("%d files end with %s: %q", len(found), end, found)
	}
	b, err := os.ReadFile(found[0])
	if err != nil {
		r.t.Fatal(err)
	}
	return string(b)
}

func TestHistoryNamesWhoSignedAVersion(t *testing.T) {
	r, w := signedPast(t)
	r.signs(w.M[1], "Your Mac", r.file("demo/a.txt", "one"))
	r.commit(w.M[1].ID, "Your Mac", r.file("demo/a.txt", "not his")) // by the hub alone
	r.signs(w.M[1], "Your Mac", r.file("demo/a.txt", "three"))
	r.signs(w.M[2], "Your Mac", r.gone("demo/a.txt"))
	all := r.says(0, []string{"computer-2", "server-3", notByYours}, "history", r.at("demo/a.txt"))
	if strings.Contains(all, "Your Mac") || strings.Count(all, notByYours) != 1 {
		t.Fatalf("the hub's name for a machine:\n%s", all)
	}
	r.says(0, []string{"Deleted", "server-3"}, "history", r.at("demo"))
}

func TestAnOlderVersionOfNobodyNeverGoesIntoTheFolder(t *testing.T) {
	r, w := signedPast(t)
	r.signs(w.M[1], "PC", r.file("demo/run.sh", "one"))
	r.commit(w.M[1].ID, "PC", r.file("demo/run.sh", "not his"))
	r.signs(w.M[1], "PC", r.file("demo/run.sh", "three"))
	r.write("demo/run.sh", "three")
	at := r.at("demo/run.sh")

	r.says(1, []string{"No machine on your list signed this version. It is not in your folder", "~", "run.sh.not-signed"}, "restore", at, "2")
	r.has("demo/run.sh", "three")
	if got := r.keptText("demo/run.sh.not-signed"); got != "not his" {
		t.Fatalf("kept: %q", got)
	}

	// The hub says that it has what is here. That is its word alone, so a copy stays on this computer.
	r.says(0, []string{"is back, as computer-2 left it", "What was there is in ~", "30 days"}, "restore", at, "1")
	r.has("demo/run.sh", "one")
	if got := r.keptText("demo/run.sh"); got != "three" {
		t.Fatalf("kept: %q", got)
	}
	if n, _ := os.ReadDir(r.at("demo")); len(n) != 1 {
		t.Fatalf("a second file in the folder: %v", n)
	}

	// What nobody else has stays in the folder, for good.
	r.write("demo/run.sh", "mine alone")
	var back restored
	if err := json.Unmarshal([]byte(r.says(0, nil, "restore", at, "1", "--json")), &back); err != nil {
		t.Fatal(err)
	}
	r.has(back.Kept, "mine alone")
}

func TestADeletedFolderComesBackWithoutWhatNobodySigned(t *testing.T) {
	r, w := signedPast(t)
	r.signs(w.M[1], "PC", r.file("demo/a.txt", "one"), r.file("demo/c.txt", "last week"))
	r.commit(w.M[1].ID, "PC", r.file("demo/b.txt", "not his"))
	r.signs(w.M[2], "PC", r.file("demo/.vscode/tasks.json", "{}"))
	r.signs(w.M[1], "PC", r.gone("demo/c.txt"))
	r.now = r.now.Add(2 * contract.RestoreGapMs * time.Millisecond)
	r.signs(w.M[1], "PC", r.gone("demo/a.txt"), r.gone("demo/b.txt"), r.gone("demo/.vscode/tasks.json"))
	demo := r.at("demo")

	r.ask = "y\n"
	r.says(0, []string{"tasks.json can run programs on this computer, and server-3 wrote it", "Not back: ", "b.txt: no machine on your list signed it", "lunafold restore"}, "restore", demo)
	r.has("demo/a.txt", "one")
	r.has("demo/.vscode/tasks.json", "{}")
	for _, no := range []string{"demo/b.txt", "demo/c.txt"} {
		if _, err := os.Lstat(r.at(no)); err == nil {
			t.Fatal(no + " came")
		}
	}
	// With --all what was deleted long before, too, and what is there stays.
	r.write("demo/a.txt", "newer")
	r.says(0, []string{"1 file (9 B) is back in"}, "restore", demo, "--all")
	r.has("demo/c.txt", "last week")
	r.has("demo/a.txt", "newer")
}

func TestHistoryNeedsAList(t *testing.T) {
	r := newPastRig(t)
	r.launch = true
	r.commit("dev_pc", "PC", r.file("a.txt", "one"))
	for _, cmd := range []string{"history", "restore"} {
		r.says(1, []string{"on no list of machines"}, cmd, r.at("a.txt"))
	}
	if n, _ := os.ReadDir(r.work); len(n) != 0 {
		t.Fatal(fmt.Sprint(n))
	}
}

// Whoever has a list looks at the signatures, also with everything awake.
func TestASignatureCountsWithSessionsToo(t *testing.T) {
	r, w := signedPast(t)
	r.launch = false
	r.commit(w.M[1].ID, "PC", r.file("demo/run.sh", "not his"))
	r.signs(w.M[1], "PC", r.file("demo/run.sh", "two"))
	r.write("demo/run.sh", "two")
	r.says(1, []string{"No machine on your list signed this version. It is not in your folder"}, "restore", r.at("demo/run.sh"), "1")
	r.has("demo/run.sh", "two")
}
