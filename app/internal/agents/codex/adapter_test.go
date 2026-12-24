package codex

import (
	"path/filepath"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestNew(t *testing.T) {
	home := t.TempDir()
	for _, c := range []struct {
		o                  Options
		codexHome, adapter string
	}{
		{Options{Role: contract.DeviceLaptop, Home: home}, filepath.Join(home, ".codex"),
			filepath.Join(home, ".lunafold", "agents", "codex-acp", contract.CodexAcpVersion)},
		{Options{Role: contract.DeviceMachine, Home: home, DataDir: filepath.Join(home, "vol"), Owner: &contract.FileOwner{}}, filepath.Join(home, "vol", "codex-home"),
			filepath.Join(home, "vol", "codex-acp", contract.CodexAcpVersion)},
		{Options{Role: contract.DeviceLaptop, Home: home, CodexHome: filepath.Join(home, "x") + "/", AdapterPrefix: filepath.Join(home, "y")}, filepath.Join(home, "x"), filepath.Join(home, "y")},
	} {
		a, err := New(c.o)
		if err != nil || a.CodexHome() != c.codexHome || a.o.AdapterPrefix != c.adapter {
			t.Errorf("%+v: %+v %v", c.o, a, err)
		}
	}
	for _, o := range []Options{{Home: home}, {Role: "phone", Home: home}, {Role: contract.DeviceLaptop, Home: "relative"},
		{Role: contract.DeviceLaptop, Home: home, CodexHome: "relative"}, {Role: contract.DeviceLaptop, Home: home, Executable: "codex"}} {
		if a, err := New(o); a != nil || !contract.IsCode(err, contract.CodeInvalidRequest) {
			t.Errorf("%+v: %v", o, err)
		}
	}
	a, err := NewAdapter(contract.DeviceLaptop, "", home)
	if err != nil || a.Kind() != "codex" || a.Capabilities().BuiltInContinuation || a.Hooks() != nil || a.SessionMeta("") != nil {
		t.Fatalf("%+v %v", a, err)
	}
}
