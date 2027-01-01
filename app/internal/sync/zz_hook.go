package sync

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	gosync "sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

var (
	zzPath  = regexp.MustCompile(os.Getenv("ZZ_PATH") + "$")
	zzStory = regexp.MustCompile(`TestCapitalsInAnyOrder(s\d+e)`)
	zzMu    gosync.Mutex
	zzSaid  = map[string][]string{}
)

func (e *engine) zzAll(format string, args ...any) {
	if e.fs == nil {
		return
	}
	m := zzStory.FindStringSubmatch(e.fs.root)
	if m == nil {
		return
	}
	zzMu.Lock()
	defer zzMu.Unlock()
	line := fmt.Sprintf("ZZ %s %s %s", time.Now().Format("05.000"), strings.TrimPrefix(e.deviceID(), "dev_"), fmt.Sprintf(format, args...))
	zzSaid[m[1]] = append(zzSaid[m[1]], line)
}

func (e *engine) zz(p, format string, args ...any) {
	if zzPath.MatchString(p) {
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
			fmt.Fprintf(&b, " stamp %d saw %d by %s why %q", checks[i].K.Stamp, checks[i].Saw, checks[i].By.ID, checks[i].Why)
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

func zzBatch(batch []change) string {
	var b strings.Builder
	for i, c := range batch {
		if i == 40 {
			b.WriteString("...")
			break
		}
		base := "?"
		if c.base != nil {
			if j, err := json.Marshal(c.base); err == nil {
				base = string(j)
			}
		}
		fmt.Fprintf(&b, "%s %s %s %d|", c.op, c.path, base, c.k.Stamp)
	}
	return b.String()
}

func zzDetails(err error) string {
	if err == nil {
		return ""
	}
	j, _ := json.Marshal(errDetails(err))
	if len(j) > 1500 {
		j = j[:1500]
	}
	return string(contract.CodeOf(err)) + " " + string(j)
}
