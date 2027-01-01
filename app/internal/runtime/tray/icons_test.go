package tray

import (
	"bytes"
	"encoding/binary"
	"flag"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
)

// go test ./internal/runtime/tray -run TestIconsAreDrawnHere -draw icons writes the icons again.
// -preview <file.png> shows all of them on a light and a dark bar.
var (
	draw    = flag.String("draw", "", "write the icons into this folder")
	preview = flag.String("preview", "", "write a picture of all icons to this file")
)

// iconSizes: the tray takes 16 to 32 pixels, for screens from 100 to 200 %. systray loads the size of a desktop icon, 32
// to 64, and Windows makes it half as large.
var iconSizes = []int{16, 20, 24, 32, 40, 48, 64}

// The icons are docs/brand/lunafold-mark.svg made for few pixels: a flat folder on the same square of 64 units, whose
// edges are on multiples of 4, so they are sharp at 16 pixels. Each state differs in its shape too, not only in its color.
var (
	violet = color.NRGBA{0x76, 0x57, 0xe4, 0xff}
	gray   = color.NRGBA{0x80, 0x80, 0x80, 0xff}
	gold   = color.NRGBA{0xf8, 0xcf, 0x6a, 0xff}
	white  = color.NRGBA{0xff, 0xff, 0xff, 0xff}
	none   = color.NRGBA{}
)

// point is a place on the square, in units of 1/u of its 64 units. All of it is whole numbers, so every processor draws
// the same bytes.
type point struct{ x, y, u int }

func (p point) in(x0, y0, x1, y1 int) bool {
	return p.x >= x0*p.u && p.x < x1*p.u && p.y >= y0*p.u && p.y < y1*p.u
}

func (p point) near(x, y, r int) bool {
	dx, dy, r := p.x-x*p.u, p.y-y*p.u, r*p.u
	return dx*dx+dy*dy <= r*r
}

// folder is the outline, d units further in, with corners of 4 units.
func (p point) folder(d int) bool {
	if p.in(4+d, 8+d, 28-d, 24) {
		return p.in(8+d, 8+d, 24-d, 24) || p.in(4+d, 12+d, 28-d, 24) || p.near(8+d, 12+d, 4) || p.near(24-d, 12+d, 4)
	}
	x0, y0, x1, y1 := 4+d, 16+d, 60-d, 56-d
	return p.in(x0+4, y0, x1-4, y1) || p.in(x0, y0+4, x1, y1-4) || p.near(x0+4, y0+4, 4) || p.near(x1-4, y0+4, 4) ||
		p.near(x0+4, y1-4, 4) || p.near(x1-4, y1-4, 4)
}

// arrow points up, 20 units wide and 28 high, with its left edge at x. down turns it.
func (p point) arrow(x int, down bool) bool {
	if down {
		p.y = 72*p.u - p.y
	}
	if p.in(x+6, 32, x+14, 50) {
		return true
	}
	side := p.x - (x+10)*p.u
	if side < 0 {
		side = -side
	}
	return p.y >= 22*p.u && p.y < 34*p.u && side*12 <= (p.y-22*p.u)*10
}

// at is the color of one point of an icon.
func at(name string, p point) color.NRGBA {
	if !p.folder(0) {
		return none
	}
	switch name {
	case "connected":
		if p.near(33, 37, 15) && !p.near(40, 31, 12) {
			return gold
		}
	case "syncing":
		if p.arrow(10, false) || p.arrow(34, true) {
			return white
		}
	case "paused":
		if p.in(20, 24, 28, 48) || p.in(36, 24, 44, 48) {
			return white
		}
	case "offline": // struck through from the lower left to the upper right
		if d := p.x + p.y - 68*p.u; d > -8*p.u && d < 8*p.u {
			return none
		}
		return gray
	case "stopped": // empty
		if p.folder(8) {
			return none
		}
		return gray
	}
	return violet
}

func drawIcon(name string, size int) *image.NRGBA {
	const fine = 8 // points across one pixel
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := range size {
		for x := range size {
			var r, g, b, n int
			for i := range fine * fine {
				c := at(name, point{(2*(x*fine+i%fine) + 1) * 64, (2*(y*fine+i/fine) + 1) * 64, 2 * fine * size})
				if c.A != 0 {
					r, g, b, n = r+int(c.R), g+int(c.G), b+int(c.B), n+1
				}
			}
			if n > 0 {
				img.SetNRGBA(x, y, color.NRGBA{uint8(r / n), uint8(g / n), uint8(b / n), uint8(n * 255 / (fine * fine))})
			}
		}
	}
	return img
}

