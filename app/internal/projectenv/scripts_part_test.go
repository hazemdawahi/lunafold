package projectenv

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
)

// The project's own scripts for a new database: its first setup, its migrations and its sample data. The part that runs them
// is not built yet. This file has the two places that change with it: the call (part) and the list of the tests that wait
// for it (red). The other scripts*_test.go say what has to hold.

// order is what the caller of the part knows: the databases that Lunafold made just now, the person's shell, whether a new
// database is still empty, and the yes to a digest.
type order struct {
	made  []needs.Service
	shell []string
	empty func(context.Context, needs.Service) (bool, error)
	yes   func(digest string) bool // nil: nobody said yes
}

// report is how it went. state is one of none, elsewhere, waits, done, there, filled, changed, stopped and failed.
type report struct {
	state, says, digest string
	commands, next      []string // as shown, in their order; next are those that are left for the person
}

// part is the one call of the part. Until it is built this is what a machine does today: it reads the project and makes it
// ready, and no script of the project but .lunafold/setup.sh is among that. The packages and the databases have tests of
// their own, so they are left out here.
func part(ctx context.Context, m Machine, root string, get func(file, name string) (string, bool), _ order) (report, error) {
	at, err := os.OpenRoot(root)
	if err != nil {
		return report{}, err
	}
	defer at.Close()
	n, err := needs.Look(ctx, at, get)
	if err != nil {
		return report{}, err
	}
	n.Units, n.Services = nil, nil
	r, err := Make(ctx, m, n, nil)
	said := slices.Clone(r.NotDone)
	for _, f := range n.Other {
		said = append(said, f.What)
	}
	return report{state: "none", says: strings.Join(said, "\n")}, err
}

// red are the tests that wait for a part: which one makes them green, and the words with which they fail until then. In
// an ordinary run each of them has to fail with these words, so nobody can forget it: once it holds, or fails in another
// way, the run is red until its line is changed or taken out. LUNAFOLD_RED=1 runs them all as they stand.
var red = map[string]struct{ part, today string }{
	"TestAnAddressOnAnotherHostStopsEveryScript":        {scriptsPart, `(?s)\.env: said .* and not "DATABASE_URL points to db\.example\.com\. I ran nothing\."`},
	"TestEveryPlaceOfAnAddressIsLookedAt":               {scriptsPart, `beside \.env\.local, which is good: said`},
	"TestAnAddressHereThatLunafoldDidNotMake":           {scriptsPart, `a tunnel to another database: said`},
	"TestTheAddressIsLookedAtOnceMoreBeforeEachCommand": {scriptsPart, `ran \[\], not \[npm run db:migrate\]`},
	"TestTheScriptsOfRealProjects":                      {scriptsPart, `prisma: found \[\]`},
	"TestHalfOfTheSQLFilesIsNone":                       {scriptsPart, `said "" and not "db/init/03-more\.sh`},
	"TestOneYesForTheseBytes":                           {scriptsPart, `no digest`},
	"TestAnAgentCannotSayYes":                           {scriptsPart, `nobody said yes: state "none"`},
	"TestTheYesCanComeLater":                            {scriptsPart, `state "none", not "waits"`},
	"TestTheyRunOnce":                                   {scriptsPart, `the first time: state "none", not "done"`},
	"TestTwoAtTheSameTimeRunThemOnce":                   {scriptsPart, `ran \[\]`},
	"TestADatabaseWithSomethingInItIsLeftAlone":         {scriptsPart, `state "none", not "filled"`},
	"TestAStopInTheMiddle":                              {scriptsPart, `the first command never began`},
	"TestAScriptThatFails":                              {scriptsPart, `state "none", not "failed"`},
	"TestAScriptThatChangesBeforeItsTurn":               {scriptsPart, `state "none", not "changed"`},
	"TestWhatACommandGets":                              {scriptsPart, `ran nothing`},
	"TestRealProgramsRun":                               {scriptsPart, `state "none", not "done"`},
	"TestScriptsFillARealPostgres":                      {scriptsPart, `state "none", not "done"`},
}

const scriptsPart = "the project's own scripts (projectenv.Scripts)"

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
	case t.Skipped():
	case said == "":
		t.Errorf("this holds now: take %s out of the list red", t.Name())
	case !regexp.MustCompile(waits.today).MatchString(said):
		t.Errorf("it waits for %s, and fails in another way than %q:\n%s", waits.part, waits.today, said)
	default:
		t.Logf("red until %s is built:\n%s", waits.part, said)
	}
}

// noted keeps what a test says in place of failing with it.
type noted struct {
	testing.TB
	mu   sync.Mutex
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
func (n *noted) Fail()                     { n.note("failed") }
func (n *noted) FailNow()                  { n.note("failed"); runtime.Goexit() }
func (n *noted) Failed() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.said) > 0
}

// A name on the list without its test would be forgotten.
func TestTheListRedNamesTests(t *testing.T) {
	files, _ := filepath.Glob("scripts*_test.go")
	var all strings.Builder
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		all.Write(b)
	}
	for name := range red {
		if !strings.Contains(all.String(), "func "+name+"(t *testing.T) {\n\tholds(t, ") {
			t.Errorf("%s is on the list red, and no test of that name asks the list", name)
		}
	}
}
