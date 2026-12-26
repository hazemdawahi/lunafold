package contract

import (
	"fmt"
	"io"
	"iter"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/iotest"
)

func TestComingFilesText(t *testing.T) {
	if got := ComingFilesText(nil); got != "" {
		t.Errorf("nothing on its way: %q", got)
	}
	files := []ComingFile{{Path: "data/train.bin", Size: 39_840_000_000, Left: 12}, {Path: "notes.db", Size: 52_428_800}}
	want := " Big files are still on their way to this machine, and each one appears only once it is whole: data/train.bin (39.8 GB), " +
		"notes.db (52 MB). Wait for those you need, and do not make them again."
	if got := ComingFilesText(files); got != want {
		t.Errorf("%q", got)
	}
	if got := ComingFilesText(make([]ComingFile, PendingPathsMax+2)); !strings.Contains(got, " and 2 more. ") {
		t.Errorf("more than fit: %q", got)
	}
}

// data.md §2.2: the lists in Go are the example's.
func TestDataNamesMatchTheExample(t *testing.T) {
	var want DataNames
	readJSON(t, filepath.Join(contractsDir, "examples", "data", "DataNames.json"), &want)
	if !reflect.DeepEqual(DataNameLists, want) {
		t.Errorf("Go %+v, DataNames.json %+v", DataNameLists, want)
	}
}

// The names git gives to what is in its stores.
var (
	gitPack = ".git/objects/pack/pack-" + strings.Repeat("4d7a", 10) + ".pack"
	lfsFile = "app/.git/lfs/objects/4d/7a/" + strings.Repeat("4d7a", 16)
)

// data.md §2.1: each row, and the rows above it winning.
// Private names stay on their device below a data folder that git ignores (row 8), and names that are data as often do not.
func TestPrivateNamesAreNoData(t *testing.T) {
	stays := []string{"prod.env", "config.env", "prod.env.bak", "env.production", "token.json", "secret.json", "secrets.toml", "creds.json", "s/creds.json", "auth.json", "storageState.json", "bot.session", "cookies.txt",
		"acme.json", "le/ab/private_key.json", "ks/UTC--2026-01-01T00-00-00.0Z--ab", "wallet.dat", "vault.kdbx", "backup.gpg", "wg0.conf", "Client.OVPN",
		"ts/tailscaled.state", ".s3cfg", ".boto", "deploy_key", "hf_token", ".huggingface/token", "kaggle.json", ".kaggle/x",
		"chrome/Default/Cookies", "chrome/Default/Login Data", "chrome/Profile 1/Cookies", "chrome/Default/Network/Cookies", "ff/x.default/key4.db", "ff/x.default/logins.json",
		"token.json.bak", "auth.json~", "auth.json.old.1", "secrets/stripe_live", "gitea/conf/app.ini", "ha/.storage/auth", "ha/.storage/auth_provider.homeassistant"}
	never := []string{"client_secret_1.apps.googleusercontent.com.json", "application_default_credentials.json", "rclone.conf"} // no list of data is needed
	goes := []string{"tokenizer.json", "tokens.json", "id.json", "map.asc", "cookies/1.jpg", "web-data/a.csv", "Flickr8k.token.txt", "secretary.csv",
		"environment.csv", "train.csv", "wg.conf", "prod.env.example", "session/1.json", "default/data.csv", "keys.csv", "authors.json"}
	for want, names := range map[int][]string{1: never, 8: stays, 7: goes} {
		for _, name := range names {
			f := DataFacts{Path: "p/data/" + name, Size: 10, Ignored: true, InDataFolder: true}
			if row, _ := DataRule(f); row != want {
				t.Errorf("%s: row %d, want %d", name, row, want)
			}
		}
	}
	// Only git's line makes them private: a file that syncs today goes on.
	if row, _ := DataRule(DataFacts{Path: "data/prod.env", Size: DataMinBytes, InDataFolder: true, NoRoom: true}); row != 9 {
		t.Errorf("a big file that git does not ignore: row %d", row)
	}
}

