package sync

// Temporary: tells a trace what the look at git's objects found. Never to be joined.

import (
	"fmt"
	gosync "sync"
)

var zzSays gosync.Map // *Syncer to func(string)

func (e *engine) zz(f string, a ...any) {
	if say, ok := zzSays.Load(e.s); ok {
		say.(func(string))(fmt.Sprintf(f, a...))
	}
}
