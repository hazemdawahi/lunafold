package sync

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	gosync "sync"
	"testing"
)

// red are the tests of ordinary files that wait for a part: which one makes them green, and the words with which they fail until
// then. In an ordinary run each of them has to fail with these words, so nobody can forget it: once it holds, or fails in another
// way, the run is red until its line is changed or taken out. LUNAFOLD_RED=1 runs them all as they stand.
var red = map[string]struct{ part, today string }{
	"TestOrdinaryFullRoom/beside_other_files": {oneStays, waitsWhole},
	"TestOrdinaryFullRoom/in_a_project":       {oneStays, waitsWhole},
}

const (
	// oneStays: a file that has no room in the hub stays here alone, with its name in the status. Today a new folder or project waits
	// whole with it, and nothing says for which file.
	oneStays   = "a file without room in the hub stays here alone and has its name in the status"
	waitsWhole = `^the video holds back 4 of 8 small files: [^\n]*\nnothing on Alpha names the video: [^\n]*$`
)

// holds runs a test that may be on the list red.
func holds(t *testing.T, right func(t testing.TB)) {
	t.Helper()
	waits, listed := red[t.Name()]
	if !listed || os.Getenv("LUNAFOLD_RED") == "1" {
		right(t)
		return
	}
	n := &noted{TB: t}
	done := make(chan struct{})
	go func() { // a Fatal ends this goroutine, not the test
		defer close(done)
		right(n)
	}()
	<-done
	switch said := strings.Join(n.said, "\n"); {
	case said == "":
		t.Errorf("this holds now: take %s out of the list red", t.Name())
	case !regexp.MustCompile(waits.today).MatchString(said):
		t.Errorf("it waits for %s, and fails in another way than %q:\n%s", waits.part, waits.today, said)
	default:
		t.Logf("red until this part is there: %s\n%s", waits.part, said)
	}
}

// noted keeps what a test says in place of failing with it.
type noted struct {
	testing.TB
	mu   gosync.Mutex
	said []string
}

func (n *noted) note(s string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.said = append(n.said, s)
}
func (n *noted) Error(a ...any)            { n.note(fmt.Sprint(a...)) }
func (n *noted) Errorf(f string, a ...any) { n.note(fmt.Sprintf(f, a...)) }
func (n *noted) Fatal(a ...any)            { n.note(fmt.Sprint(a...)); runtime.Goexit() }
func (n *noted) Fatalf(f string, a ...any) { n.note(fmt.Sprintf(f, a...)); runtime.Goexit() }

// A name on the list without its test would be forgotten.
func TestOrdinaryRedNamesTests(t *testing.T) {
	files, _ := filepath.Glob("ordinary*_test.go")
	var all strings.Builder
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		all.Write(b)
	}
	for name := range red {
		if test, _, _ := strings.Cut(name, "/"); !strings.Contains(all.String(), "func "+test+"(t *testing.T)") {
			t.Errorf("no test %s", test)
		}
	}
}
