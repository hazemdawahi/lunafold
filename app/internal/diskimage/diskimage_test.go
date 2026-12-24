package diskimage

import (
	"errors"
	"testing"
)

// An error of a disk that is not there any more is none.
func TestLetGoOfADiskThatIsGone(t *testing.T) {
	calls := 0
	if err := LetGo(t.TempDir(), func() error { calls++; return errors.New("not attached") }); err != nil || calls != 1 {
		t.Errorf("%d calls: %v", calls, err)
	}
}
