package tunnel

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// stream.md §12.2, data-moves.md §5.8: two computers have a tunnel for a big file, which is there once both came, carries bytes both
// ways and ends for both with either.
func TestDialData(t *testing.T) {
	h := newHub(t)
	dial := func(ctx context.Context, me, peer string) (net.Conn, error) {
		return DialData(ctx, Config{RouterURL: h.srv.URL, Token: func(context.Context) (string, error) { return "lfd_" + me, nil }}, peer)
	}
	type dialled struct {
		c   net.Conn
		err error
	}
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	first := make(chan dialled, 1)
	go func() { c, err := dial(ctx, laptopID, machineID); first <- dialled{c, err} }()
	select {
	case d := <-first:
		t.Fatalf("it is there before the other one: %v", d.err)
	case <-time.After(300 * time.Millisecond):
	}
	there, err := dial(ctx, machineID, laptopID)
	if err != nil {
		t.Fatal(err)
	}
	here := <-first
	if here.err != nil {
		t.Fatal(here.err)
	}
	want := bytes.Repeat([]byte("0123456789abcdef"), 5<<20/16) // more than a message, and than a frame of the pipe
	for _, ends := range [][2]net.Conn{{here.c, there}, {there, here.c}} {
		go ends[0].Write(want)
		got := make([]byte, len(want))
		if _, err := io.ReadFull(ends[1], got); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("other bytes came: %v", err)
		}
	}
	here.c.Close()
	if n, err := io.Copy(io.Discard, there); n != 0 || h.upgrades.Load() != 2 {
		t.Errorf("after the end %d bytes, %v, and %d sockets in all", n, err, h.upgrades.Load())
	}
}

// Whatever keeps the tunnel from being there ends the wait for it.
func TestDialDataWithoutTheOther(t *testing.T) {
	h := newHub(t)
	cfg := Config{RouterURL: h.srv.URL, Token: func(context.Context) (string, error) { return "lfd_" + laptopID, nil }}
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if c, err := DialData(ctx, cfg, machineID); err == nil || c != nil {
		t.Errorf("alone: %v", err)
	}
	h.setRefuse(func(string) *contract.Error {
		return &contract.Error{Status: http.StatusForbidden, Code: contract.CodeForbidden, Message: "no transfer"}
	})
	ctx, cancel = context.WithTimeout(t.Context(), patience)
	defer cancel()
	if _, err := DialData(ctx, cfg, machineID); err == nil || ctx.Err() != nil {
		t.Errorf("refused: %v", err)
	}
}
