package deploytest

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// deploy/data-key.sh with every shell of this computer, and with TestDataKeyOnServers in containers of the systems that a
// server has. Never the authorized_keys of who runs the tests: each run gets a HOME of its own.

var dataKeyScript = filepath.Join(deployDir, "data-key.sh")

const (
	thisLaptop  = "dev_01jzx5k8q2w3e4r5t6y7v8b9n0"
	otherLaptop = "dev_01jzx5k8q2w3e4r5t6y7v8b9n1"
	// What the containers of TestDataKeyOnServers say to the tests in them.
	inBoxEnv     = "LUNAFOLD_TEST_IN_BOX"
	smallDiskEnv = "LUNAFOLD_TEST_SMALL_DISK"
)

// dataKey is the line of data.md §6.1 for a key that nobody has.
func dataKey(laptop, seed string) string {
	sum := sha256.Sum256([]byte(seed))
	blob := append([]byte("\x00\x00\x00\x0bssh-ed25519\x00\x00\x00\x20"), sum[:]...)
	return `restrict,command="docker exec -i lunafold-machine lunafold runner data-pipe" ssh-ed25519 ` +
		base64.StdEncoding.EncodeToString(blob) + " lunafold-data:" + laptop
}

func keyOf(line string) string {
	f := strings.Fields(line)
	return f[len(f)-2]
}

// dataKeyShells are the shells of this computer that a server can have as its sh.
func dataKeyShells(t *testing.T) map[string][]string {
	t.Helper()
	found := map[string][]string{"sh": {"sh"}}
	for name, argv := range map[string][]string{"dash": {"dash"}, "busybox": {"busybox", "sh"}} {
		if _, err := exec.LookPath(argv[0]); err == nil {
			found[name] = argv
		}
	}
	return found
}

// runDataKey streams the script as an add does, through a session without a terminal.
func runDataKey(t *testing.T, shell []string, home string, env []string, args ...string) result {
	t.Helper()
	cmd := exec.Command(shell[0], append(append(slices.Clone(shell[1:]), "-s", "--"), args...)...)
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + home}, env...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return execute(t, cmd, readFile(t, dataKeyScript))
}

func outcomeOf(r result) string {
	_, word, _ := strings.Cut(r.stdout, "outcome=")
	return strings.TrimSpace(word)
}

// keysHome is a home whose .ssh has this authorized_keys.
func keysHome(t *testing.T, text string, perm os.FileMode) (home, file string) {
	t.Helper()
	home, _ = workspace(t)
	file = filepath.Join(home, ".ssh/authorized_keys")
	if err := os.Mkdir(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, perm); err != nil {
		t.Fatal(err)
	}
	return home, file
}

// onlyKeys checks that nothing lies beside the file.
func onlyKeys(t *testing.T, file string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Dir(file))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), "lunafold") {
			t.Errorf("%s was left", e.Name())
		}
	}
}

const ownersKey = "ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABgQDowner= owner@laptop"

