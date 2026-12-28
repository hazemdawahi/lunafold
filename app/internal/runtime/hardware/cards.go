package hardware

import (
	"cmp"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// found is a graphics adapter as the system lists it, of any maker.
type found struct {
	maker  uint16 // its PCI vendor
	model  string // the system's own name, "" when it has none
	memory uint64 // its own, in bytes; 0: the system does not say
	usable bool   // a program on this device can compute on it now
}

// makers are those whose cards are named here. NVIDIA's own tool names its cards, and what it leaves out does not work.
var makers = map[uint16]string{0x1002: "AMD", 0x8086: "Intel"}

// cards is the list of a device (stream.md §7.6, D-1165): what nvidia-smi listed, then each adapter that counts.
func cards(nvidia []contract.HardwareGPU, others []found) []contract.HardwareGPU {
	list := nvidia
	for _, f := range others {
		maker := makers[f.maker]
		if maker == "" || !f.usable || f.memory > 0 && f.memory < contract.HardwareCardMinBytes {
			continue
		}
		list = card(list, maker, cmp.Or(contract.HardwareText(f.model), "graphics card"), f.memory)
	}
	return list
}
