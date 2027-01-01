package cli

import (
	"cmp"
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
	// launch: as the program starts, with its signed list; else with all that sleeps, and without one.
	launch bool
	odd    oddHub
}

// oddHub is a hub that somebody else controls: it says of the file at one path that it is at another. It also counts what it is asked.
type oddHub struct {
	*fakes.Storage
	says            map[string]string
	extra           []contract.DeletedItem
	entryAt, looked int
}

func (h *oddHub) said(en contract.Entry) contract.Entry {
	en.Path = cmp.Or(h.says[en.Path], en.Path)
	return en
}

func (h *oddHub) EntryAt(ctx context.Context, ns, p string, seq int64) (contract.Entry, error) {
	h.entryAt++
	for is, says := range h.says {
		if says == p {
			p = is
		}
	}
	en, err := h.Storage.EntryAt(ctx, ns, p, seq)
	return h.said(en), err
}

func (h *oddHub) Index(ctx context.Context, ns string, o contract.IndexOptions) (contract.IndexPage, error) {
	h.looked++
	return h.Storage.Index(ctx, ns, o)
}

func (h *oddHub) History(ctx context.Context, ns string, o contract.HistoryOptions) (contract.HistoryPage, error) {
	page, err := h.Storage.History(ctx, ns, o)
	for i, v := range page.Versions {
		if v.Entry != nil {
			en := h.said(*v.Entry)
			page.Versions[i].Entry = &en
		}
	}
	return page, err
}

func (h *oddHub) Deleted(ctx context.Context, ns string, o contract.DeletedOptions) (contract.DeletedPage, error) {
	page, err := h.Storage.Deleted(ctx, ns, o)
	page.Items = append(page.Items, h.extra...)
	for i, it := range page.Items {
		page.Items[i].LastEntry = h.said(it.LastEntry)
	}
	return page, err
}

func newPastRig(t *testing.T) *pastRig { return pastRigOn(t, newRig(t, true)) }

