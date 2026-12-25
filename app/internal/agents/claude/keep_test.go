package claude

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// keepRig is a computer of its own, with managed settings of its own.
func keepRig(t *testing.T, role contract.DeviceKind, settings string) (e *testEnv, file, managed string) {
	t.Helper()
	e = newEnv(t, role, nil)
	file, managed = filepath.Join(e.cfg, "settings.json"), filepath.Join(e.home, "managed", "managed-settings.json")
	e.a.hooks.managedPath = managed
	if settings != "" {
		writeFile(t, file, settings)
	}
	return e, file, managed
}

func readText(t *testing.T, p string) string {
	t.Helper()
	data, err := os.ReadFile(p)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(data)
}

func keep(t *testing.T, e *testEnv) {
	t.Helper()
	if err := e.a.KeepSessions(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func release(t *testing.T, e *testEnv) {
	t.Helper()
	if err := e.a.ReleaseSessions(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// agents.md §4.7: the number goes up to 3650 and never down, all other keys and their order stay, and an uninstall puts
// back what stood there.
func TestKeepSessions(t *testing.T) {
	for name, tc := range map[string]struct{ before, kept, after string }{
		"no file":       {"", "{\n  \"cleanupPeriodDays\": 3650\n}\n", "{}\n"},
		"no number":     {"{\n  \"model\": \"opus\",\n  \"env\": {}\n}\n", "{\n  \"model\": \"opus\",\n  \"env\": {},\n  \"cleanupPeriodDays\": 3650\n}\n", "{\n  \"model\": \"opus\",\n  \"env\": {}\n}\n"},
		"a lower one":   {"{\n  \"cleanupPeriodDays\": 90,\n  \"model\": \"opus\"\n}\n", "{\n  \"cleanupPeriodDays\": 3650,\n  \"model\": \"opus\"\n}\n", "{\n  \"cleanupPeriodDays\": 90,\n  \"model\": \"opus\"\n}\n"},
		"a higher one":  {"{\"cleanupPeriodDays\": 99999}", "{\"cleanupPeriodDays\": 99999}", "{\"cleanupPeriodDays\": 99999}"},
		"a huge one":    {"{\"cleanupPeriodDays\": 1e30}", "{\"cleanupPeriodDays\": 1e30}", "{\"cleanupPeriodDays\": 1e30}"},
		"the same, his": {"{\"cleanupPeriodDays\": 3650}", "{\"cleanupPeriodDays\": 3650}", "{\"cleanupPeriodDays\": 3650}"},
		"a word":        {"{\n  \"cleanupPeriodDays\": \"30\"\n}\n", "{\n  \"cleanupPeriodDays\": 3650\n}\n", "{\n  \"cleanupPeriodDays\": \"30\"\n}\n"},
	} {
		t.Run(name, func(t *testing.T) {
			e, file, _ := keepRig(t, contract.DeviceLaptop, tc.before)
			keep(t, e)
			keep(t, e)
			if got := readText(t, file); got != tc.kept {
				t.Fatalf("kept %q", got)
			}
			release(t, e)
			release(t, e)
			if got := readText(t, file); got != tc.after {
				t.Fatalf("put back %q", got)
			}
		})
	}
}

// One write for one choice: whoever sets another number afterwards keeps it, through every later start and an uninstall.
func TestKeepSessionsWritesOnce(t *testing.T) {
	e, file, _ := keepRig(t, contract.DeviceLaptop, `{"model": "opus"}`)
	keep(t, e)
	his := `{"model": "opus", "cleanupPeriodDays": 7}`
	writeFile(t, file, his)
	keep(t, e)
	if got := readText(t, file); got != his {
		t.Fatalf("written again: %q", got)
	}
	release(t, e)
	if got := readText(t, file); got != his {
		t.Fatalf("his number is gone: %q", got)
	}
	// After an uninstall the next choice counts again.
	keep(t, e)
	if got := readText(t, file); !strings.Contains(got, "3650") {
		t.Fatalf("the next choice: %q", got)
	}
}

// A computer that stops between the two writes finishes at the next start, and still knows what stood there.
func TestKeepSessionsAfterACut(t *testing.T) {
	for name, file := range map[string]string{"before the settings": `{"cleanupPeriodDays": 90}`, "after the settings": `{"cleanupPeriodDays": 3650}`} {
		t.Run(name, func(t *testing.T) {
			e, path, _ := keepRig(t, contract.DeviceLaptop, file)
			writeFile(t, e.a.keepMarkPath(), `{"before":90,"wrote":true,"done":false}`)
			keep(t, e)
			if got := mustJSON(t, []byte(readText(t, path))); got["cleanupPeriodDays"] != float64(3650) {
				t.Fatalf("kept %v", got)
			}
			release(t, e)
			if got := mustJSON(t, []byte(readText(t, path))); got["cleanupPeriodDays"] != float64(90) {
				t.Fatalf("put back %v", got)
			}
		})
	}
}

// Managed settings that name the key decide: nothing is written while they do, or while nobody can tell.
func TestKeepSessionsLeavesManagedSettings(t *testing.T) {
	const before = `{"model": "opus"}`
	for name, tc := range map[string]struct {
		file, text string
		fails      bool
	}{
		"the file":       {"managed-settings.json", `{"cleanupPeriodDays": 20}`, false},
		"a file beside":  {filepath.Join("managed-settings.d", "10-days.json"), `{"cleanupPeriodDays": 20}`, false},
		"no JSON at all": {"managed-settings.json", `{"cleanup`, true},
	} {
		t.Run(name, func(t *testing.T) {
			e, file, managed := keepRig(t, contract.DeviceLaptop, before)
			p := filepath.Join(filepath.Dir(managed), tc.file)
			writeFile(t, p, tc.text)
			if err := e.a.KeepSessions(context.Background()); (err != nil) != tc.fails {
				t.Fatalf("err %v", err)
			}
			if got := readText(t, file); got != before {
				t.Fatalf("written under managed settings: %q", got)
			}
			writeFile(t, p, `{"model": "sonnet"}`) // they no longer say it: the next start does it
			keep(t, e)
			if got := readText(t, file); !strings.Contains(got, "3650") {
				t.Fatalf("not written after that: %q", got)
			}
		})
	}
}

// A settings file that is no JSON is left alone and tried again. A server never keeps anything.
func TestKeepSessionsLeavesABrokenFileAndAServer(t *testing.T) {
	e, file, _ := keepRig(t, contract.DeviceLaptop, `{"model": `)
	if err := e.a.KeepSessions(context.Background()); !contract.IsCode(err, contract.CodeInvalidState) {
		t.Fatalf("err %v", err)
	}
	if got := readText(t, file); got != `{"model": ` {
		t.Fatalf("changed a broken file: %q", got)
	}
	writeFile(t, file, `{}`)
	keep(t, e)
	if got := readText(t, file); !strings.Contains(got, "3650") {
		t.Fatalf("not tried again: %q", got)
	}
	s, file, _ := keepRig(t, contract.DeviceMachine, `{}`)
	keep(t, s)
	release(t, s)
	if got := readText(t, file); got != `{}` || readText(t, s.a.keepMarkPath()) != "" {
		t.Fatalf("a server kept: %q", got)
	}
}

// The setup sync carries the settings to the servers, whose own copy is made from them: the number arrives there as it
// is, a laptop gets nothing back, and a second look changes nothing. So it runs in no circle (state.md §13.7).
func TestKeptNumberSyncsOnce(t *testing.T) {
	e, file, _ := keepRig(t, contract.DeviceLaptop, `{"model": "opus"}`)
	keep(t, e)
	stored, _, err := SanitizeSettings([]byte(readText(t, file)))
	if err != nil {
		t.Fatal(err)
	}
	first, err := MergeSettings(stored, nil, nil, contract.HistoryRetentionDays)
	if err != nil || mustJSON(t, first)["cleanupPeriodDays"] != float64(3650) {
		t.Fatalf("on a server %s %v", first, err)
	}
	if again, err := MergeSettings(stored, first, stored, contract.HistoryRetentionDays); err != nil || string(again) != string(first) {
		t.Fatalf("again %s %v", again, err)
	}
}

// Claude Code deletes a conversation after 30 days without a number, or with one that it refuses. An administrator's counts
// before the user's, the last file of his folder before the others.
func TestKeepsFor(t *testing.T) {
	for name, tc := range map[string]struct {
		user, managed, more string
		days                float64
	}{
		"nothing":             {"", "", "", 30},
		"no number":           {`{"model":"opus"}`, "", "", 30},
		"the user's":          {`{"cleanupPeriodDays":90}`, "", "", 90},
		"half a day":          {`{"cleanupPeriodDays":0.5}`, "", "", 30},
		"zero":                {`{"cleanupPeriodDays":0}`, "", "", 30},
		"a word":              {`{"cleanupPeriodDays":"90"}`, "", "", 30},
		"a huge one":          {`{"cleanupPeriodDays":1e30}`, "", "", keepDays},
		"broken":              {`{"cleanupPeriodDays":`, "", "", 30},
		"the administrator's": {`{"cleanupPeriodDays":90}`, `{"cleanupPeriodDays":7}`, "", 7},
		"his folder's":        {`{"cleanupPeriodDays":90}`, `{"cleanupPeriodDays":7}`, `{"cleanupPeriodDays":5}`, 5},
	} {
		t.Run(name, func(t *testing.T) {
			e, _, managed := keepRig(t, contract.DeviceLaptop, tc.user)
			if tc.managed != "" {
				writeFile(t, managed, tc.managed)
			}
			if tc.more != "" {
				writeFile(t, filepath.Join(filepath.Dir(managed), "managed-settings.d", "10-days.json"), tc.more)
			}
			got, err := e.a.KeepsFor(context.Background())
			if want := time.Duration(tc.days * float64(24*time.Hour)); err != nil || got != want {
				t.Errorf("KeepsFor = %v, %v; want %v", got, err, want)
			}
		})
	}
}
