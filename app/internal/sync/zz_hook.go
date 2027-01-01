package sync

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
)

var zzPath = regexp.MustCompile(os.Getenv("ZZ_PATH") + "$")

func (e *engine) zzAll(format string, args ...any) {
	if e.fs != nil && os.Getenv("ZZ_PATH") != "" && strings.Contains(e.fs.root, os.Getenv("ZZ_SEED")) {
		fmt.Printf("ZZ %s %s %s\n", time.Now().Format("05.000000"), e.deviceID(), fmt.Sprintf(format, args...))
	}
}

func (e *engine) zz(p, format string, args ...any) {
	if os.Getenv("ZZ_PATH") != "" && zzPath.MatchString(p) {
		e.zzAll("%s: %s", p, fmt.Sprintf(format, args...))
	}
}

func zzItems(list []applyItem, checks []checked) string {
	var b strings.Builder
	for i, it := range list {
		fmt.Fprintf(&b, "[%d %s", it.seq, it.op)
		if it.entry != nil {
			fmt.Fprintf(&b, " %.8s", it.entry.ContentID)
		}
		if i < len(checks) {
			fmt.Fprintf(&b, " stamp %d saw %d why %q", checks[i].K.Stamp, checks[i].Saw, checks[i].Why)
		}
		b.WriteString("]")
	}
	return b.String()
}

func zzSteps(steps []step) string {
	var b strings.Builder
	for _, s := range steps {
		fmt.Fprintf(&b, "[do %d stamp %d hidden %v keep %v]", s.Do, s.In.K.Stamp, s.Hidden, s.Keep)
	}
	return b.String()
}
