package contract

import (
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func init() {
	registry["copies/LocalCopy"] = ctor[LocalCopy]()
	registry["copies/CopyList"] = ctor[CopyList]()
	registry["copies/CopyReviewRules"] = ctor[CopyReviewRules]()
}

// The lists of states, refusals and reasons are the schema's, in its order.
func TestCopyEnums(t *testing.T) {
	enum := func(def string) (out []string) {
		for _, v := range schemas(t).def("copies/" + def).v.(map[string]any)["enum"].([]any) {
			out = append(out, v.(string))
		}
		return out
	}
	names := func(list any) (out []string) {
		for v := reflect.ValueOf(list); len(out) < v.Len(); {
			out = append(out, v.Index(len(out)).String())
		}
		return out
	}
	for def, list := range map[string]any{"CopyState": CopyStates, "CopyRefusal": CopyRefusals, "CopyReason": CopyReasons} {
		if got, want := names(list), enum(def); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: Go %v, schema %v", def, got, want)
		}
	}
}

func TestCopyReviewRules(t *testing.T) {
	var want CopyReviewRules
	readJSON(t, filepath.Join(contractsDir, "examples", "copies", "CopyReviewRules.json"), &want)
	if !reflect.DeepEqual(CopyReviewRuleLists, want) {
		t.Errorf("CopyReviewRuleLists differ from examples/copies/CopyReviewRules.json")
	}
	const changed, added = false, true
	for _, c := range []struct {
		path  string
		added bool
		want  CopyReason
	}{
		{"src/login.ts", changed, ""},
		{"src/login.ts", added, ""},
		{"docs/testing.md", changed, ""},
		{"src/latest.go", changed, ""},
		{"package.json", changed, ""}, // the caller looks at its scripts
		{"package-lock.json", changed, ""},
		{".lunafold/check.sh", changed, CopyReasonChecks},
		{".lunafold/copy.sh", added, CopyReasonChecks},
		{"tests/login.test.ts", changed, CopyReasonTests},
		{"tests/login.test.ts", added, ""},
		{"pkg/sync/apply_test.go", changed, CopyReasonTests},
		{"src/test/java/AppTest.java", changed, CopyReasonTests},
		{"playwright.config.ts", added, CopyReasonTests},
		{"Makefile", changed, CopyReasonBuild},
		{"services/api/Dockerfile", added, CopyReasonBuild},
		{".github/workflows/ci.yml", changed, CopyReasonBuild},
		{".claude/settings.json", changed, CopyReasonRuns},
		{".codex/config.toml", added, CopyReasonRuns}, // an agent's files in a project: by its profile
		{".agents/skills/x/run.sh", added, CopyReasonRuns},
		{"opencode.json", changed, CopyReasonRuns},
		{".cursor/mcp.json", added, CopyReasonRuns},
		{".cargo/config.toml", added, CopyReasonRuns},
		{"tests/conftest.py", added, CopyReasonTests}, // it says how the tests run, so a new one waits as well
		{"vite.config.ts", changed, CopyReasonTests},
		{"setup.cfg", added, CopyReasonTests},
		{".husky/pre-commit", changed, CopyReasonRuns},
		{".vscode/tasks.json", changed, CopyReasonRuns},
		{".VSCODE/tasks.json", changed, CopyReasonRuns},
		{"config/.env.production", added, CopyReasonKey},
		{".env.example", changed, ""},
		{"certs/dev.pem", added, CopyReasonKey},
	} {
		if got := CopyReasonOf(c.path, c.added); got != c.want {
			t.Errorf("CopyReasonOf(%q, added %t) = %q, want %q", c.path, c.added, got, c.want)
		}
	}
}

// A copy gets what each agent reads at a project's top, also an agent that was added since.
func TestCopyLocalFiles(t *testing.T) {
	for _, p := range AgentProfiles() {
		for _, name := range p.ProjectFiles.ForceInclude {
			if has := slices.Contains(CopyLocalFiles, name); has == strings.Contains(name, "/") {
				t.Errorf("%s of %s: %t", name, p.Name, has)
			}
		}
	}
	for _, name := range []string{"CLAUDE.md", "AGENTS.md", "GEMINI.md", ".mcp.json", CopyCheckScript, CopyCopyScript} {
		if !slices.Contains(CopyLocalFiles, name) {
			t.Errorf("%s is missing in %v", name, CopyLocalFiles)
		}
	}
}

func TestCopyRefusalOf(t *testing.T) {
	err := RefuseCopy(CopyRefusalNoCommit, nil, "%s has no commit yet", "shop")
	if CopyRefusalOf(err) != CopyRefusalNoCommit || CodeOf(err) != CodeInvalidState || err.Details["paths"] != nil {
		t.Errorf("%v %v", err, err.Details)
	}
	if got := CopyRefusalOf(NewError(CodeNotFound, "")); got != "" {
		t.Errorf("not_found is no refusal, got %q", got)
	}
	if !IsCopiesFolder(CopiesFolderIgnore) || IsCopiesFolder("*\n") {
		t.Error("a copies folder is known by its .gitignore")
	}
}
