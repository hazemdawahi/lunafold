package sync

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func init() {
	holdFile = func(t *testing.T, p string) func() {
		name, err := windows.UTF16PtrFromString(p)
		if err != nil {
			t.Fatal(err)
		}
		h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
		if err != nil {
			return func() {}
		}
		return func() { _ = windows.CloseHandle(h) }
	}
}

// noNames has Windows say nothing by the name alone, as on a network drive or an exFAT stick: then each look opens the file.
func noNames(t *testing.T) {
	old := ntQueryByName
	ntQueryByName = windows.NewLazySystemDLL("ntdll.dll").NewProc("NoSuchQuestion")
	t.Cleanup(func() { ntQueryByName = old })
}

// How often does a look say "nothing is there" of a file that is there all the time, since each save only puts a new one in its place? And how often is that
// FILE_DELETED, which was an error before?
func TestNamesBLooksAtWhatIsReplaced(t *testing.T) {
	for _, where := range []string{"by name", "opened", "opened, on a network drive"} {
		t.Run(where, func(t *testing.T) {
			dir := t.TempDir()
			if where != "by name" {
				noNames(t)
			}
			if strings.Contains(where, "network") {
				dir = `\\localhost\` + strings.Replace(dir, ":", "$", 1)
				if _, err := os.Stat(dir); err != nil {
					t.Skipf("no such share here: %v", err)
				}
			}
			file := filepath.Join(dir, "best.bin")
			if err := os.WriteFile(file, []byte("first"), 0o644); err != nil {
				t.Fatal(err)
			}
			d, err := openDirPath(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer closeDir(d)
			var over atomic.Bool
			var looks, none, twice, deleted, pending, missing, other atomic.Int64
			var lookers gosync.WaitGroup
			for range 2 {
				lookers.Go(func() {
					for !over.Load() {
						looks.Add(1)
						if where == "by name" {
							if st, err := statAt(d, "best.bin"); err == nil && st.Kind == kindNone {
								none.Add(1)
							}
							continue
						}
						h, err := ntOpen(d, "best.bin", windows.FILE_READ_ATTRIBUTES, windows.FILE_OPEN, windows.FILE_OPEN_REPARSE_POINT, nil)
						switch err {
						case nil:
							windows.CloseHandle(h)
							continue
						case windows.STATUS_FILE_DELETED:
							deleted.Add(1)
						case windows.STATUS_DELETE_PENDING:
							pending.Add(1)
						case windows.STATUS_OBJECT_NAME_NOT_FOUND:
							missing.Add(1)
						default:
							other.Add(1)
						}
						if st, err := statAt(d, "best.bin"); err == nil && st.Kind == kindNone {
							twice.Add(1)
						}
					}
				})
			}
			refused := 0
			for i := range 4000 {
				if err := os.WriteFile(file+".tmp", []byte(strings.Repeat("x", i%500)), 0o644); err != nil {
					t.Fatal(err)
				}
				if os.Rename(file+".tmp", file) != nil {
					refused++
				}
			}
			over.Store(true)
			lookers.Wait()
			t.Logf("STATUS %s: %d looks beside 4000 saves (%d refused): none %d; FILE_DELETED %d, DELETE_PENDING %d, NAME_NOT_FOUND %d, other %d; the next look says none too: %d",
				where, looks.Load(), refused, none.Load(), deleted.Load(), pending.Load(), missing.Load(), other.Load(), twice.Load())
		})
	}
}

// A file that programs save all the time, in the ways that they have, while the file sync works: no delete of it goes up. Gone for good is only what stays
// away for longer than goneLookMs.
func TestNamesBNoDeleteOfWhatIsThere(t *testing.T) {
	for _, how := range []string{"by name", "opened"} {
		t.Run(how, func(t *testing.T) {
			if how == "opened" {
				noNames(t)
			}
			c := newCluster(t)
			names := []string{"replaced", "deleted-and-anew", "aside-and-anew", "held-by-a-scanner", "link-target"}
			files := map[string]string{}
			for _, n := range names {
				files["work/"+n+"/a.txt"] = "first"
			}
			d := c.device("Alpha", contract.DeviceLaptop, onWindowsDisk(), withWatcher(50*time.Millisecond), withGoneLook(contract.GoneLookMs*time.Millisecond), withFiles(files))
			d.flush()
			gaps := make([]time.Duration, len(names))
			saves, refused := make([]int, len(names)), make([]int, len(names))
			last := make([]string, len(names))
			var all gosync.WaitGroup
			end := time.Now().Add(40 * time.Second)
			for i, n := range names {
				all.Go(func() {
					p := d.abs("work/" + n + "/a.txt")
					put := func(at, text string) bool {
						for stop := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
							if err := os.WriteFile(at, []byte(text), 0o644); err == nil {
								return true
							} else if time.Now().After(stop) {
								t.Errorf("%s: %v", n, err)
								return false
							}
						}
					}
					for k := 0; time.Now().Before(end); k++ {
						text := fmt.Sprintf("%s %d %s", n, k, strings.Repeat("y", k%50))
						began := time.Now()
						ok := true
						switch n {
						case "replaced", "link-target":
							ok = put(p+".tmp", text) && os.Rename(p+".tmp", p) == nil
							began = time.Now()
						case "deleted-and-anew":
							ok = os.Remove(p) == nil
							time.Sleep(time.Duration(k%12) * 10 * time.Millisecond)
							put(p, text)
						case "aside-and-anew":
							ok = os.Rename(p, p+"~") == nil
							time.Sleep(time.Duration(k%12) * 10 * time.Millisecond)
							put(p, text)
							_ = os.Remove(p + "~")
						case "held-by-a-scanner":
							name, _ := windows.UTF16PtrFromString(p)
							h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
							if err == nil {
								time.AfterFunc(time.Duration(k%12)*10*time.Millisecond, func() { _ = windows.CloseHandle(h) })
							}
							// the old way to delete: the name stays, and nobody can open it, until the scanner lets it go
							if h2, err := windows.CreateFile(name, windows.DELETE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_DELETE_ON_CLOSE, 0); err == nil {
								_ = windows.CloseHandle(h2)
							}
							ok = put(p, text)
						}
						if !ok {
							refused[i]++
						} else {
							gaps[i] = max(gaps[i], time.Since(began))
							last[i] = text
						}
						saves[i]++
						time.Sleep(time.Duration(5+k%70) * time.Millisecond)
					}
				})
			}
			all.Wait()
			d.flush()
			deletes := map[string]int{}
			d.st.mu.Lock()
			for _, req := range d.st.commits {
				for _, ch := range req.Changes {
					if ch.Op == contract.OpDelete {
						deletes[ch.Path]++
					}
				}
			}
			d.st.mu.Unlock()
			for i, n := range names {
				p := "work/" + n + "/a.txt"
				t.Logf("STATUS %s, %s: %d saves (%d refused), away for %v at most; deletes of it that went up: %d", how, n, saves[i], refused[i], gaps[i], deletes[p])
				if deletes[p] > 0 && gaps[i] < contract.GoneLookMs*time.Millisecond {
					t.Errorf("%s, %s: %d deletes went up for a file that is there", how, n, deletes[p])
				}
				text, _ := d.read(p)
				if got := c.remoteContent(p); got != text {
					t.Errorf("%s, %s: the hub has %q, the disk %q", how, n, got, text)
				}
			}
		})
	}
}
