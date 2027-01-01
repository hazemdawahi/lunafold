//go:build !windows

package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store/storetest"
)

// What was secret when a command began stays masked in its output and in its own line, whatever becomes of its project.
func TestAnOldOutputStaysMasked(t *testing.T) {
	const password, other = "hunter2-hunter2-old", "another-one-since-today"
	for name, later := range map[string]func(project string) error{
		"nothing happened":       func(string) error { return nil },
		"the project is renamed": func(p string) error { return os.Rename(p, p+"-two") },
		"the project is deleted": os.RemoveAll,
		"the password is a new one": func(p string) error {
			return os.WriteFile(filepath.Join(p, ".env"), []byte("DB_PASSWORD="+other+"\n"), 0o600)
		},
		"the new one begins as the old one": func(p string) error {
			return os.WriteFile(filepath.Join(p, ".env"), []byte("DB_PASSWORD="+password[:10]+"\n"), 0o600)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := put(t, "", map[string]string{"app/.env": "DB_PASSWORD=" + password + "\n"})
			project := filepath.Join(s.o.Spaces[0], "app")
			rec := contract.JobRecord{Command: "login " + password, Cwd: project}
			rec.Masked = s.Remember(contract.Job{JobRecord: rec})
			if b, err := json.Marshal(rec.Masked); err != nil || len(rec.Masked.Values) != 1 || strings.Contains(string(b), password) {
				t.Fatalf("the record knows %s, %v", b, err)
			}
			id := storetest.Put(t, s.jobs, rec, "login with "+password+" failed, twice: "+password+password+"\nthen "+other+"\n", storetest.Ended(time.Now(), 0))
			if err := later(project); err != nil {
				t.Fatal(err)
			}
			for _, r := range []contract.JobRead{{}, from(15), {Find: "hunter"}, {Find: "failed"}} {
				out := read(t, s, id, r).Text
				if strings.Contains(out, "hunter2-") {
					t.Errorf("%+v: it leaves the machine in clear: %q", r, out)
				}
				if name == "the password is a new one" && strings.Contains(out, other) {
					t.Errorf("%+v: and the one of now: %q", r, out)
				}
				if r.Find == "" && r.From == nil && !strings.Contains(out, "login with [redacted] failed, twice: [redacted][redacted]\nthen ") {
					t.Errorf("it says %q", out)
				}
			}
			j := job(t, s, id)
			if j.Masked != nil {
				t.Error("a list has no use for what the record knows")
			}
			if text := s.Mask(j, j.Command); text != "login [redacted]" {
				t.Errorf("its command is %q", text)
			}
		})
	}
}

// A command can write into its own record.
func TestARecordThatKnowsNonsense(t *testing.T) {
	s, _ := put(t, "", nil)
	rec := contract.JobRecord{Command: "npm test", Cwd: s.o.Spaces[0], Masked: &contract.JobMasked{Values: []contract.JobMaskedValue{{Bytes: -3, Sum: 1}, {Bytes: 0}, {Bytes: 1 << 40}, {Bytes: 8, Sum: 8 * 'a'}}}}
	id := storetest.Put(t, s.jobs, rec, "aaaaaaaa is there\n", storetest.Ended(time.Now(), 0))
	if out := read(t, s, id, contract.JobRead{}).Text; out != "aaaaaaaa is there\n" {
		t.Errorf("it says %q", out)
	}
}