func pastRigOn(t *testing.T, on *rig) *pastRig {
	r := &pastRig{rig: on, t: t, now: time.Now().Add(-5 * time.Hour)}
	r.work = filepath.Join(r.home, "work")
	r.hub = fakes.NewStorage("dev_pc", "PC", func() time.Time { return r.now })
	r.odd.Storage = r.hub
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
	if r.launch {
		e.Environ = []string{"LUNAFOLD_TEST_HOOKS=1"}
	}
	e.Components.Storage = func(node.StorageOptions) (contract.Storage, error) {
		if r.fail != nil {
			for _, m := range []string{"History", "Index", "Deleted"} {
				r.hub.FailNext(m, r.fail)
			}
		}
		return &r.odd, nil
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
	r.says(2, []string{"is there", "Choose a version: lunafold history"}, "restore", a)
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
	r.says(0, []string{"3 files (9 B) are back in"}, "restore", demo)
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
	r.says(0, []string{"1 file (3 B) is back in"}, "restore", r.at("demo"), "--yes")
	r.has("demo/a.txt", "one")
	if _, err := os.Lstat(r.at("demo2")); err == nil {
		t.Fatal("a folder whose name begins the same came too")
	}
	r.says(1, []string{"nothing was deleted in"}, "restore", r.at("demo"), "--yes")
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
	r.says(0, []string{"tasks.json can run programs on this computer, and gpu-box wrote it.", "3 files (7 B) are"}, "restore", demo)
	r.has("demo/.vscode/tasks.json", "{}")
}

func TestRestoreSaysWhyNot(t *testing.T) {
	r := newPastRig(t)
	r.commit("dev_pc", "PC", r.file("demo/a.txt", "one"), r.file("demo/dir/b.txt", "two"))
	r.commit("dev_pc", "PC", r.file("demo/a.txt", "three"))
	r.write("demo/a.txt", "three")
	first := "1"

	if all := r.says(1, []string{"never in the file history", "copy it from there"}, "restore", r.at("demo/.env")); strings.Contains(all, "values bring") {
		t.Error("a deleted .env is never brought twice (values.md §10.5):", all)
	}
	r.says(1, []string{"never syncs"}, "restore", r.at("demo/id_rsa"))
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
	for in, want := range map[string]string{"demo/a.txt": "demo/a.txt", "my notes.md": "'my notes.md'", "it's": `'it'\''s'`, "-rf": "./-rf", "$HOME": "'$HOME'", "Müll.txt": "Müll.txt"} {
		if got := shellWordOn("linux", in); got != want {
			t.Errorf("%q is %s, want %s", in, got, want)
		}
	}
	for in, want := range map[string]string{"C:/work/a.txt": "C:/work/a.txt", "My report.xlsx": `"My report.xlsx"`, "Anna's report.xlsx": `"Anna's report.xlsx"`, "a,b.txt": `"a,b.txt"`, "it's $5.txt": "'it''s $5.txt'"} {
		if got := shellWordOn("windows", in); got != want {
			t.Errorf("%q is %s on a PC, want %s", in, got, want)
		}
	}
	if _, ok := commands()["restore"]; !ok || !slices.Contains([]string{historyUsage}, commands()["history"].usage) {
		t.Error("the commands are not there")
	}
}

// offered is the command that a line of history offers, without the program's name.
func (r *pastRig) offered(said, line string) []string {
	r.t.Helper()
	_, rest, ok := strings.Cut(said, line+": lunafold ")
	if !ok {
		r.t.Fatalf("no line %q:\n%s", line, said)
	}
	rest, _, _ = strings.Cut(rest, "\n")
	return asTyped(rest)
}

// asTyped are the words of a line as a shell takes them. What stands in quotes is one word: the person of a PC can have a name with a space.
func asTyped(line string) (words []string) {
	var word strings.Builder
	quote, begun := rune(0), false
	for _, c := range line + " " {
		switch {
		case quote != 0 && c == quote:
			quote = 0
		case quote == 0 && (c == '\'' || c == '"'):
			quote, begun = c, true
		case quote == 0 && c == ' ':
			if begun {
				words = append(words, word.String())
			}
			word.Reset()
			begun = false
		default:
			word.WriteRune(c)
			begun = true
		}
	}
	return words
}

func TestEachDeleteOfAFolderCanComeBack(t *testing.T) {
	r := newPastRig(t)
	r.commit("dev_pc", "PC", r.file("shop/src/a.ts", "a"), r.file("shop/src/lib/b.ts", "bb"), r.file("shop/src/c.ts", "ccc"), r.file("shop/readme.md", "r"))
	r.write("shop/readme.md", "r")
	r.commit("dev_pc", "MacBook", r.gone("shop/src")) // 2
	r.now = r.now.Add(40 * time.Minute)
	r.commit("dev_pc", "PC", r.file("shop/src/tmp.txt", "x"))
	r.commit("dev_pc", "PC", r.gone("shop/src/tmp.txt")) // 4
	r.write("shop/src/new.ts", "new")
	src := r.at("shop/src")

	var got struct {
		Deleted []pastDelete `json:"deleted"`
	}
	if err := json.Unmarshal([]byte(r.says(0, nil, "history", src, "--json")), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Deleted) != 4 || got.Deleted[0].Path != "shop/src/tmp.txt" || got.Deleted[0].Version != 4 || got.Deleted[1].Version != 2 || got.Deleted[3].Version != 2 {
		t.Fatalf("%+v", got.Deleted)
	}
	// The last delete is not the one that the person means. The question says when it was, and that there is more.
	r.ask = "n\n"
	r.says(0, []string{"Bring 1 file, 1 B back to", "on PC? [y/N]", "More was deleted in", "lunafold history"}, "restore", src)
	r.ask = "y\n"
	r.says(0, []string{"Bring 3 files, 6 B back to", ", deleted ", "on MacBook? [y/N]", "3 files (6 B) are back in"}, "restore", src, "2")
	r.has("shop/src/a.ts", "a")
	r.has("shop/src/lib/b.ts", "bb")
	r.has("shop/src/new.ts", "new")
	if _, err := os.Lstat(r.at("shop/src/tmp.txt")); err == nil {
		t.Error("the scratch file came too")
	}
	r.says(1, []string{"is a folder now", "version 3"}, "restore", src, "3")
}

func TestAFileComesBackByTheVersionOfItsDelete(t *testing.T) {
	r := newPastRig(t)
	r.commit("dev_pc", "PC", r.file("demo/a.txt", "one"))
	r.commit("dev_pc", "PC", r.gone("demo/a.txt"))
	r.commit("dev_pc", "PC", r.file("demo/a.txt", "a new one"))
	r.commit("dev_pc", "PC", r.gone("demo/a.txt"))
	r.says(0, []string{"is back"}, "restore", r.at("demo/a.txt"), "2")
	r.has("demo/a.txt", "one")
}

// Files are deleted every few minutes for hours, and then the folder. It all comes, and the question says how long that took.
func TestALongDeleteSaysWhenItBegan(t *testing.T) {
	r := newPastRig(t)
	r.now = time.Now().Add(-8 * time.Hour)
	for i := range 40 {
		r.commit("dev_pc", "PC", r.file(fmt.Sprintf("demo/old%02d.ts", i), "x"))
	}
	w := (&Env{Now: time.Now}).words()
	from := ""
	for i := range 40 {
		r.now = r.now.Add(8 * time.Minute)
		r.commit("dev_pc", "PC", r.gone(fmt.Sprintf("demo/old%02d.ts", i)))
		from = cmp.Or(from, w.At(r.now.UnixMilli()))
	}
	r.commit("dev_pc", "PC", r.gone("demo"))
	r.says(1, []string{"40 files", "deleted from " + from + " to " + w.At(r.now.UnixMilli())}, "restore", r.at("demo"))
	r.says(1, []string{"nothing in", "was deleted in version 3"}, "restore", r.at("demo"), "3")
}

// The folder is gone here. A part of its deletes went up long ago, the rest waits for a yes.
func TestHalfAFolderSaysThatThereIsMore(t *testing.T) {
	r := newPastRig(t)
	r.commit("dev_pc", "PC", r.file("demo/a.txt", "one"), r.file("demo/b.txt", "two"))
	r.commit("dev_pc", "PC", r.gone("demo/a.txt"))
	r.says(0, []string{"1 file (3 B) is back in", "More was deleted in", "lunafold history"}, "restore", r.at("demo"), "--yes")
	r.has("demo/b.txt", "two")
	var back restored
	if err := json.Unmarshal([]byte(r.says(0, nil, "restore", r.at("demo"), "--yes", "--json")), &back); err != nil || back.Files != 1 || back.Earlier {
		t.Fatalf("%+v, %v", back, err)
	}
	r.has("demo/a.txt", "one")
}

func TestWhatGitDeletedIsNotWhatAPersonLost(t *testing.T) {
	r := newPastRig(t)
	head, old := "shop/.git/HEAD", "shop/.git/refs/heads/old"
	r.commit("dev_pc", "PC", r.file("shop/src/a.ts", "a"), r.file(head, "ref"), r.file(old, "1"), r.file("shop/.git/index", "2"))
	r.write(head, "ref")
	r.commit("dev_pc", "PC", r.gone("shop/src"))
	r.now = r.now.Add(40 * time.Minute)
	r.commit("dev_pc", "PC", r.gone(old))
	all := r.says(0, []string{"src/"}, "history", r.at("shop"))
	if strings.Contains(all, ".git") {
		t.Errorf("git's own files are listed:\n%s", all)
	}
	r.says(0, []string{"is back in"}, append(r.offered(all, "Bring a deleted one back"), "--yes")...)
	r.has("shop/src/a.ts", "a")
	if err := os.RemoveAll(r.at("shop/src")); err != nil {
		t.Fatal(err)
	}
	r.says(0, []string{"1 file (1 B) is back in"}, "restore", r.at("shop"), "--yes")
	r.has("shop/src/a.ts", "a")
	for _, p := range []string{old, "shop/.git/index"} { // the second one is at the hub: git took it away a moment ago
		if _, err := os.Lstat(r.at(p)); err == nil {
			t.Errorf("%s came back into a repository that is here", p)
		}
	}
	// Much later the whole project went, and a new repository was begun in its place: the old one is named.
	r.now = r.now.Add(40 * time.Minute)
	r.commit("dev_pc", "PC", r.file("shop/src/a.ts", "a"))
	r.says(1, []string{"nothing was deleted in", "once you have moved that one away"}, "restore", r.at("shop"), "--yes")
	r.commit("dev_pc", "PC", r.gone("shop"))
	if err := os.RemoveAll(r.at("shop")); err != nil {
		t.Fatal(err)
	}
	r.write(head, "new")
	r.says(0, []string{"1 file (1 B) is back in", "shop/.git: the repository that is there stays as it is"}, "restore", r.at("shop"), "--yes")
	r.has(head, "new")
	// Without a repository there it comes as a whole, but for the branch that git had deleted long before.
	if err := os.RemoveAll(r.at("shop")); err != nil {
		t.Fatal(err)
	}
	r.says(0, []string{"3 files"}, "restore", r.at("shop"), "--yes")
	r.has(head, "ref")
	if _, err := os.Lstat(r.at(old)); err == nil {
		t.Error("the branch that was deleted long before came too")
	}
}

// The files went and the folder stayed, and their delete waits for a yes.
func TestFilesThatOnlyTheHubStillHasComeBack(t *testing.T) {
	r := newPastRig(t)
	r.commit("dev_pc", "PC", r.file("big/src/a.ts", "a"), r.file("big/src/b.ts", "bb"), r.file("big/src/keep.ts", "k"))
	r.write("big/src/keep.ts", "mine, changed")
	r.write("big/src/new.ts", "new")
	src := r.at("big/src")
	all := r.says(0, []string{"2 files are not here now, and your hub still has them"}, "history", src)
	r.says(0, []string{"2 files (3 B) are back in"}, append(r.offered(all, "still has them"), "--yes")...)
	for p, want := range map[string]string{"a.ts": "a", "b.ts": "bb", "keep.ts": "mine, changed", "new.ts": "new"} {
		r.has("big/src/"+p, want)
	}
	r.says(1, []string{"nothing was deleted in"}, "restore", src, "--yes")
}

func TestTheRowsOfADatabaseThatIsHereAreNotOffered(t *testing.T) {
	r := newPastRig(t)
	r.commit("dev_pc", "PC", r.file("demo/app.db", "SQLite format 3\x00 1"), r.file("demo/app.db-wal", "rows"))
	r.commit("dev_pc", "PC", r.file("demo/app.db", "SQLite format 3\x00 2"), r.gone("demo/app.db-wal"))
	r.write("demo/app.db", "SQLite format 3\x00 2")
	if all := r.says(0, []string{"app.db"}, "history", r.at("demo")); strings.Contains(all, "-wal") {
		t.Errorf("it is offered:\n%s", all)
	}
	r.says(1, []string{"old rows of the database app.db"}, "restore", r.at("demo/app.db-wal"))
	r.says(1, []string{"nothing was deleted in"}, "restore", r.at("demo"), "--yes")
}

func TestAVersionFromBeforeAChangeOfCase(t *testing.T) {
	r := newPastRig(t)
	r.commit("dev_pc", "PC", r.file("Readme.md", "a week of work"))
	r.commit("dev_pc", "PC", r.gone("Readme.md"), r.file("README.md", "a short new one"))
	r.write("README.md", "a short new one")
	if _, err := os.Lstat(r.at("Readme.md")); err != nil {
		t.Skip("this disk tells the two names apart")
	}
	all := r.says(0, []string{"Readme.md"}, "history", r.work)
	r.says(2, []string{"is there", "Choose a version: lunafold history"}, r.offered(all, "Bring a deleted one back")...)
	r.says(0, []string{"15 B, now", "14 B"}, "history", r.at("Readme.md"))
	r.says(0, []string{"is back"}, "restore", r.at("Readme.md"), "1")
	r.has("README.md", "a week of work")
	if n, _ := os.ReadDir(r.work); len(n) != 1 || n[0].Name() != "README.md" {
		t.Errorf("%v", n) // what was there is the hub's current version
	}
}

func TestAHubThatAnswersWithAnotherFileIsRefused(t *testing.T) {
	r := newPastRig(t)
	r.commit("dev_pc", "PC", r.file("notes.txt", "notes"), r.file("demo/a.txt", "a"), r.file("demo/x1", "MARKER"), r.file("other/x.txt", "MARKER"))
	r.commit("dev_pc", "PC", r.file("notes.txt", "notes 2"))
	r.write("notes.txt", "notes 2")
	r.write("demo/build.sh", "mine")
	for _, to := range []string{"demo/build.sh", "demo/.git/hooks/pre-commit", "demo/.env"} {
		r.odd.says = map[string]string{"notes.txt": to}
		r.says(1, []string{"the answer of your hub is not about"}, "restore", r.at("notes.txt"), "1")
	}
	if err := os.RemoveAll(r.at("demo")); err != nil {
		t.Fatal(err)
	}
	r.commit("dev_pc", "PC", r.gone("demo"), r.gone("other"))
	other, err := r.hub.Deleted(context.Background(), r.spaceID, contract.DeletedOptions{Prefix: "other"})
	if err != nil {
		t.Fatal(err)
	}
	r.odd.says, r.odd.extra = nil, other.Items
	r.says(1, []string{"the answer of your hub is not about"}, "restore", r.at("demo"), "--yes")
	r.odd.says, r.odd.extra = map[string]string{"demo/x1": "demo/.git/hooks/pre-commit"}, nil
	r.says(1, []string{"the answer of your hub is not about"}, "restore", r.at("demo"), "--yes")
	if n, _ := os.ReadDir(r.work); len(n) != 1 {
		t.Errorf("%v", n)
	}
	r.has("notes.txt", "notes 2")
}

func TestAProjectNamesTheValuesThatDidNotCome(t *testing.T) {
	r := newPastRig(t)
	r.commit("dev_pc", "PC", r.file("shop/a.txt", "a"), r.file("shop/api/b.txt", "b"), r.file("shop/api/src/c.txt", "c"))
	r.commit("dev_pc", "PC", r.gone("shop"))
	ref := func(root, name string) contract.ValuesFile {
		return contract.ValuesFile{ValuesFileRef: contract.ValuesFileRef{ValuesProject: contract.ValuesProject{SpaceID: r.spaceID, Root: root}, Name: name}}
	}
	r.router.Handle("GET /v1/values", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(contract.ValuesView{Files: []contract.ValuesFile{ref("shop", ".env"), ref("shop", "api/.env.local"), ref("other", ".env")}, Yeses: []contract.ValuesYes{}})
	})
	r.write("shop/.env", "KEY=here")
	all := r.says(0, []string{"3 files (3 B) are back in", ".env.local: its values are never in the file history"}, "restore", r.at("shop"), "--yes")
	if strings.Contains(all, "other/.env") || strings.Count(all, "Not back") != 1 {
		t.Error(all)
	}
}