// The file stays as it is but for the one line, whatever it looked like.
func TestDataKeyLine(t *testing.T) {
	line, old, another := dataKey(thisLaptop, "new"), dataKey(thisLaptop, "old"), dataKey(otherLaptop, "another")
	many := strings.Repeat(ownersKey+"\n", 2000)
	odd := "# lunafold-data:" + thisLaptop + "\n" +
		"  # " + old + "\n" +
		ownersKey + " and lunafold-data:" + thisLaptop + "\n" +
		`restrict,command="echo lunafold-data:` + thisLaptop + `" ` + ownersKey + "\n"
	for _, c := range []struct {
		name, before string
		perm         os.FileMode
		added        string // "": before and the line
		removed      string // after the add; "": before
	}{
		{name: "empty", perm: 0o600},
		{name: "the owner's key", before: ownersKey + "\n", perm: 0o600},
		{name: "a last line that does not end", before: "# mine\n" + ownersKey, perm: 0o600, added: "# mine\n" + ownersKey + "\n" + line + "\n", removed: "# mine\n" + ownersKey + "\n"},
		{name: "CRLF", before: "# mine\r\n" + ownersKey + "\r\n", perm: 0o600},
		{name: "the mode that the owner gave", before: ownersKey + "\n", perm: 0o644},
		{name: "read-only", before: ownersKey + "\n", perm: 0o400},
		{name: "2,000 lines", before: many, perm: 0o600},
		{name: "an own restrict line", before: `restrict,pty,command="docker exec -i lunafold-machine lunafold runner data-pipe" ` + ownersKey + "\n", perm: 0o600},
		{name: "bytes that are no text", before: "# \x00\xff\xfe\x80 \xc3\n\n\n \t\n" + ownersKey + "\n", perm: 0o600},
		{name: "lines that only look like ours", before: odd, perm: 0o600},
		{name: "another laptop's line", before: another + "\n" + ownersKey + "\n", perm: 0o600},
		{name: "our old line twice", before: old + "\n" + ownersKey + "\n" + old + "\n" + another + "\n", perm: 0o600,
			added: ownersKey + "\n" + another + "\n" + line + "\n", removed: ownersKey + "\n" + another + "\n"},
		{name: "our old line, which an editor changed", before: ownersKey + "\r\n" + `from="10.0.0.1",` + old + " \r\n" + another, perm: 0o600,
			added: ownersKey + "\r\n" + another + "\n" + line + "\n", removed: ownersKey + "\r\n" + another + "\n"},
		{name: "our old line behind a zero byte", before: ownersKey + "\x00laptop\n" + old + "\n" + another + "\n", perm: 0o600,
			added: ownersKey + "\x00laptop\n" + another + "\n" + line + "\n", removed: ownersKey + "\x00laptop\n" + another + "\n"},
		{name: "our old line behind a block of zeros", before: another + "\n" + strings.Repeat("\x00", 200) + "\n" + old + "\n" + ownersKey + "\n", perm: 0o600,
			added: another + "\n" + strings.Repeat("\x00", 200) + "\n" + ownersKey + "\n" + line + "\n", removed: another + "\n" + strings.Repeat("\x00", 200) + "\n" + ownersKey + "\n"},
		{name: "our old line at the end, without one", before: ownersKey + "\n" + old, perm: 0o600, added: ownersKey + "\n" + line + "\n", removed: ownersKey + "\n"},
	} {
		if c.added == "" {
			c.added = c.before + line + "\n"
		}
		if c.removed == "" {
			c.removed = c.before
		}
		for shell, argv := range dataKeyShells(t) {
			t.Run(shell+"/"+c.name, func(t *testing.T) {
				home, file := keysHome(t, c.before, c.perm)
				check := func(step, want string, r result) {
					t.Helper()
					if got := readFile(t, file); r.code != 0 || r.stderr != "" || outcomeOf(r) != "ok" || got != want {
						t.Fatalf("%s: %+v, the file has %d bytes:\n%.600q\nwant %d:\n%.600q", step, r, len(got), got, len(want), want)
					}
					if got := mode(t, file); got != c.perm {
						t.Errorf("%s: mode %o, want %o", step, got, c.perm)
					}
					onlyKeys(t, file)
				}
				r := runDataKey(t, argv, home, nil, "add", line)
				check("add", c.added, r)
				if want := strings.Contains(c.name, "our old line"); strings.Contains(r.stdout, "replaced="+keyOf(old)+"\n") != want {
					t.Errorf("replaced: %q", r.stdout)
				}
				check("add again", c.added, runDataKey(t, argv, home, nil, "add", line))
				check("remove", c.removed, runDataKey(t, argv, home, nil, "remove", thisLaptop))
				check("remove again", c.removed, runDataKey(t, argv, home, nil, "remove", thisLaptop))
			})
		}
	}
}

// Where there is no file and no folder, both are made as ssh wants them.
func TestDataKeyMakesTheFile(t *testing.T) {
	line := dataKey(thisLaptop, "new")
	for shell, argv := range dataKeyShells(t) {
		for _, folder := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/folder %v", shell, folder), func(t *testing.T) {
				home, _ := workspace(t)
				dir := filepath.Join(home, ".ssh")
				if r := runDataKey(t, argv, home, nil, "remove", thisLaptop); outcomeOf(r) != "ok" {
					t.Errorf("remove: %+v", r)
				}
				if _, err := os.Lstat(dir); err == nil {
					t.Error("remove made a folder")
				}
				want := os.FileMode(0o700)
				if folder {
					want = 0o750
					if err := os.Mkdir(dir, want); err != nil {
						t.Fatal(err)
					}
				}
				r := runDataKey(t, argv, home, nil, "add", line)
				file := filepath.Join(dir, "authorized_keys")
				if outcomeOf(r) != "ok" || r.stderr != "" || readFile(t, file) != line+"\n" {
					t.Fatalf("%+v", r)
				}
				if mode(t, dir) != want || mode(t, file) != 0o600 {
					t.Errorf("modes %o and %o", mode(t, dir), mode(t, file))
				}
				onlyKeys(t, file)
			})
		}
	}
}

