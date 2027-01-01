package sync

import (
	"fmt"
	"os"
	"strings"
	"time"
)

func (e *engine) zz(f string, a ...any) {
	if os.Getenv("ZZ") == "" {
		return
	}
	line := fmt.Sprintf(f, a...)
	if !strings.Contains(line, "/.git/") && !strings.Contains(line, "walk") && !strings.Contains(line, "round") {
		return
	}
	fmt.Fprintln(os.Stderr, "ZZ", time.Now().Format("05.000"), e.deviceID(), line)
}
