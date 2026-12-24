//go:build !windows

package gitwork

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
)

// No key of a changed file is in what goes to the hub.
func TestCompareHidesKeys(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	random := func(n int) string {
		const letters = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
		b := make([]byte, n)
		for i := range b {
			b[i] = letters[r.Intn(len(letters))]
		}
		return string(b) + "7a"
	}
	var keys []string
	key := func(begin string, n int) string {
		k := random(n)
		keys = append(keys, k)
		return begin + k
	}
	pem := func(lines int) string {
		text := "-----BEGIN PRIVATE KEY-----\n"
		for range lines {
			text += key("", 62) + "\n"
		}
		return text + "-----END PRIVATE KEY-----\n"
	}
	begins := []string{"sk-ant-api03-", "sk-proj-", "sk_live_", "npm_", "hf_", "glpat-", "github_pat_", "ghp_", "xoxb-", "SG.", "ya29.", "lfd_", "pypi-", "dop_v1_"}
	before, after := chgTree{}, chgTree{}
	for i, begin := range begins {
		// At the start of the line, where git's own column stands before it; in the lines around a change; behind the second @@.
		around := key(begin, 40) + "\n"
		far := "func " + key(begin, 40) + "() {\n" + chgLines(8, "x")
		name := fmt.Sprintf("f%d", i)
		before[name] = chgText(far + around + key(begin, 40) + "\nA=" + key(begin, 40) + "\n" + around)
		after[name] = chgText(far + around + key(begin, 40) + "\nA=\"" + key(begin, 40) + "\"\n" + around)
	}
	before["url"], after["url"] = chgText("a\n"), chgText("a\nu = \"postgres://me:"+key("", 20)+"@db/x\"\n")
	before["key.txt"], after["key.txt"] = chgText("a\n"+pem(6)+"b\n"), chgText("a\n"+pem(6)+"b\n")
	// Only its middle changed: the first line is among the lines around, or not there at all.
	first, second := key("", 62)+"\n", chgLines(3, "text")
	before["part"] = chgText(second + "-----BEGIN PRIVATE KEY-----\n" + first + key("", 62) + "\n" + first + "-----END PRIVATE KEY-----\n")
	after["part"] = chgText(second + "-----BEGIN PRIVATE KEY-----\n" + first + key("", 62) + "\n" + first + "-----END PRIVATE KEY-----\n")
	rest := ""
	for range 6 {
		rest += key("", 62) + "\n"
	}
	before["tail"] = chgText("-----BEGIN PRIVATE KEY-----\n" + rest + "-----END PRIVATE KEY-----\nold\n")
	after["tail"] = chgText("-----BEGIN PRIVATE KEY-----\n" + rest + "-----END PRIVATE KEY-----\nnew\n")
	for _, name := range []string{".env", "conf/.env.local", "id_ed25519"} {
		before[name], after[name] = chgText("A="+key("", 30)+"\n"), chgText("A="+key("", 30)+"\n")
	}
	before["old/.env"], after["plain.txt"] = chgText(chgLines(20, "a")+key("", 30)+"\n"), chgText(chgLines(20, "a")+key("", 30)+"\n")

	repo := chgNew(t, before, after)
	got := repo.compare(0, 1, Limits{Hide: agentstate.HideKeys})
	json := string(encoded(got))
	for _, k := range keys {
		if strings.Contains(json, k) {
			t.Errorf("%s is in it", k)
		}
	}
	secret := 0
	for _, f := range got.Files {
		switch {
		case f.Cut == CutSecret:
			secret++
			if f.Patch != "" {
				t.Errorf("%s has a patch", f.Path)
			}
		case f.Cut != "" || f.Patch == "":
			t.Errorf("%+v", f)
		case strings.HasPrefix(f.Path, "f"):
			if !strings.Contains(f.Patch, "\n-...") || !strings.Contains(f.Patch, "\n+...") || !strings.Contains(f.Patch, "\n ...") || f.Added != 2 {
				t.Errorf("the changed lines do not show: %+v", f)
			}
		}
	}
	if secret != 4 {
		t.Errorf("%d files without their text", secret)
	}
	want := `@@ -1,10 +1,10 @@\n a\n ...\n` + strings.Repeat(`-...\n`, 6) + strings.Repeat(`+...\n`, 6) + ` -...\n b\n`
	if !strings.Contains(json, want) {
		t.Errorf("the private key shows as something else than %s", want)
	}
}

// A file of 300 MB is listed, and git never has it in its memory. It is empty but for its end, so it takes no room on the disk.
func TestCompareOfALargeFile(t *testing.T) {
	const size = 300 << 20
	repo := chgNew(t, chgTree{"a": chgText("a\n")})
	large := func(add string) string {
		name := filepath.Join(t.TempDir(), add)
		f, err := os.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteAt([]byte(add), size); err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(repo.git(nil, "-c", "core.bigFileThreshold=1m", "hash-object", "-w", name))
	}
	one, two := large("one"), large("two")
	small := strings.TrimSpace(repo.git([]byte("small\n"), "hash-object", "-w", "--stdin"))
	tree := func(files ...string) {
		repo.commits = append(repo.commits, strings.TrimSpace(repo.git([]byte(strings.Join(files, "")), "mktree")))
	}
	file := func(id, name string) string { return "100644 blob " + id + "\t" + name + "\n" }
	repo.commits = nil
	tree(file(one, "data"), file(small, "small"))
	tree(file(two, "data"))
	tree(file(one, ".env"), file(two, "moved"), file(small, "new"))
	tree(file(one, ".env"), file(one, "other"))
	peak := func() int64 { // the most that one of the programs so far had
		var use syscall.Rusage
		if err := syscall.Getrusage(syscall.RUSAGE_CHILDREN, &use); err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS == "darwin" {
			return use.Maxrss
		}
		return use.Maxrss << 10
	}
	before := peak()
	for i, want := range []string{
		"changed data large, deleted small ",
		"added .env secret, renamed moved , added new ",
		"deleted moved large, deleted new , added other large",
	} {
		got := repo.compare(i, i+1, Limits{})
		var said []string
		for _, f := range got.Files {
			said = append(said, f.Kind+" "+f.Path+" "+f.Cut)
			if f.Cut == CutLarge && (f.Added != 0 || f.Removed != 0) || f.Path == "new" && f.Patch == "" {
				t.Errorf("%+v", f)
			}
		}
		if strings.Join(said, ", ") != want {
			t.Errorf("step %d: %s", i, strings.Join(said, ", "))
		}
	}
	if now := peak(); now > before && now > size/2 {
		t.Errorf("a git took %d MB", now>>20)
	}
}
