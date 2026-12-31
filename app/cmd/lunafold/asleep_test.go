package main

import (
	"context"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// With the program's own parts, as people get Lunafold: nothing of ~/.claude and ~/.codex goes to the hub, no request names a
// namespace of an agent, and no file there changes. The folder of the person goes on. Awake the same computer does ask for
// its agent's namespace, so the look finds what it looks for.
func TestNothingOfAnAgentsFolderGoesToTheHub(t *testing.T) {
	const words = "only-of-the-agent"
	for name, sleeping := range map[string]contract.Sleeping{"asleep": contract.SleepingIn(nil), "awake": nil} {
		t.Run(name, func(t *testing.T) {
			git, err := exec.LookPath("git")
			if err != nil {
				t.Fatal(err)
			}
			tools := t.TempDir() // git alone: no agent, no npm
			if runtime.GOOS == "windows" {
				tools = filepath.Dir(git) // git finds its own parts from there
			} else if err := os.Symlink(git, filepath.Join(tools, "git")); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", tools)
			var log lockedBuffer
			var mu sync.Mutex
			var asked []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				mu.Lock()
				asked = append(asked, r.Method+" "+r.URL.String()+" "+string(body))
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_, _ = io.WriteString(w, `{"error":{"code":"forbidden","message":"refused"}}`)
			}))
			defer srv.Close()
			has := func(text string) bool {
				mu.Lock()
				defer mu.Unlock()
				return strings.Contains(strings.Join(asked, "\n"), text)
			}
			home, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home) // Windows
			for _, f := range []string{".claude/settings.json", ".claude/CLAUDE.md", ".claude/projects/-proj/0b6a8f0e-1c2d-4e5f-8a9b-0c1d2e3f4a5b.jsonl",
				".codex/config.toml", ".codex/AGENTS.md", "proj/CLAUDE.md", "proj/.claude/settings.json"} {
				p := filepath.Join(home, filepath.FromSlash(f))
				if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(`{"x":"`+words+`"}`), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			before := treeOf(t, home, ".claude") + treeOf(t, home, ".codex")
			proj := filepath.Join(home, "proj")
			n, err := node.New(node.Config{Role: contract.DeviceLaptop, Version: "0.0.0-test", RouterURL: srv.URL, DeviceID: "dev_a", BackgroundOnly: true,
				Book:     signtest.New(t, contract.KindComputer).M[0].Disk, // without a list it asks the hub for nothing
				Sleeping: sleeping, Token: func(context.Context) (string, error) { return "lfd_FAKE-token-for-tests", nil },
				StateDir: filepath.Join(home, ".lunafold", "state"), AgentLogDir: filepath.Join(home, "logs"), ConfigDir: filepath.Join(home, ".claude"),
				Profile: contract.PathProfile{Home: home, Spaces: map[string]string{"spc_1": proj}, TmpRoot: filepath.Join(home, "tmp"),
					ClaudeConfigDir: filepath.Join(home, ".claude"), UID: 501},
				Spaces: func() []contract.LocalSpace {
					return []contract.LocalSpace{{SpaceID: "spc_1", Path: proj, Name: "proj"}}
				},
				Components: components(), Logger: slog.New(slog.NewTextHandler(&log, nil))})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			if err := n.StartSync(ctx); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				cancel()
				stop, done := context.WithTimeout(context.Background(), 20*time.Second)
				defer done()
				_ = n.Syncer.Stop(stop)
				if ended := n.Agent.Stopped(); ended != nil {
					select {
					case <-ended:
					case <-stop.Done():
					}
				}
			})
			// The folder's own sync asks this hub nothing, since it never says welcome: its log shows that it runs.
			folder := func() bool {
				return slices.ContainsFunc(log.lines(), func(l string) bool {
					return strings.Contains(l, "component=sync") && strings.Contains(l, "namespace=spc_1")
				})
			}
			awake := sleeping == nil
			for end := time.Now().Add(20 * time.Second); !folder() || awake && !has(contract.IDPrefixAgentNamespace); time.Sleep(20 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatalf("the hub was asked only for %q, and the log says %q", asked, log.lines())
				}
			}
			if awake {
				return
			}
			time.Sleep(2 * time.Second)
			if has(contract.IDPrefixAgentNamespace) || has(words) {
				t.Errorf("the hub got %q", asked)
			}
			if now := treeOf(t, home, ".claude") + treeOf(t, home, ".codex"); now != before {
				t.Errorf("the agents' folders were\n%sand are\n%s", before, now)
			}
		})
	}
}

// treeOf is each file below a folder of home with its size and the time of its last change.
func treeOf(t *testing.T, home, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(filepath.Join(home, dir), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err == nil {
			b.WriteString(p + " " + info.Mode().String() + " " + info.ModTime().String() + "\n")
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}
