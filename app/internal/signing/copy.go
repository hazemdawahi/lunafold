package signing

import (
	"errors"
	"io/fs"
	"os"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// copyFile says that this computer runs on a copy of another one's disk (trust.md §1): it has the id that both have. It counts
// only while the lists here are those that came with the disk.
const copyFile = "copy"

// SetCopy notes that the hub has this machine beside itself, or that it has not any more.
func (d *Disk) SetCopy(on bool) error {
	s, err := d.load()
	if err != nil || s.kept.Me == "" {
		return err
	}
	if on {
		return config.WriteFileAtomic(d.path(copyFile), []byte(s.kept.Me+"\n"), 0o600)
	}
	if err := os.Remove(d.path(copyFile)); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// CopyOf is the machine that this computer is a copy of; one without an id: of none.
func (d *Disk) CopyOf() contract.Machine {
	s, err := d.load()
	if err != nil || !d.copied(s) {
		return contract.Machine{}
	}
	return s.ever(s.kept.Me)
}

func (d *Disk) copied(s *state) bool {
	if s.kept.Me == "" {
		return false
	}
	b, err := ownfile.Read(d.path(copyFile))
	return err == nil && strings.TrimSpace(string(b)) == s.kept.Me
}