func TestDataRule(t *testing.T) {
	const mib = 1 << 20
	const huge = MaxFileBytes + 1
	for _, c := range []struct {
		name string
		f    DataFacts
		row  int
		want DataClass
	}{
		{"a secret, whatever its size", DataFacts{Path: "data/id_rsa.bin", Size: huge, Ignored: true, InDataFolder: true}, 1, DataOrdinary},
		{"a secret under another spelling", DataFacts{Path: "Data/.ENV", Size: huge}, 1, DataOrdinary},
		{"a cache", DataFacts{Path: "node_modules/a/model.onnx", Size: huge, Excluded: true}, 1, DataOrdinary},
		{"a git hook", DataFacts{Path: ".git/hooks/pre-commit", Size: huge}, 1, DataOrdinary},
		{"the Git LFS store", DataFacts{Path: lfsFile, Size: 10}, 2, DataYes},
		{"another name in the Git LFS store", DataFacts{Path: "app/.git/lfs/objects/config", Size: huge}, 3, DataOrdinary},
		{"a git pack", DataFacts{Path: gitPack, Size: MaxFileBytes}, 3, DataOrdinary},
		{"a git pack over the limit", DataFacts{Path: gitPack, Size: huge}, 3, DataNeeded},
		{"another name in git's store", DataFacts{Path: ".git/objects/pack/pack-1.pack", Size: huge}, 3, DataOrdinary},
		{"git's config", DataFacts{Path: ".git/config", Size: huge}, 3, DataOrdinary},
		{"Claude's folder", DataFacts{Path: "app/.claude/models/m.pt", Size: huge, Ignored: true, InDataFolder: true}, 3, DataOrdinary},
		{"Lunafold's folder", DataFacts{Path: ".lunafold/data/x.bin", Size: huge, Ignored: true, InDataFolder: true}, 3, DataOrdinary},
		{"a rule file in a data folder", DataFacts{Path: "data/.LunafoldIgnore", Size: 10, Ignored: true, InDataFolder: true}, 3, DataOrdinary},
		{"the agent's own file in a data folder", DataFacts{Path: "data/CLAUDE.md", Size: 10, Ignored: true, InDataFolder: true}, 3, DataOrdinary},
		{"another agent's file in a data folder", DataFacts{Path: "data/Agents.md", Size: 10, Ignored: true, InDataFolder: true}, 3, DataOrdinary},
		{"another agent's folder", DataFacts{Path: "app/.codex/models/m.pt", Size: huge, Ignored: true, InDataFolder: true}, 3, DataOrdinary},
		{"a Git LFS file", DataFacts{Path: "weights/base.bin", Size: 10, Git: DataGitLFS, NoRoom: true}, 4, DataYes},
		{"a Git LFS file that the router has room for", DataFacts{Path: "weights/base.bin", Size: MaxFileBytes, Git: DataGitLFS}, 4, DataOrdinary},
		{"a Git LFS file over the limit", DataFacts{Path: "weights/base.bin", Size: huge, Git: DataGitLFS}, 4, DataYes},
		{"a Git LFS file that is data already", DataFacts{Path: "weights/base.bin", Size: 10, Git: DataGitLFS, Known: true}, 4, DataYes},
		{"a tracked file over the limit", DataFacts{Path: "a.iso", Size: huge, Git: DataGitTracked}, 5, DataNeeded},
		{"a tracked file at the limit", DataFacts{Path: "data/a.pt", Size: MaxFileBytes, Git: DataGitTracked}, 6, DataOrdinary},
		{"an index nobody can read", DataFacts{Path: "data/a.pt", Size: huge, Git: DataGitUnsure}, 6, DataOrdinary},
		{"an ignored file, and an index nobody can read", DataFacts{Path: "data/a.csv", Size: 10, Ignored: true, InDataFolder: true, Git: DataGitUnsure}, 6, DataOrdinary},
		{"an ignored file that git tracks", DataFacts{Path: "data/a.csv", Size: 10, Ignored: true, InDataFolder: true, Git: DataGitTracked}, 7, DataYes},
		{"an ignored Git LFS file", DataFacts{Path: "data/a.psd", Size: 10, Ignored: true, InDataFolder: true, Git: DataGitLFS}, 7, DataYes},
		{"an ignored secret that git tracks", DataFacts{Path: "data/token.json", Size: 10, Ignored: true, InDataFolder: true, Git: DataGitTracked}, 8, DataStays},
		{"an ignored file of no data folder that git tracks", DataFacts{Path: "notes.log", Size: 10, Ignored: true, Git: DataGitTracked}, 8, DataStays},
		{"an ignored data folder", DataFacts{Path: "data/labels.txt", Size: 0, Ignored: true, InDataFolder: true}, 7, DataYes},
		{"ignored weights", DataFacts{Path: "out/ckpt.PT", Size: mib + 1, Ignored: true}, 7, DataYes},
		{"ignored weights, small", DataFacts{Path: "out/ckpt.pt", Size: mib, Ignored: true}, 8, DataStays},
		{"ignored, big, no data name", DataFacts{Path: "core.dump", Size: huge, Ignored: true}, 8, DataStays},
		{"untracked, over the limit", DataFacts{Path: "movie.mp4", Size: huge}, 9, DataYes},
		{"untracked, and the router has room", DataFacts{Path: "movie.mp4", Size: MaxFileBytes}, 10, DataOrdinary},
		{"untracked, at the size, without room", DataFacts{Path: "movie.mp4", Size: DataMinBytes, NoRoom: true}, 9, DataYes},
		{"untracked, below it, without room", DataFacts{Path: "movie.mp4", Size: DataMinBytes - 1, NoRoom: true}, 10, DataOrdinary},
		{"data that shrank", DataFacts{Path: "movie.mp4", Size: 1, Known: true}, 9, DataYes},
		{"untracked weights", DataFacts{Path: "last.safetensors", Size: mib + 1, NoRoom: true}, 9, DataYes},
		{"untracked weights, and the router has room", DataFacts{Path: "last.safetensors", Size: mib + 1}, 10, DataOrdinary},
		{"a table in a folder git does not ignore", DataFacts{Path: "data/a.csv", Size: 3 * mib, InDataFolder: true}, 10, DataOrdinary},
	} {
		if row, got := DataRule(c.f); row != c.row || got != c.want {
			t.Errorf("%s: row %d %s, want row %d %s", c.name, row, got, c.row, c.want)
		}
	}
}