func TestAPersonWhoDoesNotKnowTheName(t *testing.T) {
	r := newPastRig(t)
	r.commit("dev_pc", "PC", r.file("shop/Report.xlsx", "1"), contract.Change{Op: contract.OpMkdir, Path: "shop/empty"})
	r.commit("dev_pc", "PC", r.gone("shop/Report.xlsx"))
	r.write("shop/x.txt", "x")
	r.commit("dev_pc", "PC", r.file("shop/x.txt", "x"))
	if err := os.Mkdir(r.at("shop/empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	all := r.says(1, []string{"capital letters count"}, "restore", r.at("shop/report.xlsx"))
	_, hint, _ := strings.Cut(all, "`lunafold ")
	hint, _, _ = strings.Cut(hint, "`")
	r.says(0, []string{"Report.xlsx"}, asTyped(hint)...)
	r.says(2, []string{"needs quotes"}, "restore", "My", "report.xlsx")
	r.says(2, []string{"needs quotes"}, "history", "My", "report.xlsx")
	t.Chdir(r.at("shop"))
	if all, dot := r.says(0, []string{"Report.xlsx"}, "history"), r.says(0, nil, "history", "."); all != dot {
		t.Errorf("history alone is that of the folder of the terminal:\n%s\n%s", all, dot)
	}
	r.says(0, []string{"Fetching 1 file, 1 B. Nothing changes until all are here.", "1 file (1 B) is back in shop, deleted "}, "restore", ".", "--yes")
	if err := os.Remove(r.at("shop/empty")); err != nil {
		t.Fatal(err)
	}
	r.says(0, []string{"1 empty folder is back in shop"}, "restore", ".", "--yes")
}

func TestAFolderCostsTheHubFewQuestions(t *testing.T) {
	r := newPastRig(t)
	var files, goes []contract.Change
	for i := range contract.HistoryListRows {
		files, goes = append(files, r.file(fmt.Sprintf("demo/%02d.txt", i), "x")), append(goes, r.gone(fmt.Sprintf("demo/%02d.txt", i)))
	}
	r.commit("dev_pc", "PC", append(files, r.file("demo/stays.txt", "y"), r.file("demo/__init__.py", ""))...)
	r.commit("dev_pc", "PC", append(goes, r.gone("demo/__init__.py"))...)
	r.write("demo/stays.txt", "y")
	r.says(0, []string{"19.txt", "--all"}, "history", r.at("demo"))
	if r.odd.looked != 0 {
		t.Errorf("the index was read %d times, and no row of it had room", r.odd.looked)
	}
	r.says(0, []string{"21 files"}, "restore", r.at("demo"), "--yes")
	if r.odd.entryAt != 0 {
		t.Errorf("%d questions for files whose chunks were in the list", r.odd.entryAt)
	}
	r.has("demo/19.txt", "x")
	r.has("demo/__init__.py", "")
}
