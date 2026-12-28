package hardware

import (
	"encoding/json"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestWhichCardsAreNamed(t *testing.T) {
	const amd, intel, nvidia, gib = 0x1002, 0x8086, 0x10de, 1 << 30
	rtx := []contract.HardwareGPU{{Model: "NVIDIA GeForce RTX 4090"}}
	many := make([]found, contract.HardwareGpusMax+1)
	for i := range many {
		many[i] = found{amd, "AMD Instinct MI300X", 0, true}
	}
	for _, c := range []struct {
		name   string
		nvidia []contract.HardwareGPU
		others []found
		want   string
	}{
		{"none", nil, nil, `null`},
		{"a Radeon", nil, []found{{amd, "AMD Radeon RX 7900 XTX", 25753026560, true}}, `[{"model":"AMD Radeon RX 7900 XTX","vramBytes":25753026560}]`},
		{"4 GB as a driver says it", nil, []found{{amd, "AMD Radeon RX 6400", 4278190080, true}}, `[{"model":"AMD Radeon RX 6400","vramBytes":4278190080}]`},
		{"names without a maker", nil, []found{{amd, "Radeon RX 580 Series", 8 * gib, true}, {intel, "Arc B580", 0, true}},
			`[{"model":"AMD Radeon RX 580 Series","vramBytes":8589934592},{"model":"Intel Arc B580"}]`},
		{"no name", nil, []found{{amd, " \x00", 8 * gib, true}, {intel, "", 0, true}}, `[{"model":"AMD graphics card","vramBytes":8589934592},{"model":"Intel graphics card"}]`},
		{"the least memory", nil, []found{{amd, "a", contract.HardwareCardMinBytes, true}, {amd, "b", contract.HardwareCardMinBytes - 1, true}}, `[{"model":"AMD a","vramBytes":3221225472}]`},
		{"graphics built into a processor", nil, []found{{amd, "AMD Radeon(TM) Graphics", 2 * gib, true}, {intel, "Intel(R) UHD Graphics 770", 128 << 20, true}}, `null`},
		{"a built-in one that got more", nil, []found{{amd, "AMD Radeon(TM) 8060S Graphics", 96 * gib, true}}, `[{"model":"AMD Radeon(TM) 8060S Graphics","vramBytes":103079215104}]`},
		{"what no program can use", nil, []found{{amd, "AMD Radeon RX 7900 XTX", 24 * gib, false}}, `null`},
		{"NVIDIA's tool alone names its cards", nil, []found{{nvidia, "NVIDIA GeForce RTX 4090", 24 * gib, true}}, `null`},
		{"every other maker", nil, []found{{0x1414, "Microsoft Hyper-V Video", 8 * gib, true}, {0x15ad, "VMware SVGA 3D", 8 * gib, true}, {0x1a03, "ASPEED Graphics Family", 0, true}, {0x1af4, "Virtio GPU", 0, true}, {0, "", 8 * gib, true}}, `null`},
		{"NVIDIA's first", rtx, []found{{amd, "AMD Radeon RX 6600", 8 * gib, true}}, `[{"model":"NVIDIA GeForce RTX 4090"},{"model":"AMD Radeon RX 6600","vramBytes":8589934592}]`},
	} {
		got, err := json.Marshal(cards(c.nvidia, c.others))
		if err != nil || string(got) != c.want {
			t.Errorf("%s:\n got %s %v\nwant %s", c.name, got, err, c.want)
		}
	}
	if got := cards(nil, many); len(got) != contract.HardwareGpusMax {
		t.Errorf("%d cards, want the first %d", len(got), contract.HardwareGpusMax)
	}
}
