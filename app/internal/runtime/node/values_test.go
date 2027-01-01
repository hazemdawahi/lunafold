package node

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// values.md §3.1: a machine's hello carries the public half of its seal key, asked for anew at every connect. A machine
// that has no key for now, and a laptop, leave the field out, which changes nothing at the router.
func TestHelloCarriesTheSealKey(t *testing.T) {
	var key atomic.Value
	key.Store("")
	n, p := newNode(t, func(c *Config) { c.SealKey = func() string { return key.Load().(string) } })
	run(t, n)
	waitWelcomed(t, n)
	key.Store("BCkp")
	n.WS.Reconnect()
	if !p.router.WaitFor(5*time.Second, func([]contract.Message) bool { return len(p.router.Hellos()) > 1 }) {
		t.Fatal("no second hello")
	}
	laptop, lp := newNode(t, nil)
	run(t, laptop)
	waitWelcomed(t, laptop)
	for name, h := range map[string]*contract.DeviceHelloMsg{"without a key": p.router.Hellos()[0], "a laptop's": lp.router.Hellos()[0]} {
		if raw, err := json.Marshal(h); err != nil || strings.Contains(string(raw), "sealKey") {
			t.Errorf("a hello %s says %s %v", name, raw, err)
		}
	}
	if got := p.router.Hellos()[1].SealKey; got != "BCkp" {
		t.Errorf("the next hello has the key %q", got)
	}
}

// values.md §10.4: a computer's hello says why no values may come, asked for anew at every connect, and says nothing else.
func TestHelloSaysThatValuesStayAway(t *testing.T) {
	var why atomic.Value
	why.Store(contract.ValuesManaged)
	n, p := newNode(t, func(c *Config) {
		c.ValuesApart = func(context.Context) contract.ValuesApart { return why.Load().(contract.ValuesApart) }
	})
	run(t, n)
	waitWelcomed(t, n)
	why.Store(contract.ValuesApart(""))
	n.WS.Reconnect()
	if !p.router.WaitFor(5*time.Second, func([]contract.Message) bool { return len(p.router.Hellos()) > 1 }) {
		t.Fatal("no second hello")
	}
	if got := p.router.Hellos()[0].ValuesApart; got != contract.ValuesManaged {
		t.Errorf("the hello says %q", got)
	}
	if raw, err := json.Marshal(p.router.Hellos()[1]); err != nil || strings.Contains(string(raw), "valuesApart") {
		t.Errorf("the next hello says %s %v", raw, err)
	}
}

// trust.md §3.2: a device that listens asks for the lists of machines at every welcome and on every `trust.changed`.
func TestTrustChanged(t *testing.T) {
	var asks atomic.Int32
	n, p := newNode(t, func(c *Config) { c.OnTrust = func() { asks.Add(1) } })
	run(t, n)
	waitWelcomed(t, n)
	reaches := func(want int32) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); asks.Load() != want; time.Sleep(2 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("asked %d times, want %d", asks.Load(), want)
			}
		}
	}
	reaches(1)
	if err := p.router.Push(&contract.TrustChangedMsg{N: 2}); err != nil {
		t.Fatal(err)
	}
	reaches(2)
}

// values.md §4.3: `values.changed` reaches a device that listens, each time; one that does not goes on as before.
func TestValuesChanged(t *testing.T) {
	var asks atomic.Int32
	listens, p := newNode(t, func(c *Config) { c.OnValuesChanged = func() { asks.Add(1) } })
	run(t, listens)
	waitWelcomed(t, listens)
	other, op := newNode(t, nil)
	run(t, other)
	waitWelcomed(t, other)
	for range 2 {
		for _, r := range []*parts{p, op} {
			if err := r.router.Push(&contract.ValuesChangedMsg{}); err != nil {
				t.Fatal(err)
			}
		}
	}
	// The settings come after it on the same connection, so once they are in, the messages before them were handled.
	cloud := &contract.SettingsChangedMsg{Settings: contract.Settings{Mode: contract.ModeCloud}, Caps: contract.CapsFor(contract.PlanFree)}
	for _, r := range []*parts{p, op} {
		if err := r.router.Push(cloud); err != nil {
			t.Fatal(err)
		}
	}
	for deadline := time.Now().Add(5 * time.Second); listens.Settings().Mode != contract.ModeCloud || other.Settings().Mode != contract.ModeCloud; {
		if time.Now().After(deadline) {
			t.Fatal("a message after values.changed did not arrive")
		}
		time.Sleep(2 * time.Millisecond)
	}
	if got := asks.Load(); got != 2 {
		t.Errorf("asked %d times for 2 messages", got)
	}
}