// A link stays a link, and one that leads to a file which is not this user's alone is not followed.
func TestDataKeyLinks(t *testing.T) {
	line := dataKey(thisLaptop, "new")
	for shell, argv := range dataKeyShells(t) {
		for _, c := range []struct {
			name, want string
			spoil      func(home, target string) error
		}{
			{"to a file of this user", "ok", nil},
			{"to nothing", "link", func(_, target string) error { return os.Remove(target) }},
			{"into a folder that others may write to", "link", func(_, target string) error { return os.Chmod(filepath.Dir(target), 0o777) }},
			{"to a file that others may write to", "file", func(_, target string) error { return os.Chmod(target, 0o666) }},
			{"to a file with a second name", "file", func(_, target string) error { return os.Link(target, target+"-2") }},
			{"in a circle", "link", func(home, target string) error {
				os.Remove(target)
				return os.Symlink(filepath.Join(home, ".ssh/authorized_keys"), target)
			}},
		} {
			t.Run(shell+"/"+c.name, func(t *testing.T) {
				home, file := keysHome(t, "", 0o600)
				target := filepath.Join(home, "dot files", "keys")
				if err := os.Mkdir(filepath.Dir(target), 0o755); err != nil {
					t.Fatal(err)
				}
				os.Remove(file)
				if err := os.Symlink("../dot files/keys", file); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(target, []byte(ownersKey), 0o640); err != nil {
					t.Fatal(err)
				}
				want := ownersKey + "\n" + line + "\n"
				if c.spoil != nil {
					want = ownersKey
					if err := c.spoil(home, target); err != nil {
						t.Fatal(err)
					}
				}
				r := runDataKey(t, argv, home, nil, "add", line)
				if outcomeOf(r) != c.want {
					t.Errorf("%+v, want %s", r, c.want)
				}
				if to, err := os.Readlink(file); err != nil || to != "../dot files/keys" {
					t.Errorf("the link: %q, %v", to, err)
				}
				if got, err := os.ReadFile(target); err == nil && string(got) != want {
					t.Errorf("the file: %q", got)
				}
				onlyKeys(t, target)
			})
		}
		t.Run(shell+"/the folder is a link", func(t *testing.T) {
			home, _ := workspace(t)
			if err := os.Mkdir(filepath.Join(home, "ssh"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("ssh", filepath.Join(home, ".ssh")); err != nil {
				t.Fatal(err)
			}
			if r := runDataKey(t, argv, home, nil, "add", line); outcomeOf(r) != "ok" || readFile(t, filepath.Join(home, "ssh/authorized_keys")) != line+"\n" {
				t.Errorf("%+v", r)
			}
		})
	}
}

// One word, and nothing is changed.
func TestDataKeyRefuses(t *testing.T) {
	line := dataKey(thisLaptop, "new")
	chmod := func(what string, perm os.FileMode) func(t *testing.T, home string) {
		return func(t *testing.T, home string) {
			if err := os.Chmod(filepath.Join(home, what), perm); err != nil {
				t.Fatal(err)
			}
		}
	}
	for shell, argv := range dataKeyShells(t) {
		for _, c := range []struct {
			name, want string
			root       bool // it is so for root too
			spoil      func(t *testing.T, home string)
		}{
			{"a home that others may write to", "home", true, chmod("", 0o777)},
			{"a home that the group may write to", "home", true, chmod("", 0o775)},
			{"a folder that others may write to", "folder", true, chmod(".ssh", 0o777)},
			{"a file that others may write to", "file", true, chmod(".ssh/authorized_keys", 0o666)},
			{"a folder that is read-only", "readonly", false, chmod(".ssh", 0o500)},
			{"a file that this user may not read", "file", false, chmod(".ssh/authorized_keys", 0o200)},
			{"a folder that is a file", "folder", true, func(t *testing.T, home string) {
				os.RemoveAll(filepath.Join(home, ".ssh"))
				os.WriteFile(filepath.Join(home, ".ssh"), nil, 0o600)
			}},
			{"a file that is a folder", "file", true, func(t *testing.T, home string) {
				os.Remove(filepath.Join(home, ".ssh/authorized_keys"))
				os.Mkdir(filepath.Join(home, ".ssh/authorized_keys"), 0o700)
			}},
			{"no folder in a home that is read-only", "readonly", false, func(t *testing.T, home string) {
				os.RemoveAll(filepath.Join(home, ".ssh"))
				chmod("", 0o500)(t, home)
			}},
		} {
			t.Run(shell+"/"+c.name, func(t *testing.T) {
				if os.Getuid() == 0 && !c.root {
					t.Skip("root may do that")
				}
				home, file := keysHome(t, ownersKey+"\n", 0o600)
				c.spoil(t, home)
				t.Cleanup(func() { os.Chmod(home, 0o700); os.Chmod(filepath.Join(home, ".ssh"), 0o700) })
				before := tree(t, home)
				r := runDataKey(t, argv, home, nil, "add", line)
				if r.code != 0 || r.stderr != "" || r.stdout != "outcome="+c.want+"\n" {
					t.Errorf("%+v, want %s", r, c.want)
				}
				if after := tree(t, home); after != before {
					t.Errorf("before\n%s\nafter\n%s", before, after)
				}
				_ = file
			})
		}
		t.Run(shell+"/a home of somebody else", func(t *testing.T) {
			if os.Getuid() == 0 {
				t.Skip("everything here is root's")
			}
			if r := runDataKey(t, argv, "/", nil, "add", line); r.stdout != "outcome=home\n" {
				t.Errorf("%+v", r)
			}
		})
	}
}

// tree is every file below dir with its mode, time and text.
func tree(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if st, serr := os.Lstat(path); serr == nil {
			text, _ := os.ReadFile(path)
			fmt.Fprintf(&b, "%s %v %v %q\n", strings.TrimPrefix(path, dir), st.Mode(), st.ModTime(), text)
		}
		return nil
	})
	return b.String()
}