func dataVectors(t *testing.T) DataVectors {
	t.Helper()
	var v DataVectors
	readJSON(t, filepath.Join(contractsDir, "examples", "data", "DataVectors.json"), &v)
	return v
}

func setOf(v DataManifestVector) DataSet {
	path := "train/data"
	if v.Kind == DataFileSet {
		path = "train/data/train.bin"
	}
	return DataSet{Path: path, Kind: v.Kind, ManifestID: v.ManifestID, Size: v.Size, Files: v.Files}
}

func filesOf(files []DataFile) iter.Seq2[DataFile, error] {
	return func(yield func(DataFile, error) bool) {
		for _, f := range files {
			if !yield(f, nil) {
				return
			}
		}
	}
}

// data.md §3: reading gives the vector's sums, and writing what was read gives the text back.
func TestDataManifestVectors(t *testing.T) {
	for _, v := range dataVectors(t).Manifests {
		var files []DataFile
		got, err := ReadDataManifest(strings.NewReader(v.Text), setOf(v), func(f DataFile) error { files = append(files, f); return nil })
		want := DataManifest{ID: v.ManifestID, Size: v.Size, Files: v.Files, Pieces: v.Pieces}
		if err != nil || got != want {
			t.Errorf("%s: read %+v, %v; want %+v", v.Name, got, err, want)
			continue
		}
		var b strings.Builder
		if got, err = WriteDataManifest(&b, filesOf(files)); err != nil || got != want || b.String() != v.Text {
			t.Errorf("%s: wrote %+v, %v:\n%s", v.Name, got, err, b.String())
		}
		var again []DataFile
		if got, err = RereadDataManifest(strings.NewReader(v.Text), setOf(v), func(f DataFile) error { again = append(again, f); return nil }); err != nil || got != want || !reflect.DeepEqual(again, files) {
			t.Errorf("%s: read again %+v, %v", v.Name, got, err)
		}
		other := setOf(v)
		other.ManifestID = strings.Repeat("0", 64)
		if _, err := RereadDataManifest(strings.NewReader(v.Text), other, func(DataFile) error { return nil }); !IsCode(err, CodeInvalidRequest) {
			t.Errorf("%s: another text passes for it: %v", v.Name, err)
		}
	}
}

