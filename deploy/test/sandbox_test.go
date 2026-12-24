package deploytest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// dockerFilter is the SHA-256 of the filter that Docker gives a container by itself: github.com/moby/profiles,
// seccomp/default.json at seccomp/v0.3.0.
const dockerFilter = "6416b47770785a41ac59073cdc77d9fe98517df2799dc83ef207e622de3053f6"

// lunafold-seccomp.json is Docker's own filter, byte for byte, with five rules before it: the calls with which Codex builds
// its sandbox (contracts/agents.md §8.10), each with its reason, for the two processors the image is built for, and no wider
// than Codex needs. That each is needed and that they are enough shows machine/test/imagetest/codex_test.go.
func TestFilterIsDockersAndFiveCalls(t *testing.T) {
	text := readFile(t, filepath.Join(deployDir, "lunafold-seccomp.json"))
	head, rest, ok := strings.Cut(text, "\t\"syscalls\": [\n")
	at := strings.Index(rest, "\t\t{\n\t\t\t\"names\": [\n\t\t\t\t\"accept\",")
	if !ok || at < 0 {
		t.Fatal("the filter no longer starts as Docker's does")
	}
	if sum := sha256.Sum256([]byte(head + "\t\"syscalls\": [\n" + rest[at:])); hex.EncodeToString(sum[:]) != dockerFilter {
		t.Errorf("without its first rules the filter is not Docker's own any more")
	}

	type arg struct {
		Index, Value, ValueTwo uint64
		Op                     string
	}
	type rule struct {
		Names    []string
		Action   string
		Args     []arg
		Comment  string
		Includes struct{ Arches []string }
	}
	var own struct{ Syscalls []rule }
	if err := json.Unmarshal([]byte("{\"syscalls\": ["+strings.TrimSuffix(strings.TrimSpace(rest[:at]), ",")+"]}"), &own); err != nil {
		t.Fatal(err)
	}
	const newUser, detach = 0x10000000, 2 // CLONE_NEWUSER, MNT_DETACH
	want := map[string][]arg{
		"clone":      {{Index: 0, Value: newUser, ValueTwo: newUser, Op: "SCMP_CMP_MASKED_EQ"}},
		"unshare":    {{Index: 0, Value: newUser, Op: "SCMP_CMP_EQ"}},
		"mount":      nil,
		"pivot_root": nil,
		"umount2":    {{Index: 1, Value: detach, Op: "SCMP_CMP_EQ"}},
	}
	for _, r := range own.Syscalls {
		args, known := want[strings.Join(r.Names, " ")]
		if !known || r.Action != "SCMP_ACT_ALLOW" || !slices.Equal(r.Args, args) || !strings.HasPrefix(r.Comment, "Lunafold: ") ||
			!slices.Equal(r.Includes.Arches, []string{"amd64", "arm64"}) {
			t.Errorf("rule %+v", r)
		}
		delete(want, r.Names[0])
	}
	if len(want) != 0 {
		t.Errorf("no rule for %v", want)
	}
}

// lunafold-apparmor keeps what Docker's own profile forbids, but for the mounts, and where this host has AppArmor 3.0 or
// later its parser takes it.
func TestProfileKeepsWhatDockerForbids(t *testing.T) {
	path := filepath.Join(deployDir, "lunafold-apparmor")
	var rules []string
	for _, line := range strings.Split(readFile(t, path), "\n") {
		line, _, _ = strings.Cut(line, "#")
		if line = strings.TrimSpace(line); line != "" {
			rules = append(rules, line)
		}
	}
	for _, r := range []string{"abi <abi/3.0>,", "profile lunafold-machine flags=(attach_disconnected,mediate_deleted) {", "mount,", "pivot_root,",
		"deny network alg,", "deny network vsock,", "deny @{PROC}/* w,", "deny @{PROC}/sys/[^k]** w,", "deny @{PROC}/sysrq-trigger rwklx,",
		"deny @{PROC}/kcore rwklx,", "deny /sys/[^f]*/** wklx,", "deny /sys/firmware/** rwklx,", "deny /sys/kernel/security/** rwklx,"} {
		if !slices.Contains(rules, r) {
			t.Errorf("the profile lacks %q", r)
		}
	}
	if _, err := os.Stat("/etc/apparmor.d/abi/3.0"); err != nil {
		t.Skip("this host has no AppArmor 3.0")
	}
	if out, err := exec.Command("apparmor_parser", "--skip-kernel-load", "--skip-cache", path).CombinedOutput(); err != nil {
		t.Errorf("apparmor_parser: %v\n%s", err, out)
	}
}
