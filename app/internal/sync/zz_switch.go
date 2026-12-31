package sync

import (
	"os"
	"sync/atomic"
)

// Only in the copy of a reviewer: both repairs can be taken out, and what they cost is counted.
var capOff, goneOff, fixGap, fixList atomic.Bool
var capSpent, capCalls, goneSpent atomic.Int64

func init() {
	capOff.Store(os.Getenv("LF_CAP_OFF") != "")
	goneOff.Store(os.Getenv("LF_GONE_OFF") != "")
	fixGap.Store(os.Getenv("LF_FIX") != "")
	fixList.Store(os.Getenv("LF_FIX") != "")
}
