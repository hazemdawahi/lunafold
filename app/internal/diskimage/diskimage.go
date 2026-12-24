// Package diskimage has what the tests need that mount a disk image on a Mac. No program uses it.
package diskimage

import (
	"os"
	"path/filepath"
	"time"
)

// patience is how long a slow Mac may hold a disk that nobody uses any more.
const patience = 15 * time.Second

// LetGo takes the disk away that is mounted at on, by detach. It asks again while the system still holds the disk, and an
// error is none when the disk is gone all the same.
func LetGo(on string, detach func() error) error {
	for end := time.Now().Add(patience); ; time.Sleep(500 * time.Millisecond) {
		err := detach()
		if err == nil || !mounted(on) {
			return nil
		} else if time.Now().After(end) {
			return err
		}
	}
}

// mounted: another disk is at on than the one that its folder lies on.
func mounted(on string) bool {
	at, err := os.Stat(on)
	above, err2 := os.Stat(filepath.Dir(on))
	return err == nil && err2 == nil && device(at) != device(above)
}
