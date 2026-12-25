// Package hardware finds out what a device is made of (stream.md §7.6, D-610): what programs there can use, so the limit
// of a container counts and not the size of its host. It never fails: what it cannot read in time is left out. Nothing
// runs for it but nvidia-smi, and it logs nothing.
package hardware

import (
	"cmp"
	"context"
	"runtime"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Options says where Read looks; a zero value is the real place.
type Options struct {
	Root   string // stands in for / wherever a file is read or nvidia-smi is looked for
	Folder string // diskBytes is the size of the disk that holds it; without it there is none
	// User runs nvidia-smi as somebody else than this process, which has to be root for it; nil: as itself.
	User *contract.FileOwner

	cpus  func() int    // the CPUs that this process may use
	limit time.Duration // hardwareReadTimeoutMs: how long nvidia-smi may take
}

// Read takes as long as nvidia-smi does, so it is called in the background, once for each process.
func Read(ctx context.Context, o Options) contract.Hardware {
	o = o.real()
	if o.cpus == nil {
		o.cpus = runtime.NumCPU // on Linux that is the affinity
	}
	h := system(ctx, o)
	h.CPUs = number(uint64(max(0, o.cpus())), contract.HardwareCpusMax, h.CPUs)
	if o.Folder != "" {
		h.DiskBytes = number(askDisk(ctx, o.Folder).size, contract.HardwareBytesMax, nil)
	}
	return h
}

// Nvidia are the cards that nvidia-smi lists now, none when there is no such tool, when it fails or when it takes longer
// than hardwareReadTimeoutMs.
func Nvidia(ctx context.Context, o Options) []contract.HardwareGPU { return o.real().nvidia(ctx) }

func (o Options) real() Options {
	o.Root = cmp.Or(o.Root, "/")
	o.limit = cmp.Or(o.limit, contract.HardwareReadTimeoutMs*time.Millisecond)
	return o
}

// FreeDisk is what a program without root's rights can still write on the disk that holds path. nil: not known. 0: the
// disk is full. A network disk that does not answer costs diskReadTimeoutMs.
func FreeDisk(path string) *int64 {
	d := askDisk(context.Background(), path)
	if d.size == 0 || d.free > contract.HardwareBytesMax {
		return nil
	}
	free := int64(d.free)
	return &free
}

// number is n, or the smaller limit; nil when there is nothing or more than a device can have.
func number(n, most uint64, limit *int64) *int64 {
	if limit != nil && (n == 0 || uint64(*limit) < n) {
		n = uint64(*limit)
	}
	if n == 0 || n > most {
		return nil
	}
	v := int64(n)
	return &v
}

// card is a graphics card for the list; without a name it cannot be in it.
func card(list []contract.HardwareGPU, model string, vram uint64) []contract.HardwareGPU {
	model = contract.HardwareText(model)
	if model == "" || len(list) == contract.HardwareGpusMax {
		return list
	}
	return append(list, contract.HardwareGPU{Model: model, VRAMBytes: number(vram, contract.HardwareBytesMax, nil)})
}

type space struct{ size, free uint64 } // bytes; size 0: not known

// blocks is a disk of so many blocks, or nothing when that is more bytes than a number holds.
func blocks(size, free, bytes uint64) space {
	if bytes == 0 || size > 1<<63/bytes || free > 1<<63/bytes {
		return space{}
	}
	return space{size * bytes, free * bytes}
}

// asking holds a place for each question to a disk: one that never gets its answer keeps its thread for ever, so there
// are only so many.
var asking = make(chan struct{}, 4)

// askDisk is what the disk that holds path says within diskReadTimeoutMs.
func askDisk(ctx context.Context, path string) space {
	ctx, end := context.WithTimeout(ctx, contract.DiskReadTimeoutMs*time.Millisecond)
	defer end()
	select {
	case asking <- struct{}{}:
	case <-ctx.Done():
		return space{}
	}
	return within(ctx, func() space {
		defer func() { <-asking }()
		return disk(path)
	})
}

// within is f's answer, or nothing when ctx ends first: the system can keep a call for ever, and no signal ends it.
func within[T any](ctx context.Context, f func() T) (v T) {
	answer := make(chan T, 1)
	go func() { answer <- f() }()
	select {
	case v = <-answer:
	case <-ctx.Done():
	}
	return v
}
