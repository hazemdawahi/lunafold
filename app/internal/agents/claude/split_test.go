package claude

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Split changes the id at the top of each line and in the paths of what the new session gets, and no other byte.
func TestSplit(t *testing.T) {
	e := newEnv(t, contract.DeviceLaptop, nil)
	const other = "11111111-2222-4333-8444-555555555555"
	seed := [16]byte{0: 0xab, 6: 0xff, 8: 0xff, 15: 1}
	thought := `{"type":"assistant","uuid":"a1","sessionId":"` + testSID + `","message":{"id":"m1","role":"assistant","content":[` +
		`{"type":"thinking","thinking":"see /p/` + testSID + `/tool-results/a.txt \u0041","signature":"` + testSID + `=="},` +
		`{"type":"tool_use","id":"t1","name":"Read","input":{"file_path":"/p/` + testSID + `/tool-results/a.txt","sessionId":"` + testSID + `"}}]}}` + "\n"
	saved := func(sep string) string {
		return `{"type":"user","uuid":"` + testSID + `","sessionId":"` + testSID + `","forkedFrom":{"sessionId":"` + other + `","messageUuid":"x"},"message":{"role":"user",` +
			`"content":[{"type":"tool_result","tool_use_id":"t1","content":[{"type":"text","text":"saved to ` + sep + `p` + sep + testSID + sep + `tool-results` + sep + `a.txt, ` +
			`not ` + sep + testSID + sep + `subagents, id ` + testSID + `"}]}]},"toolUseResult":{"path":"` + sep + `file-history` + sep + testSID + sep + `x@v1"}}` + "\n"
	}
	text := userPrompt(t, "u1", e.space, "Fix\nthe login", 0) + thought + saved("/") + saved(`\\`) + "no JSON " + testSID + "\n"
	id, out, err := e.a.Split(testSID, []byte(text), seed, "My PC")
	if err != nil {
		t.Fatal(err)
	}
	if !SessionIDRe.MatchString(id) || id[14] != '4' || !strings.ContainsRune("89ab", rune(id[19])) {
		t.Errorf("the id %s is not one of Claude's form", id)
	}
	top := func(s string) string {
		return strings.ReplaceAll(s, `","sessionId":"`+testSID+`","`, `","sessionId":"`+id+`","`)
	}
	want := strings.ReplaceAll(userPrompt(t, "u1", e.space, "Fix\nthe login", 0), testSID, id) + top(thought)
	for _, sep := range []string{"/", `\\`} {
		s := top(saved(sep))
		s = strings.ReplaceAll(s, testSID+sep+"tool-results", id+sep+"tool-results")
		want += strings.ReplaceAll(s, "file-history"+sep+testSID, "file-history"+sep+id)
	}
	want += "no JSON " + testSID + "\n" + `{"type":"custom-title","customTitle":"Fix the login (My PC)","sessionId":"` + id + `"}` + "\n"
	if string(out) != want {
		t.Errorf("got\n%s\nwant\n%s", out, want)
	}
	if !strings.Contains(text, testSID) || strings.Contains(text, id) {
		t.Error("the text that came in changed")
	}
}

func TestSplitTitles(t *testing.T) {
	e := newEnv(t, contract.DeviceLaptop, nil)
	prompt := userPrompt(t, "u1", e.space, "Fix the login", 0)
	named := func(kind, field, title string) string {
		return line(t, map[string]any{"type": kind, field: title, "sessionId": testSID})
	}
	ai, custom := named("ai-title", "aiTitle", "Login work"), named("custom-title", "customTitle", "Mine")
	for name, c := range map[string]struct{ text, want string }{
		"the first prompt":       {prompt, "Fix the login (My PC)"},
		"the agent's":            {prompt + ai, "Login work (My PC)"},
		"the person's":           {custom + prompt + ai, "Mine (My PC)"},
		"split here before":      {prompt + named("custom-title", "customTitle", "Mine (My PC)"), "Mine (My PC)"},
		"split elsewhere before": {prompt + named("custom-title", "customTitle", "Mine (MacBook)"), "Mine (MacBook) (My PC)"},
		"no title":               {assistant(t, "a1", "m1", 1, nil, textBlk("hi")), "(My PC)"},
		"a cut last line":        {strings.TrimSuffix(prompt, "\n"), "Fix the login (My PC)"},
	} {
		_, out, err := e.a.Split(testSID, []byte(c.text), [16]byte{}, "My PC")
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		var last struct {
			Type, CustomTitle string
		}
		if err := json.Unmarshal([]byte(lines[len(lines)-1]), &last); err != nil || last.Type != "custom-title" || last.CustomTitle != c.want {
			t.Errorf("%s: %+v, %v", name, last, err)
		}
	}
	for _, sid := range []string{"", "../x"} {
		if _, _, err := e.a.Split(sid, []byte(prompt), [16]byte{}, "My PC"); !contract.IsCode(err, contract.CodeNotSupported) {
			t.Errorf("%q: %v", sid, err)
		}
	}
	if _, _, err := e.a.Split(testSID, nil, [16]byte{}, "My PC"); !contract.IsCode(err, contract.CodeNotSupported) {
		t.Errorf("nothing: %v", err)
	}
}
