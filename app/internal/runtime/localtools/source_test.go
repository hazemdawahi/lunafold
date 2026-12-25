//go:build unix

package localtools

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// agents.md §5.1: the computer that has a tool says where it came from, once for each version, and says nothing while the
// registry does not answer.
func TestWhereAToolCameFrom(t *testing.T) {
	bins := map[string]any{"it": "./cli.js"}
	own := func(more map[string]any) map[string]any {
		m := map[string]any{"name": "it", "version": "1.2.3", "bin": bins, "dependencies": map[string]any{"a": "^1"}}
		for k, v := range more {
			m[k] = v
		}
		return m
	}
	for name, c := range map[string]struct {
		here   map[string]any
		record map[string]any // nil: the registry does not have it
		set    map[string]any
		want   contract.ToolSource
	}{
		"the same":               {here: own(nil), record: own(map[string]any{"bin": map[string]any{"it": "cli.js"}}), want: contract.ToolPublic},
		"optional ones in both":  {here: own(map[string]any{"optionalDependencies": map[string]any{"f": "2"}}), record: own(map[string]any{"dependencies": map[string]any{"a": "^1", "f": "2"}}), want: contract.ToolPublic},
		"other commands":         {here: own(map[string]any{"bin": map[string]any{"that": "cli.js"}}), record: own(nil), want: contract.ToolOther},
		"other dependencies":     {here: own(map[string]any{"dependencies": map[string]any{}}), record: own(nil), want: contract.ToolOther},
		"not in the registry":    {here: own(nil), want: contract.ToolOther},
		"npm's registry is his":  {here: own(nil), record: own(nil), set: map[string]any{"registry": "https://npm.example.com/"}, want: contract.ToolOther},
		"a scope of his company": {here: own(nil), record: own(nil), set: map[string]any{"@acme:registry": "https://npm.example.com/"}, want: contract.ToolPublic},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.setPlan(plan{Settings: c.set})
			data, _ := json.Marshal(c.here)
			w.write(filepath.Join(w.folder(), "it", "package.json"), string(data))
			var up atomic.Bool
			w.reg.mu.Lock()
			w.reg.first = func(rw http.ResponseWriter, req *http.Request) bool {
				switch {
				case !up.Load():
					http.Error(rw, "later", http.StatusServiceUnavailable)
				case c.record == nil:
					http.Error(rw, `"Not Found"`, http.StatusNotFound)
				default:
					_ = json.NewEncoder(rw).Encode(c.record)
				}
				return true
			}
			w.reg.mu.Unlock()
			s := &Sources{Env: func() []string { return w.env }, Registry: w.reg.URL + "/"}
			if c.set["registry"] == nil {
				if got := s.Of(context.Background(), "it", "1.2.3"); got != "" {
					t.Fatalf("without an answer: %q", got)
				}
			}
			up.Store(true)
			for range 3 {
				if got := s.Of(context.Background(), "it", "1.2.3"); got != c.want {
					t.Fatalf("got %q, want %q", got, c.want)
				}
			}
			w.reg.mu.Lock()
			defer w.reg.mu.Unlock()
			if len(w.reg.asked) > 2 {
				t.Fatalf("asked %d times: %v", len(w.reg.asked), w.reg.asked)
			}
		})
	}
}

func TestNoNpmSaysNothing(t *testing.T) {
	s := &Sources{Env: func() []string { return []string{"PATH=" + t.TempDir()} }}
	if got := s.Of(context.Background(), "it", "1.2.3"); got != "" {
		t.Fatalf("got %q", got)
	}
}
