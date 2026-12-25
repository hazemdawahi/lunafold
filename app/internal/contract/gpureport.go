package contract

import "regexp"

// The patterns of GpuReport in contracts/schema/stream.json. Each has only printable ASCII, so nothing in a report can
// start a line or steer a terminal.
var (
	gpuReason = regexp.MustCompile(`^[a-z][a-z_]{0,39}$`)
	gpuCard   = regexp.MustCompile(`^[A-Za-z0-9 ._()/+:-]+$`)
	gpuDriver = regexp.MustCompile(`^[0-9][0-9A-Za-z.-]{0,31}$`)
	gpuLine   = regexp.MustCompile(`^[ -~]+$`)
)

// The largest numbers of a GPUReport in the schema.
const (
	gpuCountMax    = 1024
	gpuMemoryMbMax = 1 << 30
	gpuCudaMax     = 1000
)

// TakeGPU is what is right in a report from outside, by the router's rule (files-api.md §12): a wrong optional field is
// left out, with a wrong required one there is no report, and a state that this version does not know is GPUUnavailable.
func TakeGPU(r *GPUReport) *GPUReport {
	if r == nil || r.State == "" || r.Maker != "nvidia" && r.Maker != "amd" || len(r.Card) > GpuTextMaxChars || !gpuCard.MatchString(r.Card) ||
		r.Count < 1 || r.Count > gpuCountMax || len(r.Line) > GpuLineMaxChars || !gpuLine.MatchString(r.Line) || r.At < 0 {
		return nil
	}
	c := *r
	switch c.State {
	case GPURestart:
		if c.Restart != GPURestartNow && c.Restart != GPURestartOwner {
			return nil
		}
	case GPUSettingUp, GPURestarting, GPUReady, GPUUnavailable, GPUOff:
		c.Restart = ""
	default:
		c.State, c.Restart = GPUUnavailable, ""
	}
	if !gpuReason.MatchString(c.Reason) {
		c.Reason = ""
	}
	if !gpuDriver.MatchString(c.Driver) {
		c.Driver = ""
	}
	if n := c.MemoryMb; n != nil && (*n < 1 || *n > gpuMemoryMbMax) {
		c.MemoryMb = nil
	}
	if n := c.Cuda; n != nil && (*n < 1 || *n > gpuCudaMax) {
		c.Cuda = nil
	}
	return &c
}
