package sync

import (
	"fmt"
	"os"
	"runtime"
	"strings"
)

// temporary
func zz(e *engine, p string, f string, a ...any) {
	if os.Getenv("ZZ") == "" || p != "proj/.git/refs/heads/main" && p != "proj/.git/packed-refs" && !strings.HasPrefix(p, "proj/.git/logs/refs/heads/main") {
		return
	}
	pcs := make([]uintptr, 12)
	n := runtime.Callers(3, pcs)
	fr := runtime.CallersFrames(pcs[:n])
	var names []string
	for {
		x, more := fr.Next()
		name := x.Function[strings.LastIndex(x.Function, ".")+1:]
		names = append(names, fmt.Sprintf("%s:%d", name, x.Line))
		if !more || len(names) > 6 {
			break
		}
	}
	loose, _ := os.ReadFile(e.fs.root + "/proj/.git/refs/heads/main")
	packed, _ := os.ReadFile(e.fs.root + "/proj/.git/packed-refs")
	id := "-"
	for l := range strings.Lines(string(packed)) {
		if strings.HasSuffix(strings.TrimSpace(l), " refs/heads/main") {
			id = l[:7]
		}
	}
	lo := "-"
	if len(loose) > 7 {
		lo = string(loose[:7])
	}
	r := e.recs[p]
	rec := "none"
	if r != nil {
		rec = fmt.Sprintf("v%d c%.6s seen %v", r.Version, strings.TrimPrefix(r.ContentID, "sha256:"), r.observed())
	}
	fmt.Fprintf(os.Stderr, "ZZ %s %s | %s | loose %s packed %s | rec %s | %s\n", e.deviceID(), strings.TrimPrefix(p, "proj/.git/"), fmt.Sprintf(f, a...), lo, id, rec, strings.Join(names, " < "))
}