// ico is a Windows icon with one bitmap of 32 bits a pixel for each size.
// https://learn.microsoft.com/en-us/previous-versions/ms997538(v=msdn.10)
func ico(name string) []byte {
	le := binary.LittleEndian
	head := le.AppendUint16(le.AppendUint16([]byte{0, 0}, 1), uint16(len(iconSizes)))
	var body []byte
	for _, size := range iconSizes {
		img := drawIcon(name, size)
		bits := le.AppendUint32(nil, 40) // BITMAPINFOHEADER
		bits = le.AppendUint32(bits, uint32(size))
		bits = le.AppendUint32(bits, uint32(2*size)) // the colors, then the mask
		bits = le.AppendUint16(bits, 1)
		bits = le.AppendUint16(bits, 32)
		bits = append(bits, make([]byte, 24)...)
		row := (size + 31) / 32 * 4
		mask := make([]byte, row*size) // for what cannot read alpha
		for y := range size {
			for x := range size { // from the bottom up
				c := img.NRGBAAt(x, size-1-y)
				bits = append(bits, c.B, c.G, c.R, c.A)
				if c.A < 128 {
					mask[y*row+x/8] |= 0x80 >> (x % 8)
				}
			}
		}
		bits = append(bits, mask...)
		head = append(head, byte(size), byte(size), 0, 0, 1, 0, 32, 0)
		head = le.AppendUint32(head, uint32(len(bits)))
		head = le.AppendUint32(head, uint32(6+16*len(iconSizes)+len(body)))
		body = append(body, bits...)
	}
	return append(head, body...)
}

