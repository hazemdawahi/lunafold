package values

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Before a command starts on a server, the newest .env goes there, and what does not go has its name in the answer.
func TestTheFilesGoBeforeAStart(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	h.allow("*", "*")
	d := newDesk(t, h, "dev_mac", s)
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { d.w.Run(ctx); close(done) }()
	defer func() { stop(); <-done }()
	space := contract.LocalSpace{SpaceID: spc, Path: d.space, Name: "dev"}
	start := func(what string, behind, left []string) {
		t.Helper()
		b, l, _ := d.w.ForStart(ctx, space, "shop", "dev_box")
		if !slices.Equal(b, behind) || !slices.Equal(l, left) {
			t.Errorf("%s: behind %q, left %q, want %q and %q", what, b, l, behind, left)
		}
	}
	calls := func() []string {
		h.mu.Lock()
		defer h.mu.Unlock()
		c := d.hub.calls
		d.hub.calls = nil
		return c
	}

	calls()
	start("no such file", nil, nil)
	if got := calls(); got != nil {
		t.Errorf("a project without one, and the hub was asked %q", got)
	}
	d.edit(t, "shop/.env", "A=s3cret-1\n")
	start("a new file", nil, nil)
	s.ask(t)
	s.has(t, "with the start", "shop/.env", "A=s3cret-1\n")
	d.edit(t, "shop/.env", "A=s3cret-2\n")
	start("an edit", nil, nil)
	s.ask(t)
	s.has(t, "right after the edit", "shop/.env", "A=s3cret-2\n")

	d.hub.before = func(what string) error {
		if what == "put shop/.env" {
			return errors.New("no way through")
		}
		return nil
	}
	d.edit(t, "shop/.env", "A=s3cret-3\n")
	start("the hub does not take it", []string{"shop/.env"}, nil)
	d.hub.before = nil
	start("a moment later", nil, nil)
	s.ask(t)
	s.has(t, "a moment later", "shop/.env", "A=s3cret-3\n")

	d.edit(t, "shop/.env", "")
	start("a program writes it now", []string{"shop/.env"}, nil)
	d.edit(t, "shop/.env", "A=s3cret-3\n")
	d.edit(t, "shop/.env.local", "")
	start("an empty one that nobody has values of", nil, nil)

	if runtime.GOOS != "windows" && os.Getuid() != 0 {
		if err := os.Chmod(filepath.Join(d.space, "shop", ".env"), 0); err != nil {
			t.Fatal(err)
		}
		start("nobody can read it", []string{"shop/.env"}, nil)
		if err := os.Chmod(filepath.Join(d.space, "shop", ".env"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	d.remove(t, "shop/.env.local")
	if symlink(t, ".env", filepath.Join(d.space, "shop", ".env.local")) {
		start("a link never goes", nil, []string{"shop/.env.local"})
	}
}

// An environment file that the person deleted a moment ago: the target keeps it, and the command reads it.
func TestADeletedFileIsNamedBeforeAStart(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	h.allow("*", "*")
	d := newDesk(t, h, "dev_mac", s)
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { d.w.Run(ctx); close(done) }()
	defer func() { stop(); <-done }()
	space := contract.LocalSpace{SpaceID: spc, Path: d.space, Name: "dev"}
	d.edit(t, "shop/.env", "A=s3cret-1\n")
	d.edit(t, "shop/.env.local", "A=s3cret-test-db\n")
	if b, l, g := d.w.ForStart(ctx, space, "shop", "dev_box"); len(b)+len(l)+len(g) > 0 {
		t.Fatal(b, l, g)
	}
	s.ask(t)
	s.has(t, "before", "shop/.env.local", "A=s3cret-test-db\n")
	d.remove(t, "shop/.env.local")
	behind, left, gone := d.w.ForStart(ctx, space, "shop", "dev_box")
	s.ask(t)
	state, _ := s.Asked(spc, "shop")
	s.has(t, "after", "shop/.env.local", "A=s3cret-test-db\n") // fails when the server took it away
	if len(behind)+len(left) > 0 || !slices.Equal(gone, []string{"shop/.env.local"}) {
		t.Errorf("behind %q, left %q, gone %q, the server says %q, own %q", behind, left, gone, state, s.OwnIn(spc, "shop"))
	}
	d.remove(t, "shop/.env")
	if _, _, gone := d.w.ForStart(ctx, space, "shop", "dev_box"); !slices.Equal(gone, []string{"shop/.env", "shop/.env.local"}) {
		t.Errorf("with no such file here any more: %q", gone)
	}
}
