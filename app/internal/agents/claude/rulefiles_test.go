package claude

import "testing"

func TestHasRules(t *testing.T) {
	a := &Adapter{}
	for path, want := range map[string]bool{
		".claude/settings.json": true, "shop/.claude/settings.local.json": true, "a/b/.claude/settings.json": true,
		"shop/.claude/settings.json.bak": false, "shop/claude/settings.json": false, "x.claude/settings.json": false, ".claude/agents/settings.json": false,
	} {
		if got := a.HasRules(path); got != want {
			t.Errorf("HasRules(%q) = %v", path, got)
		}
	}
}

func TestTakesBack(t *testing.T) {
	a := &Adapter{}
	const before = `{"permissions":{"allow":["Bash(ls)","Bash(rm:*)"],"deny":["Read(./a)"]},"enabledMcpjsonServers":["db"]}`
	for name, c := range map[string]struct {
		now  string
		want bool
	}{
		"nothing changed":       {before, false},
		"added":                 {`{"permissions":{"allow":["Bash(date)","Bash(ls)","Bash(rm:*)"],"deny":["Read(./a)"],"ask":["x"]},"enabledMcpjsonServers":["db"]}`, false},
		"another key":           {`{"model":"m","permissions":{"allow":["Bash(ls)","Bash(rm:*)"],"deny":["Read(./a)"]},"enabledMcpjsonServers":["db"]}`, false},
		"in the other spelling": {`{"permissions":{"allow":["Bash(ls)","Bash(rm *)"],"deny":["Read(./a)"]},"enabledMcpjsonServers":["db"]}`, false},
		"an allow":              {`{"permissions":{"allow":["Bash(ls)"],"deny":["Read(./a)"]},"enabledMcpjsonServers":["db"]}`, true},
		"moved to deny":         {`{"permissions":{"allow":["Bash(ls)"],"deny":["Read(./a)","Bash(rm:*)"]},"enabledMcpjsonServers":["db"]}`, true},
		"a deny":                {`{"permissions":{"allow":["Bash(ls)","Bash(rm:*)"]},"enabledMcpjsonServers":["db"]}`, true},
		"a server of .mcp.json": {`{"permissions":{"allow":["Bash(ls)","Bash(rm:*)"],"deny":["Read(./a)"]}}`, true},
		"all":                   {`{}`, true},
		"no JSON":               {`{"permissions":{"allow":["Bash(ls)",]}}`, true},
		"gone":                  {"", true},
	} {
		if got := a.TakesBack([]byte(before), []byte(c.now)); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
	if a.TakesBack([]byte(`{"model":"m"}`), nil) {
		t.Error("a file without rules takes none back")
	}
}

// What the machine added itself comes back into the laptop's version, and nothing that the laptop took out of it.
func TestPutBack(t *testing.T) {
	const base = `{"permissions":{"allow":["Bash(ls)","Bash(rm:*)"]},"env":{"A":"1"},"model":"m","old":true}`
	for _, c := range []struct{ name, own, taken, base, want string }{
		{"its own approval", `{"permissions":{"allow":["Bash(ls)","Bash(rm:*)","Bash(npm test)"]},"env":{"A":"1"},"model":"m","old":true}`,
			`{"permissions":{"allow":["Bash(ls)"]},"env":{"A":"1"},"model":"m","old":true}`, base,
			`{"permissions":{"allow":["Bash(ls)","Bash(npm test)"]},"env":{"A":"1"},"model":"m","old":true}`},
		{"the lists are gone", `{"permissions":{"allow":["Bash(ls)","Bash(npm test)"],"deny":["x"]},"enabledMcpjsonServers":["db"]}`,
			`{}`, `{"permissions":{"allow":["Bash(ls)"]}}`, `{"permissions":{"allow":["Bash(npm test)"],"deny":["x"]},"enabledMcpjsonServers":["db"]}`},
		{"other keys: only what the laptop left as it was", `{"permissions":{"allow":["Bash(ls)","Bash(rm:*)"],"defaultMode":"plan"},"env":{"A":"2"},"model":"n","hooks":{}}`,
			`{"permissions":{"allow":["Bash(ls)"]},"env":{"A":"1"},"model":"o","old":true}`, base,
			`{"permissions":{"allow":["Bash(ls)"],"defaultMode":"plan"},"env":{"A":"2"},"model":"o","hooks":{}}`},
		{"nothing of its own", base, `{"permissions":{"allow":["Bash(ls)","Bash(ls)"]}}`, base, ""},
		{"nothing of its own, no permissions left", base, `{"env":{"A":"1"},"model":"m","old":true}`, base, ""},
		{"no base", `{"permissions":{"allow":["own"]}}`, `{}`, "", ""},
		{"its own copy is no JSON", `{"permissions":`, `{}`, base, ""},
	} {
		out, err := (&Adapter{}).PutBack([]byte(c.taken), []byte(c.own), []byte(c.base))
		if err != nil || c.want == "" && out != nil || c.want != "" && compact(t, out) != c.want {
			t.Errorf("%s: %s, %v, want %s", c.name, out, err, c.want)
		}
	}
	if out, err := (&Adapter{}).PutBack([]byte(`{"a":`), []byte(base), []byte(base)); err == nil {
		t.Errorf("a laptop's version that is no JSON: %s", out)
	}
}
