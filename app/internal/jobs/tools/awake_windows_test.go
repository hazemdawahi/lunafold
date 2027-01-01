package tools

import (
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// The clock of Awake is the one without the sleep: never ahead of the one that counts it. A machine of GitHub never sleeps, so that it
// stands still in a sleep only a real PC shows.
func TestAwakeIsNotAheadOfTheUptime(t *testing.T) {
	awake := Awake()
	if up := windows.DurationSinceBoot(); awake < time.Second || awake > up+time.Second {
		t.Errorf("awake for %v, up for %v", awake, up)
	}
}
