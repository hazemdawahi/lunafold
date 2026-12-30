package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
)

// pastRig is a computer whose hub has files with a history: `lunafold history` and `lunafold restore` (files-api.md §8.11).
type pastRig struct {
	*rig
	t    *testing.T
	hub  *fakes.Storage
	now  time.Time
	work string
	// ask is what a person at a terminal answers.
	ask  string
	fail error
}

func newPastRig(t *testing.T) *pastRig {
	r := &pastRig{rig: newRig(t, true), t: t, now: time.Now().Add(-5 * time.Hour)}
	r.work = filepath.Join(r.home, "work")
	r.hub = fakes.NewStorage("dev_pc", "PC", func() time.Time { return r.now })
	r.router.Handle("GET /v1/devices", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(contract.DevicesResponse{Devices: []contract.Device{{DeviceID: "dev_pc", Name: "PC", Kind: contract.DeviceLaptop},
			{DeviceID: "dev_box", Name: "gpu-box", Kind: contract.DeviceMachine}}})
	})
	return r
}

// commit is one commit of a device, a minute after the one before.
func (r *pastRig) commit(id, name string, changes ...contract.Change) {
	r.t.Helper()
	r.now = r.now.Add(time.Minute)
	auto := true
	if _, err := r.hub.As(id, name).Commit(context.Background(), r.spaceID, contract.CommitRequest{IdempotencyKey: contract.NewULID(r.now), Changes: changes,
		Options: &contract.CommitOptions{AutoParents: &auto}}); err != nil {
		r.t.Fatal(err)
	}
}

func (r *pastRig) file(p, text string) contract.Change {
	chunks := []contract.Chunk{}
	if text != "" {
		chunks = append(chunks, contract.Chunk{SHA256: r.hub.AddBlob([]byte(text)), Size: int64(len(text))})
	}
	return contract.PutFile(p, nil, chunks, "00000000", r.now.UnixMilli(), false)
}

func (r *pastRig) gone(p string) contract.Change {
	all := true
	return contract.Change{Op: contract.OpDelete, Path: p, Recursive: &all}
}

func (r *pastRig) do(args ...string) (int, string, string) {
	r.t.Helper()
	e, out, errOut := r.env(r.ask, args...)
	e.Interactive = r.ask != ""
	e.Components.Storage = func(node.StorageOptions) (contract.Storage, error) {
		if r.fail != nil {
			for _, m := range []string{"History", "Index", "Deleted"} {
				r.hub.FailNext(m, r.fail)
			}
		}
		return r.hub, nil
	}
	code := Run(context.Background(), e)
	if r.fail != nil { // the failures that this command did not meet are not the next one's
		_, _ = r.hub.History(context.Background(), r.spaceID, contract.HistoryOptions{Path: "x"})
		_, _ = r.hub.Index(context.Background(), r.spaceID, contract.IndexOptions{Prefix: "x"})
		_, _ = r.hub.Deleted(context.Background(), r.spaceID, contract.DeletedOptions{Prefix: "x"})
	}
	return code, out.String(), errOut.String()
}

func (r *pastRig) at(p string) string { return filepath.Join(r.work, filepath.FromSlash(p)) }

