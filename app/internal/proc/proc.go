// Package proc asks the system about processes and starts programs, which each system does in its own
// way.
package proc

import (
	"slices"
	"strings"
	"time"
)

// sameProcess reports whether the process that started at start can be the one whose pid was written
// down at written. A start in the future means the clock was set back since, so the two times say
// nothing about each other: it then counts as the same, since a session that a terminal may have open
// stays that terminal's.
func sameProcess(start, written, now time.Time) bool {
	return !start.After(written.Add(clockStep)) || start.After(now)
}

// clockStep: Windows knows exactly when a process started, but a program reads a clock there that moves in steps of up to
// 15.6 ms. So a pid that was written down right after its start can carry a time before it.
const clockStep = 20 * time.Millisecond

// sortedEnv is env in the order that Windows wants, by name in any case, as os/exec sorts it. The
// folders that cmd.exe keeps for each drive ("=C:=C:\x") come first.
// https://learn.microsoft.com/en-us/windows/win32/api/processthreadsapi/nf-processthreadsapi-createprocessw#remarks
func sortedEnv(env []string) []string {
	name := func(kv string) string {
		n, _, _ := strings.Cut(kv, "=")
		return strings.ToUpper(n)
	}
	return slices.SortedStableFunc(slices.Values(env), func(a, b string) int { return strings.Compare(name(a), name(b)) })
}
