package hardware

// adapter is what Windows' display kernel says of one graphics adapter (d3dkmthk.h, D-1167).
type adapter struct {
	kind   uint32 // the bits of D3DKMT_ADAPTERTYPE
	maker  uint32 // its PCI vendor
	name   string
	memory uint64 // its own, in bytes
}

const (
	kindRenders  = 1 << 0
	kindSoftware = 1 << 2 // Windows draws with the processor
	kindIndirect = 1 << 6 // a display over USB, the network or a program, which another adapter draws for
)

// found is the adapter for the list. Only its own memory tells a real card from one that is built into the processor.
func (a adapter) found() found {
	f := found{model: a.name, memory: a.memory, usable: a.memory > 0 && a.kind&(kindRenders|kindSoftware|kindIndirect) == kindRenders}
	if a.maker <= 0xffff {
		f.maker = uint16(a.maker)
	}
	return f
}
