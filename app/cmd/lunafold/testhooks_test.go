package main

import (
	"bytes"
	"context"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/cli"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/secrets"
)

type keychainMustNotRun struct{ t *testing.T }

func (k keychainMustNotRun) Get(context.Context, contract.KeychainAccount) (string, error) {
	k.t.Error("login Keychain read")
	return "", contract.ErrSecretNotFound
}

func (k keychainMustNotRun) Set(context.Context, contract.KeychainAccount, string) error {
	k.t.Error("login Keychain written")
	return nil
}

func (k keychainMustNotRun) Delete(context.Context, contract.KeychainAccount) error {
	k.t.Error("login Keychain deleted")
	return nil
}

// harness.md N1: under LUNAFOLD_TEST_HOOKS the secrets live in LUNAFOLD_TEST_SECRETS_DIR, never in
// the login Keychain; the variable alone is ignored.
func TestTestSecretsDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "secrets")
	var warn bytes.Buffer
	store, _, err := testHooks([]string{"LUNAFOLD_TEST_HOOKS=1", envTestSecretsDir + "=" + dir}, &warn, keychainMustNotRun{t}, false)
	if err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	code := cli.Run(context.Background(), cli.Env{Args: []string{"keychain", "set", "device-token"}, Stdin: strings.NewReader("lfd_FAKE-hooks-token\n"),
		Stdout: &out, Stderr: &errOut, Home: t.TempDir(), Version: "0.1.0", Secrets: store})
	st, serr := os.Stat(filepath.Join(dir, "device-token"))
	if code != 0 || serr != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("keychain set: %d %s %v %v", code, errOut.String(), st, serr)
	}
	if v, err := store.Get(context.Background(), contract.KeychainDeviceToken); err != nil || v != "lfd_FAKE-hooks-token" {
		t.Fatalf("read back %q %v", v, err)
	}
	for _, env := range [][]string{{"LUNAFOLD_TEST_HOOKS=1"}, {"LUNAFOLD_TEST_HOOKS=1", envTestSecretsDir + "=relative"}} {
		if _, _, err := testHooks(env, io.Discard, keychainMustNotRun{t}, false); err == nil {
			t.Fatalf("%v accepted", env)
		}
	}
	kc := keychainMustNotRun{t}
	if s, _, err := testHooks([]string{envTestSecretsDir + "=" + dir}, &warn, kc, false); err != nil || s != contract.SecretStore(kc) ||
		!strings.Contains(warn.String(), "LUNAFOLD_TEST_SECRETS_DIR is ignored without LUNAFOLD_TEST_HOOKS=1") {
		t.Fatalf("without hooks: %T %v %q", s, err, warn.String())
	}
	if _, ok := store.(secrets.FileStore); !ok {
		t.Fatalf("store %T", store)
	}
}

// The list of projects on a server is asleep, and only a test wakes it (whole-folder.md §1).
func TestServerListsWakeForATestOnly(t *testing.T) {
	t.Cleanup(func() { contract.ServerProjectLists = false })
	for _, c := range []struct {
		env  []string
		want bool
	}{
		{nil, false}, {[]string{envTestLists + "=1"}, false}, {[]string{"LUNAFOLD_TEST_HOOKS=1"}, false},
		{[]string{"LUNAFOLD_TEST_HOOKS=1", envTestLists + "=1"}, true},
	} {
		contract.ServerProjectLists = false
		if _, _, err := testHooks(c.env, io.Discard, keychainMustNotRun{t}, true); err != nil || contract.ServerProjectLists != c.want {
			t.Errorf("%v: %v, %v", c.env, contract.ServerProjectLists, err)
		}
	}
}

// What git ignores stays: only a test that wakes the agents' state lets their files along (state.md §10.1).
func TestIgnoredAgentFilesWakeForATestOnly(t *testing.T) {
	t.Cleanup(func() { contract.IgnoredAgentFiles = false })
	for _, c := range []struct {
		env  []string
		want bool
	}{
		{nil, false}, {[]string{"LUNAFOLD_AWAKE=all"}, false}, {[]string{"LUNAFOLD_TEST_HOOKS=1"}, false}, {[]string{"LUNAFOLD_TEST_HOOKS=1", "LUNAFOLD_AWAKE=power"}, false},
		{[]string{"LUNAFOLD_TEST_HOOKS=1", "LUNAFOLD_AWAKE=power,agent_state"}, true}, {[]string{"LUNAFOLD_TEST_HOOKS=1", "LUNAFOLD_AWAKE=all"}, true},
	} {
		contract.IgnoredAgentFiles = false
		if _, _, err := testHooks(c.env, io.Discard, keychainMustNotRun{t}, true); err != nil || contract.IgnoredAgentFiles != c.want {
			t.Errorf("%v: %v, %v", c.env, contract.IgnoredAgentFiles, err)
		}
	}
}

