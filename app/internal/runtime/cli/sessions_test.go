package cli

import (
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// LUNAFOLD_SESSIONS goes from the environment through the daemon's and the runner's options and their node to the state
// sync of an agent. Without it the hub is told what the examples of the contracts say, and with on also what sessions of
// our own need (config.md §3, stream.md §5.1).
func TestTheSwitchReachesTheDaemonAndTheRunner(t *testing.T) {
	for _, command := range []string{"daemon", "runner"} {
		t.Run(command, func(t *testing.T) {
			if command == "runner" && runtime.GOOS == "windows" {
				t.Skip("a server runs Linux")
			}
			example := map[string]string{"daemon": "laptop", "runner": "machine"}[command]
			raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "contracts", "examples", "stream", "DeviceHelloMsg."+example+"-sessions-off.json"))
			if err != nil {
				t.Fatal(err)
			}
			var off contract.DeviceHelloMsg
			if err := json.Unmarshal(raw, &off); err != nil {
				t.Fatal(err)
			}
			if command == "daemon" && contract.HostOS() == contract.OSWindows { // D-762, D-529
				off.Capabilities = slices.DeleteFunc(off.Capabilities, func(c contract.Capability) bool {
					return c == contract.CapabilityPower || c == contract.CapabilityForwards
				})
			}
			for _, sessions := range []string{"LUNAFOLD_SESSIONS=on", "LUNAFOLD_SESSIONS=ON", ""} {
				r := newRig(t, command == "daemon")
				e, _, errOut := r.env("", command)
				e.Environ = []string{"LUNAFOLD_TEST_HOOKS=1", "LUNAFOLD_AWAKE=all"} // what else sleeps is in asleep_test.go
				if command == "runner" {
					e.Args = append(e.Args, "work") // the inner process: the outer one hands it every variable (runner.Stay)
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
				if on := sessions == "LUNAFOLD_SESSIONS=on"; on {
					if len(h.Agents) == 0 || !slices.Contains(h.Capabilities, contract.CapabilityACP) || !slices.Contains(h.Capabilities, contract.CapabilityAgents) {
						t.Errorf("%q: the hub is told %v and %+v", sessions, h.Capabilities, h.Agents)
					}
				} else if h.Agents == nil || len(h.Agents) != 0 || !slices.Equal(h.Capabilities, off.Capabilities) {
					t.Errorf("%q: the hub is told %v and %+v, want %v and no agent", sessions, h.Capabilities, h.Agents, off.Capabilities)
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
			named := map[string]bool{}
			for _, el := range lit.Elts {
				if kv, ok := el.(*ast.KeyValueExpr); ok {
					if key, ok := kv.Key.(*ast.Ident); ok {
						named[key.Name] = true
					}
				}
			}
			for _, field := range []string{"BackgroundOnly", "Sleeping"} {
				if !named[field] {
					t.Errorf("%s makes %s.Options without %s", name, pkg.Name, field)
				}
			}
			return true
		})
	}
	if found["daemon"] != 1 || found["runner"] != 4 {
		t.Errorf("found %v", found)
	}
}
