package datalink

import (
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// cards gives this computer the networks of a test.
func cards(t *testing.T, nets ...string) {
	was := subnets
	t.Cleanup(func() { subnets = was })
	subnets = func() (all []netip.Prefix) {
		for _, n := range nets {
			all = append(all, netip.MustParsePrefix(n))
		}
		return all
	}
}

func TestOwnNetwork(t *testing.T) {
	cards(t, "192.168.1.0/24", "10.0.0.0/20", "169.254.0.0/16", "fd12:3456::/64", "fe80::/64", "2001:db8:7::/64")
	for host, want := range map[string]bool{
		"192.168.1.20": true, "10.0.0.5": true, "169.254.7.7": true, "fd12:3456::1": true, "fe80::1": true, "fe80::1%en0": true, "::ffff:192.168.1.20": true,
		"2001:db8:7::9": true, // a neighbour with an address of the internet
		"gpu-box.local": true, "GPU-Box.LOCAL": true, "gpu-box.local.": true,
		"203.0.113.7": false, "2001:db8::1": false, "gpu-box": false, "local": false, ".local": false, "gpu-box.example.com": false, "a.local.example.com": false,
		"gpu.corp.local":    false, // the domain of a company
		"127.0.0.1":         false, // the end of a tunnel to anywhere
		"100.101.102.103":   false, // Tailscale, to anywhere
		"fd7a:115c:a1e0::1": false, // too
		"192.168.2.20":      false, // the network of another house, or one behind a VPN
		"172.16.4.4":        false, // too
		"10.147.17.23":      false,
		"":                  false,
	} {
		if got := OwnNetwork(host); got != want {
			t.Errorf("OwnNetwork(%q) = %v", host, got)
		}
	}
	cards(t)
	if OwnNetwork("192.168.1.20") {
		t.Error("a private address is in the own network of a computer without a network")
	}
}

// What the cards of this very computer say: never its own address, nor the card of a VPN.
func TestSubnets(t *testing.T) {
	for _, n := range subnets() {
		if !n.IsValid() || n.Addr().IsLoopback() || n.Bits() == 0 {
			t.Errorf("%v is a network of this computer", n)
		}
	}
	for name, want := range map[string]bool{"en0": false, "eth0": false, "wlp3s0": false, "bridge100": false, "enp0s31f6": false,
		"utun4": true, "tun0": true, "tap0": true, "wg0": true, "ztabcdef12": true, "feth1234": true, "tailscale0": true} {
		if isTunnel(name) != want {
			t.Errorf("%s: a tunnel is %v", name, !want)
		}
	}
}

func TestLinks(t *testing.T) {
	cards(t, "192.168.1.0/24")
	dir := t.TempDir()
	if links, err := Links(filepath.Join(dir, "nowhere")); err != nil || links != nil {
		t.Errorf("no folder: %v, %v", links, err)
	}
	const a, b = "dev_01jzx5k8q2w3e4r5t6y7v8b9m1", "dev_01jzx5k8q2w3e4r5t6y7v8b9m2"
	for name, host := range map[string]string{a: "192.168.1.20", b: "gpu.example.com", "new-" + a: "192.168.1.21", "notes": "192.168.1.22"} {
		os.MkdirAll(filepath.Join(dir, name), 0o700)
		os.WriteFile(filepath.Join(dir, name, configFile), []byte("Host data\n  HostName "+host+"\n  Port 22\n  User luna\n  HostKeyAlias "+name+"\n"), 0o600)
	}
	os.MkdirAll(filepath.Join(dir, "dev_01jzx5k8q2w3e4r5t6y7v8b9m3"), 0o700) // without its config, it leads nowhere
	want := []contract.DataReach{{DeviceID: a, OwnNetwork: true}, {DeviceID: b}}
	if links, err := Links(dir); err != nil || !slices.Equal(links, want) {
		t.Errorf("%v, %v", links, err)
	}
	os.WriteFile(filepath.Join(dir, a, "refused"), nil, 0o600) // as the data pipe leaves it
	if links, err := Links(dir); err != nil || !slices.Equal(links, want[1:]) {
		t.Errorf("with a key that is refused: %v, %v", links, err)
	}
}

// ssh's own answer, from a configuration of the test: -F keeps the owner's out.
func TestSSHAddress(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("needs ssh")
	}
	config := filepath.Join(t.TempDir(), "config")
	text := `Host box
  HostName gpu.example.com
  Port 2222
  User ubuntu
Host behind
  ProxyJump box
Host program
  ProxyCommand nc %h %p
Host none
  ProxyJump none
  ProxyCommand none
Host *
  User luna
`
	if err := os.WriteFile(config, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	for target, want := range map[string]Address{
		"box":             {"gpu.example.com", 2222, "ubuntu", true},
		"root@box":        {"gpu.example.com", 2222, "root", true},
		"203.0.113.7":     {"203.0.113.7", 22, "luna", true},
		"behind":          {"behind", 22, "luna", false},
		"program":         {"program", 22, "luna", false},
		"none":            {"none", 22, "luna", true},
		"ssh://a@box:922": {"gpu.example.com", 922, "a", true},
	} {
		out, err := exec.Command("ssh", "-G", "-F", config, "--", target).Output()
		if got := SSHAddress(string(out)); err != nil || got != want {
			t.Errorf("%s: %+v, %v, want %+v", target, got, err, want)
		}
	}
}