// The runner reads no secret (its token comes from LUNAFOLD_MACHINE_TOKEN and LUNAFOLD_DATA), and
// neither does `lunafold agent` beside it, so under the hooks both start without
// LUNAFOLD_TEST_SECRETS_DIR, as the harness runs them (machine.md §5 plus the test switches); their
// store still never reaches the login Keychain. A relative
// directory is refused for it too, and the daemon still needs the directory.
func TestRunnerNeedsNoTestSecretsDir(t *testing.T) {
	if !secretFreeCommand([]string{"runner"}) || !secretFreeCommand([]string{"runner", "health"}) || !secretFreeCommand([]string{"agent", "login", "claude"}) ||
		!secretFreeCommand([]string{"jobs", "read", "npm test"}) || !secretFreeCommand([]string{"copies", "merge", "fix-login"}) || !secretFreeCommand([]string{"mcp"}) || !secretFreeCommand([]string{"at-home", "192.168.1.2/24", "02:00:00:00:00:01"}) ||
		secretFreeCommand([]string{"daemon"}) || secretFreeCommand([]string{"keychain", "set", "device-token"}) || secretFreeCommand(nil) {
		t.Fatal("secretFreeCommand")
	}
	store, _, err := testHooks([]string{"LUNAFOLD_TEST_HOOKS=1"}, io.Discard, keychainMustNotRun{t}, true)
	if err != nil {
		t.Fatalf("runner refused: %v", err)
	}
	if _, err := store.Get(context.Background(), contract.KeychainDeviceToken); err == nil {
		t.Fatal("the runner's store answered a secret")
	}
	if err := store.Set(context.Background(), contract.KeychainDeviceToken, "lfd_FAKE"); err == nil {
		t.Fatal("the runner's store took a secret")
	}
	if _, _, err := testHooks([]string{"LUNAFOLD_TEST_HOOKS=1", envTestSecretsDir + "=relative"}, io.Discard, keychainMustNotRun{t}, true); err == nil {
		t.Fatal("a relative directory accepted for the runner")
	}
	if _, _, err := testHooks([]string{"LUNAFOLD_TEST_HOOKS=1"}, io.Discard, keychainMustNotRun{t}, false); err == nil {
		t.Fatal("the daemon started without the directory")
	}
}

// harness.md N2: LUNAFOLD_TEST_CA_FILE's certificates are trusted for the router; a file without a
// certificate stops the command.
func TestTestCAFile(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	defer srv.Close()
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	base := []string{"LUNAFOLD_TEST_HOOKS=1", envTestSecretsDir + "=" + t.TempDir()}
	_, client, err := testHooks(append(base, envTestCAFile+"="+ca), io.Discard, keychainMustNotRun{t}, false)
	if err != nil {
		t.Fatal(err)
	}
	res, err := client.Get(srv.URL)
	if err != nil || res.StatusCode != http.StatusNoContent {
		t.Fatalf("with the test CA: %v", err)
	}
	res.Body.Close()
	_, plain, _ := testHooks(base, io.Discard, keychainMustNotRun{t}, false)
	if plain == nil {
		plain = &http.Client{}
	}
	if _, err := plain.Get(srv.URL); err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("without the test CA: %v", err)
	}
	empty := filepath.Join(t.TempDir(), "empty.pem")
	if err := os.WriteFile(empty, []byte("no certificate here\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{empty, filepath.Join(t.TempDir(), "missing.pem"), "relative.pem"} {
		if _, _, err := testHooks(append(base, envTestCAFile+"="+f), io.Discard, keychainMustNotRun{t}, false); err == nil {
			t.Fatalf("%s accepted", f)
		}
	}
}
