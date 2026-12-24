//go:build !windows

package datapipe

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const (
	aHostKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIEb3Zm9yIGEgdGVzdCwgbm90IGEgcmVhbCBob3N0IGtleQ== root@gpu-box"
	aMachine = "dev_01m9zm4tq2c7x1v0k8s3a6dpwn"
	aLaptop  = "dev_01m9zm4tq2c7x1v0k8s3a6dpwm"
)

// data.md §6.2: the whole text of what ssh reads, with a folder that has a space and a percent sign in its name.
func TestSSHConfig(t *testing.T) {
	want := `Host data
  HostName gpu-box.example.com
  Port 2222
  User ubuntu
  HostKeyAlias dev_01m9zm4tq2c7x1v0k8s3a6dpwn
  IdentityFile "/Users/a b/100%%/data/key"
  IdentitiesOnly yes
  IdentityAgent none
  UserKnownHostsFile "/Users/a b/100%%/data/known_hosts"
  GlobalKnownHostsFile /dev/null
  StrictHostKeyChecking yes
  UpdateHostKeys no
  BatchMode yes
  PreferredAuthentications publickey
  RequestTTY no
  ConnectTimeout 15
  Ciphers ^aes128-gcm@openssh.com
  LogLevel ERROR
`
	if got := sshConfig("/Users/a b/100%/data", aMachine, Address{Host: "gpu-box.example.com", Port: 2222, User: "ubuntu"}); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// data.md §6.1, §6.2: the key, who may read it, the host's keys under the machine's id, and the line for the host.
func TestNewHost(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "secrets", "data 100%", aMachine)
	a := Address{Host: "10.0.0.7", Port: 22, User: "root"}
	h, err := NewHost(context.Background(), dir, aMachine, a, []string{aHostKey + "\n", "ecdsa-sha2-nistp256 AAAAE2VjZHNh"})
	if err != nil {
		t.Fatal(err)
	}
	for name, mode := range map[string]os.FileMode{".": 0o700 | os.ModeDir, "key": 0o600, "known_hosts": 0o600, "config": 0o600} {
		if st, err := os.Lstat(filepath.Join(dir, name)); err != nil || st.Mode() != mode {
			t.Errorf("%s: %v, %v; want %v", name, st.Mode(), err, mode)
		}
	}
	key := readFile(t, dir, "key")
	if out, err := exec.Command("ssh-keygen", "-y", "-P", "", "-f", filepath.Join(dir, "key")).Output(); err != nil || !strings.HasPrefix(string(out), "ssh-ed25519 ") {
		t.Errorf("the key: %q, %v; want ed25519 without a passphrase", out, err)
	}
	if got, want := readFile(t, dir, "known_hosts"), aMachine+" "+strings.TrimSuffix(aHostKey, " root@gpu-box")+"\n"+aMachine+" ecdsa-sha2-nistp256 AAAAE2VjZHNh\n"; got != want {
		t.Errorf("known_hosts is %q, want %q", got, want)
	}

	pub := strings.Fields(readFile(t, dir, "key.pub"))
	for _, c := range []struct {
		container string
		sudo      bool
		want      string
	}{
		{"lunafold-machine", false, `restrict,command="docker exec -i lunafold-machine lunafold runner data-pipe" ssh-ed25519 ` + pub[1] + " lunafold-data:" + aLaptop},
		{"box2", true, `restrict,command="sudo -n docker exec -i box2 lunafold runner data-pipe" ssh-ed25519 ` + pub[1] + " lunafold-data:" + aLaptop},
	} {
		if got, err := h.KeyLine(aLaptop, c.container, c.sudo); err != nil || got != c.want {
			t.Errorf("KeyLine: %q, %v; want %q", got, err, c.want)
		}
	}
	for _, c := range []struct{ laptop, container string }{{aLaptop, `x" ssh-rsa`}, {aLaptop, "-v"}, {aLaptop, ""}, {aLaptop, "a b"}, {aLaptop, "a\nb"}, {"someone", "box"}, {aLaptop + "\n", "box"}} {
		if got, err := h.KeyLine(c.laptop, c.container, false); !contract.IsCode(err, contract.CodeInvalidRequest) {
			t.Errorf("KeyLine(%q, %q): %q, %v", c.laptop, c.container, got, err)
		}
	}

	// Added again, at a new address and after a crash in the middle of making a key: the key stays, the rest is new.
	if err := os.WriteFile(filepath.Join(dir, "new-key"), []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.Host = "gpu-box"
	if _, err := NewHost(context.Background(), dir, aMachine, a, []string{aHostKey}); err != nil {
		t.Fatal(err)
	}
	if readFile(t, dir, "key") != key || !strings.Contains(readFile(t, dir, "config"), "HostName gpu-box\n") || strings.Contains(readFile(t, dir, "known_hosts"), "ecdsa") {
		t.Error("the second add changed the key, or left the address or the host keys as they were")
	}
}

func readFile(t testing.TB, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// data.md §6.2: nothing gets into the config that could be read as another option, and no folder is made for it.
func TestNewHostRefuses(t *testing.T) {
	good := Address{Host: "gpu-box", Port: 22, User: "ubuntu"}
	with := func(fn func(*Address)) Address { a := good; fn(&a); return a }
	dir := filepath.Join(t.TempDir(), "d")
	for name, c := range map[string]struct {
		dir, machine string
		a            Address
		keys         []string
	}{
		"a host that is an option":      {dir, aMachine, with(func(a *Address) { a.Host = "-oProxyCommand=touch /tmp/x" }), []string{aHostKey}},
		"a host with a second line":     {dir, aMachine, with(func(a *Address) { a.Host = "gpu\n  ProxyCommand touch x" }), []string{aHostKey}},
		"a host with a line feed":       {dir, aMachine, with(func(a *Address) { a.Host = "gpu\n" }), []string{aHostKey}},
		"a host with a token":           {dir, aMachine, with(func(a *Address) { a.Host = "%h" }), []string{aHostKey}},
		"no host":                       {dir, aMachine, with(func(a *Address) { a.Host = "" }), []string{aHostKey}},
		"a user that is an option":      {dir, aMachine, with(func(a *Address) { a.User = "-l" }), []string{aHostKey}},
		"a user with a space":           {dir, aMachine, with(func(a *Address) { a.User = "a b" }), []string{aHostKey}},
		"port 0":                        {dir, aMachine, with(func(a *Address) { a.Port = 0 }), []string{aHostKey}},
		"port 65536":                    {dir, aMachine, with(func(a *Address) { a.Port = 65536 }), []string{aHostKey}},
		"a machine that is no id":       {dir, "gpu-box", good, []string{aHostKey}},
		"no host key":                   {dir, aMachine, good, nil},
		"a host key with a second line": {dir, aMachine, good, []string{aHostKey + "\n* " + aHostKey}},
		"a host key for every host":     {dir, aMachine, good, []string{"@cert-authority * " + aHostKey}},
		"a folder with a quote":         {dir + `"`, aMachine, good, []string{aHostKey}},
		"a folder with a variable":      {dir + "/${HOME}", aMachine, good, []string{aHostKey}},
		"a folder with a second line":   {dir + "\n", aMachine, good, []string{aHostKey}},
		"a folder that is relative":     {"secrets/data", aMachine, good, []string{aHostKey}},
	} {
		if _, err := NewHost(context.Background(), c.dir, c.machine, c.a, c.keys); !contract.IsCode(err, contract.CodeInvalidRequest) {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := os.Lstat(c.dir); err == nil {
			t.Errorf("%s: there is a folder", name)
		}
	}
}