// idOf is the manifest id of data.md §3 without any check: the text without the times.
func idOf(text string) string {
	var b strings.Builder
	for _, l := range strings.SplitAfter(text, "\n") {
		if f := strings.SplitN(l, " ", 5); len(f) == 5 && f[0] == "file" {
			l = strings.Join([]string{f[0], f[1], f[2], f[4]}, " ")
		}
		b.WriteString(l)
	}
	return SHA256Hex([]byte(b.String()))
}

// data.md §3: a reader takes nothing that breaks a rule, also under the right id, and nothing that is not the data set it
// was told of.
func TestDataManifestRefuses(t *testing.T) {
	v := dataVectors(t)
	pack, one := v.Manifests[1], v.Manifests[0]
	if idOf(pack.Text) != pack.ManifestID {
		t.Fatal("idOf is wrong")
	}
	replace := func(old, new string) string {
		if !strings.Contains(pack.Text, old) {
			t.Fatalf("%q is not in the vector", old)
		}
		return strings.Replace(pack.Text, old, new, 1)
	}
	hello := "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824 5\n"
	run := "acba25512100f80b56fc3ccd14c65be55d94800cda77585c5f41a887e398f9be 3\n"
	for _, c := range []struct {
		name, text string
		code       ErrorCode
	}{
		{"nothing", "", CodeInvalidRequest},
		{"another head", replace("lfm1", "lfm2"), CodeInvalidRequest},
		{"cut in a line", pack.Text[:len(pack.Text)-1], CodeInvalidRequest},
		{"a file more", pack.Text + "file 0 - 0 zz\n", CodeInvalidRequest},
		{"a file less", "lfm1\nfile 5 - 0 a\n" + hello, CodeInvalidRequest},
		{"out of order", "lfm1\nfile 5 - 0 b\n" + hello + "file 3 - 0 a\n" + run + "file 0 - 0 c\n", CodeInvalidRequest},
		{"a path twice", "lfm1\nfile 5 - 0 a\n" + hello + "file 3 - 0 a\n" + run + "file 0 - 0 c\n", CodeInvalidRequest},
		{"a size below zero", replace("file 0 ", "file -1 "), CodeInvalidRequest},
		{"more than was announced", replace("file 5 ", "file 9223372036854775807 "), CodeInvalidRequest},
		{"pieces cut elsewhere", replace(hello, hello[:65]+"4\n"+hello[:65]+"1\n"), CodeInvalidRequest},
		{"a piece of another size", replace(hello, hello[:65]+"6\n"), CodeInvalidRequest},
		{"no piece", replace(hello, ""), CodeInvalidRequest},
		{"a hash in capitals", replace(hello, strings.ToUpper(hello)), CodeInvalidRequest},
		{"no mode", replace(" x ", " y "), CodeInvalidRequest},
		{"a line without an end", replace("a b.txt", strings.Repeat("a", 5000)), CodeInvalidRequest},
		{"the path of a data set that is one file", replace("a b.txt", "."), CodeInvalidRequest},
		{"out of the folder", replace("a b.txt", "../b"), CodeInvalidPath},
		{"an absolute path", replace("a b.txt", "/b"), CodeInvalidPath},
		{"a long name", replace("a b.txt", strings.Repeat("a", 256)), CodeInvalidPath},
		{"a secret", replace("a b.txt", ".ENV"), CodeNeverSyncedPath},
		{"git's config", replace("a b.txt", ".git/config"), CodeProtectedPath},
		{"a git object", replace("a b.txt", ".git/objects/aa/bb"), CodeProtectedPath},
		{"a rule file", replace("a b.txt", ".gitignore"), CodeProtectedPath},
	} {
		set := setOf(pack)
		set.ManifestID = idOf(c.text)
		if m, err := ReadDataManifest(strings.NewReader(c.text), set, func(DataFile) error { return nil }); !IsCode(err, c.code) {
			t.Errorf("%s: %+v, %v; want %s", c.name, m, err, c.code)
		}
	}
	for name, text := range map[string]string{"another name": replace("tool", "tool2"), "another mode": replace(" x ", " - "),
		"a number with a zero": replace("file 5 ", "file 05 ")} {
		if _, err := ReadDataManifest(strings.NewReader(text), setOf(pack), func(DataFile) error { return nil }); !IsCode(err, CodeInvalidRequest) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for path, want := range map[string]ErrorCode{".claude/settings.json": CodeProtectedPath, "a/.env": CodeNeverSyncedPath, "a/../b": CodeInvalidPath,
		gitPack: "", strings.Replace(gitPack, ".pack", ".idx", 1): "", lfsFile: "",
		// In git's stores nothing but the names that git gives: another one leads git to other objects, or is a repository of its own.
		".git/objects/info/alternates": CodeProtectedPath, ".git/objects/pack/pack-1.pack": CodeProtectedPath, "app/.git/lfs/objects/4d/7a/4d7a": CodeProtectedPath,
		".git/objects/pack/x/" + gitPack: CodeProtectedPath, "app/.git/lfs/objects/x/.git/config": CodeProtectedPath} {
		set := setOf(one)
		set.Path = path
		if _, err := ReadDataManifest(strings.NewReader(one.Text), set, func(DataFile) error { return nil }); CodeOf(err) != want {
			t.Errorf("a data set at %s: %v, want %q", path, err, want)
		}
	}
}

// data.md §4.1: a record names files on this device's disk, so one that is wrong is refused before anything is done with it.
func TestDataSetCheck(t *testing.T) {
	v := dataVectors(t)
	pack := setOf(v.Manifests[1])
	pack.Version = 1
	store := pack
	store.Path = "app/.git/lfs/objects"
	for _, set := range []DataSet{pack, store} {
		if err := set.Check(); err != nil {
			t.Errorf("%s: %v", set.Path, err)
		}
	}
	for name, c := range map[string]struct {
		code   ErrorCode
		change func(*DataSet)
	}{
		"an id that is a path":      {CodeInvalidRequest, func(s *DataSet) { s.ManifestID = "../../../etc/passwd" }},
		"no id":                     {CodeInvalidRequest, func(s *DataSet) { s.ManifestID = "" }},
		"an id in capitals":         {CodeInvalidRequest, func(s *DataSet) { s.ManifestID = strings.ToUpper(s.ManifestID) }},
		"another kind":              {CodeInvalidRequest, func(s *DataSet) { s.Kind = "folder" }},
		"no version":                {CodeInvalidRequest, func(s *DataSet) { s.Version = 0 }},
		"a size below zero":         {CodeInvalidRequest, func(s *DataSet) { s.Size = -1 }},
		"no file":                   {CodeInvalidRequest, func(s *DataSet) { s.Files = 0 }},
		"one file that is three":    {CodeInvalidRequest, func(s *DataSet) { s.Kind = DataFileSet }},
		"no path":                   {CodeInvalidPath, func(s *DataSet) { s.Path = "" }},
		"a path out of the space":   {CodeInvalidPath, func(s *DataSet) { s.Path = "../data" }},
		"a folder of the agent's":   {CodeProtectedPath, func(s *DataSet) { s.Path = "a/.claude/skills" }},
		"a folder that never syncs": {CodeNeverSyncedPath, func(s *DataSet) { s.Path = "a/.ssh" }},
	} {
		set := pack
		c.change(&set)
		if err := set.Check(); !IsCode(err, c.code) {
			t.Errorf("%s: %v, want %s", name, err, c.code)
		}
	}
}

// endless gives line(0), line(1), … and fails the test when a reader goes on past a megabyte.
type endless struct {
	t    *testing.T
	line func(n int) string
	n    int
	rest string
	read int
}

func (e *endless) Read(p []byte) (int, error) {
	if e.rest == "" {
		e.rest = e.line(e.n)
		e.n++
	}
	n := copy(p, e.rest)
	e.rest = e.rest[n:]
	if e.read += n; e.read > 1<<20 {
		e.t.Fatal("the reader never stops")
	}
	return n, nil
}

// data.md §3: a sender cannot make the reader take more files or bytes than the data set it announced.
func TestDataManifestIsBounded(t *testing.T) {
	set := setOf(dataVectors(t).Manifests[1])
	for name, line := range map[string]func(n int) string{
		"files":  func(n int) string { return fmt.Sprintf("file 0 - 0 f%09d\n", n) },
		"pieces": func(n int) string { return strings.Repeat("a", 64) + " 4194304\n" },
	} {
		head := "lfm1\n"
		if name == "pieces" {
			head += fmt.Sprintf("file %d - 0 a\n", int64(1)<<60)
		}
		r := io.MultiReader(strings.NewReader(head), &endless{t: t, line: line})
		if _, err := ReadDataManifest(r, set, func(DataFile) error { return nil }); !IsCode(err, CodeInvalidRequest) {
			t.Errorf("endless %s: %v", name, err)
		}
	}
}

// A connection that is lost is not a bad manifest, wherever it is lost.
func TestDataManifestLostConnection(t *testing.T) {
	pack := dataVectors(t).Manifests[1]
	for n := range len(pack.Text) {
		r := io.MultiReader(strings.NewReader(pack.Text[:n]), iotest.ErrReader(NewError(CodeUnavailable, "lost")))
		if _, err := ReadDataManifest(r, setOf(pack), func(DataFile) error { return nil }); !IsCode(err, CodeUnavailable) {
			t.Fatalf("lost after %d bytes: %v", n, err)
		}
	}
}

// data.md §6.5.
func TestDataPipeMAC(t *testing.T) {
	for _, v := range dataVectors(t).Proofs {
		for side, want := range map[DeviceKind]string{DeviceLaptop: v.LaptopMac, DeviceMachine: v.MachineMac} {
			if got, err := DataPipeMAC(v.Secret, side, v.TransferID, v.LaptopChallenge, v.MachineChallenge); err != nil || got != want {
				t.Errorf("%s: %s %v, want %s", side, got, err, want)
			}
		}
	}
	for _, secret := range []string{"", "00", strings.Repeat("0", 62), strings.Repeat("g", 64)} {
		if _, err := DataPipeMAC(secret, DeviceLaptop, "", "", ""); err == nil {
			t.Errorf("secret %q taken", secret)
		}
	}
}

// The pieces of a file are its chunks: the same content id as any other writer's.
func TestDataPieceSize(t *testing.T) {
	for size, want := range map[int64][]int64{0: nil, 1: {1}, SingleChunkMaxBytes: {SingleChunkMaxBytes}, SingleChunkMaxBytes + 1: {SingleChunkMaxBytes + 1},
		WorkerChunkBytes: {WorkerChunkBytes}, 2*WorkerChunkBytes + 7: {WorkerChunkBytes, WorkerChunkBytes, 7}} {
		var got []int64
		for n := int64(0); DataPieceSize(size, n) > 0; n++ {
			got = append(got, DataPieceSize(size, n))
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%d bytes: %v, want %v", size, got, want)
		}
	}
}
