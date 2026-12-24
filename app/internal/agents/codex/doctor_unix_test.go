//go:build !windows

package codex

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestDoctorChecks(t *testing.T) {
	d := testProcScripts(t, Options{Role: contract.DeviceLaptop})
	check := func(want string) {
		t.Helper()
		if raw, _ := contract.Marshal(d.DoctorChecks(t.Context())); string(raw) != want {
			t.Fatalf("%s\nwant %s", raw, want)
		}
	}
	check(`[{"id":"codex_version","ok":true,"severity":"info","message":"Codex 0.171.0.","fix":null},` +
		`{"id":"codex_acp","ok":true,"severity":"info","message":"codex-acp 2.16.1.","fix":null}]`)
	codex := filepath.Join(d.dir, "bin", "codex")
	if err := os.Remove(codex); err != nil { // another file: its version is asked again
		t.Fatal(err)
	}
	testProcWrite(t, codex, testProcCodexScript, 0o755)
	testProcWrite(t, filepath.Join(d.dir, "version"), "0.170.0", 0o600)
	if err := os.RemoveAll(d.o.AdapterPrefix); err != nil {
		t.Fatal(err)
	}
	check(`[{"id":"codex_version","ok":false,"severity":"error","message":"Codex 0.170.0 is older than 0.171.0.","fix":"Update Codex."},` +
		`{"id":"codex_acp","ok":false,"severity":"error","message":"codex-acp 2.16.1 is not installed at ` + d.o.AdapterPrefix + `.","fix":"Run \"lunafold setup --adapter\"."}]`)
	if err := os.Remove(codex); err != nil {
		t.Fatal(err)
	}
	check("null") // nobody uses Codex here
}
