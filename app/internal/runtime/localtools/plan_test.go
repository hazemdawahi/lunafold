//go:build !windows

package localtools

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

func TestPlan(t *testing.T) {
	other := func(name, version, source string) List {
		return List{Computer: "gpu-box", Tools: []Tool{{Name: name, Version: version, Source: source}}}
	}
	for _, c := range []struct {
		name    string
		mine    List
		others  []List
		mem     Memory
		version string
		kind    Kind
		why     string
	}{
		{name: "missing here", others: []List{tools("tsx@4.1.0")}, version: "4.1.0", kind: Install},
		{name: "the highest", others: []List{tools("tsx@4.9.0"), tools("tsx@4.10.0"), tools("tsx@4.2.0")}, version: "4.10.0", kind: Install},
		{name: "a release before a higher prerelease", others: []List{tools("tsx@5.0.0-beta.1"), tools("tsx@4.0.0")}, version: "4.0.0", kind: Install},
		{name: "a prerelease when there is no release", others: []List{tools("tsx@5.0.0-beta.1"), tools("tsx@5.0.0-beta.2")}, version: "5.0.0-beta.2", kind: Install},
		{name: "a version before no version", others: []List{other("tsx", "file:../x", SourcePublic), tools("tsx@4.0.0")}, version: "4.0.0", kind: Install},
		{name: "one list knows that it is public", others: []List{other("tsx", "4.0.0", ""), tools("tsx@4.0.0")}, version: "4.0.0", kind: Install},
		{name: "here at another version", mine: tools("tsx@3.0.0"), others: []List{tools("tsx@4.0.0")}},
		{name: "from elsewhere", others: []List{other("tsx", "4.0.0", SourceOther)}, version: "4.0.0", kind: Cannot, why: "public registry"},
		{name: "the list does not say", others: []List{other("tsx", "4.0.0", "")}, version: "4.0.0", kind: Cannot, why: "public registry"},
		{name: "removed here", mem: Memory{Had: map[string]bool{"tsx": true}}, others: []List{tools("tsx@4.0.0")}, version: "4.0.0", kind: Cannot, why: "you removed it"},
		{name: "waits", mem: Memory{Tries: map[string]Tries{"tsx": {Version: "4.0.0", Kind: Wait, Next: t0.Add(time.Hour), Why: "w"}}}, others: []List{tools("tsx@4.0.0")}, version: "4.0.0", kind: Wait, why: "w"},
		{name: "was held", mem: Memory{Tries: map[string]Tries{"tsx": {Version: "4.0.0", Kind: Held, Next: t0.Add(time.Hour), Why: "h"}}}, others: []List{tools("tsx@4.0.0")}, version: "4.0.0", kind: Held, why: "h"},
		{name: "waited", mem: Memory{Tries: map[string]Tries{"tsx": {Version: "4.0.0", Kind: Wait, Next: t0, Why: "w"}}}, others: []List{tools("tsx@4.0.0")}, version: "4.0.0", kind: Install},
		{name: "another version waits", mem: Memory{Tries: map[string]Tries{"tsx": {Version: "4.0.0", Kind: Wait, Next: t0.Add(time.Hour)}}}, others: []List{tools("tsx@4.1.0")}, version: "4.1.0", kind: Install},
		{name: "npm itself", others: []List{tools("npm@12.0.0", "corepack@0.30.0", "lunafold@0.1.3")}},
		{name: "the agents", others: []List{tools("@anthropic-ai/claude-code@2.1.347", "@openai/codex@0.178.0", "@google/gemini-cli@0.74.1")}},
	} {
		t.Run(c.name, func(t *testing.T) {
			steps := Plan(c.mine, c.others, c.mem, t0)
			if c.kind == "" {
				if len(steps) != 0 {
					t.Fatalf("got %+v, want nothing", steps)
				}
				return
			}
			if len(steps) != 1 || steps[0].Kind != c.kind || steps[0].Version != c.version || !strings.Contains(steps[0].Why, c.why) || (c.why == "") != (steps[0].Why == "") {
				t.Fatalf("got %+v", steps)
			}
		})
	}
}