// Nothing but the one command can be added, whatever a caller sends.
func TestDataKeyTakesOnlyItsOwnLine(t *testing.T) {
	line := dataKey(thisLaptop, "new")
	in := func(old, with string) string { return strings.Replace(line, old, with, 1) }
	for shell, argv := range dataKeyShells(t) {
		t.Run(shell, func(t *testing.T) {
			home, file := keysHome(t, ownersKey+"\n", 0o600)
			before := tree(t, home)
			for _, args := range [][]string{
				{}, {"add"}, {"add", ""}, {"add", line, line}, {"look"}, {"other", line}, {"remove", ""}, {"remove", "dev_x"}, {"remove", ".*"},
				{"remove", thisLaptop + "\n" + otherLaptop}, {"look", "a b"}, {"look", "--help"}, {"look", "$(id)"},
				{"add", line + "\n"}, {"add", line + "\nssh-rsa AAAA you"}, {"add", "ssh-rsa AAAA you\n" + line}, {"add", line + "\r"}, {"add", " " + line},
				{"add", in("restrict,", "")}, {"add", in("restrict,", "restrict,pty,")}, {"add", in("restrict,", `restrict,permitopen="*:*",`)},
				{"add", in("docker exec", "docker run")}, {"add", in("docker exec", "sudo docker exec")}, {"add", in("docker exec -i", "docker exec -i --privileged")},
				{"add", in("lunafold-machine", "lunafold-machine;id")}, {"add", in("lunafold-machine", "-u")}, {"add", in("lunafold-machine", "../x")}, {"add", in("data-pipe", "data-pipe; sh")},
				{"add", in(`data-pipe"`, `data-pipe\""`)}, {"add", in("ssh-ed25519", "ssh-rsa")}, {"add", in(keyOf(line), "AAAA")}, {"add", in(keyOf(line), keyOf(line)+"AAAA")},
				{"add", in(thisLaptop, "dev_1")}, {"add", in("lunafold-data:", "")}, {"add", line + " more"},
			} {
				if r := runDataKey(t, argv, home, nil, args...); r.code != 0 || r.stdout != "outcome=invalid\n" || r.stderr != "" {
					t.Errorf("%q: %+v", args, r)
				}
			}
			if after := tree(t, home); after != before {
				t.Errorf("the home changed:\n%s", after)
			}
			withSudo := in("docker exec", "sudo -n docker exec")
			if r := runDataKey(t, argv, home, nil, "add", withSudo); outcomeOf(r) != "ok" || readFile(t, file) != ownersKey+"\n"+withSudo+"\n" {
				t.Errorf("with sudo: %+v", r)
			}
		})
	}
}

