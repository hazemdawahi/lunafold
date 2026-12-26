package cli

import (
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// LUNAFOLD_SESSIONS goes from the environment through the daemon's and the runner's options and their node to the state
// sync of an agent. So far the hub is told the same with it and without (config.md §3, D-1080).
func TestTheSwitchReachesTheDaemonAndTheRunner(t *testing.T) {
	for _, command := range []string{"daemon", "runner"} {
		t.Run(command, func(t *testing.T) {
			if command == "runner" && runtime.GOOS == "windows" {
				t.Skip("a server runs Linux")
			}
			hellos := map[string]string{}
			for _, sessions := range []string{"LUNAFOLD_SESSIONS=on", "LUNAFOLD_SESSIONS=ON", ""} {
				r := newRig(t, command == "daemon")
				e, _, errOut := r.env("", command)
				e.Environ = []string{"LUNAFOLD_TEST_HOOKS=1"}
				if command == "runner" {
					data := filepath.Join(r.home, "data")
					e.Environ = append(e.Environ, "LUNAFOLD_ROUTER_URL="+r.router.URL, "LUNAFOLD_MACHINE_TOKEN="+cliToken, "LUNAFOLD_PROVIDER=local",
						"LUNAFOLD_IDLE_EXIT=0", "LUNAFOLD_PATH_MODE=rewrite", "LUNAFOLD_DATA="+data, "HOME="+r.home, "CLAUDE_CODE_TMPDIR="+r.home,
						`LUNAFOLD_ACP_AGENT_COMMAND=["/bin/fake-acp-agent"]`)
				}
				if sessions != "" {
					e.Environ = append(e.Environ, sessions)
				}
				told := make(chan bool, 8)
				e.Components.AgentSync = func(d contract.AgentDeps) (contract.AgentStateSync, error) {
					told <- d.BackgroundOnly
					return fakes.NewAgentState(), nil
				}
				ctx, stop := context.WithCancel(t.Context())
				ended := make(chan int, 1)
				go func() { ended <- Run(ctx, e) }()
				said := r.router.WaitFor(30*time.Second, func([]contract.Message) bool { return len(r.router.Hellos()) > 0 })
				stop()
				if code := <-ended; !said {
					t.Fatalf("%q: no hello, exit %d: %s", sessions, code, errOut)
				}
				if got, want := <-told, sessions != "LUNAFOLD_SESSIONS=on"; got != want {
					t.Errorf("%q: BackgroundOnly is %v at the agent", sessions, got)
				}
				h := r.router.Hellos()[0]
				b, err := json.Marshal([]any{h.Capabilities, h.Agents})
				if err != nil {
					t.Fatal(err)
				}
				hellos[sessions] = string(b)
			}
			for sessions, h := range hellos {
				if h != hellos["LUNAFOLD_SESSIONS=on"] {
					t.Errorf("%q: the hub is told\n%s\nand with on\n%s", sessions, h, hellos["LUNAFOLD_SESSIONS=on"])
				}
			}
		})
	}
}

// The commands of a server's container give the runner's options no node, so nothing there shows the value: each place in
// this package that makes options of the daemon or the runner names it.
func TestEveryOptionsNameTheSwitch(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]int{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			sel, ok := lit.Type.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Options" {
				return true
			}
			pkg, _ := sel.X.(*ast.Ident)
			if pkg == nil || pkg.Name != "daemon" && pkg.Name != "runner" {
				return true
			}
			found[pkg.Name]++
			for _, el := range lit.Elts {
				if kv, ok := el.(*ast.KeyValueExpr); ok {
					if key, ok := kv.Key.(*ast.Ident); ok && key.Name == "BackgroundOnly" {
						return true
					}
				}
			}
			t.Errorf("%s makes %s.Options without BackgroundOnly", name, pkg.Name)
			return true
		})
	}
	if found["daemon"] != 1 || found["runner"] != 4 {
		t.Errorf("found %v", found)
	}
}
