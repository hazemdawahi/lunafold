//go:build linux || darwin

package hardware

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The lines are those of the real lists (testdata/names).
const (
	amdList    = "/usr/share/libdrm/amdgpu.ids"
	debianList = "/usr/share/misc/pci.ids"
	fedoraList = "/usr/share/hwdata/pci.ids"
)

// device is one below /sys/bus/pci/devices, as its driver shows it.
type device struct {
	at, class, vendor, device, revision, driver string
	files                                       map[string]string // more of them
	node                                        string            // its render node in /sys, "" for none
}

// put writes a file below root.
func put(t *testing.T, root, name, text string) {
	t.Helper()
	file := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// machine makes the root of a computer: its devices, the files below /dev that are there, and the lists of names that it has.
// With /dev/kfd its kernel computes with each card that amdgpu drives.
func machine(t *testing.T, devices []device, dev []string, lists ...string) Options {
	t.Helper()
	root := t.TempDir()
	var amd []string
	for _, d := range devices {
		dir := filepath.Join("sys/bus/pci/devices", d.at)
		for name, value := range map[string]string{"class": d.class, "vendor": d.vendor, "device": d.device, "revision": d.revision} {
			put(t, root, filepath.Join(dir, name), "0x"+value+"\n")
		}
		for name, value := range d.files {
			put(t, root, filepath.Join(dir, name), value+"\n")
		}
		if d.node != "" {
			put(t, root, filepath.Join(dir, "drm", d.node, "dev"), "226:128\n")
			put(t, root, filepath.Join(dir, "drm/card0/dev"), "226:0\n")
		}
		if d.driver != "" {
			if err := os.Symlink("../../../../bus/pci/drivers/"+d.driver, filepath.Join(root, dir, "driver")); err != nil {
				t.Fatal(err)
			}
		}
		if d.driver == "amdgpu" && d.node != "" {
			amd = append(amd, d.node)
		}
	}
	for _, name := range dev {
		put(t, root, filepath.Join("dev", name), "")
	}
	if slices.Contains(dev, "kfd") {
		computes(t, root, 0, amd...)
	}
	for _, list := range lists {
		raw, err := os.ReadFile(filepath.Join("testdata/names", filepath.Base(list)))
		if err != nil {
			t.Fatal(err)
		}
		put(t, root, list, string(raw))
	}
	return Options{Root: root, limit: time.Minute}
}

// computes writes the kernel's own list of what computes: the processor, whose render node is 0, so many cards that a container
// was not given, of which it cannot read (a folder in place of the file does that), and the card of each of these render nodes.
func computes(t *testing.T, root string, closed int, nodes ...string) {
	t.Helper()
	const list = "sys/class/kfd/kfd/topology/nodes"
	if err := os.RemoveAll(filepath.Join(root, list)); err != nil {
		t.Fatal(err)
	}
	put(t, root, list+"/0/properties", "cpu_cores_count 16\nsimd_count 0\nvendor_id 0\ndrm_render_minor 0\nhive_id 0\n")
	for i := range closed {
		if err := os.MkdirAll(filepath.Join(root, list, strconv.Itoa(1+i), "properties"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for i, node := range nodes {
		put(t, root, filepath.Join(list, strconv.Itoa(1+closed+i), "properties"),
			"cpu_cores_count 0\nsimd_count 192\nvendor_id 4098\ndrm_render_minor "+strings.TrimPrefix(node, "renderD")+"\nhive_id 0\n")
	}
}

func vram(bytes string) map[string]string { return map[string]string{"mem_info_vram_total": bytes} }

func TestLinuxCards(t *testing.T) {
	bridge := device{at: "0000:00:00.0", class: "060000", vendor: "1022", device: "14d8", revision: "00"}
	raphael := device{"0000:0e:00.0", "030000", "1002", "164e", "d8", "amdgpu", vram("536870912"), "renderD129"}
	xtx := device{"0000:03:00.0", "030000", "1002", "744c", "c8", "amdgpu", vram("25753026560"), "renderD128"}
	uhd := device{"0000:00:02.0", "030000", "8086", "a780", "04", "i915", nil, "renderD128"}
	a770 := device{"0000:03:00.0", "030000", "8086", "56a0", "08", "i915", nil, "renderD129"}
	b580 := device{"0000:03:00.0", "030000", "8086", "e20b", "00", "xe", nil, "renderD128"}
	mi300x := device{"0000:83:00.0", "120000", "1002", "74a1", "00", "amdgpu", vram("206141652992"), "renderD128"}
	mi210 := func(at string, files map[string]string) device {
		return device{at, "038000", "1002", "740f", "02", "amdgpu", files, "renderD128"}
	}
	change := func(d device, f func(*device)) device { f(&d); return d }
	const xtxCard = `{"model":"AMD Radeon RX 7900 XTX","vramBytes":25753026560}`
	amd, dri := []string{"kfd", "dri/renderD128", "dri/renderD129"}, []string{"dri/renderD128", "dri/renderD129"}
	for _, c := range []struct {
		name    string
		devices []device
		dev     []string
		lists   []string
		want    string
	}{
		{"nothing", nil, nil, nil, `null`},
		{"Radeon RX 7900 XTX", []device{bridge, xtx}, amd, []string{amdList, debianList}, `[` + xtxCard + `]`},
		{"a revision that libdrm's list does not have", []device{{"0000:03:00.0", "030000", "1002", "7550", "ff", "amdgpu", vram("17095983104"), "renderD128"}}, amd,
			[]string{amdList, debianList}, `[{"model":"AMD Radeon RX 9070/9070 XT/9070 GRE","vramBytes":17095983104}]`},
		{"RX 9070 XT", []device{{"0000:03:00.0", "030000", "1002", "7550", "c0", "amdgpu", vram("17095983104"), "renderD128"}}, amd, []string{amdList}, `[{"model":"AMD Radeon RX 9070 XT","vramBytes":17095983104}]`},
		{"RX 6600", []device{{"0000:03:00.0", "030000", "1002", "73ff", "c7", "amdgpu", vram("8573157376"), "renderD128"}}, amd, []string{amdList, fedoraList}, `[{"model":"AMD Radeon RX 6600","vramBytes":8573157376}]`},
		{"no list of names", []device{xtx}, amd, nil, `[{"model":"AMD graphics card","vramBytes":25753026560}]`},
		{"Fedora's place", []device{xtx}, amd, []string{fedoraList}, `[{"model":"AMD Radeon RX 7900 XT/7900 XTX/7900 GRE/7900M","vramBytes":25753026560}]`},
		{"a device without a name in brackets", []device{{"0000:03:00.0", "038000", "1002", "7388", "01", "amdgpu", vram("34342961152"), "renderD128"}}, amd, []string{amdList, debianList}, `[{"model":"AMD graphics card","vramBytes":34342961152}]`},
		{"Ryzen with built-in graphics alone", []device{bridge, raphael}, amd, []string{amdList}, `null`},
		{"Ryzen with an extra Radeon", []device{bridge, xtx, raphael}, amd, []string{amdList}, `[` + xtxCard + `]`},
		{"Strix Halo with 96 GB for the graphics", []device{{"0000:c5:00.0", "030000", "1002", "1586", "c1", "amdgpu", vram("103079215104"), "renderD128"}}, amd, []string{amdList}, `[{"model":"AMD Radeon 8060S Graphics","vramBytes":103079215104}]`},
		{"two, the smaller one first on the bus", []device{change(xtx, func(d *device) {
			d.at, d.device, d.revision, d.files = "0000:02:00.0", "73ff", "c7", vram("8573157376")
		}), xtx, change(xtx, func(d *device) { d.at = "0000:04:00.0" })}, amd, []string{amdList},
			`[` + xtxCard + `,` + xtxCard + `,{"model":"AMD Radeon RX 6600","vramBytes":8573157376}]`},
		{"a Radeon with the old driver", []device{change(xtx, func(d *device) { d.driver = "radeon" })}, amd, []string{amdList}, `null`},
		{"a Radeon given to a virtual machine", []device{change(xtx, func(d *device) { d.driver = "vfio-pci" })}, amd, []string{amdList}, `null`},
		{"a Radeon without a driver", []device{change(xtx, func(d *device) { d.driver = "" })}, amd, []string{amdList}, `null`},
		{"the sound of a Radeon", []device{change(xtx, func(d *device) { d.class = "040300" })}, amd, []string{amdList}, `null`},
		{"Arc A770", []device{uhd, a770}, dri, []string{debianList}, `[{"model":"Intel Arc A770"}]`},
		{"Arc B580", []device{b580}, dri, []string{fedoraList}, `[{"model":"Intel Arc B580"}]`},
		{"an Arc without a list of names", []device{b580}, dri, nil, `[{"model":"Intel graphics card"}]`},
		{"an Arc without its render node", []device{b580}, []string{"kfd", "dri/renderD129", "dri/card0"}, []string{debianList}, `null`},
		{"an Intel built-in one", []device{uhd}, dri, []string{debianList}, `null`},
		{"a Radeon and an Arc", []device{b580, change(xtx, func(d *device) { d.at = "0000:09:00.0" })}, amd, []string{amdList, debianList}, `[` + xtxCard + `,{"model":"Intel Arc B580"}]`},
		{"Instinct MI300X", []device{mi300x}, amd, []string{amdList}, `[{"model":"AMD Instinct MI300X","vramBytes":206141652992}]`},
		{"Instinct MI210, which has its name itself", []device{
			mi210("0000:41:00.0", map[string]string{"product_name": "AMD Instinct MI210", "mem_info_vram_total": "68702699520"}),
			mi210("0000:42:00.0", map[string]string{"product_name": "AMD Instinct MI210"}),
			mi210("0000:43:00.0", vram("536870912")),
		}, amd, nil, `[{"model":"AMD Instinct MI210","vramBytes":68702699520},{"model":"AMD Instinct MI210"}]`},
		{"an empty name of its own", []device{change(xtx, func(d *device) { d.files = map[string]string{"product_name": "", "mem_info_vram_total": "25753026560"} })}, amd, []string{amdList}, `[` + xtxCard + `]`},
		{"a laptop with NVIDIA, whose tool is not there, and Intel", []device{uhd, {"0000:01:00.0", "030000", "10de", "2757", "a1", "nvidia", nil, "renderD129"}}, dri, []string{debianList}, `null`},
		{"a virtual machine", []device{{"0000:00:01.0", "030000", "1af4", "1050", "01", "virtio-pci", nil, "renderD128"}}, dri, []string{debianList}, `null`},
		{"a server with an ASPEED chip", []device{{"0000:03:00.0", "030000", "1a03", "2000", "41", "ast", nil, ""}}, nil, []string{debianList}, `null`},
		{"a container without the card of its host", []device{mi300x, xtx, change(b580, func(d *device) { d.at = "0000:09:00.0" })}, nil, []string{amdList, debianList}, `null`},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := text(t, onLinux(t.Context(), machine(t, c.devices, c.dev, c.lists...), 1).GPUs); got != c.want {
				t.Errorf("\n got %s\nwant %s", got, c.want)
			}
		})
	}
}

// /dev/kfd says that AMD's driver is there, and the kernel's list which of its cards compute.
func TestLinuxCardsThatDoNotCompute(t *testing.T) {
	var eight []device
	var all []string
	for i := range 8 {
		d := device{fmt.Sprintf("0000:%d3:00.0", i), "120000", "1002", "74a1", "00", "amdgpu", vram("206141652992"), fmt.Sprintf("renderD%d", 128+i)}
		eight, all = append(eight, d), append(all, d.node)
	}
	rx580 := []device{{"0000:03:00.0", "030000", "1002", "67df", "e7", "amdgpu", vram("8589934592"), "renderD128"}}
	const one = `[{"model":"AMD Instinct MI300X","vramBytes":206141652992}]`
	for _, c := range []struct {
		name    string
		devices []device
		dev     []string
		closed  int
		nodes   []string
		want    string
	}{
		{"a container that was given one of eight", eight, []string{"kfd", "dri/renderD130"}, 7, []string{"renderD130"}, one},
		{"the same one without a device cgroup, so it can read of all eight", eight, []string{"kfd", "dri/renderD130"}, 0, all, one},
		{"a container that was given the card for pictures only", rx580, []string{"dri/renderD128"}, 0, []string{"renderD128"}, `null`},
		{"a card that the kernel leaves out, such as one in a slot without PCIe atomics", rx580, []string{"kfd", "dri/renderD128"}, 0, nil, `null`},
		{"another card is in the kernel's list", rx580, []string{"kfd", "dri/renderD128", "dri/renderD129"}, 0, []string{"renderD129"}, `null`},
	} {
		t.Run(c.name, func(t *testing.T) {
			o := machine(t, c.devices, c.dev, amdList)
			computes(t, o.Root, c.closed, c.nodes...)
			if got := text(t, onLinux(t.Context(), o, 1).GPUs); got != c.want {
				t.Errorf("\n got %s\nwant %s", got, c.want)
			}
		})
	}
}

// Beside NVIDIA's cards, which its own tool lists.
func TestLinuxCardsOfTwoMakers(t *testing.T) {
	o := smi(t, "usr/bin", "echo 'NVIDIA GeForce RTX 2060, 6144'\n")
	other := machine(t, []device{{"0000:03:00.0", "030000", "1002", "744c", "c8", "amdgpu", vram("25753026560"), "renderD128"}}, []string{"kfd", "dri/renderD128"}, amdList)
	for _, dir := range []string{"sys", "dev", "usr/share"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(o.Root, dir)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(other.Root, dir), filepath.Join(o.Root, dir)); err != nil {
			t.Fatal(err)
		}
	}
	const want = `[{"model":"NVIDIA GeForce RTX 2060","vramBytes":6442450944},{"model":"AMD Radeon RX 7900 XTX","vramBytes":25753026560}]`
	if got := text(t, onLinux(t.Context(), o, 1).GPUs); got != want {
		t.Errorf("\n got %s\nwant %s", got, want)
	}
}

func TestNamesOfCards(t *testing.T) {
	o := Options{Root: t.TempDir()}
	put(t, o.Root, amdList, "# 744C,\tC8,\tnot this one\n\n1.0.0\n744C,\tCC,\tAMD Radeon RX 7900 XT\n\t1002,\t0E3B,\tthe card of one board\n"+
		"  744c , c8 ,  AMD Radeon RX 7900 XTX, new \r\n744C,\tC8,\ta second line\n7550,\tC0,\n7590\n73FF,\tC7")
	put(t, o.Root, debianList, "#\t744c  not this one [no]\n10de  NVIDIA Corporation\n\t744c  Another maker [no]\n1002  Advanced Micro Devices, Inc. [AMD/ATI]\n"+
		"\t7388  Arcturus GL-XL\n\t\t1002 0c34  A board [no]\n\t73bf  Navi 21 [Radeon RX 6800/6800 XT / 6900 XT]\n\t\t1002 744c  A board [no]\n\t\t744c 0001  A board [no]\n"+
		"\t744C  Navi 31 [Radeon RX 7900 XT]  \n\t3e70  RV380 [Radeon X600] (Secondary)\n\t7550  Navi 48 [RX 90\n8086  Intel Corporation\n\t56a0  DG2 [Arc A770]\n\t73ff  Another maker [no]\nC 03  Display controller\n\t56a5  A class [no]\n\te20b")
	for _, c := range []struct{ got, want string }{
		{o.amdName("744c", "c8"), "AMD Radeon RX 7900 XTX, new"},
		{o.amdName("744c", "cc"), "AMD Radeon RX 7900 XT"},
		{o.amdName("744c", "00"), ""},
		{o.amdName("7550", "c0"), ""},
		{o.amdName("73ff", "c7"), ""},
		{o.amdName("", ""), ""},
		{o.pciName("1002", "744c"), "Radeon RX 7900 XT"},
		{o.pciName("1002", "73bf"), "Radeon RX 6800/6800 XT / 6900 XT"},
		{o.pciName("1002", "3e70"), "Radeon X600"},
		{o.pciName("1002", "7388"), ""},
		{o.pciName("1002", "7550"), ""},
		{o.pciName("1002", "73ff"), ""},
		{o.pciName("8086", "56a0"), "Arc A770"},
		{o.pciName("8086", "56a5"), ""},
		{o.pciName("8086", "e20b"), ""},
		{o.pciName("8086", ""), ""},
		{Options{Root: t.TempDir()}.pciName("8086", "56a0"), ""},
	} {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
}

// A card whose driver is stuck: a read that never ends costs its own list and nothing else.
func TestLinuxCardThatHangs(t *testing.T) {
	o := smi(t, "usr/bin", "echo 'NVIDIA L4, 23034'\n")
	block := make(chan struct{})
	defer close(block)
	// The limit is nvidia-smi's too, and a busy computer needs a while for a script.
	o.limit = 5 * time.Second
	began := time.Now()
	got := text(t, o.gpus(t.Context(), func() []found { <-block; return nil }))
	if want := `[{"model":"NVIDIA L4","vramBytes":24152899584}]`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	if took := time.Since(began); took > 4*o.limit {
		t.Errorf("it took %s", took)
	}
	ctx, end := context.WithCancel(t.Context())
	end()
	if got := o.gpus(ctx, func() []found { <-block; return nil }); got != nil {
		t.Errorf("after the end: %v", got)
	}
}

// And a tool that hangs costs only NVIDIA's cards.
func TestNvidiaThatHangsBesideAnotherCard(t *testing.T) {
	o := smi(t, "usr/bin", "sleep 600\n")
	o.limit = time.Second
	got := o.gpus(t.Context(), func() []found { return []found{{0x1002, "AMD Radeon RX 6600", 8 << 30, true}} })
	if want := `[{"model":"AMD Radeon RX 6600","vramBytes":8589934592}]`; text(t, got) != want {
		t.Errorf("got %s, want %s", text(t, got), want)
	}
}
