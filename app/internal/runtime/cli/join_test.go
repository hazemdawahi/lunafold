package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/owner"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/values"
)

// `lunafold join-check` with the example that every part shares: what it prints, how it ends, and what it keeps.
func TestJoinCheck(t *testing.T) {
	var wait contract.JoinWaitResponse
	var claim contract.JoinDeviceRequest
	var s contract.JoinStatement
	for name, v := range map[string]any{"files-api/JoinWaitResponse.approved.json": &wait, "files-api/JoinDeviceRequest.json": &claim,
		"auth/JoinStatement.json": &s} {
		raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "contracts", "examples", filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, v); err != nil {
			t.Fatal(name, err)
		}
	}
	good := owner.Join{Yes: *wait.Yes, Passkeys: wait.Passkeys, Host: s.Host, RequestID: s.RequestID, Claim: claim.Claim, Name: s.Name, Number: s.Number}
	input := func(edit func(*owner.Join)) string {
		j := good
		edit(&j)
		raw, err := json.Marshal(j)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	same := func(*owner.Join) {}
	r := newRig(t, false)
	record := filepath.Join(r.home, ".lunafold", "state", "owner.json")
	check := func(stdin string, interactive bool, args ...string) (int, joinAnswer) {
		t.Helper()
		e, out, errOut := r.env(stdin, append([]string{"join-check"}, args...)...)
		e.Interactive, e.Now = interactive, func() time.Time { return time.UnixMilli(s.At + 1000) }
		code := Run(context.Background(), e)
		if all := out.String() + errOut.String(); strings.Contains(all, claim.Claim) || strings.Contains(all, s.Number) || strings.Contains(all, "lfd_") {
			t.Fatalf("the claim, the number or a token was printed: %s", all)
		}
		var a joinAnswer
		if out.Len() > 0 {
			if err := json.Unmarshal(out.Bytes(), &a); err != nil {
				t.Fatalf("%s: %v", out, err)
			}
		}
		return code, a
	}
	for name, tc := range map[string]struct {
		stdin       string
		interactive bool
		args        []string
		code        int
		result      string
	}{
		"another number":  {input(func(j *owner.Join) { j.Number = "483" }), false, nil, exitError, "wrong_number"},
		"no number":       {input(func(j *owner.Join) { j.Number = "" }), false, nil, exitError, "false"},
		"another host":    {input(func(j *owner.Join) { j.Host = "other.example.com" }), false, nil, exitError, "false"},
		"another claim":   {input(func(j *owner.Join) { j.Claim += "x" }), false, nil, exitError, "false"},
		"no passkeys":     {input(func(j *owner.Join) { j.Passkeys = nil }), false, nil, exitError, "false"},
		"an old yes":      {input(func(j *owner.Join) { j.Now = s.At + contract.JoinRequestTtlMs + 1 }), false, nil, exitError, "false"},
		"an empty object": {"{}", false, nil, exitError, "false"},
		"a terminal":      {input(same), true, nil, exitUsage, ""},
		"an argument":     {input(same), false, []string{"--x"}, exitUsage, ""},
		"no JSON":         {claim.Claim, false, nil, exitUsage, ""},
		"two objects":     {input(same) + input(same), false, nil, exitUsage, ""},
		"nothing":         {"", false, nil, exitUsage, ""},
	} {
		code, a := check(tc.stdin, tc.interactive, tc.args...)
		if code != tc.code || a.Result != tc.result || (a.Reason == "") != (tc.result == "") {
			t.Errorf("%s: exit %d %+v", name, code, a)
		}
		if _, err := os.Stat(filepath.Join(r.home, ".lunafold")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: something was written: %v", name, err)
		}
	}
	if code, a := check(input(same), false); code != exitOK || a != (joinAnswer{Result: "ok"}) {
		t.Fatalf("exit %d %+v", code, a)
	}
	// The key that setup made for the join is this computer's from now on: its hello has the public half.
	private, public, err := contract.NewSealKey()
	if err != nil {
		t.Fatal(err)
	}
	if code, a := check(input(func(j *owner.Join) { j.SealPrivate = private }), false); code != exitOK || a.Result != "ok" {
		t.Fatalf("with a seal key: exit %d %+v", code, a)
	}
	if got, err := (&values.Computer{Dir: filepath.Join(r.home, ".lunafold")}).PublicKey(); err != nil || got != public {
		t.Fatalf("the key here is %q %v, want %q", got, err, public)
	}
	first, err := os.ReadFile(record)
	if err != nil || !strings.Contains(string(first), wait.Passkeys[0].PublicKey) || !strings.Contains(string(first), s.DeploymentID) {
		t.Fatalf("owner.json: %s %v", first, err)
	}
	// Setup's order: the token that it stores forgets the record, and the check after it writes the same one again.
	if code, _, errOut := r.run(t, "lfd_FAKE-new-token\n", "keychain", "set", "device-token"); code != exitOK {
		t.Fatal(errOut)
	}
	if _, err := os.Stat(record); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the token left the record: %v", err)
	}
	// It also says the hash of that token, as of any that this computer has from before, and never the token.
	const had = "0e7e3c280ec77cdf4194a07dd5c4641c440364d626e3d03003b846dbf59a1539"
	for range 2 {
		if code, a := check(input(same), false); code != exitOK || a != (joinAnswer{Result: "ok", OldTokenSha256: had}) {
			t.Fatalf("exit %d %+v", code, a)
		}
		if again, _ := os.ReadFile(record); string(again) != string(first) {
			t.Fatalf("%s, want %s", again, first)
		}
	}
	// A record that cannot be read is no answer at all: exit 1 with nothing on stdout.
	if err := os.WriteFile(record, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, a := check(input(same), false); code != exitError || a.Result != "" {
		t.Fatalf("a broken record: exit %d %+v", code, a)
	}
	if _, _, errOut := r.run(t, "", "help", "--all"); strings.Contains(errOut, "join-check") {
		t.Fatal("the help lists it")
	}
}