// Whatever cuts it off, between any two of its steps, the file is the old one or the new one, and the next run mends the rest.
func TestDataKeyCutOff(t *testing.T) {
	line, old := dataKey(thisLaptop, "new"), dataKey(thisLaptop, "old")
	programs := []string{"cat", "chmod", "cksum", "cp", "cut", "find", "grep", "head", "id", "ln", "mkdir", "mv", "readlink", "rm", "sed", "sync", "tail", "wc"}
	stride := 1
	if runtime.GOOS == "darwin" {
		stride = 19 // a Mac starts programs slowly: some of the cuts, and all of them on Linux
	}
	for shell, argv := range dataKeyShells(t) {
		if shell == "busybox" || shell == "dash" && stride > 1 {
			continue // busybox has the programs built in
		}
		for _, c := range []struct{ name, before, after string }{
			{"a new file", "", line + "\n"},
			{"a file of the owner", old + "\n" + ownersKey, ownersKey + "\n" + line + "\n"},
		} {
			for _, sig := range []string{"KILL", "TERM"} {
				t.Run(shell+"/"+c.name+"/"+sig, func(t *testing.T) {
					cuts := 0
					for step := 1; ; step += stride {
						home, _ := workspace(t)
						file := filepath.Join(home, ".ssh/authorized_keys")
						if c.before != "" {
							home, file = keysHome(t, c.before, 0o400)
						}
						bin, count := t.TempDir(), filepath.Join(t.TempDir(), "count")
						for _, p := range programs {
							real, err := exec.LookPath(p)
							if err != nil {
								t.Fatal(err)
							}
							// Odd steps end the script before a program did its work, even ones after it.
							text := fmt.Sprintf("#!/bin/sh\nprintf x >> '%[1]s'\nn=$(($(wc -c < '%[1]s')))\n[ $((n * 2 - 1)) != %[2]d ] || { kill -%[3]s $SCRIPT; exit 1; }\n'%[4]s' \"$@\"; r=$?\n[ $((n * 2)) != %[2]d ] || kill -%[3]s $SCRIPT\nexit $r\n", count, step, sig, real)
							text = strings.Replace(text, "$(($(wc ", "$(($(/usr/bin/wc ", 1)
							if err := os.WriteFile(filepath.Join(bin, p), []byte(text), 0o755); err != nil {
								t.Fatal(err)
							}
						}
						cmd := exec.Command("/bin/sh", "-c", `SCRIPT=$$; export SCRIPT; exec "$@"`, "sh")
						cmd.Args = append(append(cmd.Args, argv...), dataKeyScript, "add", line)
						cmd.Env = []string{"PATH=" + bin + ":" + os.Getenv("PATH"), "HOME=" + home}
						r := execute(t, cmd, "")
						done := outcomeOf(r) == "ok"
						got, err := os.ReadFile(file)
						if now := string(got); now != c.before && now != c.after || err != nil && c.before != "" || done && now != c.after {
							t.Fatalf("step %d: %+v, the file has %q (%v)", step, r, now, err)
						}
						if err == nil && c.before != "" && mode(t, file) != 0o400 {
							t.Errorf("step %d: mode %o", step, mode(t, file))
						}
						if _, err := os.Stat(filepath.Dir(file)); err == nil && sig == "TERM" {
							onlyKeys(t, file)
						}
						if r := runDataKey(t, argv, home, nil, "add", line); outcomeOf(r) != "ok" || readFile(t, file) != c.after {
							t.Fatalf("step %d, again: %+v, the file has %q", step, r, readFile(t, file))
						}
						onlyKeys(t, file)
						if r.code != 0 {
							cuts++
						}
						n, _ := os.ReadFile(count)
						if step > 2*len(n) {
							break // it had no such step any more
						}
					}
					if cuts*stride < 10 {
						t.Errorf("only %d cuts", cuts)
					}
				})
			}
		}
	}
	t.Run("a file of the owner with a name like that", func(t *testing.T) {
		home, file := keysHome(t, ownersKey+"\n", 0o600)
		kept, left := file+".lunafold-backup", file+".lunafold-99999999" // no system counts its processes that far
		for _, name := range []string{kept, left} {
			if err := os.WriteFile(name, []byte("text"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if r := runDataKey(t, []string{"sh"}, home, nil, "add", line); outcomeOf(r) != "ok" || readFile(t, kept) != "text" {
			t.Errorf("%+v", r)
		}
		if _, err := os.Lstat(left); err == nil {
			t.Error("what an earlier run left is still there")
		}
	})
	t.Run("a stream that ends early", func(t *testing.T) {
		script := readFile(t, dataKeyScript)
		for _, share := range []float64{0.3, 0.6, 0.9, 0.999} {
			home, _ := workspace(t)
			cmd := exec.Command("sh", "-s", "--", "add", line)
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home}
			if r := execute(t, cmd, script[:int(share*float64(len(script)))]); r.stdout != "" {
				t.Errorf("at %v: %+v", share, r)
			}
			if _, err := os.Lstat(filepath.Join(home, ".ssh")); err == nil {
				t.Errorf("at %v: it did something", share)
			}
		}
	})
}

// Some computers at once: the owner's keys stay, and whoever is told "ok" and is alone has its line.
func TestDataKeyAtOnce(t *testing.T) {
	home, file := keysHome(t, ownersKey+"\n", 0o600)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			laptop := thisLaptop[:len(thisLaptop)-1] + fmt.Sprint(i)
			if r := runDataKey(t, []string{"sh"}, home, nil, "add", dataKey(laptop, laptop)); outcomeOf(r) != "ok" && outcomeOf(r) != "busy" {
				t.Errorf("%+v", r)
			}
		})
	}
	wg.Wait()
	got := readFile(t, file)
	lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
	if lines[0] != ownersKey || len(lines) < 2 {
		t.Errorf("the file has %q", got)
	}
	for _, l := range lines[1:] {
		if laptop := l[len(l)-len(thisLaptop):]; l != dataKey(laptop, laptop) {
			t.Errorf("a line that nobody added: %q", l)
		}
	}
	onlyKeys(t, file)
}

// The label of SELinux comes along, or nothing happens: with another one, sshd could not read the file any more.
func TestDataKeyLabel(t *testing.T) {
	for _, works := range []bool{true, false} {
		home, file := keysHome(t, ownersKey+"\n", 0o600)
		root, bin, log := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "log")
		if err := os.MkdirAll(filepath.Join(root, "sys/fs/selinux/enforce"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bin, "chcon"), []byte(fmt.Sprintf("#!/bin/sh\necho \"$*\" >> '%s'\n%v\n", log, works)), 0o755); err != nil {
			t.Fatal(err)
		}
		r := runDataKey(t, []string{"sh"}, home, []string{"PATH=" + bin + ":" + os.Getenv("PATH"), "LUNAFOLD_TEST_ROOT=" + root}, "add", dataKey(thisLaptop, "new"))
		want, text := "ok", ownersKey+"\n"+dataKey(thisLaptop, "new")+"\n"
		if !works {
			want, text = "label", ownersKey+"\n"
		}
		if real, _ := filepath.EvalSymlinks(file); outcomeOf(r) != want || readFile(t, file) != text || !strings.HasPrefix(readFile(t, log), "--reference="+real+" "+real+".lunafold-") {
			t.Errorf("chcon %v: %+v, called with %q", works, r, readFile(t, log))
		}
		onlyKeys(t, file)
	}
}

