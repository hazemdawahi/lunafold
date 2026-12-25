package contract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestTakeGPU(t *testing.T) {
	whole := func() *GPUReport {
		return &GPUReport{State: GPURestart, Reason: "lost", Maker: "nvidia", Card: "NVIDIA L4", Count: 2, MemoryMb: new(int64(23034)), Driver: "580.95.05",
			Cuda: new(int64(13)), Line: "The GPU on gpu-box does not answer any more: 2 x NVIDIA L4.", Restart: GPURestartOwner, At: 1797431400000}
	}
	if got := TakeGPU(whole()); !reflect.DeepEqual(got, whole()) {
		t.Errorf("a right one became %+v", got)
	}
	if TakeGPU(nil) != nil {
		t.Error("a report out of nothing")
	}
	for name, wrong := range map[string]func(r *GPUReport){
		"no state":               func(r *GPUReport) { r.State = "" },
		"another maker":          func(r *GPUReport) { r.Maker = "intel" },
		"no card":                func(r *GPUReport) { r.Card = "" },
		"a line break in a card": func(r *GPUReport) { r.Card = "NVIDIA L4\nstate=ready" },
		"a card's name too long": func(r *GPUReport) { r.Card = strings.Repeat("L", GpuTextMaxChars+1) },
		"no cards":               func(r *GPUReport) { r.Count = 0 },
		"too many cards":         func(r *GPUReport) { r.Count = 1025 },
		"no line":                func(r *GPUReport) { r.Line = "" },
		"an escape in the line":  func(r *GPUReport) { r.Line = "ready \x1b[31m" },
		"a line break at its end": func(r *GPUReport) {
			r.Line += "\n"
		},
		"a line too long":     func(r *GPUReport) { r.Line = strings.Repeat("l", GpuLineMaxChars+1) },
		"nobody may restart":  func(r *GPUReport) { r.Restart = "" },
		"a time before 1970":  func(r *GPUReport) { r.At = -1 },
		"somebody else may":   func(r *GPUReport) { r.Restart = "anybody" },
		"a letter not ASCII":  func(r *GPUReport) { r.Line = "caf\u00e9" },
		"a card not in ASCII": func(r *GPUReport) { r.Card = "\u202eL4" },
	} {
		r := whole()
		if wrong(r); TakeGPU(r) != nil {
			t.Errorf("%s: it was taken", name)
		}
	}
	for name, c := range map[string]struct{ edit, want func(r *GPUReport) }{
		"a reason":                          {func(r *GPUReport) { r.Reason = "Lost it" }, func(r *GPUReport) { r.Reason = "" }},
		"a driver":                          {func(r *GPUReport) { r.Driver = "580;rm" }, func(r *GPUReport) { r.Driver = "" }},
		"the memory":                        {func(r *GPUReport) { r.MemoryMb = new(int64(0)) }, func(r *GPUReport) { r.MemoryMb = nil }},
		"the CUDA":                          {func(r *GPUReport) { r.Cuda = new(int64(1001)) }, func(r *GPUReport) { r.Cuda = nil }},
		"a new state":                       {func(r *GPUReport) { r.State = "resting" }, func(r *GPUReport) { r.State, r.Restart = GPUUnavailable, "" }},
		"a restart of a card that is ready": {func(r *GPUReport) { r.State = GPUReady }, func(r *GPUReport) { r.State, r.Restart = GPUReady, "" }},
	} {
		got, want := whole(), whole()
		c.edit(got)
		c.want(want)
		if got = TakeGPU(got); !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n got %+v\nwant %+v", name, got, want)
		}
	}
}

// The patterns and limits are the schema's.
func TestTakeGPUHasTheSchemasPatterns(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "contracts", "schema", "stream.json"))
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Defs struct {
			GpuReport struct {
				Properties map[string]struct {
					Pattern   string `json:"pattern"`
					Maximum   int64  `json:"maximum"`
					MaxLength int    `json:"maxLength"`
				} `json:"properties"`
			} `json:"GpuReport"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	p := schema.Defs.GpuReport.Properties
	for name, got := range map[string]string{"reason": gpuReason.String(), "card": gpuCard.String(), "driver": gpuDriver.String(), "line": gpuLine.String()} {
		if got != p[name].Pattern {
			t.Errorf("%s: %s, the schema has %s", name, got, p[name].Pattern)
		}
	}
	for name, got := range map[string]int64{"count": gpuCountMax, "memoryMb": gpuMemoryMbMax, "cuda": gpuCudaMax} {
		if got != p[name].Maximum {
			t.Errorf("%s: at most %d, the schema has %d", name, got, p[name].Maximum)
		}
	}
	if p["card"].MaxLength != GpuTextMaxChars || p["line"].MaxLength != GpuLineMaxChars {
		t.Errorf("the lengths of the schema: %d and %d", p["card"].MaxLength, p["line"].MaxLength)
	}
}