func TestPlanRefusesNamesThatAreNone(t *testing.T) {
	bad := List{Tools: []Tool{
		{Name: "--registry=http://x", Version: "1.0.0", Source: SourcePublic}, {Name: "../x", Version: "1.0.0", Source: SourcePublic},
		{Name: "a b", Version: "1.0.0", Source: SourcePublic}, {Name: "x\x1b[2J\u202e", Version: "1.0.0", Source: SourcePublic},
		{Name: "ok", Version: "latest", Source: SourcePublic}, {Name: "ok2", Version: "1.0.0 --force", Source: SourcePublic},
		{Name: "ok3", Version: "git+https://x/y", Source: SourcePublic}, {Name: "@a/../../b", Version: "1.0.0", Source: SourcePublic},
	}}
	steps := Plan(List{}, []List{bad}, Memory{}, t0)
	if len(steps) != len(bad.Tools) {
		t.Fatalf("%d steps", len(steps))
	}
	for _, s := range steps {
		if s.Kind != Cannot || strings.ContainsAny(s.Name+s.Version+s.Why, "\x1b\u202e") {
			t.Errorf("%+q", s)
		}
	}
}

func TestMemory(t *testing.T) {
	others := []List{tools("tsx@4.0.0")}
	n := &Npm{Folder: "/a", List: tools("tsx@4.0.0", "pnpm@9.0.0")}
	var mem Memory
	mem.See(n)
	n.List = tools("pnpm@9.0.0")
	mem.See(n)
	if s := Plan(n.List, others, mem, t0)[0]; s.Kind != Cannot {
		t.Errorf("a tool that the owner removed comes back: %+v", s)
	}
	n.Folder = "/b"
	mem.See(n)
	if s := Plan(n.List, others, mem, t0)[0]; s.Kind != Install {
		t.Errorf("another npm folder does not start anew: %+v", s)
	}

	// An hour after the first failure, a day after each later one, also after the memory was a file.
	at := t0
	for i, wait := range []time.Duration{time.Hour, 24 * time.Hour, 24 * time.Hour} {
		s := Plan(n.List, others, mem, at)[0]
		if s.Kind != Install {
			t.Fatalf("try %d: %+v", i, s)
		}
		s.Kind, s.Why = Wait, "npm could not install it"
		mem.Note(s, at)
		data, err := json.Marshal(mem)
		if err != nil {
			t.Fatal(err)
		}
		mem = Memory{}
		if err := json.Unmarshal(data, &mem); err != nil {
			t.Fatal(err)
		}
		at = at.Add(wait)
		early := Plan(n.List, others, mem, at.Add(-time.Second))[0]
		if early.Kind != Wait || !early.At.Equal(at) || early.Why == "" {
			t.Fatalf("try %d: %+v, want one at %v", i, early, at)
		}
		mem.Note(early, at.Add(-time.Second)) // what Plan said from the memory counts as no try
	}
	if mem.Tries["tsx"].Failed != 3 {
		t.Errorf("%+v", mem.Tries)
	}
	mem.Note(Step{Tool: tools("tsx@5.0.0").Tools[0], Kind: Wait}, at)
	if got := mem.Tries["tsx"]; got.Failed != 1 || !got.Next.Equal(at.Add(time.Hour)) {
		t.Errorf("another version starts with the failures of the one before: %+v", got)
	}
	mem.Note(Step{Tool: tools("tsx@5.0.0").Tools[0], Kind: Install}, at) // it was stopped
	if mem.Tries["tsx"].Failed != 1 {
		t.Errorf("a stop counts as a failure: %+v", mem.Tries)
	}
	mem.Note(Step{Tool: tools("tsx@5.0.0").Tools[0], Kind: Done}, at)
	if _, left := mem.Tries["tsx"]; left || !mem.Had["tsx"] {
		t.Errorf("%+v", mem)
	}
	mem.Note(Step{Tool: Tool{Name: "tsy", Version: "1.0.0"}, Kind: Cannot, Why: "Plan alone"}, at)
	if len(mem.Tries) != 0 {
		t.Errorf("%+v", mem.Tries)
	}
}
