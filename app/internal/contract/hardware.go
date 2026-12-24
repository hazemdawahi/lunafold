package contract

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Hardware is what a device is made of (stream.md §7.6, D-610). A nil or empty field is not known, or there is
// none of it.
type Hardware struct {
	CPUs        *int64        `json:"cpus,omitempty"`
	CPUModel    string        `json:"cpuModel,omitempty"`
	MemoryBytes *int64        `json:"memoryBytes,omitempty"`
	DiskBytes   *int64        `json:"diskBytes,omitempty"` // of the disk that holds the linked folder
	GPUs        []HardwareGPU `json:"gpus,omitempty"`
	Xcode       bool          `json:"xcode,omitempty"`
}

// HardwareGPU is a graphics card, by its maker's own name.
type HardwareGPU struct {
	Model     string `json:"model"`
	VRAMBytes *int64 `json:"vramBytes,omitempty"`
}

// HardwareText makes a name fit for Hardware, and for a terminal: a character that does not show, a line break too, is a
// blank, blanks are joined, and it ends after HardwareTextMaxChars.
func HardwareText(s string) string {
	s = strings.Join(strings.FieldsFunc(s, func(c rune) bool {
		return c == utf8.RuneError || unicode.IsSpace(c) || unicode.In(c, unicode.Cc, unicode.Cf, unicode.Cs, unicode.Zl, unicode.Zp)
	}), " ")
	if r := []rune(s); len(r) > HardwareTextMaxChars {
		s = strings.TrimSpace(string(r[:HardwareTextMaxChars]))
	}
	return s
}