func TestIconsAreDrawnHere(t *testing.T) {
	for _, name := range iconNames {
		want := ico(name)
		if *draw != "" {
			if err := os.WriteFile(filepath.Join(*draw, name+".ico"), want, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if have, err := os.ReadFile(filepath.Join("icons", name+".ico")); err != nil || !bytes.Equal(have, want) {
			t.Errorf("icons/%s.ico is not what this file draws (%v): go test ./internal/runtime/tray -run TestIconsAreDrawnHere -draw icons", name, err)
		}
	}
	files, err := filepath.Glob("icons/*")
	if err != nil || len(files) != len(iconNames) {
		t.Errorf("%v, %v for %v", files, err, iconNames)
	}
	if *preview != "" {
		writePreview(t, *preview)
	}
}

// bars are the taskbars of Windows 11.
var bars = []color.NRGBA{{0xf3, 0xf3, 0xf3, 0xff}, {0x20, 0x20, 0x20, 0xff}}

func over(c, bar color.NRGBA) color.NRGBA {
	mix := func(a, b uint8) uint8 { return uint8((int(a)*int(c.A) + int(b)*(255-int(c.A))) / 255) }
	return color.NRGBA{mix(c.R, bar.R), mix(c.G, bar.G), mix(c.B, bar.B), 0xff}
}

// writePreview shows each icon at 16, 24 and 32 pixels, and 16 made eight times as large.
func writePreview(t *testing.T, file string) {
	img := image.NewNRGBA(image.Rect(0, 0, 240*len(iconNames), 160*len(bars)))
	for row, bar := range bars {
		for y := range 160 {
			for x := range img.Rect.Dx() {
				img.SetNRGBA(x, row*160+y, bar)
			}
		}
		for col, name := range iconNames {
			put := func(size, times, left, top int) {
				icon := drawIcon(name, size)
				for y := range size * times {
					for x := range size * times {
						img.SetNRGBA(col*240+left+x, row*160+top+y, over(icon.NRGBAAt(x/times, y/times), bar))
					}
				}
			}
			put(16, 8, 16, 16)
			put(16, 1, 168, 16)
			put(24, 1, 168, 48)
			put(32, 1, 168, 88)
		}
	}
	out, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	if err := png.Encode(out, img); err != nil {
		t.Fatal(err)
	}
}

// contrast is that of WCAG 2: 3 is the least for a sign.
func contrast(a, b color.NRGBA) float64 {
	light := func(c color.NRGBA) float64 {
		line := func(v uint8) float64 {
			f := float64(v) / 255
			if f <= 0.04045 {
				return f / 12.92
			}
			return math.Pow((f+0.055)/1.055, 2.4)
		}
		return 0.2126*line(c.R) + 0.7152*line(c.G) + 0.0722*line(c.B) + 0.05
	}
	la, lb := light(a), light(b)
	return max(la, lb) / min(la, lb)
}

func TestIconsCanBeRead(t *testing.T) {
	for _, bar := range bars {
		for _, c := range []color.NRGBA{violet, gray} {
			if r := contrast(c, bar); r < 3 {
				t.Errorf("%v on the bar %v: %.2f", c, bar, r)
			}
		}
	}
	for _, c := range []color.NRGBA{gold, white} {
		if r := contrast(c, violet); r < 3 {
			t.Errorf("%v on the folder: %.2f", c, r)
		}
	}
	// Without color, on both bars, any two of them differ clearly in at least 16 of the 256 pixels.
	for i, a := range iconNames {
		for _, b := range iconNames[:i] {
			for _, bar := range bars {
				ia, ib, differ := drawIcon(a, 16), drawIcon(b, 16), 0
				for y := range 16 {
					for x := range 16 {
						if contrast(over(ia.NRGBAAt(x, y), bar), over(ib.NRGBAAt(x, y), bar)) >= 2 {
							differ++
						}
					}
				}
				if differ < 16 {
					t.Errorf("%s and %s differ in %d pixels on %v", a, b, differ, bar)
				}
			}
		}
	}
}

func TestIconAndTooltip(t *testing.T) {
	status := func(connected bool, states ...contract.SyncState) Menu {
		st := contract.DaemonStatus{Router: contract.DaemonRouterStatus{Connected: connected}}
		for _, s := range states {
			st.Spaces = append(st.Spaces, contract.DaemonSpaceStatus{SpaceID: "spc_a", Path: `C:\dev`, State: s,
				LastError: map[contract.SyncState]*contract.ErrorBody{contract.SyncError: {Code: contract.CodeInsufficientStorage}}[s]})
		}
		return MenuFor(&st, nil)
	}
	for _, c := range []struct {
		m          Menu
		icon, text string
	}{
		{MenuFor(nil, control.ErrDaemonDown), "stopped", "Lunafold\nLunafold is not running\nTo start it, type: lunafold daemon start"},
		{MenuFor(nil, os.ErrDeadlineExceeded), "stopped", "Lunafold\nLunafold does not answer\nIt tries again. To see why, type: lunafold doctor"},
		{status(true), "connected", "Lunafold\nConnected"},
		{status(true, contract.SyncSyncing), "syncing", "Lunafold (syncing)\nConnected"},
		{status(true, contract.SyncPaused, contract.SyncSyncing), "syncing", "Lunafold (syncing)\nConnected\nC:\\dev is paused."},
		{status(true, contract.SyncPaused), "paused", "Lunafold (paused)\nConnected\nPaused."},
		{status(true, contract.SyncError), "connected", "Lunafold\nConnected\nSyncing stopped: your hub is full."},
		{status(false, contract.SyncPaused), "offline", "Lunafold\nNot connected\nPaused."},
		{status(false, contract.SyncSyncing), "offline", "Lunafold\nNot connected"},
	} {
		if icon, text := iconName(c.m), tooltip(c.m); icon != c.icon || text != c.text {
			t.Errorf("%+v: %s, %q", c.m, icon, text)
		}
	}
	exact := Menu{CanAct: true, Status: strings.Repeat("a", maxTooltip-len("Lunafold\n"))}
	if s := tooltip(exact); s != "Lunafold\n"+exact.Status {
		t.Errorf("cut without need: %q", s)
	}
	for _, long := range []string{strings.Repeat("ü🌙", 90), "a" + strings.Repeat("ü🌙", 90), exact.Status + "a"} {
		s := tooltip(Menu{CanAct: true, Status: long})
		if n := len(utf16.Encode([]rune(s))); n > maxTooltip || n < maxTooltip-1 || !strings.HasSuffix(s, "…") || strings.Contains(s, "\ufffd") {
			t.Errorf("%d characters: %q", n, s)
		}
	}
}
