package cli

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// trust.md §11.3: after a removal `lunafold machines` names each machine whose last signed word is from before it, until it signs
// something with the new list. What the hub says of it counts for nothing.
func TestWhoHasNotHeardOfARemoval(t *testing.T) {
	r := newRig(t, true)
	h := newJobsHub(t, r)
	r.router.Handle("GET /v1/sessions", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"sessions": []any{}})
	})
	if text := machinesOut(t, r); strings.Contains(text, "has not heard") {
		t.Fatalf("nobody was removed:\n%s", text)
	}
	gone := []contract.Signed{h.w.Next(0, func(l *contract.MachineList) {
		l.Machines = slices.DeleteFunc(l.Machines, func(m contract.Machine) bool { return m.ID == h.off })
	})}
	takes := func(b interface {
		Take([]contract.Signed) error
	}) {
		if err := b.Take(gone); err != nil {
			t.Fatal(err)
		}
	}
	takes(signing.Open(config.PathsIn(filepath.Join(r.home, ".lunafold")).StateDir))
	takes(h.w.M[2])
	const want = "My PC has not heard yet that old-box was removed. Open Lunafold there, or turn it off. Until then whoever has old-box and your " +
		"Cloudflare account can use My PC, and through it your other machines.\n"
	if text := machinesOut(t, r); !strings.HasSuffix(text, want) || strings.Count(text, "has not heard") != 1 {
		t.Fatalf("it says:\n%s", text)
	}
	takes(h.w.M[1])
	if text := machinesOut(t, r); strings.Contains(text, "has not heard") {
		t.Fatalf("all have heard of it:\n%s", text)
	}
}
