package profiles

import (
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What a hello reads (agent-profiles.md §11.4). With a whole agent: internal/agents/basic, TestHello.
func TestModesOf(t *testing.T) {
	for answer, want := range map[string]string{
		`{"modes": {"currentModeId": "b", "availableModes": [{"id": "a", "name": "A"}, {"id": "b"}, {"id": ""}]}}`:                                                             "b=b a=A ",
		`{"modes": {"currentModeId": "x", "availableModes": [{"id": "a", "name": "A"}]}, "configOptions": [{"id": "mode", "currentValue": "z", "options": [{"value": "z"}]}]}`: "a=A ",
		`{"configOptions": [{"id": "model", "category": "model", "currentValue": "m", "options": [{"value": "m"}]},
			{"id": "how", "category": "mode", "currentValue": "q", "options": [{"value": "p", "name": "P"}, {"group": "g", "name": "More", "options": [{"value": "q", "name": "Q"}]}]}]}`: "q=Q p=P ",
		`{"configOptions": [{"id": "mode", "category": "other", "options": [{"value": "p"}]}], "modes": null}`: "",
		`null`: "", `{"modes": []}`: "",
	} {
		got := ""
		for _, m := range ModesOf([]byte(answer)) {
			got += m.ID + "=" + m.Name + " "
		}
		if got != want {
			t.Errorf("%s: %q, not %q", answer, got, want)
		}
	}
}

func TestUsableSignIn(t *testing.T) {
	way := func(name string) contract.ListedSignIn {
		return contract.ListedSignIn{ID: "x", Type: contract.SignInTerminal, Env: map[string]string{"FINE": "1", name: "1"}}
	}
	for _, name := range []string{"PATH", "Path", "HOME", "http_proxy", "HTTPS_PROXY", "NODE_OPTIONS", "LD_PRELOAD", "DYLD_INSERT_LIBRARIES", "PYTHONPATH", "BASH_ENV",
		"PERL5LIB", "JAVA_TOOL_OPTIONS", "_JAVA_OPTIONS", "SSL_CERT_FILE", "NODE_EXTRA_CA_CERTS", "ANTHROPIC_BASE_URL", "LUNAFOLD_X"} {
		if UsableSignIn(way(name)) {
			t.Errorf("a way that sets %s is used", name)
		}
	}
	for _, w := range []contract.ListedSignIn{{ID: "x", Type: "env_var"}, {Type: contract.SignInAgent}, {ID: "x"}} {
		if UsableSignIn(w) {
			t.Errorf("%+v is used", w)
		}
	}
	if !UsableSignIn(way("ACME_LOGIN")) || !UsableSignIn(contract.ListedSignIn{ID: "x", Type: contract.SignInAgent}) {
		t.Error("a good way is not used")
	}
}
