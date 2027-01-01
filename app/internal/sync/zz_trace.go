package sync

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"
)

var zzPath = os.Getenv("ZZ")

// temporary
func zz(e *engine, p string, f string, a ...any) {
	if zzPath == "" || p != zzPath {
		return
	}
	pcs := make([]uintptr, 12)
	n := runtime.Callers(2, pcs)
	fr := runtime.CallersFrames(pcs[:n])
	var names []string
	for {
		x, more := fr.Next()
		name := x.Function[strings.LastIndex(x.Function, ".")+1:]
		names = append(names, fmt.Sprintf("%s:%d", name, x.Line))
		if !more || len(names) > 7 {
			break
		}
	}
	now, err := os.ReadFile(e.fs.root + "/" + p)
	there := fmt.Sprintf("%.30q", now)
	if err != nil {
		there = "none"
	}
	fmt.Fprintf(os.Stderr, "ZZ %s %s | %s | disk %s | %s | %s\n", time.Now().Format("05.000"), e.deviceID(), fmt.Sprintf(f, a...), there, zzRec(e, p), strings.Join(names, " < "))
}

func zzRec(e *engine, p string) string {
	r := e.recs[p]
	if r == nil {
		return "rec none"
	}
	return fmt.Sprintf("rec v%d c%.6s seen %v by %s", r.Version, strings.TrimPrefix(r.ContentID, "sha256:"), r.observed(), r.Writer)
}

func zzEntry(en any) string { return fmt.Sprintf("%.400v", zzShort(en)) }

func zzShort(en any) any {
	return fmt.Sprintf("%+v", en)
}
