//go:build darwin

package contract

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"unicode"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// opensAs creates a file named a in a fresh folder under dir and reports, for each b, whether opening
// b reaches that file; ok is false when the volume refuses the name a (EILSEQ: a code point its
// Unicode table does not assign).
func opensAs(t *testing.T, dir, a string, bs ...string) (same []bool, ok bool) {
	t.Helper()
	d, err := os.MkdirTemp(dir, "n")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(d)
	pa := filepath.Join(d, a)
	if err := os.MkdirAll(filepath.Dir(pa), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pa, nil, 0o644); err != nil {
		if errors.Is(err, syscall.EILSEQ) {
			return nil, false
		}
		t.Fatal(err)
	}
	fa, err := os.Lstat(pa)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range bs {
		fb, err := os.Lstat(filepath.Join(d, b))
		same = append(same, err == nil && os.SameFile(fa, fb))
	}
	return same, true
}

// TestAPFSKeyOnThisDisk checks APFSKey against the volume of the test's temp folder when it folds
// names (the macOS default): every pair of spellings the volume opens as one file must have one key,
// for the measured cases and for every code point with case or decomposition data. Pairs the key
// joins but the volume keeps apart (a macOS whose Unicode table is older) are only logged: rules
// that match them as well stay on the safe side.
func TestAPFSKeyOnThisDisk(t *testing.T) {
	dir := t.TempDir()
	if same, _ := opensAs(t, dir, "a", "A"); !same[0] {
		t.Skip("the temp folder's volume is case-sensitive")
	}
	apart := 0
	check := func(a, b string, disk bool) {
		key := APFSKey(a) == APFSKey(b)
		switch {
		case disk && !key:
			t.Errorf("the disk opens %+q as %+q, but their APFSKeys differ", a, b)
		case key && !disk:
			if apart++; apart <= 20 {
				t.Logf("the disk keeps %+q and %+q apart; APFSKey joins them", a, b)
			}
		}
	}
	for _, c := range apfsMeasured {
		if same, ok := opensAs(t, dir, c.a, c.b); ok {
			check(c.a, c.b, same[0])
		}
	}
	if testing.Short() {
		return
	}
	fold := cases.Fold()
	n := 0
	for r := rune(0x80); r <= unicode.MaxRune; r++ {
		if r >= 0xD800 && r <= 0xDFFF || r >= 0xAC00 && r <= 0xD7A3 && (r-0xAC00)%997 != 0 {
			continue // surrogates; Hangul syllables are sampled
		}
		s := string(r)
		others := map[string]bool{}
		for _, o := range []string{fold.String(s), norm.NFD.String(s), string(unicode.ToLower(r)),
			string(unicode.ToUpper(r)), string(unicode.ToTitle(r))} {
			others[o] = o != s
		}
		for m := unicode.SimpleFold(r); m != r; m = unicode.SimpleFold(m) {
			others[string(m)] = true
		}
		var bs []string
		for o, differs := range others {
			if differs {
				bs = append(bs, "a"+o+"b")
			}
		}
		if len(bs) == 0 {
			continue
		}
		same, ok := opensAs(t, dir, "a"+s+"b", bs...)
		if !ok {
			continue
		}
		n++
		for i, b := range bs {
			check("a"+s+"b", b, same[i])
		}
	}
	t.Logf("%d code points checked on the disk; %d spelling pairs the key joins and the disk keeps apart", n, apart)
}