// Who this is, the host's keys, how Docker runs here, and the container. It changes nothing.
func TestDataKeyLook(t *testing.T) {
	const docker = `#!/bin/sh
echo "${AS_ROOT:+sudo }docker $*" >> "$LOG"
[ "$DOCKER" != down ] || { echo 'Cannot connect to the Docker daemon' >&2; exit 1; }
[ "$DOCKER" = plain ] || [ -n "${AS_ROOT:-}" ] || { echo 'permission denied while trying to connect' >&2; exit 1; }
[ "$1" = container ] || exit 0
[ -n "$RUNNING" ] || exit 1
echo "$RUNNING"
`
	const sudo = `#!/bin/sh
[ "$1" = -n ] || { echo 'sudo was not told to ask nothing' >> "$LOG"; exit 1; }
[ "$DOCKER" = sudo ] || exit 1
shift
AS_ROOT=1 exec "$@"
`
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	inspect := "docker container inspect --format {{.State.Running}} box_1"
	for shell, argv := range dataKeyShells(t) {
		for _, c := range []struct{ docker, running, want, calls string }{
			{"plain", "true", "docker=plain\ncontainer=running\n", "docker info\n" + inspect + "\n"},
			{"plain", "false", "docker=plain\ncontainer=stopped\n", "docker info\n" + inspect + "\n"},
			{"plain", "", "docker=plain\ncontainer=missing\n", "docker info\n" + inspect + "\n"},
			{"sudo", "true", "docker=sudo\ncontainer=running\n", "docker info\nsudo docker info\nsudo " + inspect + "\n"},
			{"password", "true", "docker=denied\n", "docker info\n"},
			{"down", "true", "docker=down\n", "docker info\n"},
			{"none", "", "docker=missing\n", ""},
		} {
			t.Run(shell+"/"+c.docker+"/"+c.running, func(t *testing.T) {
				home, _ := workspace(t)
				before := tree(t, home)
				root, bin, log := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "log")
				for name, text := range map[string]string{"etc/ssh/ssh_host_ed25519_key.pub": "ssh-ed25519 AAAAC3Nz root@box\n", "etc/ssh/ssh_host_rsa_key.pub": "ssh-rsa AAAAB3Nz",
					"etc/ssh/ssh_host_ed25519_key-cert.pub": "a certificate", "etc/ssh/ssh_host_ed25519_key": "a secret"} {
					os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755)
					if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				path := bin + ":" + os.Getenv("PATH")
				if c.docker == "none" { // only what the script needs, for this computer has a docker
					path = bin
					for _, p := range []string{"id", "grep", "rm"} {
						real, _ := exec.LookPath(p)
						os.Symlink(real, filepath.Join(bin, p))
					}
					argv = append([]string{}, argv...)
					argv[0], _ = exec.LookPath(argv[0])
				} else {
					os.WriteFile(filepath.Join(bin, "docker"), []byte(docker), 0o755)
					os.WriteFile(filepath.Join(bin, "sudo"), []byte(sudo), 0o755)
				}
				os.WriteFile(log, nil, 0o600)
				r := runDataKey(t, argv, home, []string{"PATH=" + path, "LUNAFOLD_TEST_ROOT=" + root, "LOG=" + log, "DOCKER=" + c.docker, "RUNNING=" + c.running}, "look", "box_1")
				want := "user=" + me.Username + "\nhostkey=ssh-ed25519 AAAAC3Nz\nhostkey=ssh-rsa AAAAB3Nz\n" + c.want + "outcome=ok\n"
				if r.code != 0 || r.stderr != "" || r.stdout != want {
					t.Errorf("%+v\nwant %q", r, want)
				}
				if got := readFile(t, log); got != c.calls {
					t.Errorf("calls:\n%s", got)
				}
				if tree(t, home) != before {
					t.Error("the home changed")
				}
			})
		}
	}
}

func TestDataKeyShellcheck(t *testing.T) {
	cmd := exec.Command("shellcheck", "-s", "sh", dataKeyScript)
	if _, err := exec.LookPath("shellcheck"); err != nil {
		img := os.Getenv("DEPLOY_TEST_SHELLCHECK_IMAGE")
		if img == "" {
			t.Skip("no shellcheck here, and DEPLOY_TEST_SHELLCHECK_IMAGE is empty")
		}
		cmd = exec.Command("docker", "run", "--rm", "-v", deployDir+":/deploy:ro", img, "-s", "sh", "/deploy/data-key.sh")
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("shellcheck: %v\n%s", err, out)
	}
}

