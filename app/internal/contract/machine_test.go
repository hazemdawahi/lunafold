package contract

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
)

func TestMachineNpmConfigArgs(t *testing.T) {
	args := MachineNpmConfigArgs()
	user := args[slices.Index(args, "--userconfig")+1]
	global := args[slices.Index(args, "--globalconfig")+1]
	if user != "/dev/null" || global != MachineEmptyNpmrc {
		t.Fatalf("npm config flags %q: want --userconfig /dev/null --globalconfig %s", args, MachineEmptyNpmrc)
	}
	// npm exits 1 ("double-loading config") when both name the same file.
	if user == global {
		t.Fatalf("user and global npm config are the same file %q", user)
	}
	// no registry request for npm's own version (npm 11.21.3 in the image takes it for every command)
	if !slices.Contains(args, "--no-update-notifier") {
		t.Fatalf("npm config flags %q: want --no-update-notifier", args)
	}
	i := slices.Index(args, "--userconfig") + 1
	args[i] = "changed"
	if MachineNpmConfigArgs()[i] != "/dev/null" {
		t.Fatal("MachineNpmConfigArgs returns a shared slice")
	}
}

// Every npm Lunafold runs gets the same proxy and CA variables, those set, and no other but the few that make Node take
// the system's certificates on the laptop: setup's list there (setup/src/lib/adapter.ts NPM_PASSTHROUGH) is NpmPassthrough.
func TestNpmPassthrough(t *testing.T) {
	env := []string{"PATH=/usr/bin", "NODE_EXTRA_CA_CERTS=/ca.pem", "HTTP_PROXY=", "https_proxy=http://p:1", "npm_config_registry=x",
		"HTTPS_PROXY=http://P:1", "no_proxy=localhost", "HTTPS_PROXY_X=y"}
	want := []string{"HTTPS_PROXY=http://P:1", "https_proxy=http://p:1", "no_proxy=localhost", "NODE_EXTRA_CA_CERTS=/ca.pem"}
	if got := NpmPassthroughEnv(env); !slices.Equal(got, want) {
		t.Fatalf("NpmPassthroughEnv = %q, want %q", got, want)
	}
	src, err := os.ReadFile(filepath.Join("..", "..", "..", "setup", "src", "lib", "adapter.ts"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`NPM_PASSTHROUGH = \[([^\]]*)\]`).FindSubmatch(src)
	if m == nil {
		t.Fatal("no NPM_PASSTHROUGH in setup/src/lib/adapter.ts")
	}
	var ts []string
	for _, q := range regexp.MustCompile(`"([^"]+)"`).FindAllSubmatch(m[1], -1) {
		ts = append(ts, string(q[1]))
	}
	if !slices.Equal(ts, NpmPassthrough) {
		t.Fatalf("setup's NPM_PASSTHROUGH %q, Go's NpmPassthrough %q", ts, NpmPassthrough)
	}
}

// An own server is found by its id, wherever it stands in the list; the machine of a provider is in Machine alone.
func TestDeploymentStatusServer(t *testing.T) {
	a, b, fly := "dev_a", "dev_b", "dev_fly"
	own := DeploymentStatus{
		Machine:  MachineStatus{DeviceID: &a, State: MachineReady},
		Machines: []MachineStatus{{DeviceID: &b, State: MachineOffline}, {DeviceID: &a, State: MachineReady}},
	}
	provider := DeploymentStatus{Machine: MachineStatus{DeviceID: &fly, State: MachineReady}}
	if m := own.Server(b); m != &own.Machines[0] {
		t.Fatalf("Server(b) = %+v", m)
	}
	if m := own.Server(a); m != &own.Machines[1] {
		t.Fatalf("Server(a) = %+v", m)
	}
	if m := provider.Server(fly); m != &provider.Machine {
		t.Fatalf("Server(fly) = %+v", m)
	}
	if m, none := own.Server("dev_c"), (&DeploymentStatus{}).Server(""); m != nil || none != nil {
		t.Fatalf("an id that no server has: %+v, %+v", m, none)
	}
}
