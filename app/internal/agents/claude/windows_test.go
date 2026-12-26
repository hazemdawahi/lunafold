package claude

import (
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestWindowsTmpRoot(t *testing.T) {
	for _, c := range []struct {
		want string
		env  []string
	}{
		{`C:\Users\alice\AppData\Local\Temp\claude`, []string{`Temp=C:\Users\alice\AppData\Local\Temp`, `TMP=C:\other`}},
		{`C:\Users\JOHNSM~1\AppData\Local\Temp\claude`, []string{`TMP=C:\Users\JOHNSM~1\AppData\Local\Temp\`}},
		{`D:\t\claude`, []string{`TEMP=C:\x`, `claude_code_tmpdir=D:/t`}},
		{`C:\x\claude`, []string{`TEMP=C:\x`, `CLAUDE_CODE_TMPDIR=t`}},
		{`C:\Windows\temp\claude`, []string{`SystemRoot=C:\Windows`}},
		{``, nil},
	} {
		if got := WindowsTmpRoot(c.env); got != c.want {
			t.Errorf("%q: got %q, want %q", c.env, got, c.want)
		}
	}
}

// Windows looks a variable up without regard to case, so what Lunafold keeps from an agent is kept from it in every spelling.
func TestVariablesInAnyCase(t *testing.T) {
	was := foldsVars
	foldsVars = true
	defer func() { foldsVars = was }()
	e := newEnv(t, contract.DeviceLaptop, []string{`Path=C:\Windows`, "claude_code_oauth_token=old", "Lunafold_Device_Token=lfd_fake",
		"Claude_Code_Skip_Prompt_History=1", "claude_config_dir=x", "anthropic_api_key=old", "Editor=vim", `UserProfile=C:\Users\old`})
	env, err := e.a.AgentEnv(contract.SpawnOptions{Home: `C:\Users\alice`, Credential: &contract.AgentCredential{Kind: contract.AuthAPIKey, Value: "new"},
		ExtraEnv: []string{`PATH=D:\tools`, "aws_region=x", "fly_app=x", "claude_code_transcript_local_gc=1", "Anthropic_Auth_Token=x", "lunafold_x=1"}})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		if _, twice := got[strings.ToUpper(k)]; twice {
			t.Errorf("%s is there twice", k)
		}
		got[strings.ToUpper(k)] = v
	}
	for k, want := range map[string]string{"PATH": `D:\tools`, "ANTHROPIC_API_KEY": "new", "EDITOR": "vim", "HOME": `C:\Users\alice`, "USERPROFILE": `C:\Users\alice`} {
		if got[k] != want {
			t.Errorf("%s = %q, want %q", k, got[k], want)
		}
	}
	for _, k := range []string{"CLAUDE_CODE_OAUTH_TOKEN", "LUNAFOLD_DEVICE_TOKEN", "CLAUDE_CODE_SKIP_PROMPT_HISTORY", "CLAUDE_CONFIG_DIR",
		"AWS_REGION", "FLY_APP", "CLAUDE_CODE_TRANSCRIPT_LOCAL_GC", "ANTHROPIC_AUTH_TOKEN", "LUNAFOLD_X"} {
		if v, ok := got[k]; ok {
			t.Errorf("%s=%s passed", k, v)
		}
	}
	if cred, _ := SelectCredential([]string{"anthropic_api_key=k"}); cred == nil || cred.Value != "k" {
		t.Errorf("the credential: %+v", cred)
	}
}

func TestWindowsNames(t *testing.T) {
	if got := windowsManagedSettings([]string{`PROGRAMFILES=D:\Programs`}); got != `D:\Programs\ClaudeCode\managed-settings.json` {
		t.Error(got)
	}
	if got := windowsManagedSettings(nil); got != `C:\Program Files\ClaudeCode\managed-settings.json` {
		t.Error(got)
	}
	for p, want := range map[string]bool{
		`C:\Users\John Smith\.lunafold\bin\lunafold.exe`: true, "C:/Users/alice/.lunafold/bin/Lunafold.EXE": true,
		"/Users/alice/.lunafold/bin/lunafold": true, "lunafold": true,
		`C:\x\lunafoldw.exe`: false, `C:\lunafold.exe\claude.exe`: false, "/opt/lunafold/bin/notify": false, "": false,
	} {
		if isLunafoldProgram(p) != want {
			t.Errorf("isLunafoldProgram(%q) = %v", p, !want)
		}
	}
	names := []string{"-work-dev", "c--Users-alice-dev-shop", "C--Users-alice-dev"}
	for want, dir := range map[string]string{
		"C--Users-alice-dev-shop": "c--Users-alice-dev-shop", // typed in VS Code, with a small drive letter
		"C--Users-alice-dev":      "C--Users-alice-dev",
		"C--Users-alice-other":    "C--Users-alice-other",
	} {
		if got := sameProjectDir(names, want); got != dir {
			t.Errorf("%s: got %s, want %s", want, got, dir)
		}
	}
	if got := sameProjectDir([]string{"c--x", "C--x"}, "C--x"); got != "C--x" {
		t.Errorf("the exact name comes first: %s", got)
	}
	env := []string{"anthropic_api_key=old", "PATH=x", "Anthropic_Api_Key=new", "broken"}
	if got := lookupEnvFold(env, "ANTHROPIC_API_KEY"); got != "new" {
		t.Error(got)
	}
	if got := lookupEnvFold(env, "BROKEN"); got != "" {
		t.Error(got)
	}
}
