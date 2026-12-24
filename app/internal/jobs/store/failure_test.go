//go:build !windows

package store

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestFailureInALine(t *testing.T) {
	for _, l := range []string{
		"--- FAIL: TestA (0.60s)", "FAIL\tshop/api\t1.2s", "test t::route_3 ... FAILED", "BUILD FAILURE", "not ok 5 - status",
		"Traceback (most recent call last):", "panic: runtime error", "main.c:1:10: fatal error: x.h: No such file",
		"error: could not compile", "  error[E0308]: mismatched types", "main.c:3:5: error: expected ';'", "src/a.ts(3,5): error TS2304: Cannot find name",
		"npm ERR! code 1", "npm error code ELIFECYCLE", "  ✕ adds (3 ms)", "✗ a", "  ✘ [fail]: a", "✖ a", " × a 3ms",
		"    1) a answers 200", "Tests:       1 failed, 9 passed, 10 total", "10 failed", " ❯ t3.test.mjs (2 tests | 1 failed) 12ms",
		"tests/test_a.py ..F.  [ 60%]", "test_a.py F", "test_a.py E", ".....F....", "..E", "sx.XF.", "F.  [100%]", "FF  [100%]", "···F",
	} {
		if end, _ := failure(l); end == 0 {
			t.Errorf("no failure in %q", l)
		}
	}
	for _, l := range []string{
		"", "0 failed", "test result: ok. 10 passed; 0 failed; 0 ignored", "errors: 0", "epoch 3 error 0.21", "10 passed", "PASS", "ok 1 - x",
		"  ✔ a (60ms)", "  ✓ a", "no failures", "FAILED_TESTS=0", "a failed login is refused", "(1) first", "step 1) of 3", "2 × 3", "src/panic.go",
		"tests/test_a.py ....  [ 60%]", "..........", "E", "F", "FE", "sx", "TestFail", "terror: x", "x error: y", "v10 failed",
	} {
		if end, _ := failure(l); end != 0 {
			t.Errorf("a failure in %q", l)
		}
	}
}

// runners are the outputs that testdata/runners holds, of ten test runners: each ran a suite of five files that passes
// (.good.txt) and one whose third file fails (.bad.txt). They are as they came, but for the folder: jest 30.5.2, vitest 5.1.2,
// mocha 12.0.3, @playwright/test 1.66.1, ava 8.6.1 and node --test of Node.js 22.22.1 in a container without a network,
// pytest 8.4.2, unittest of Python 3.9, go 1.27.5 and cargo 1.99.1 on a Mac. failure is what the first line with a failure
// has, later what the runner prints after it: so the failure is known before the later tests have run.
var runners = map[string]struct{ failure, later string }{
	"ava":           {"✘ [fail]: t3 › status of route 3 a", "t4 › status of route 4 a"},
	"cargo":         {"test t::route_3_a ... FAILED", "test t::route_5_a ... ok"},
	"go":            {"--- FAIL: TestA (0.02s)", "m/p4"},
	"go-v":          {"--- FAIL: TestA (0.02s)", "m/p4"},
	"jest":          {"FAIL ./t3.test.js", "PASS ./t2.test.js"},
	"mocha":         {"1) a answers 200", "route 4"},
	"node":          {"not ok 5 - status of route 3 a", "ok 7 - status of route 4 a"},
	"node-spec":     {"✖ status of route 3 a", "status of route 4 a"},
	"playwright":    {"✘   5 t3.spec.ts:2:1 › status of route 3 a", "t4.spec.ts:2:1"},
	"playwright-ci": {"····F·····", ""},
	"pytest":        {"test_t3.py F.", "test_t4.py .."},
	"pytest-q":      {"....F.....", ""},
	"pytest-v":      {"test_t3.py::test_a FAILED", "test_t4.py::test_a PASSED"},
	"unittest":      {"....F.....", ""},
	"vitest":        {"t3.test.mjs (2 tests | 1 failed)", "t4.test.mjs (2 tests)"},
}

