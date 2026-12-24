//go:build !windows

package codex

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestAuthStatus(t *testing.T) {
	d := testProcScripts(t, Options{Role: contract.DeviceLaptop, Keys: func(context.Context) map[string]string { return map[string]string{"OPENAI_API_KEY": "sk-1"} }})
	file := filepath.Join(d.dir, ".codex", "auth.json")
	check := func(what string, ok bool, kind contract.AuthKind, method string) {
		t.Helper()
		st, err := d.AuthStatus(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		if st.Method != nil {
			got = *st.Method
		}
		if st.Agent != "codex" || st.OK != ok || st.Kind != kind || got != method || *st.CLIVersion != "0.171.0" || *st.AdapterVersion != contract.CodexAcpVersion || st.CheckedAt == 0 {
			t.Fatalf("%s: %+v %q", what, st, got)
		}
		if billed := slices.Contains(st.Warnings, contract.WarnAPIKeyBilling); st.Warnings == nil || billed != (kind == contract.AuthAPIKey) {
			t.Fatalf("%s: warnings %v", what, st.Warnings)
		}
	}
	check("in the keychain", true, contract.AuthOther, "")
	for text, want := range map[string]struct {
		kind   contract.AuthKind
		method string
	}{
		`{"auth_mode":"chatgpt","tokens":{}}`:                  {contract.AuthSubscription, "chatgpt"},
		`{"auth_mode":"apikey","OPENAI_API_KEY":"sk-proj-1"}`:  {contract.AuthAPIKey, "api_key"},
		`{"OPENAI_API_KEY":null,"tokens":{"id_token":"x"}}`:    {contract.AuthSubscription, "chatgpt"},
		`{"OPENAI_API_KEY":"sk-proj-1"}`:                       {contract.AuthAPIKey, "api_key"},
		`{"auth_mode":"bedrockApiKey","bedrock_api_key":null}`: {contract.AuthCloudProvider, "bedrockApiKey"},
		`{"auth_mode":"agentIdentity"}`:                        {contract.AuthOther, "agentIdentity"},
		`{"auth_mode":"of a later version, or a secret"}`:      {contract.AuthOther, ""}, // on a machine the agent can write the file
		`{"auth_mode":`: {contract.AuthOther, ""},
	} {
		testProcWrite(t, file, text, 0o600)
		check(text, true, want.kind, want.method)
	}
	testProcWrite(t, filepath.Join(d.dir, "signed"), "1", 0o600)
	check("signed out, and a computer has no key of Lunafold's", false, contract.AuthNone, "")

	owner := &contract.FileOwner{UID: os.Getuid(), GID: os.Getgid()}
	key := "sk-1"
	d = testProcScripts(t, Options{Role: contract.DeviceMachine, Owner: owner, Keys: func(context.Context) map[string]string { return map[string]string{"OPENAI_API_KEY": key} }})
	testProcWrite(t, filepath.Join(d.dir, "signed"), "1", 0o600)
	check("a machine with a key", true, contract.AuthAPIKey, "api_key")
	key = ""
	check("a machine without", false, contract.AuthNone, "")
}

// What `codex login status` prints can be a part of a key: it is in no file and no answer.
func TestAuthStatusText(t *testing.T) {
	d := testProcScripts(t, Options{Role: contract.DeviceLaptop})
	st, err := d.AuthStatus(t.Context())
	raw, _ := contract.Marshal(st)
	if err != nil || strings.Contains(string(raw), "SECRET") {
		t.Fatalf("%s %v", raw, err)
	}
	_ = filepath.WalkDir(d.dir, func(path string, e fs.DirEntry, err error) error {
		if raw, _ := os.ReadFile(path); e.Type().IsRegular() && filepath.Base(path) != "codex" && strings.Contains(string(raw), "SECRET") {
			t.Errorf("%s has the text", path)
		}
		return err
	})
	testProcWrite(t, filepath.Join(d.dir, "bin", "codex"), "no program", 0o755)
	if _, err := d.AuthStatus(t.Context()); err == nil {
		t.Fatal("a program that does not start is no answer")
	}
	if err := os.Remove(filepath.Join(d.dir, "bin", "codex")); err != nil {
		t.Fatal(err)
	}
	if st, err := d.AuthStatus(t.Context()); err != nil || st.OK || st.Kind != contract.AuthNone || st.CLIVersion != nil {
		t.Fatalf("without Codex: %+v %v", st, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	testProcWrite(t, filepath.Join(d.dir, "bin", "codex"), testProcCodexScript, 0o755)
	if _, err := d.AuthStatus(ctx); err != context.Canceled {
		t.Fatalf("cancelled: %v", err)
	}
}

// state.md §15.1: the key and the tokens of auth.json, the old ones too, and no other word of it.
func TestOwnSecrets(t *testing.T) {
	d := testProcScripts(t, Options{Role: contract.DeviceLaptop})
	file := filepath.Join(d.dir, ".codex", "auth.json")
	check := func(want ...string) {
		t.Helper()
		got := slices.Sorted(slices.Values(d.OwnSecrets()))
		if !slices.Equal(got, want) {
			t.Fatalf("%q, want %q", got, want)
		}
	}
	check()
	testProcWrite(t, file, `{"auth_mode":"chatgpt","OPENAI_API_KEY":null,"last_refresh":"2026-12-22T10:00:00Z",
		"tokens":{"id_token":"id-1","access_token":"access-1","refresh_token":"refresh-1","account_id":"account-1"}}`, 0o600)
	check("access-1", "id-1", "refresh-1")
	testProcWrite(t, file, `{"tokens":{"id_token":"id-1","access_to`, 0o600) // it is being written
	check("access-1", "id-1", "refresh-1")
	testProcWrite(t, file, `{"OPENAI_API_KEY":"key-1","tokens":{"id_token":"id-1","access_token":"access-2","refresh_token":"refresh-1"},
		"agent_identity":{"agent_runtime_id":"runtime-1","agent_private_key":"private-1"},"bedrock_access_keys":{"access_key_id":"kid-1","secret_access_key":"secret-1","region":"eu"},"personal_access_token":"personal-1"}`, 0o600)
	check("access-1", "access-2", "id-1", "key-1", "personal-1", "private-1", "refresh-1", "secret-1")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	check("access-1", "access-2", "id-1", "key-1", "personal-1", "private-1", "refresh-1", "secret-1")
	if err := syscall.Mkfifo(file, 0o600); err != nil {
		t.Fatal(err)
	}
	check("access-1", "access-2", "id-1", "key-1", "personal-1", "private-1", "refresh-1", "secret-1") // and does not wait for the pipe
}
