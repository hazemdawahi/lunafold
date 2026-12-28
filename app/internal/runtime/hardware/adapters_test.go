package hardware

import (
	"encoding/json"
	"testing"
)

func TestAdaptersOfWindows(t *testing.T) {
	const gib, renders, shows, first = 1 << 30, kindRenders, 1 << 1, 1 << 3
	for _, c := range []struct {
		name string
		list []adapter
		want string
	}{
		{"none", nil, `null`},
		{"Radeon RX 7900 XTX with the graphics of its Ryzen", []adapter{
			{renders | shows | first, 0x1002, "AMD Radeon RX 7900 XTX", 25753026560},
			{renders | shows, 0x1002, "AMD Radeon(TM) Graphics", 512 << 20},
			{renders | kindSoftware, 0x1414, "Microsoft Basic Render Driver", 0},
		}, `[{"model":"AMD Radeon RX 7900 XTX","vramBytes":25753026560}]`},
		{"Arc A770, whose registry says 2 GB", []adapter{{renders | shows, 0x8086, "Intel(R) Arc(TM) A770 Graphics", 16 * gib}}, `[{"model":"Intel(R) Arc(TM) A770 Graphics","vramBytes":17179869184}]`},
		{"an Intel built-in one", []adapter{{renders | shows, 0x8086, "Intel(R) UHD Graphics 770", 128 << 20}}, `null`},
		{"a card that only computes", []adapter{{renders | 1<<11, 0x1002, "AMD Radeon Pro V520", 8573157376}}, `[{"model":"AMD Radeon Pro V520","vramBytes":8573157376}]`},
		{"memory that Windows does not say", []adapter{{renders | shows, 0x1002, "AMD Radeon RX 6600", 0}}, `null`},
		{"a kind that Windows does not say", []adapter{{0, 0x1002, "AMD Radeon RX 6600", 8 * gib}}, `null`},
		{"an adapter that only shows", []adapter{{shows, 0x1002, "AMD Radeon RX 6600", 8 * gib}}, `null`},
		{"software", []adapter{{renders | kindSoftware, 0x1002, "AMD Radeon RX 6600", 8 * gib}}, `null`},
		{"an indirect display", []adapter{{renders | shows | kindIndirect, 0x1002, "AMD Radeon RX 6600", 8 * gib}}, `null`},
		{"no name", []adapter{{renders, 0x1002, "", 8 * gib}}, `[{"model":"AMD graphics card","vramBytes":8589934592}]`},
		{"NVIDIA, whose tool says it", []adapter{{renders | shows, 0x10de, "NVIDIA GeForce RTX 4090", 24 * gib}}, `null`},
		{"Hyper-V", []adapter{{shows, 0x1414, "Microsoft Hyper-V Video", 0}, {renders | kindSoftware, 0x1414, "Microsoft Basic Render Driver", 0}}, `null`},
		{"VMware", []adapter{{renders | shows, 0x15ad, "VMware SVGA 3D", 8 * gib}}, `null`},
		{"a number that no PCI maker has", []adapter{{renders, 0xffffffff, "a", 8 * gib}, {renders, 0x11002, "b", 8 * gib}}, `null`},
	} {
		var list []found
		for _, a := range c.list {
			list = append(list, a.found())
		}
		got, err := json.Marshal(cards(nil, list))
		if err != nil || string(got) != c.want {
			t.Errorf("%s:\n got %s %v\nwant %s", c.name, got, err, c.want)
		}
	}
}
