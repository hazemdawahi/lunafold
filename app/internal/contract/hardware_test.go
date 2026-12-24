package contract

import (
	"strings"
	"testing"
)

func TestHardwareText(t *testing.T) {
	for in, want := range map[string]string{
		"NVIDIA GeForce RTX 4090":         "NVIDIA GeForce RTX 4090",
		"  Intel(R)\tXeon(R)   CPU \n":    "Intel(R) Xeon(R) CPU",
		"a\x1b[31mb\r\nc":                 "a [31mb c",
		"gpu\u202eevil\u2028x\u200by":     "gpu evil x y",
		"bad\xffbytes":                    "bad bytes",
		"处理器 9":                           "处理器 9",
		"\x00\u2066":                      "",
		strings.Repeat("处", 200):          strings.Repeat("处", 64),
		strings.Repeat("a", 63) + " tail": strings.Repeat("a", 63),
	} {
		if got := HardwareText(in); got != want {
			t.Errorf("HardwareText(%q) = %q, want %q", in, got, want)
		}
	}
}
