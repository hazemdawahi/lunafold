package claude

import (
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestCommandIsLunafold(t *testing.T) {
	for cmd, want := range map[string]bool{
		"/Applications/Lunafold Beta.app/Contents/MacOS/lunafold": true,
		`"/Users/sam/My Tools/lunafold" hook Stop`:                true,
		"'/opt/lunafold' hook Stop":                               true,
		"/usr/local/bin/lunafold hook Stop":                       true,
		"lunafold":                                                true,
		`C:\Users\John Smith\.lunafold\bin\lunafold.exe`:          true,
		`"C:\Users\John Smith\.lunafold\bin\Lunafold.EXE" hook x`: true,
		`D:/tools/LUNAFOLD.exe hook Stop`:                         true,
		`C:\tools\lunafoldw.exe`:                                  false,
		"/usr/local/bin/lunafold-helper":                          false,
		"/usr/local/bin/notify lunafold-done":                     false,
		`"/Users/sam/My Tools/notify" lunafold`:                   false,
		`"unterminated lunafold`:                                  false,
		"":                                                        false,
	} {
		if got := commandIsLunafold(cmd); got != want {
			t.Errorf("commandIsLunafold(%q) = %v, want %v", cmd, got, want)
		}
	}
}

// hooks install writes the absolute path as command; a path with spaces is still Lunafold's
// (state.md §14.1 step 3).
func TestSanitizeDropsInstalledHooksWithSpacesInPath(t *testing.T) {
	in := `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"/Applications/Lunafold Beta.app/Contents/MacOS/lunafold","args":["hook","Stop"]}]},{"hooks":[{"type":"command","command":"say done"}]}]}}`
	out, reds, err := SanitizeSettings([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "Lunafold Beta") || !strings.Contains(string(out), "say done") {
		t.Fatalf("sanitized %s", out)
	}
	if r := redactionSet(reds); len(r) != 1 || r["settings.json:/hooks/Stop/0"] != contract.RedactionLunafoldHook {
		t.Fatalf("redactions %v", r)
	}
}
