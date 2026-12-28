//go:build windows

package hardware

import (
	"context"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
)

var procGlobalMemoryStatusEx = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")

func system(ctx context.Context, o Options) contract.Hardware {
	others := cardsOfWindows
	if o.Root != "/" { // a test, which does not read this PC
		others = func() []found { return nil }
	}
	h := contract.Hardware{GPUs: o.gpus(ctx, others)}
	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, `HARDWARE\DESCRIPTION\System\CentralProcessor\0`, registry.QUERY_VALUE); err == nil {
		model, _, _ := k.GetStringValue("ProcessorNameString")
		h.CPUModel = contract.HardwareText(model)
		_ = k.Close()
	}
	memory := struct { // MEMORYSTATUSEX
		length, _ uint32
		total     uint64
		_         [6]uint64
	}{}
	memory.length = uint32(unsafe.Sizeof(memory))
	if ok, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&memory))); ok != 0 {
		h.MemoryBytes = number(memory.total, contract.HardwareBytesMax, nil)
	}
	return h
}

// nvidia runs the driver's own tool, from the system's folder only and never from Path. What it starts ends with it.
func (o Options) nvidia(ctx context.Context) []contract.HardwareGPU {
	dir := o.Root
	if dir == "/" {
		var err error
		if dir, err = windows.GetSystemDirectory(); err != nil {
			return nil
		}
	}
	limited, end := context.WithTimeout(ctx, o.limit)
	defer end()
	// A tool that waits for a broken driver does not even end when it is ended: then it is left alone.
	last, stop := context.WithTimeout(context.WithoutCancel(ctx), 2*o.limit)
	defer stop()
	return within(last, func() []contract.HardwareGPU {
		out, _ := proc.Output(limited, 0, nil, filepath.Join(dir, "nvidia-smi.exe"), askCards...)
		if limited.Err() != nil {
			return nil // its last line can be half a number
		}
		return cardsIn(string(out))
	})
}

func cardsOfWindows() (list []found) {
	all, _ := adapters()
	for _, a := range all {
		list = append(list, a.found())
	}
	return list
}

// The display kernel's calls and their structures (d3dkmthk.h), which golang.org/x/sys does not have.
var (
	gdi32                = windows.NewLazySystemDLL("gdi32.dll")
	procEnumAdapters2    = gdi32.NewProc("D3DKMTEnumAdapters2")
	procQueryAdapterInfo = gdi32.NewProc("D3DKMTQueryAdapterInfo")
	procCloseAdapter     = gdi32.NewProc("D3DKMTCloseAdapter")
)

type (
	enumAdapters2 struct {
		count uint32
		list  *adapterInfo
	}
	adapterInfo struct {
		handle uint32
		_      [4]uint32 // its LUID, and how it shows a picture
	}
	queryAdapterInfo struct {
		handle   uint32
		question int32
		answer   unsafe.Pointer
		size     uint32
	}
	segmentSizeInfo     struct{ dedicatedVideo, dedicatedSystem, sharedSystem uint64 }
	adapterRegistryInfo struct{ adapter, bios, dac, chip [windows.MAX_PATH]uint16 }
	queryDeviceIDs      struct{ index, vendor, device, subVendor, subSystem, revision, bus uint32 }
)

const ( // KMTQUERYADAPTERINFOTYPE
	askSegmentSize  = 3
	askRegistryInfo = 8
	askAdapterType  = 15
	askDeviceIDs    = 31
)

// adapters are all that Windows lists, software ones too. What one of them does not answer stays empty.
func adapters() (list []adapter, err error) {
	open, err := openAdapters()
	if err != nil {
		return nil, err
	}
	defer closeAdapters(open)
	for _, info := range open {
		var a adapter
		_ = query(info.handle, askAdapterType, &a.kind)
		var ids queryDeviceIDs
		if query(info.handle, askDeviceIDs, &ids) == nil {
			a.maker = ids.vendor
		}
		var names adapterRegistryInfo
		if query(info.handle, askRegistryInfo, &names) == nil {
			a.name = windows.UTF16ToString(names.adapter[:])
		}
		var memory segmentSizeInfo
		if query(info.handle, askSegmentSize, &memory) == nil {
			a.memory = memory.dedicatedVideo
		}
		list = append(list, a)
	}
	return list, nil
}

// openAdapters opens every adapter; closeAdapters gives them back.
func openAdapters() ([]adapterInfo, error) {
	for _, p := range []*windows.LazyProc{procEnumAdapters2, procQueryAdapterInfo, procCloseAdapter} {
		if err := p.Find(); err != nil {
			return nil, err // a Windows without a display, where a call would be a panic
		}
	}
	var ask enumAdapters2
	enum := func() error { return status(procEnumAdapters2.Call(uintptr(unsafe.Pointer(&ask)))) }
	if err := enum(); err != nil || ask.count == 0 { // without a list it says how many there can be
		return nil, err
	}
	list := make([]adapterInfo, ask.count)
	ask.list = &list[0]
	if err := enum(); err != nil {
		return nil, err
	}
	return list[:min(int(ask.count), len(list))], nil
}

func closeAdapters(list []adapterInfo) {
	for _, info := range list {
		_, _, _ = procCloseAdapter.Call(uintptr(unsafe.Pointer(&info.handle))) // D3DKMT_CLOSEADAPTER is the handle alone
	}
}

// query fills answer with what the adapter says to one question.
func query[T any](handle uint32, question int32, answer *T) error {
	ask := queryAdapterInfo{handle, question, unsafe.Pointer(answer), uint32(unsafe.Sizeof(*answer))}
	return status(procQueryAdapterInfo.Call(uintptr(unsafe.Pointer(&ask))))
}

// status is the NTSTATUS that a call gives back in the lower half; a negative one is an error.
func status(r, _ uintptr, _ error) error {
	if int32(r) < 0 {
		return windows.NTStatus(uint32(r))
	}
	return nil
}

// disk is what this user can have of it.
func disk(path string) space {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return space{}
	}
	var mine, size, free uint64
	if err := windows.GetDiskFreeSpaceEx(name, &mine, &size, &free); err != nil {
		return space{}
	}
	return blocks(size, mine, 1)
}
