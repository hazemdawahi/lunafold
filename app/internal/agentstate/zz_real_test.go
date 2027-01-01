package agentstate

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestZZReal(t *testing.T) {
	n, held := 0, 0
	_ = filepath.WalkDir("/tmp/real", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		b, _ := os.ReadFile(p)
		b = b[:min(len(b), contract.RunResultKeyBytes)]
		began := time.Now()
		is := HoldsKey(p, string(b))
		n++
		if is {
			held++
			var known []string
			c := keyCutter{s: string(b), known: &known}
			c.run()
			for _, v := range c.cuts[:min(len(c.cuts), 5)] {
				t.Logf("  cut %.60q (%d)", v, len(v))
			}
		}
		t.Logf("held %v %7d KB %4d ms %s", is, len(b)>>10, time.Since(began).Milliseconds(), p)
		return nil
	})
	t.Logf("%d files, %d held", n, held)
}
