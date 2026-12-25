//go:build darwin && cgo

package netcost

import (
	"testing"
	"time"
)

// macOS answers at once, whatever the answer is.
func TestTheSystemSpeaks(t *testing.T) {
	begin()
	select {
	case <-first:
	case <-time.After(30 * time.Second):
		t.Fatal("the Network framework said nothing")
	}
	t.Logf("this Mac's network costs money: %v", Costly())
}
