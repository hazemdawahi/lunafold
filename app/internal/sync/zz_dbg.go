package sync

import (
	"fmt"
	"os"
	"strings"
)

var dbgOn = os.Getenv("LF_DBG") != ""

func (e *engine) dbg(f string, a ...any) {
	if dbgOn {
		fmt.Fprintf(os.Stderr, "DBG %s "+f+"\n", append([]any{e.deviceName()}, a...)...)
	}
}

func dbgBatch(batch []change) string {
	var out []string
	for _, c := range batch {
		if strings.Contains(c.path, "/objects") || strings.Contains(c.path, "/info") || strings.Contains(c.path, "description") {
			continue
		}
		out = append(out, fmt.Sprintf("%s %s p%d t%d rec%v", c.op, c.path, c.phase, c.turn, c.recursive))
	}
	return strings.Join(out, "; ")
}
