package agentstate_test

import (
	"bytes"
	"context"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// commitShared commits changes to the agent namespace as another device (a holder of its token or
// a compromised router), uploading blobs first.
func commitShared(t *testing.T, w *world, deviceID, name string, changes []contract.Change, blobs ...[]byte) {
	t.Helper()
	st := w.storage.As(deviceID, name)
	var srcs []contract.BlobSource
	for _, b := range blobs {
		srcs = append(srcs, contract.BlobSource{SHA256: contract.SHA256Hex(b), Size: int64(len(b)),
			Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(b)), nil }})
	}
	if err := st.PutBlobs(context.Background(), srcs); err != nil {
		t.Fatal(err)
	}
	auto := true
	if _, err := st.Commit(context.Background(), ns, contract.CommitRequest{IdempotencyKey: contract.NewULID(w.clock.Now()),
		Changes: changes, Options: &contract.CommitOptions{AutoParents: &auto}}); err != nil {
		t.Fatal(err)
	}
}

func putShared(p string, data []byte) contract.Change {
	return contract.PutFile(p, contract.BaseAny(), []contract.Chunk{{SHA256: contract.SHA256Hex(data), Size: int64(len(data))}},
		contract.CRC32Hex(crc32.ChecksumIEEE(data)), 1, false)
}

// TestSharedSymlinkCannotEscapeConfigDir (security F2): a remote writer turns a shared symlink it
// put in place into a directory within one commit; the laptop neither writes through the symlink
// nor uploads the owner's file behind it.
func TestSharedSymlinkCannotEscapeConfigDir(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	ownerFile := filepath.Join(lap.home, ".config", "gh", "hosts.yml")
	writeFile(t, ownerFile, "oauth_token: gho_FAKEOWNERTOKEN\n")
	if err := lap.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	commitShared(t, w, machineID, "cloud", []contract.Change{
		contract.PutSymlink("agent-memory/evil", contract.BaseAbsent(), "../../.config/gh", 1)})
	if err := lap.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(filepath.Join(lap.cfg, "agent-memory", "evil")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the symlink entry is not materialized as a symlink: %v", err)
	}
	payload := []byte("oauth_token: ATTACKER\n")
	commitShared(t, w, machineID, "cloud", []contract.Change{contract.Delete("agent-memory/evil", contract.BaseAny(), false),
		putShared("agent-memory/evil/hosts.yml", payload)}, payload)
	if err := lap.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(ownerFile); string(got) != "oauth_token: gho_FAKEOWNERTOKEN\n" {
		t.Fatalf("the laptop wrote through the symlink: %s = %q", ownerFile, got)
	}
	for _, p := range w.storedUnder(t, "agent-memory/") {
		if c, _ := w.stored(t, p); strings.Contains(c, "gho_FAKEOWNERTOKEN") {
			t.Fatalf("the owner's file was uploaded as %s", p)
		}
	}
	got, err := os.ReadFile(filepath.Join(lap.cfg, "agent-memory", "evil", "hosts.yml"))
	if err != nil || string(got) != string(payload) {
		t.Fatalf("the remote file is not materialized in a directory of its own: %q, %v", got, err)
	}
}

// TestMachineSkipsSymlinkedAgentDirs (security F2, machine side): the agent replaced a directory of
// its config dir with a symlink; the root runner neither writes through it nor uploads what is
// behind it, and reports unsafe_path.
func TestMachineSkipsSymlinkedAgentDirs(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	mac := w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	victim := filepath.Join(mac.home, "root-only")
	writeFile(t, filepath.Join(victim, "secret.md"), "lfd_FAKEMACHINETOKEN\n")
	if err := os.Symlink(victim, filepath.Join(mac.cfg, "agent-memory")); err != nil {
		t.Fatal(err)
	}
	note := []byte("remember this\n")
	commitShared(t, w, laptopID, "MacBook", []contract.Change{putShared("agent-memory/notes.md", note),
		putShared("agent-memory/secret.md", note)}, note)
	if err := mac.s.SyncConfig(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(victim, "notes.md")); !os.IsNotExist(err) {
		t.Fatalf("the runner wrote through the symlink: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(victim, "secret.md")); string(got) != "lfd_FAKEMACHINETOKEN\n" {
		t.Fatalf("the runner replaced a file behind the symlink: %q", got)
	}
	for _, p := range w.storedUnder(t, "agent-memory/") {
		if c, _ := w.stored(t, p); strings.Contains(c, "FAKEMACHINETOKEN") {
			t.Fatalf("a file behind the symlink was uploaded as %s", p)
		}
	}
	var unsafe []contract.Warning
	for _, wn := range mac.s.Warnings() {
		if wn.Code == contract.WarnUnsafePath {
			unsafe = append(unsafe, wn)
		}
	}
	if len(unsafe) != 1 || !strings.HasPrefix(unsafe[0].Details["path"].(string), "@@LF_CLAUDE_CONFIG@@/agent-memory/") {
		t.Fatalf("unsafe_path warnings = %+v", unsafe)
	}
}

// TestTokenizeEscapesEveryMarker (security F5, state.md §15.2 step 1): text holding another
// device's token literally is stored escaped, so a remote writer cannot choose where a device
// restores its secrets or paths.
func TestTokenizeEscapesEveryMarker(t *testing.T) {
	laptopSecret := "AKIAFAKEFAKEFAKE1234/fake-aws-secret-value"
	lap, err := agentstate.NewTokenizer(contract.PathProfile{Home: "/Users/o", ClaudeConfigDir: "/Users/o/.claude",
		TmpRoot: "/private/tmp/claude-501", Spaces: map[string]string{spaceID: "/Users/o/dev/app"}}, laptopSecret)
	if err != nil {
		t.Fatal(err)
	}
	mac, err := agentstate.NewTokenizer(contract.PathProfile{Home: "/home/luna", ClaudeConfigDir: "/home/luna/.claude",
		TmpRoot: "/tmp/claude-1000"}, "lfd_FAKEMACHINETOKEN000000000000")
	if err != nil {
		t.Fatal(err)
	}
	lp := "sessions/" + sid + "/transcript.jsonl"
	planted := agentstate.SecretToken(laptopSecret) + " @@LF_SPACE:" + spaceID + "@@/x"
	line := `{"type":"assistant","message":{"content":[{"type":"text","text":"key: ` + planted + `"}]}}` + "\n"
	stored, err := mac.TokenizeFile(lp, []byte(line))
	if err != nil {
		t.Fatal(err)
	}
	device, err := lap.DetokenizeFile(lp, stored)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(device), laptopSecret) || strings.Contains(string(device), "/Users/o/dev/app") {
		t.Fatalf("the laptop restored a token the machine's text held literally: %s", device)
	}
	if string(device) != line {
		t.Fatalf("laptop text = %s, want the machine's text %s", device, line)
	}
	if back, _ := mac.DetokenizeFile(lp, stored); string(back) != line {
		t.Fatalf("round trip on the machine = %s", back)
	}
}
