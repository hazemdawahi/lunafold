package proc

import "time"

// StayAwake keeps a timer running until the program ends, one that is due within a second. Go 1.26 and 1.27 have a fault:
// when a garbage collection begins in the moment in which another goroutine enters a system call that takes long, such as
// a read of stdin or the wait for a program, the whole program stands still until that call returns or until its own next
// timer, for a minute at most (golang/go#81759). The repair is in Go 1.27.6: this goes with that version.
//
// It is the first call of main: with no other goroutine there yet, nothing can stand still before the timers are set. Two of
// them take turns, so that one is still to come while the other one is set again.
func StayAwake() {
	for _, first := range []time.Duration{time.Second, 1500 * time.Millisecond} {
		var t *time.Timer
		set := make(chan struct{})
		t = time.AfterFunc(first, func() {
			<-set
			t.Reset(time.Second)
		})
		close(set)
	}
}
