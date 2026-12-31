package sync

import (
	"fmt"
	"os"
	"runtime"
	"strings"
)

// personPrint says who moves a branch (only in a clone for the review).
func personPrint(e *engine, what, p, id string) {
	if !strings.Contains(p, "refs/heads/") || strings.Contains(p, "logs/") {
		return
	}
	line := ""
	for i := 2; i < 10; i++ {
		if pc, _, n, ok := runtime.Caller(i); ok {
			name := runtime.FuncForPC(pc).Name()
			line += fmt.Sprintf(" < %s:%d", name[strings.LastIndex(name, ".")+1:], n)
		}
	}
	rec := func(p string) string {
		r := e.recs[p]
		if r == nil {
			return "none"
		}
		return fmt.Sprintf("v%d here %v by %s", r.Version, r.observed(), r.Writer)
	}
	g, _, _ := gitDirOf(p)
	if !strings.Contains(p, ".git/") {
		g = "proj/.git"
		p = g + "/" + p
	}
	fmt.Fprintf(os.Stderr, "PERSON %s %s %s %.7s rec %s; packed-refs %s; first copy through %v;%s\n", e.deviceName(), what, p, id, rec(p), rec(g+"/packed-refs"), e.meta.Materialized, line)
}