func (r *pastRig) write(p, text string) {
	r.t.Helper()
	if err := os.MkdirAll(filepath.Dir(r.at(p)), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(r.at(p), []byte(text), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r *pastRig) has(p, want string) {
	r.t.Helper()
	if got, err := os.ReadFile(r.at(p)); err != nil || string(got) != want {
		r.t.Fatalf("%s is %q (%v), want %q", p, got, err, want)
	}
}

// says runs a command that has to end with code and to print each of words.
func (r *pastRig) says(code int, words []string, args ...string) string {
	r.t.Helper()
	got, out, errOut := r.do(args...)
	all := out + errOut
	for _, w := range words {
		if !strings.Contains(all, w) {
			r.t.Errorf("%q does not say %q:\n%s", args, w, all)
		}
	}
	if got != code {
		r.t.Fatalf("%q ended with %d, want %d:\n%s", args, got, code, all)
	}
	return all
}

func TestHistoryAndRestoreOfAFile(t *testing.T) {
	r := newPastRig(t)
	r.commit("dev_pc", "PC", r.file("demo/a.txt", "one"))
	r.commit("dev_box", "gpu-box", r.file("demo/a.txt", "two!"))
	r.write("demo/a.txt", "two!")
	a := r.at("demo/a.txt")
	var got struct {
		Path     string        `json:"path"`
		Versions []pastVersion `json:"versions"`
		More     bool          `json:"more"`
	}
	if err := json.Unmarshal([]byte(r.says(0, nil, "history", a, "--json")), &got); err != nil {
		t.Fatal(err)
	}
	if got.Path != "demo/a.txt" || len(got.Versions) != 2 || got.More || !got.Versions[0].Current || got.Versions[0].Device != "gpu-box" || got.Versions[0].Size != 4 ||
		got.Versions[1].Current || got.Versions[1].Device != "PC" || got.Versions[1].At >= got.Versions[0].At {
		t.Fatalf("%+v", got)
	}
	r.says(0, []string{"gpu-box", "4 B, now", "PC", "3 B", "lunafold restore ", " <version>"}, "history", a)
	// It is there, so somebody has to say which one.
	r.says(1, []string{"is there", "lunafold history"}, "restore", a)
	r.says(1, []string{"has no version 99"}, "restore", a, "99")
	r.says(2, []string{"a version is a number"}, "restore", a, "old")
	r.has("demo/a.txt", "two!")
	first := fmt.Sprint(got.Versions[1].Version)
	r.says(0, []string{"is back, as PC left it"}, "restore", a, first)
	r.has("demo/a.txt", "one")
	r.says(0, []string{"is this version already"}, "restore", a, first)
	if n, _ := os.ReadDir(r.at("demo")); len(n) != 1 {
		t.Fatalf("%v", n)
	}
	// What the hub does not have stays beside.
	r.write("demo/a.txt", "mine alone")
	var back restored
	if err := json.Unmarshal([]byte(r.says(0, nil, "restore", a, first, "--json")), &back); err != nil {
		t.Fatal(err)
	}
	if back.Path != "demo/a.txt" || back.Files != 1 || back.Size != 3 || back.Kept == "" || len(back.Left) != 0 {
		t.Fatalf("%+v", back)
	}
	r.has(back.Kept, "mine alone")
}

func TestRestoreOfADeletedFileNeedsNothingMore(t *testing.T) {
	r := newPastRig(t)
	r.commit("dev_pc", "PC", r.file("demo/a.txt", "one"))
	r.commit("dev_pc", "PC", r.file("demo/a.txt", "two"))
	r.commit("dev_box", "gpu-box", r.gone("demo/a.txt"))
	a := r.at("demo/a.txt") // its folder is not here either
	all := r.says(0, []string{"gpu-box", "deleted"}, "history", a)
	if strings.Contains(all, "<version>") || strings.Contains(all, ", now") {
		t.Fatal(all)
	}
	r.says(0, []string{"is back, as PC left it"}, "restore", a)
	r.has("demo/a.txt", "two")
	r.says(1, []string{"your hub has no version of"}, "restore", r.at("demo/never.txt"))
	r.says(1, []string{"your hub has no version of"}, "history", r.at("demo/never.txt"))
	r.says(1, []string{"not in your workspace"}, "history", filepath.Join(r.home, "elsewhere.txt"))
}

func TestRestoreOfADeletedFolderAsksOnce(t *testing.T) {
	r := newPastRig(t)
	r.commit("dev_pc", "PC", r.file("demo/old.txt", "last week's"))
	r.commit("dev_pc", "PC", r.gone("demo/old.txt"))
	r.now = r.now.Add(time.Hour)
	r.commit("dev_pc", "PC", r.file("demo/a.txt", "one"), r.file("demo/src/b.txt", "two"), r.file("demo/.git/HEAD", "ref"))
	r.commit("dev_pc", "PC", r.gone("demo/src")) // a big folder goes in several commits
	r.commit("dev_pc", "PC", r.gone("demo"))
	demo := r.at("demo")

	var got struct {
		Deleted []pastDelete `json:"deleted"`
	}
	if err := json.Unmarshal([]byte(r.says(0, nil, "history", demo, "--json")), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Deleted) != 2 || got.Deleted[0].Path != "demo" || !got.Deleted[0].Folder || got.Deleted[0].Files != 3 || got.Deleted[0].Size != 9 || got.Deleted[1].Path != "demo/old.txt" {
		t.Fatalf("%+v", got.Deleted)
	}
	r.says(0, []string{"3 files, 9 B", "old.txt", "lunafold restore"}, "history", demo)
	r.says(1, []string{"3 files, 9 B", "--yes"}, "restore", demo)
	r.says(1, []string{"--yes"}, "restore", demo, "--json")
	r.ask = "n\n"
	r.says(0, []string{"Bring 3 files, 9 B back to"}, "restore", demo)
	if _, err := os.Lstat(demo); err == nil {
		t.Fatal("it came after a no")
	}
	r.ask = "y\n"
	r.says(0, []string{"3 files are (9 B) back in"}, "restore", demo)
	r.has("demo/a.txt", "one")
	r.has("demo/src/b.txt", "two")
	r.has("demo/.git/HEAD", "ref")
	if _, err := os.Lstat(r.at("demo/old.txt")); err == nil {
		t.Fatal("a file came back that was deleted long before the folder")
	}
}

func TestRestoreOfAFolderThatTheHubStillHas(t *testing.T) {
	r := newPastRig(t)
	r.commit("dev_pc", "PC", r.file("demo/a.txt", "one"), r.file("demo2/b.txt", "other"))
	r.says(0, []string{"1 file is (3 B) back in"}, "restore", r.at("demo"), "--yes")
	r.has("demo/a.txt", "one")
	if _, err := os.Lstat(r.at("demo2")); err == nil {
		t.Fatal("a folder whose name begins the same came too")
	}
	r.says(1, []string{"nothing was deleted in", "lunafold status"}, "restore", r.at("demo"), "--yes")
}

func TestAFileOfAServerThatRunsProgramsIsNamed(t *testing.T) {
	r := newPastRig(t)
	r.commit("dev_box", "gpu-box", r.file("demo/.vscode/tasks.json", "{}"), r.file("demo/a.txt", "one"))
	r.commit("dev_pc", "PC", r.file("demo/.vscode/launch.json", "{}"))
	r.commit("dev_pc", "PC", r.gone("demo"))
	demo := r.at("demo")
	var back restored
	if err := json.Unmarshal([]byte(r.says(0, nil, "restore", demo, "--yes", "--json")), &back); err != nil {
		t.Fatal(err)
	}
	if back.Files != 2 || len(back.Left) != 1 || back.Left[0].Path != "demo/.vscode/tasks.json" || !strings.Contains(back.Left[0].Why, "gpu-box") {
		t.Fatalf("%+v", back)
	}
	r.has("demo/.vscode/launch.json", "{}")
	if err := os.RemoveAll(demo); err != nil {
		t.Fatal(err)
	}
	r.ask = "yes\n"
	r.says(0, []string{"tasks.json can run programs on this computer, and gpu-box wrote it.", "3 files are"}, "restore", demo)
	r.has("demo/.vscode/tasks.json", "{}")
}

func TestRestoreSaysWhyNot(t *testing.T) {
	r := newPastRig(t)
	r.commit("dev_pc", "PC", r.file("demo/a.txt", "one"), r.file("demo/dir/b.txt", "two"))
	r.commit("dev_pc", "PC", r.file("demo/a.txt", "three"))
	r.write("demo/a.txt", "three")
	first := "1"

	r.says(1, []string{"never in the file history", "lunafold values bring"}, "restore", r.at("demo/.env"))
	r.says(1, []string{"never in the file history"}, "history", r.at("demo/.env.local"))
	r.says(1, []string{"git reflog", "lunafold restore"}, "restore", r.at("demo/.git/config"))
	r.says(1, []string{"git reflog"}, "history", r.at("demo/.git"))
	r.write("demo/dir/mine.txt", "mine")
	r.says(1, []string{"is a folder now"}, "restore", r.at("demo/dir"), first)

	r.fail = contract.NewError(contract.CodeUnavailable, "request failed")
	r.says(1, []string{"Your hub does not answer, so nothing was changed"}, "restore", r.at("demo/a.txt"), first)
	r.says(1, []string{"Your hub does not answer"}, "history", r.at("demo"))
	r.fail = nil

	r.hub.DropBlob(r.file("x", "one").Chunks[0].SHA256)
	r.says(1, []string{"is gone from your hub", "lunafold history"}, "restore", r.at("demo/a.txt"), first)
	r.has("demo/a.txt", "three")

	if code, _, errOut := r.do("projects", "--keep-here", r.at("demo")); code != 0 {
		t.Fatal(errOut)
	}
	r.says(1, []string{"stays on this computer only"}, "restore", r.at("demo/a.txt"), first)
	r.says(1, []string{"stays on this computer only"}, "history", r.at("demo"))
}

func TestHistoryIsAScreenful(t *testing.T) {
	r := newPastRig(t)
	n := contract.HistoryListRows + 5
	for i := range n {
		r.commit("dev_pc", "PC", r.file("many.txt", fmt.Sprint("text ", i)), r.file(fmt.Sprintf("files/%02d.txt", i), "x"))
	}
	for _, args := range [][]string{{"history", r.at("many.txt")}, {"history", r.at("files")}} {
		short := r.says(0, []string{"--all"}, args...)
		if rows := strings.Count(short, " B"); rows != contract.HistoryListRows {
			t.Errorf("%q: %d rows\n%s", args, rows, short)
		}
		if all := r.says(0, nil, append(args, "--all")...); strings.Count(all, " B") != n || strings.Contains(all, "--all") {
			t.Errorf("%q --all:\n%s", args, all)
		}
	}
	for i := range n {
		r.commit("dev_pc", "PC", r.gone(fmt.Sprintf("files/%02d.txt", i)))
	}
	short := r.says(0, []string{"Deleted", "--all", "24.txt"}, "history", r.at("files"))
	if strings.Contains(short, "Changed") || strings.Contains(short, "04.txt") {
		t.Error(short)
	}
}

func TestShellWord(t *testing.T) {
	for in, want := range map[string]string{"demo/a.txt": "demo/a.txt", "my notes.md": "'my notes.md'", "it's": `'it'\''s'`, "-rf": "'./-rf'", "$HOME": "'$HOME'"} {
		if got := shellWord(in); got != want {
			t.Errorf("%q is %s, want %s", in, got, want)
		}
	}
	if _, ok := commands()["restore"]; !ok || !slices.Contains([]string{historyUsage}, commands()["history"].usage) {
		t.Error("the commands are not there")
	}
}
