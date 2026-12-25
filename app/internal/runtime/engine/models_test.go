package engine

import (
	"cmp"
	"context"
	"encoding/json"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// namer knows the names of its agent's models; last is the model of the last reply.
type namer struct {
	*fakes.Adapter
	last string
}

func (n *namer) ModelName(m contract.ListedModel) string {
	return cmp.Or(map[string]string{"m-5-6": "Big 5.6", "m-5-5": "Small 5.5", "default": "Default"}[m.Value], m.Name, m.Value)
}

func (n *namer) LastModel(context.Context, string) string { return n.last }

// §3.13: a page gets the names of the adapter, and as the current model the one that answered last, until another is chosen.
func TestModelNames(t *testing.T) {
	n := &namer{Adapter: fakes.NewAdapter()}
	s := newHarness(t).e.newSession(Agent{Adapter: n}, sidA, 1, "sp", "demo", t.TempDir())
	list := func(current string) string {
		return `{"id":"model","category":"model","type":"select","currentValue":"` + current + `","options":[{"value":"default","name":"Default (recommended)"},` +
			`{"value":"big","name":"Big"},{"value":"m-5-5","name":"s"},{"value":"own","name":"My own","description":"Kept"}]}`
	}
	is := func(when, current string, names ...string) {
		t.Helper()
		options, _ := s.snapshot.ConfigOptions.Get()
		var o struct {
			ID, Type, CurrentValue string
			Options                []contract.ListedModel
		}
		if len(options) != 2 || json.Unmarshal(options[1], &o) != nil || o.ID != "model" || o.Type != "select" || o.CurrentValue != current || len(o.Options) != len(names) {
			t.Fatalf("%s: %s, want %s of %v", when, options, current, names)
		}
		for i, name := range names {
			if o.Options[i].Name != name {
				t.Errorf("%s: %q, want %q", when, o.Options[i].Name, name)
			}
		}
	}
	other := `{"id":"effort","category":"thought_level","currentValue":"high"}`
	answers := func(model string) { n.last = model; s.noteAnswer() }
	chooses := func(model string) {
		s.update(contract.AcpSessionUpdate(`{"sessionUpdate":"config_option_update","configOptions":[`+other+`,`+list(model)+`]}`), "")
	}
	if mode := s.noteStart(json.RawMessage(`{"configOptions":[` + other + `,` + list("default") + `]}`)); mode != "" {
		t.Errorf("mode %q", mode)
	}
	is("at the start", "default", "Default", "Big", "Small 5.5", "My own")
	answers("m-5-6")
	is("after a reply", "default", "Default (Big 5.6)", "Big", "Small 5.5", "My own")
	chooses("default")
	is("the same choice again", "default", "Default (Big 5.6)", "Big", "Small 5.5", "My own")
	chooses("big")
	is("another choice", "big", "Default", "Big", "Small 5.5", "My own")
	answers("m-5-6")
	is("a reply in the chosen one", "big", "Default", "Big 5.6", "Small 5.5", "My own")
	answers("m-5-5")
	is("a reply in another one of the list", "m-5-5", "Default", "Big", "Small 5.5", "My own")
	answers("x-1")
	is("a reply in one that the list lacks", "x-1", "Default", "Big", "Small 5.5", "My own", "x-1")
	answers("")
	is("a reply that does not say", "x-1", "Default", "Big", "Small 5.5", "My own", "x-1")
	if options, _ := s.snapshot.ConfigOptions.Get(); string(options[0]) != other {
		t.Errorf("another option is %s", options[0])
	}
}
