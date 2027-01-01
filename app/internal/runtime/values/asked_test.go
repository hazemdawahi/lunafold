package values

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What a start hears of the values of its project, and that a later pass wakes it.
func TestAsked(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	s.mkdir(t, "blog")
	is := func(what, cwd, want string) {
		t.Helper()
		if got, _ := s.Asked(spc, cwd); got != want {
			t.Fatalf("%s: %q, want %q", what, got, want)
		}
	}
	is("before the first ask", "shop", AskedUnknown)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	// next is another answer of the router.
	next := func(change func()) {
		t.Helper()
		_, woken := s.Asked(spc, "shop")
		h.mu.Lock()
		change()
		h.mu.Unlock()
		s.Ready(ctx, spc, "shop")
		select {
		case <-woken:
		case <-time.After(20 * time.Second):
			t.Fatal("a pass wakes nobody")
		}
	}
	shop := fileRef("shop", "").ValuesProject
	next(func() { h.mine.Asks = []contract.ValuesAsk{{ValuesProject: shop, Files: 1, Names: 1}} })
	is("the owner is asked", "shop", AskedYes)
	is("of another project", "blog", AskedNothing)
	takeBack := h.allow("shop", "dev_box")
	for _, soon := range []bool{true, false} {
		next(func() { h.mine.Asks, h.mine.Waiting = nil, []contract.ValuesWait{{ValuesProject: shop, Soon: soon}} })
		is("a computer has them", "shop", map[bool]string{true: AskedSoon, false: AskedNone}[soon])
		is("of another project", "blog", AskedNothing)
	}
	next(func() { h.err = contract.NewError(contract.CodeUnavailable, "") })
	is("the router is away", "shop", AskedUnknown)
	next(func() { h.mine.Waiting, h.err = nil, nil })
	is("the router is back", "shop", AskedNothing)
	takeBack()

	h.allow("shop", "dev_box")
	h.seal(t, "dev_box", fileRef("shop", ".env"), "A=s3cret-1\n")
	env := filepath.Join(s.space, "shop", ".env")
	if err := os.Symlink("elsewhere", env); err == nil {
		next(func() {})
		is("a link in the place of the file", "shop", AskedNone)
		if err := os.Remove(env); err != nil {
			t.Fatal(err)
		}
	} else if runtime.GOOS != "windows" { // not everybody may make one there
		t.Fatal(err)
	}
	next(func() {})
	s.has(t, "the file is here", "shop/.env", "A=s3cret-1\n")
	is("all is here", "shop", AskedNothing)

	// A program wrote the file a moment ago, so the newer text waits, and nobody starts with the one of before.
	writes := func(text string, at time.Time) {
		t.Helper()
		if err := os.WriteFile(env, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(env, at, at); err != nil {
			t.Fatal(err)
		}
	}
	long := time.Now().Add(-time.Hour)
	writes("A=s3cret-1\nOWN=s3cret-own\n", time.Now())
	h.seal(t, "dev_box", fileRef("shop", ".env"), "A=s3cret-2\n")
	next(func() {})
	is("the new text waits", "shop", AskedSoon)
	is("of another project", "blog", AskedNothing)
	if err := os.Chtimes(env, long, long); err != nil {
		t.Fatal(err)
	}
	next(func() {})
	s.has(t, "the new text is here", "shop/.env", "A=s3cret-2\nOWN=s3cret-own\n")
	is("nothing waits any more", "shop", AskedNothing)

	// A name of its own says nothing. Another value of a name that was given does: it wins here, and can be the older one.
	if own := s.OwnIn(spc, "shop"); own != nil {
		t.Fatalf("own values are in %q", own)
	}
	writes("A=s3cret-mine\nOWN=s3cret-own\n", long)
	next(func() {})
	if own := s.OwnIn(spc, "shop"); !slices.Equal(own, []string{".env"}) {
		t.Fatalf("own values are in %q, want .env", own)
	}
	if own := s.OwnIn(spc, "blog"); own != nil {
		t.Fatalf("of another project: %q", own)
	}
}
