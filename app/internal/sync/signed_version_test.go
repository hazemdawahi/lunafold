package sync

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestSignedVersionChecksAnOlderOne(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	a.write("b/other.txt", "stays")
	a.write("a.txt", "one")
	a.flush()
	old := c.mustEntry("a.txt")
	a.write("a.txt", "two")
	a.flush()
	a.remove("a.txt")
	a.flush()
	gone, _ := c.base.Gone(testNS, "a.txt")
	book := a.s.deps.Book

	by, at, err := SignedVersion(book, testNS, "a.txt", &old, nil)
	if err != nil || by.ID != a.id || at != old.Signed.Stamp {
		t.Fatalf("the first text: by %q at %d: %v", by.ID, at, err)
	}
	if by, _, err := SignedVersion(book, testNS, "a.txt", nil, &gone.Signed); err != nil || by.ID != a.id {
		t.Fatalf("the delete: by %q: %v", by.ID, err)
	}
	other := old
	other.Size++
	bare := old
	bare.Signed = nil
	for name, no := range map[string]*contract.Entry{"another text": &other, "no signature": &bare, "a delete without one": nil} {
		if _, _, err := SignedVersion(book, testNS, "a.txt", no, nil); !contract.IsCode(err, contract.CodeForbidden) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, _, err := SignedVersion(book, testNS, "b.txt", &old, nil); err == nil {
		t.Fatal("a version of another path counted")
	}

	state := filepath.Join(t.TempDir(), "state")
	p, err := KeepVersion(state, contract.SystemClock, "work/a.txt", false, 0, func(w io.Writer) error {
		_, err := io.WriteString(w, "not his")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(p); err != nil || string(b) != "not his" || filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(p)))) != filepath.Join(filepath.Dir(state), "kept") {
		t.Fatalf("%s: %q %v", p, b, err)
	}
}
