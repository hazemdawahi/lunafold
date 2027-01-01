package sync

import (
	"errors"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The line about files that were put away, on a day on which a command on a server writes the same file again and again.
func TestLatelookTheSameFileCountsOnce(t *testing.T) {
	s := fakeStamps(t, t.TempDir())
	at := int64(contract.JobReportMs) * 100
	if err := errors.Join(s.replaced(at, 0, "shop/package-lock.json"), s.replaced(at+1000, 0, "shop/package-lock.json")); err != nil {
		t.Fatal(err)
	}
	c, ok, err := s.replacedLine(at+2000, 0, "~/.lunafold/kept/files/")
	if err != nil || !ok || c.Count != 1 {
		t.Fatalf("%d files, want 1: %q %v", c.Count, c.line(), err)
	}
}

// The person read the line in his terminal a minute after the change: it is over.
func TestLatelookTheLineGoesOnceItWasRead(t *testing.T) {
	s := fakeStamps(t, t.TempDir())
	at := int64(contract.JobReportMs) * 100
	if err := errors.Join(s.replaced(at, 0, "shop/package-lock.json"), s.see(at+60_000)); err != nil {
		t.Fatal(err)
	}
	if c, ok, err := s.replacedLine(at+61_000, at+60_000, "~/.lunafold/kept/files/"); err != nil || ok {
		t.Fatalf("still said: %q %v", c.line(), err)
	}
	// A day of work: each new one brings all the old ones back.
	if err := s.replaced(at+120_000, at+60_000, "shop/src/a.js"); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := s.replacedLine(at+121_000, at+60_000, "~/.lunafold/kept/files/"); c.Count != 1 {
		t.Fatalf("%d files, want the new one alone: %q", c.Count, c.line())
	}
}
