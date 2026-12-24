package node

import (
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The router's time comes with the welcome and is held against this computer's clock from before the hello. The time
// that the welcome took makes an order come late, never early.
func TestOffset(t *testing.T) {
	n, p := newNode(t, nil)
	if _, ok := n.Offset(); ok {
		t.Fatal("an offset before the first welcome")
	}
	const ahead, took = 3 * time.Hour, 200 * time.Millisecond
	p.router.SetWelcome(func(w *contract.DeviceWelcomeMsg) {
		time.Sleep(took)
		w.ServerTime = time.Now().Add(ahead).UnixMilli()
	})
	run(t, n)
	waitWelcomed(t, n)
	if got, ok := n.Offset(); !ok || got < ahead+took-time.Millisecond || got > ahead+30*time.Second {
		t.Errorf("offset %s %v, want %s and a little more", got, ok, ahead+took)
	}
}