// A disk that is full while the file is written: the old one stays whole. The disk is a tmpfs of a container.
func TestDataKeyFullDisk(t *testing.T) {
	disk := os.Getenv(smallDiskEnv)
	if disk == "" {
		t.Skip("only in the containers of TestDataKeyOnServers")
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(disk, &st); err != nil || uint64(st.Blocks)*uint64(st.Bsize) > 1<<30 {
		t.Fatalf("%s is no small disk: %v", disk, err)
	}
	line := dataKey(thisLaptop, "new")
	for shell, argv := range dataKeyShells(t) {
		home := filepath.Join(disk, shell)
		file := filepath.Join(home, ".ssh/authorized_keys")
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		before := strings.Repeat(ownersKey+"\n", 1000)
		if err := os.WriteFile(file, []byte(before), 0o600); err != nil {
			t.Fatal(err)
		}
		fill := exec.Command("sh", "-c", "cat /dev/zero > "+filepath.Join(disk, "full"))
		if err := fill.Run(); err == nil {
			t.Fatal("the disk took everything")
		}
		r := runDataKey(t, argv, home, nil, "add", line)
		if outcomeOf(r) != "readonly" || readFile(t, file) != before {
			t.Errorf("%s: %+v", shell, r)
		}
		onlyKeys(t, file)
		os.Remove(filepath.Join(disk, "full"))
		if r := runDataKey(t, argv, home, nil, "add", line); outcomeOf(r) != "ok" || readFile(t, file) != before+line+"\n" {
			t.Errorf("%s, with room: %+v", shell, r)
		}
		os.RemoveAll(home)
	}
}

// With a real sshd: the script comes over the owner's session, the owner still gets in after it, and the key that it put
// there opens the one command and nothing else.
func TestDataKeyOverSSH(t *testing.T) {
	if os.Getenv(inBoxEnv) == "" {
		t.Skip("only in the containers of TestDataKeyOnServers: it uses this user's real home")
	}
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for _, name := range []string{"owner", "laptop"} {
		if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "", "-f", filepath.Join(dir, name)).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	config := filepath.Join(dir, "config")
	text := fmt.Sprintf("Host box\n HostName 127.0.0.1\n User %s\n IdentitiesOnly yes\n IdentityAgent none\n UserKnownHostsFile %s/known\n StrictHostKeyChecking accept-new\n BatchMode yes\n LogLevel ERROR\n", me.Username, dir)
	if err := os.WriteFile(config, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	ssh := func(key, stdin string, args ...string) result {
		cmd := exec.Command("ssh", append([]string{"-F", config, "-i", filepath.Join(dir, key)}, args...)...)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		return execute(t, cmd, stdin)
	}
	file := filepath.Join(me.HomeDir, ".ssh/authorized_keys")
	os.MkdirAll(filepath.Dir(file), 0o700)
	ownersLine := strings.TrimSpace(readFile(t, filepath.Join(dir, "owner.pub")))
	if err := os.WriteFile(file, []byte(ownersLine), 0o600); err != nil { // without a line feed
		t.Fatal(err)
	}
	defer os.Remove(file)

	script := readFile(t, dataKeyScript)
	look := ssh("owner", script, "box", "sh -s -- look lunafold-machine")
	if key := strings.Fields(readFile(t, "/etc/ssh/ssh_host_ed25519_key.pub"))[1]; outcomeOf(look) != "ok" || !strings.Contains(look.stdout, "user="+me.Username+"\n") ||
		!strings.Contains(look.stdout, "hostkey=ssh-ed25519 "+key+"\n") || !strings.Contains(look.stdout, "docker=plain\ncontainer=running\n") {
		t.Fatalf("look: %+v", look)
	}
	line := `restrict,command="docker exec -i lunafold-machine lunafold runner data-pipe" ` + strings.Join(strings.Fields(readFile(t, filepath.Join(dir, "laptop.pub")))[:2], " ") + " lunafold-data:" + thisLaptop
	if r := ssh("laptop", "", "box", "id"); r.code != 255 {
		t.Fatalf("the key works before it is there: %+v", r)
	}
	if r := ssh("owner", script, "box", "sh -s -- add '"+line+"'"); outcomeOf(r) != "ok" || readFile(t, file) != ownersLine+"\n"+line+"\n" {
		t.Fatalf("add: %+v", r)
	}
	if r := ssh("owner", "", "box", "echo in"); r.stdout != "in\n" {
		t.Fatalf("the owner does not get in any more: %+v", r)
	}

	// The stand-in for docker says what it was told, and passes its input back.
	const ran = "docker exec -i lunafold-machine lunafold runner data-pipe\n"
	for _, args := range [][]string{{"box"}, {"box", "id; touch /tmp/own-command"}, {"-s", "box", "sftp"}, {"-A", "-X", "box"}} {
		if r := ssh("laptop", "bytes", args...); r.stdout != ran+"bytes" {
			t.Errorf("%q: %+v", args, r)
		}
	}
	if r := ssh("laptop", "", "-tt", "-o", "LogLevel=INFO", "box"); !strings.Contains(r.stderr, "PTY allocation request failed") {
		t.Errorf("a terminal: %+v", r)
	}
	for _, args := range [][]string{{"-R", "0:127.0.0.1:9", "box"}, {"-W", "127.0.0.1:22", "box"}} {
		if r := ssh("laptop", "", append([]string{"-o", "ExitOnForwardFailure=yes"}, args...)...); r.code != 255 || strings.Contains(r.stdout, "SSH-2.0") {
			t.Errorf("%q: %+v", args, r)
		}
	}
	if _, err := os.Lstat("/tmp/own-command"); err == nil {
		t.Error("the key ran a command of its own")
	}
	if r := ssh("owner", script, "box", "sh -s -- remove "+thisLaptop); outcomeOf(r) != "ok" || readFile(t, file) != ownersLine+"\n" {
		t.Errorf("remove: %+v", r)
	}
	if r := ssh("laptop", "", "box"); r.code != 255 {
		t.Errorf("the key still works: %+v", r)
	}
}

// The same tests as a user and as root on what a server runs, with a real sshd. LUNAFOLD_TEST_DOCKER=1 asks for it.
func TestDataKeyOnServers(t *testing.T) {
	if os.Getenv("LUNAFOLD_TEST_DOCKER") != "1" {
		t.Skip("set LUNAFOLD_TEST_DOCKER=1: it needs Docker")
	}
	dir := t.TempDir()
	arch, err := exec.Command("docker", "version", "--format", "{{.Server.Arch}}").Output()
	if err != nil {
		t.Fatal(err)
	}
	build := exec.Command("go", "test", "-c", "-o", filepath.Join(dir, "deploy.test"), ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+strings.TrimSpace(string(arch)))
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	const (
		apt = "apt-get update -qq && apt-get install -y -qq --no-install-recommends openssh-server openssh-client busybox >/dev/null"
		dnf = "dnf install -y -q openssh-server openssh-clients findutils >/dev/null"
		// Its tools are those of busybox, and its sshd refuses a user without a password for locked.
		apk = "apk add -q --no-cache openssh && adduser -D owner && sed -i 's/^owner:!/owner:*/' /etc/shadow"
	)
	for _, box := range []struct{ image, install string }{{"ubuntu:22.04", apt}, {"ubuntu:24.04", apt}, {"ubuntu:26.04", apt}, {"debian:trixie-slim", apt}, {"almalinux:9", dnf}, {"alpine:3.23", apk}} {
		t.Run(box.image, func(t *testing.T) {
			name := namePrefix() + "key-" + regexp.MustCompile(`[^a-z0-9]`).ReplaceAllString(box.image, "")
			docker := func(args ...string) result { return execute(t, exec.Command("docker", args...), "") }
			docker("rm", "-f", "-v", name)
			t.Cleanup(func() { docker("rm", "-f", "-v", name) })
			setup := box.install + " && { id owner >/dev/null 2>&1 || useradd -m -s /bin/bash owner; } && mkdir -p /run/sshd && ssh-keygen -A >/dev/null" +
				` && printf '%s\n' '#!/bin/sh' 'case $1 in info) ;; container) echo true ;; *) echo "docker $*"; cat ;; esac' > /usr/bin/docker && chmod 755 /usr/bin/docker` +
				" && touch /ready && exec /usr/sbin/sshd -D -e"
			if r := docker("run", "-d", "--name", name, "--tmpfs", "/small:size=1m,mode=0777", "-v", deployDir+":/deploy:ro", "-v", dir+":/tests:ro", box.image, "sh", "-c", setup); r.code != 0 {
				t.Fatalf("%+v", r)
			}
			for limit := time.Now().Add(5 * time.Minute); docker("exec", name, "test", "-e", "/ready").code != 0; time.Sleep(time.Second) {
				if time.Now().After(limit) {
					t.Fatalf("the server does not start: %+v", docker("logs", name))
				}
			}
			for _, who := range []string{"owner", "root"} {
				r := docker("exec", "-u", who, "-w", "/deploy/test", "-e", inBoxEnv+"=1", "-e", smallDiskEnv+"=/small", "-e", "LUNAFOLD_TEST_DOCKER=", name,
					"/tests/deploy.test", "-test.v", "-test.run", "^TestDataKey")
				passed, skipped := strings.Count(r.stdout, "--- PASS"), strings.Count(r.stdout, "--- SKIP")
				if r.code != 0 {
					t.Errorf("%s: %s", who, failures(r.stdout+r.stderr))
				}
				if !strings.Contains(r.stdout, "--- PASS: TestDataKeyOverSSH") || !strings.Contains(r.stdout, "--- PASS: TestDataKeyFullDisk") {
					t.Errorf("%s: the tests of a box did not run", who)
				}
				t.Logf("%s: %d passed, %d skipped", who, passed, skipped)
			}
		})
	}
}

// failures is the output of a test without what passed.
func failures(out string) string {
	var b strings.Builder
	for l := range strings.Lines(out) {
		if !regexp.MustCompile(`^\s*(=== |--- PASS|--- SKIP|$)`).MatchString(l) {
			b.WriteString(l[:min(len(l), 1200)])
		}
	}
	return b.String()[:min(b.Len(), 8000)]
}
