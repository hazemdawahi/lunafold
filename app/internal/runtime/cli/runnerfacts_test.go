package cli

import (
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/hostfacts"
)

// fakeHome is a desktop PC at home with an armed network card.
func fakeHome(t *testing.T) hostfacts.Options {
	t.Helper()
	dir := t.TempDir()
	for name, text := range map[string]string{
		"sys/class/net/enp5s0/address": "a8:a1:59:12:34:56\n", "sys/class/net/enp5s0/device/vendor": "0x10ec\n",
		"proc/net/route": "Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\tMTU\tWindow\tIRTT\n" +
			"enp5s0\t00000000\t0101A8C0\t0003\t0\t0\t100\t00000000\t0\t0\t0\n",
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return hostfacts.Options{
		SysRoot: filepath.Join(dir, "sys"), ProcRoot: filepath.Join(dir, "proc"), MetadataURL: "http://127.0.0.1:1",
		Addrs: func(string) ([]netip.Prefix, error) {
			return []netip.Prefix{netip.MustParsePrefix("192.168.1.20/24")}, nil
		},
		Wake: func(string) contract.WakeSetting { return contract.WakeOn },
	}
}

// The two forms of `runner facts` (power.md §1) on a host that no provider's name is on, without a token or a
// configuration.
func TestRunnerFacts(t *testing.T) {
	notOnAPC(t, runsOnAServer)
	r := newRig(t, false)
	empty := t.TempDir()
	hostPlaces = hostfacts.Options{SysRoot: filepath.Join(empty, "sys"), ProcRoot: filepath.Join(empty, "proc"), MetadataURL: "http://127.0.0.1:1"}
	defer func() { hostPlaces = hostfacts.Options{} }()

	var f contract.HostFacts
	code, out, _ := r.run(t, "", "runner", "facts")
	if err := json.Unmarshal([]byte(out), &f); code != 0 || err != nil || f.Provider != contract.HostOther || f.LocalDisks != contract.LocalDisksUnknown || f.At == 0 {
		t.Errorf("facts: %d %q (%v)", code, out, err)
	}
	code, out, _ = r.run(t, "", "runner", "facts", "--env")
	if lines := strings.Split(out, "\n"); code != 0 || len(lines) != 3 || !strings.HasPrefix(lines[0], "LUNAFOLD_HOST_FACTS=ey") || lines[1] != "LUNAFOLD_HOST_POWEROFF=no" {
		t.Errorf("facts --env: %d %q", code, out)
	}
	for _, args := range [][]string{{"--json"}, {"--env=yes"}, {"home"}} {
		if code, out, _ := r.run(t, "", append([]string{"runner", "facts"}, args...)...); code != exitUsage || out != "" {
			t.Errorf("%q: %d %q", args, code, out)
		}
	}
	// The installer's two words count only when they are given.
	for args, want := range map[string]string{
		"": "no", "--docker-at-boot": "no", "--at-home": "no", "--docker-at-boot --at-home": "wakes:enp5s0",
	} {
		hostPlaces = fakeHome(t)
		_, out, _ = r.run(t, "", append([]string{"runner", "facts", "--env"}, strings.Fields(args)...)...)
		if !strings.HasSuffix(out, "\nLUNAFOLD_HOST_POWEROFF="+want+"\n") {
			t.Errorf("at home, facts --env %s: %q", args, out)
		}
	}
	if entries, err := os.ReadDir(r.home); err != nil || len(entries) != 0 {
		t.Errorf("it left %v (%v)", entries, err)
	}
}
