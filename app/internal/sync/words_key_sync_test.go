package sync

import (
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The guide says of "a key inside any other file": `lunafold status` names such a file. It looks into a few settings files only.
func TestWordsAKeyInAnOrdinaryFileIsNotNamed(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	const key = "sk-ant-api03-fakefakefakefakefakefakefake"
	a.write("shop/.mcp.json", `{"mcpServers":{"x":{"env":{"ANTHROPIC_API_KEY":"`+key+`"}}}}`)
	a.write("shop/config.py", `ANTHROPIC_API_KEY = "`+key+`"`+"\n")
	a.write("shop/settings.json", `{"env":{"ANTHROPIC_API_KEY":"`+key+`"}}`)
	a.write("shop/notes.md", "my key: "+key+"\n")
	a.flush()
	for _, p := range []string{"shop/.mcp.json", "shop/config.py", "shop/settings.json", "shop/notes.md"} {
		c.mustEntry(p) // all four went to the hub
	}
	named := map[string]bool{}
	for _, w := range a.report().Warnings {
		p, _ := w.Details["path"].(string)
		t.Logf("named: %s %s", w.Code, p)
		named[p] = true
	}
	if !named["shop/.mcp.json"] {
		t.Error("the control: .mcp.json is not named")
	}
	for _, p := range []string{"shop/config.py", "shop/settings.json", "shop/notes.md"} {
		if !named[p] {
			t.Errorf("%s went up with a key in it, and nothing names it", p)
		}
	}
}
