package contract

import (
	"encoding/json"
	"os"
	"path/filepath"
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

// The table is also the one of the web app's test (router/web/test/machineFacts.test.ts).
func TestCardName(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(contractsDir, "card-names.json"))
	if err != nil {
		t.Fatal(err)
	}
	var table struct{ Names [][3]string }
	if err := json.Unmarshal(raw, &table); err != nil || len(table.Names) == 0 {
		t.Fatalf("%d names: %v", len(table.Names), err)
	}
	for _, c := range table.Names {
		if with, without := CardName(c[0], true), CardName(c[0], false); with != c[1] || without != c[2] {
			t.Errorf("%q: %q and %q, want %q and %q", c[0], with, without, c[1], c[2])
		}
		if again := CardName(CardName(c[0], true), true); again != c[1] {
			t.Errorf("the short name of %q gets shorter: %q", c[1], again)
		}
	}
}
