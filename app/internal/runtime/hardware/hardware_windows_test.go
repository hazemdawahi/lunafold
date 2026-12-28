package hardware

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// TestMain: the test program is nvidia-smi.exe too. It says what the file beside it says, and hangs without one.
func TestMain(m *testing.M) {
	self, _ := os.Executable()
	if strings.EqualFold(filepath.Base(self), "nvidia-smi.exe") {
		if strings.Join(os.Args[1:], " ") != "--query-gpu=name,memory.total --format=csv,noheader,nounits" {
			os.Exit(2)
		}
		says, err := os.ReadFile(filepath.Join(filepath.Dir(self), "says"))
		if err != nil {
			fmt.Print("NVIDIA L4, 230")
			time.Sleep(10 * time.Minute)
		}
		fmt.Print(string(says))
		os.Exit(9) // whatever its status
	}
	os.Exit(m.Run())
}

func smi(t *testing.T, says string) Options {
	t.Helper()
	root := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "nvidia-smi.exe"), program, 0o755); err != nil {
		t.Fatal(err)
	}
	if says != "" {
		if err := os.WriteFile(filepath.Join(root, "says"), []byte(says), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return Options{Root: root, limit: time.Minute}
}

func TestWindowsCards(t *testing.T) {
	for want, says := range map[string]string{
		`[{"model":"NVIDIA GeForce RTX 4090","vramBytes":25757220864},{"model":"NVIDIA GeForce RTX 2060","vramBytes":6442450944}]`: "NVIDIA GeForce RTX 4090, 24564\r\nNVIDIA GeForce RTX 2060, 6144\r\n",
		"null": "NVIDIA-SMI has failed because it couldn't communicate with the NVIDIA driver.\r\n\x00\xff, \r\n",
	} {
		got, err := json.Marshal(Nvidia(t.Context(), smi(t, says)))
		if err != nil || string(got) != want {
			t.Errorf("%q: %s %v, want %s", says, got, err, want)
		}
	}
	if got := Nvidia(t.Context(), Options{Root: t.TempDir()}); got != nil {
		t.Errorf("no driver: %v", got)
	}
}

func TestWindowsAToolThatHangs(t *testing.T) {
	o := smi(t, "")
	o.limit = 2 * time.Second
	began := time.Now()
	if got := Nvidia(t.Context(), o); got != nil {
		t.Errorf("cards of a tool that did not end: %v", got)
	}
	if took := time.Since(began); took > 20*time.Second {
		t.Errorf("it took %s", took)
	}
	for end := time.Now().Add(20 * time.Second); os.Remove(filepath.Join(o.Root, "nvidia-smi.exe")) != nil; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the tool still runs")
		}
	}
}

func TestWindowsReadsThisPC(t *testing.T) {
	folder := t.TempDir()
	h := Read(t.Context(), Options{Folder: folder})
	t.Logf("%+v", h)
	if h.CPUs == nil || h.CPUModel == "" || h.MemoryBytes == nil || *h.MemoryBytes < 1<<28 || h.DiskBytes == nil {
		t.Fatalf("read %+v", h)
	}
	if free := FreeDisk(folder); free == nil || *free > *h.DiskBytes {
		t.Error("the free room is not known")
	}
	if FreeDisk(filepath.Join(folder, "gone")) != nil || *h.CPUs > contract.HardwareCpusMax {
		t.Error("a folder that is not there has free room")
	}
}

// A machine at GitHub has adapters and no card. A person's PC can have one.
func TestWindowsAdaptersOfThisPC(t *testing.T) {
	list, err := adapters()
	if err != nil || len(list) == 0 {
		t.Fatalf("%d adapters: %v", len(list), err)
	}
	var found []found
	for _, a := range list {
		t.Logf("%+v", a)
		if a.kind == 0 {
			t.Errorf("an adapter whose kind is not known: %+v", a)
		}
		found = append(found, a.found())
	}
	if got := cards(nil, found); os.Getenv("GITHUB_ACTIONS") != "" && got != nil {
		t.Errorf("cards where there are none: %+v", got)
	}
}

// Windows refuses a structure of another size, so each question gets an answer from one adapter at least.
func TestWindowsQuestionsToAnAdapter(t *testing.T) {
	for want, got := range map[string]uintptr{
		"enumAdapters2 16": unsafe.Sizeof(enumAdapters2{}), "adapterInfo 20": unsafe.Sizeof(adapterInfo{}), "queryAdapterInfo 24": unsafe.Sizeof(queryAdapterInfo{}),
		"segmentSizeInfo 24": unsafe.Sizeof(segmentSizeInfo{}), "adapterRegistryInfo 2080": unsafe.Sizeof(adapterRegistryInfo{}), "queryDeviceIDs 28": unsafe.Sizeof(queryDeviceIDs{}),
	} {
		if !strings.HasSuffix(want, fmt.Sprintf(" %d", got)) {
			t.Errorf("%s: it has %d bytes", want, got)
		}
	}
	open, err := openAdapters()
	if err != nil {
		t.Fatal(err)
	}
	defer closeAdapters(open)
	for name, ask := range map[string]func(uint32) error{
		"kind":   func(h uint32) error { return query(h, askAdapterType, new(uint32)) },
		"maker":  func(h uint32) error { return query(h, askDeviceIDs, new(queryDeviceIDs)) },
		"name":   func(h uint32) error { return query(h, askRegistryInfo, new(adapterRegistryInfo)) },
		"memory": func(h uint32) error { return query(h, askSegmentSize, new(segmentSizeInfo)) },
	} {
		answers := 0
		for _, info := range open {
			// The adapters of a virtual PC have no name in the registry, and Windows says so. It does not know a question that is wrong.
			if err := ask(info.handle); err != nil && !(name == "name" && errors.Is(err, windows.STATUS_OBJECT_NAME_NOT_FOUND)) {
				t.Logf("%s: %v", name, err)
				continue
			}
			answers++
		}
		if answers == 0 {
			t.Errorf("%s: none of %d adapters says it", name, len(open))
		}
	}
}

func TestWindowsGivesEachAdapterBack(t *testing.T) {
	open, err := openAdapters()
	if err != nil {
		t.Fatal(err)
	}
	var kind uint32
	for _, info := range open {
		if err := query(info.handle, askAdapterType, &kind); err != nil {
			t.Errorf("an open one: %v", err)
		}
	}
	closeAdapters(open)
	for _, info := range open {
		if query(info.handle, askAdapterType, &kind) == nil {
			t.Error("an adapter still answers after its end")
		}
	}
	// These handles are not among those that Windows counts for a process; what the calls open beside them would be.
	count := func() (n uint32) {
		if ok, _, err := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetProcessHandleCount").Call(uintptr(windows.CurrentProcess()), uintptr(unsafe.Pointer(&n))); ok == 0 {
			t.Fatal(err)
		}
		return n
	}
	before := count()
	for range 200 {
		if _, err := adapters(); err != nil {
			t.Fatal(err)
		}
	}
	if after := count(); after > before+50 { // the test program itself opens a few
		t.Errorf("%d handles before 200 reads, %d after", before, after)
	}
}

// A test that names a folder of its own gets nothing of this PC.
func TestWindowsAFolderInPlaceOfTheSystem(t *testing.T) {
	if h := Read(t.Context(), Options{Root: t.TempDir()}); h.GPUs != nil {
		t.Errorf("cards: %+v", h.GPUs)
	}
}
