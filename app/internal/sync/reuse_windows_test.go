package sync

import (
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A virus scanner or the search index reads a new file right after it was closed. What a cut download left stays meanwhile, and the next download goes on in
// it (state.md §5.5): after moments in the same try, else in a later one. A program that lets others delete the file is the worse one: with it a part that
// cannot be opened could be taken away.
func TestAProgramReadsWhatACutDownloadLeft(t *testing.T) {
	const wait = contract.WindowsReplaceWaitMs * time.Millisecond
	for name, share := range map[string]uint32{
		"and lets others delete it": windows.FILE_SHARE_READ | windows.FILE_SHARE_DELETE,
		"and lets others write":     windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE,
	} {
		for long, held := range map[string]time.Duration{"for a moment": wait / 5, "for longer": 2 * wait} {
			t.Run(name+", "+long, func(t *testing.T) {
				const size = 24 << 20
				_, l, _, b, data := cutLine(t, size)
				left := b.parts("")
				if len(left) != 1 {
					t.Fatalf("temp files after the cut: %v", left)
				}
				reader := holdOpen(t, left[0], windows.GENERIC_READ, share)
				before := l.bytes()
				l.mend()
				time.AfterFunc(held, func() { reader.Close() })
				_, _ = b.s.Apply(testCtx(t), testNS) // when it is held for longer, a later look has it
				b.wholeSoon(t, time.Minute, "big.bin", data)
				if got := l.bytes() - before; got > size/2+2*piece+slack {
					t.Errorf("%d bytes came down after the cut", got)
				}
				if p := b.parts(""); len(p) != 0 {
					t.Errorf("temp files are left: %v", p)
				}
			})
		}
	}
}
