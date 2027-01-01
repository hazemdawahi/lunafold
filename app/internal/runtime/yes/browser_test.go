package yes

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// TestInABrowser is the program's side of e2e/test/yes-page.test.ts, which has the browser and starts this with the variable
// below. The AAGUID is that of Chromium's virtual authenticator, which stands in for the finger.
func TestInABrowser(t *testing.T) {
	kinds := os.Getenv("LUNAFOLD_YES_IN_A_BROWSER") // passkey and password, in the order in which the browser makes them
	if kinds == "" {
		t.Skip("e2e/test/yes-page.test.ts starts it")
	}
	say := func(format string, a ...any) { fmt.Printf("\n@ "+format+"\n", a...) }
	dir, b := t.TempDir(), newBook(nil)
	a := Open(Config{Dir: dir, Book: b, GOOS: "darwin", Getenv: env(), TTY: noTTY, Clicked: true,
		aaguids: []string{"01020304-0506-0708-0102-030405060708"},
		Browser: func(_ context.Context, address string) (func(), error) {
			say("page %s", address)
			return func() {}, nil
		}})
	defer a.Close()
	if kinds == "over" { // the time of the page is over while a password stands in it, as yesPageTtlMs does it
		key := password(t, dir)
		b.list.Machines[0].Yes = &key
		time.AfterFunc(10*time.Second, func() { a.web.stop(); say("over") })
		if _, err := a.Yes(t.Context(), contract.PurposeList, b.next(t, withoutPC)); !errors.Is(err, ErrClosed) {
			t.Fatal(err)
		}
		return
	}
	if err := a.ShowCode(t.Context(), "0W3G-E1R7-0W3G-E1R7-0W3G-E1R7-0W3G-E1R7"); err != nil {
		t.Fatal(err)
	}
	for _, kind := range strings.Fields(kinds) {
		key, err := a.MakeKey(t.Context(), Who{testWorkspace, testMe, "MacBook Air", ""})
		if err != nil || key.Kind != kind {
			t.Fatalf("%+v %v", key, err)
		}
		say("made %s", key.Kind)
		b.mu.Lock()
		b.list.Machines[0].Yes = &key
		b.mu.Unlock()
		text := b.next(t, withoutPC)
		s, err := a.Yes(t.Context(), contract.PurposeList, text)
		if err != nil {
			t.Fatal(err)
		}
		if kind == contract.YesPassword {
			goodYes(t, b, key, contract.PurposeList, text, s)
		} else if _, raw, _ := b.Bytes(contract.PurposeList, text); s.Yes == nil || signing.VerifyPasskey(key.Key, raw, *s.Yes) != nil {
			t.Fatalf("%+v", s)
		}
		say("yes %s", kind)
	}
	if _, err := a.Yes(t.Context(), contract.PurposeList, b.next(t, withoutPC)); !errors.Is(err, ErrNo) {
		t.Fatal(err)
	}
	say("no")
	a.Tell("My PC stays.")
}