func TestFailurePatterns(t *testing.T) {
	for name, want := range runners {
		for _, file := range []string{name + ".good.txt", name + ".bad.txt"} {
			b, err := os.ReadFile(filepath.Join("testdata", "runners", file))
			if err != nil {
				t.Fatal(err)
			}
			text, first := clean(b), ""
			for line := range strings.Lines(text) {
				if end, _ := failure(strings.TrimSuffix(line, "\n")); end > 0 {
					first = line
					break
				}
			}
			switch _, rest, _ := strings.Cut(text, first); {
			case strings.HasSuffix(file, ".good.txt"):
				if first != "" {
					t.Errorf("%s: a false hit: %q", file, first)
				}
			case !strings.Contains(first, want.failure) || !strings.Contains(rest, want.later):
				t.Errorf("%s: the first failure is in %q, want the line with %q, before %q", file, first, want.failure, want.later)
			}
		}
	}
}

func lookAt(t testing.TB, l *looked, path string, over bool) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	l.look(context.Background(), &output{f: f, size: st.Size()}, over, masker(nil).mask)
}

// However an output comes in, a failure is found once and in the same line.
func TestFailuresAsTheOutputComesIn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out.log")
	long := strings.Repeat("x", blockBytes+100)
	text := "ok 1\ntest_a.py ..F.\r\n" + long + " FAIL\nnot ok 4\n" + long + "\rnot ok 5\n" + "bar 1 failed\rbar 1 failed\rbar done\nok\nFAILED"
	var once looked
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	lookAt(t, &once, path, true)
	if once.lines != 8 || once.first != 2 || once.last != 8 || once.at != 5 || once.end != int64(len(text)) {
		t.Fatalf("%+v", once)
	}
	for _, step := range []int{10_000, blockBytes, blockBytes + 1} {
		feed(t, text, step, once)
	}
	short := strings.ReplaceAll(text, long, "x")
	once.next, once.end = int64(len(short)), int64(len(short))
	feed(t, short, 1, once)
	feed(t, short, 7, once)

	// Of a line that may go on only progress counts, and the dots behind a failure are no news.
	var l looked
	for _, c := range []struct {
		text string
		end  int64
	}{{"test_a.py .", 0}, {"test_a.py ..F", 13}, {"test_a.py ..F..", 13}, {"test_a.py ..F..F", 16}, {"test_a.py ..F..F.  [100%]\n", 16},
		{"test_a.py ..F..F.  [100%]\nerror", 16}, {"test_a.py ..F..F.  [100%]\nerror: x", 16}, {"test_a.py ..F..F.  [100%]\nerror: x\n", 35}} {
		if err := os.WriteFile(path, []byte(c.text), 0o600); err != nil {
			t.Fatal(err)
		}
		if lookAt(t, &l, path, false); l.end != c.end {
			t.Errorf("%q: a failure ends at %d, want %d", c.text, l.end, c.end)
		}
	}

	// A keeper on a disk without holes empties the file.
	if err := os.WriteFile(path, []byte("ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if lookAt(t, &l, path, false); l != (looked{next: 3, lines: 1}) {
		t.Errorf("after the file was emptied: %+v", l)
	}
}

// feed looks at a text that comes in piece by piece.
func feed(t *testing.T, text string, step int, want looked) {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), "out.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var l looked
	for piece := range slices.Chunk([]byte(text), step) {
		if _, err := f.Write(piece); err != nil {
			t.Fatal(err)
		}
		lookAt(t, &l, f.Name(), false)
	}
	lookAt(t, &l, f.Name(), true)
	if l != want {
		t.Errorf("in steps of %d bytes: %+v, want %+v", step, l, want)
	}
}

func TestFailureBehindAByte(t *testing.T) {
	s, id := put(t, "a FAIL\nok\ntest_a.py .F\nok\nnot ok 3\nok", nil)
	for from, want := range map[int64]int64{0: 0, 3: 0, 7: 10, 20: 10, 21: 10, 22: 26, 23: 26, 34: 26, 35: 35, 37: 37} {
		if at, err := s.Failure(t.Context(), id, from); err != nil || at != want {
			t.Errorf("behind byte %d: %d, %v, want %d", from, at, err, want)
		}
	}
}

// The first question to a new tool server looks through every output that is kept.
func BenchmarkLook(b *testing.B) {
	line := "  ok 1234 - adds an item to the cart and shows the new sum (3 ms)\n"
	path := filepath.Join(b.TempDir(), "out.log")
	if err := os.WriteFile(path, []byte(strings.Repeat(line, contract.JobOutputMaxBytes/len(line))), 0o600); err != nil {
		b.Fatal(err)
	}
	b.SetBytes(contract.JobOutputMaxBytes)
	for b.Loop() {
		var l looked
		lookAt(b, &l, path, true)
		if l.first != 0 {
			b.Fatalf("%+v", l)
		}
	}
}
