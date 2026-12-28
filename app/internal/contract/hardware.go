package contract

import (
	"slices"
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

// HardwareGPU is a graphics card from NVIDIA, AMD or Intel, by its maker's own name (D-1165).
type HardwareGPU struct {
	Model     string `json:"model"`
	VRAMBytes *int64 `json:"vramBytes,omitempty"`
}

// GPUReport is how far the setup of a server's graphics card is (stream.md §7.6, machine.md §7.11).
type GPUReport struct {
	State    GPUState `json:"state"`
	Reason   string   `json:"reason,omitempty"`
	Maker    string   `json:"maker"` // "nvidia" or "amd"
	Card     string   `json:"card"`
	Count    int64    `json:"count"`
	MemoryMb *int64   `json:"memoryMb,omitempty"` // of the first card, in MiB
	Driver   string   `json:"driver,omitempty"`
	Cuda     *int64   `json:"cuda,omitempty"` // the newest major version that the driver runs
	Line     string   `json:"line"`           // for the owner
	// Restart is GPURestartNow or GPURestartOwner, and only there with GPURestart.
	Restart string `json:"restart,omitempty"`
	At      int64  `json:"at"` // since when it is so, in Unix milliseconds
}

// GPUState is the state in a GPUReport; a reader takes one that it does not know as GPUUnavailable.
type GPUState string

// The states of a GPUReport, and who may restart the server for its driver.
const (
	GPUSettingUp   GPUState = "setting_up"
	GPURestarting  GPUState = "restarting"
	GPUReady       GPUState = "ready"
	GPURestart     GPUState = "restart"
	GPUUnavailable GPUState = "unavailable"
	GPUOff         GPUState = "off"

	GPURestartNow   = "now"
	GPURestartOwner = "owner"
)

// cardMarks are what a maker writes behind its names.
var cardMarks = strings.NewReplacer("(R)", " ", "(r)", " ", "(TM)", " ", "(tm)", " ", "®", " ", "™", " ")

// CardName is the short name of a graphics card (stream.md §7.6, D-1166), with its maker or, where the rest says enough,
// without. Its twin is cardName in router/web/src/state/machineFacts.ts, and contracts/card-names.json tests both.
func CardName(model string, maker bool) string {
	words := strings.Fields(cardMarks.Replace(model))
	if last := len(words) - 1; last > 0 && strings.EqualFold(words[last], "Graphics") && strings.ContainsAny(strings.Join(words[:last], ""), "0123456789") {
		words = words[:last]
	}
	is := func(i int, names ...string) bool {
		return slices.ContainsFunc(names, func(name string) bool { return i < len(words) && strings.EqualFold(words[i], name) })
	}
	first := 0 // the word behind the maker
	if is(0, "NVIDIA", "AMD", "Intel") {
		first = 1
	}
	if is(first, "GeForce") && len(words) > first+1 {
		words = slices.Delete(words, first, first+1)
	}
	if !maker && first == 1 && len(words) > 1 && !is(1, "Graphics", "GPU") {
		words = words[1:]
	}
	return strings.Join(words, " ")
}

// HardwareText makes a name fit for Hardware.
func HardwareText(s string) string { return OneLine(s, HardwareTextMaxChars) }

// OneLine makes the words of a strange program fit for one line, also of a terminal: a character that does not show, a line
// break too, is a blank, blanks are joined, and it ends after most characters.
func OneLine(s string, most int) string {
	s = strings.Join(strings.FieldsFunc(s, func(c rune) bool {
		return c == utf8.RuneError || unicode.IsSpace(c) || unicode.In(c, unicode.Cc, unicode.Cf, unicode.Cs, unicode.Zl, unicode.Zp)
	}), " ")
	if r := []rune(s); len(r) > most {
		s = strings.TrimSpace(string(r[:most]))
	}
	return s
}
