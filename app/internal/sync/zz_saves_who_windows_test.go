package sync

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	gosync "sync"
	"testing"
	"time"
	"unsafe"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"golang.org/x/sys/windows"
)

var zzNtQuery = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtQueryInformationFile")

// zzWho names the programs that have the file open, "us" for this one (it always is one: it asks by a handle).
func zzWho(name string) string {
	p, _ := windows.UTF16PtrFromString(name)
	h, err := windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return "cannot open: " + err.Error()
	}
	defer windows.CloseHandle(h)
	var iosb windows.IO_STATUS_BLOCK
	buf := make([]uintptr, 64)
	if r, _, _ := zzNtQuery.Call(uintptr(h), uintptr(unsafe.Pointer(&iosb)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))*unsafe.Sizeof(buf[0]), 47); r != 0 {
		return fmt.Sprintf("status %x", r)
	}
	names, out := map[uint32]string{}, []string{}
	if snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0); err == nil {
		defer windows.CloseHandle(snap)
		e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
		for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
			names[e.ProcessID] = windows.UTF16ToString(e.ExeFile[:])
		}
	}
	for i := range min(int(uint32(buf[0])), len(buf)-1) {
		if pid := uint32(buf[1+i]); pid == uint32(os.Getpid()) {
			out = append(out, "us")
		} else {
			out = append(out, fmt.Sprintf("%s(%d)", names[pid], pid))
		}
	}
	return strings.Join(out, " ")
}

func TestZZSaves(t *testing.T) {
	plays, _ := strconv.Atoi(os.Getenv("ZZ_PLAYS"))
	for i := range max(plays, 1) {
		for _, with := range []bool{true, false} {
			t.Run(fmt.Sprintf("%d/%v", i, with), func(t *testing.T) { zzSaves(t, with) })
		}
	}
}

func zzSaves(t *testing.T, with bool) {
	var mu gosync.Mutex
	opens, last := map[string]int{}, map[string]time.Time{}
	root := t.TempDir()
	if with {
		old := openEntry
		openEntry = func(d dirHandle, name, rel string) (*os.File, localStat, error) {
			mu.Lock()
			opens[rel]++
			last[rel] = time.Now()
			mu.Unlock()
			return old(d, name, rel)
		}
		t.Cleanup(func() { openEntry = old })
		job := &commands{}
		c := newCluster(t)
		d := c.device("Alpha", contract.DeviceLaptop, onWindowsDisk(), func(cfg *deviceConfig) { cfg.watcher, cfg.data = true, job },
			withFiles(map[string]string{".gitignore": "runs/\n*.pt*\n", "app/train.py": "x", "other/train.py": "x"}))
		job.runs.Store(true)
		root = d.root
	}
	files := []string{"app/runs/last.pt", "other/runs/last.pt", "other/best.pt", "app/out/table.csv", "other/out/table.csv"}
	paths := make([]string, 6)
	for i, f := range files {
		paths[i] = filepath.Join(root, f)
	}
	files, paths[5] = append(files, "without Lunafold"), filepath.Join(t.TempDir(), "table.csv")
	all, refused, late := make([]int, 6), make([]int, 6), make([]time.Duration, 6)
	var programs gosync.WaitGroup
	for i, file := range paths {
		programs.Go(func() {
			b := make([]byte, 5<<20)
			if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
				t.Error(err)
				return
			}
			tick := time.NewTicker(100 * time.Millisecond)
			defer tick.Stop()
			was := time.Now()
			for end := time.Now().Add(2 * time.Minute); time.Now().Before(end); <-tick.C {
				b[all[i]%len(b)]++
				if err := os.WriteFile(file+".tmp", b, 0o644); err != nil {
					t.Errorf("%s: %v", file, err)
					return
				}
				all[i]++
				if err := os.Rename(file+".tmp", file); err != nil {
					who := zzWho(file)
					refused[i]++
					mu.Lock()
					ours := "never"
					if at, ok := last[files[i]]; ok {
						ours = time.Since(at).String() + " ago"
					}
					mu.Unlock()
					if refused[i] <= 6 {
						t.Logf("ZZ REFUSED with=%v %s: %v | open at: %s | we opened it: %s | the save before was %v ago", with, files[i], err, who, ours, time.Since(was).Round(time.Millisecond))
					}
				}
				late[i] = max(late[i], time.Since(was))
				was = time.Now()
			}
		})
	}
	programs.Wait()
	mu.Lock()
	defer mu.Unlock()
	for i, f := range files {
		t.Logf("ZZ COUNT with=%v %s: %d of %d refused, we opened it %d times, longest between two saves %v", with, f, refused[i], all[i], opens[f], late[i].Round(time.Millisecond))
	}
}
