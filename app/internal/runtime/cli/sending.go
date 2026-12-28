package cli

import (
	"cmp"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/tools"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
)

// sendingFile is state/sending/<jobId>.json (config.md §1): a start that needs this computer, for its other programs. The program
// that sends it holds a lock on it, so the file of one that was killed counts no more.
type sendingFile struct {
	V        int    `json:"v"`
	JobID    string `json:"jobId"`
	DeviceID string `json:"deviceId"`
	Machine  string `json:"machine"`
	Name     string `json:"name"`
	SpaceID  string `json:"spaceId"`
	Since    int64  `json:"since"`
}

// lockWait is how long a program that makes such a file can wait for its lock.
const lockWait = contract.DaemonLockRetryMs * time.Millisecond

func (c *caller) sendingDir() string { return filepath.Join(c.e.paths().StateDir, "sending") }

func (c *caller) Sending(s tools.Sending) (done func(), err error) {
	data, err := contract.Marshal(sendingFile{V: 1, JobID: s.JobID, DeviceID: s.DeviceID, Machine: s.Machine, Name: s.Name, SpaceID: s.SpaceID, Since: s.Since})
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(c.sendingDir(), 0o700); err != nil {
		return nil, err
	}
	name := filepath.Join(c.sendingDir(), s.JobID+".json")
	f, err := hold(name, data)
	if err != nil {
		return nil, err
	}
	return sync.OnceFunc(func() {
		_ = f.Close()
		_ = os.Remove(name)
	}), nil
}

// hold makes a file that this process holds locked. SendingNow of another one can have its own lock on it for a moment.
func hold(name string, data []byte) (*os.File, error) {
	f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	if _, err = f.Write(data); err == nil {
		for end := time.Now().Add(lockWait); ; time.Sleep(time.Millisecond) {
			if err = flock(f, true); !errors.Is(err, syscall.EWOULDBLOCK) || time.Now().After(end) {
				break
			}
		}
	}
	if err != nil {
		_ = f.Close()
		_ = os.Remove(name)
		return nil, err
	}
	return f, nil
}

func (c *caller) SendingNow() (now []tools.Sending) {
	files, _ := os.ReadDir(c.sendingDir())
	for _, en := range files {
		name := filepath.Join(c.sendingDir(), en.Name())
		if filepath.Ext(name) != ".json" {
			continue
		}
		f, err := ownfile.Open(name, 0)
		if err != nil {
			continue
		}
		switch err := flock(f, false); {
		case err == nil: // its program is gone, or makes it just now
			if st, err := f.Stat(); err == nil && time.Since(st.ModTime()) > lockWait {
				_ = os.Remove(name)
			}
		case errors.Is(err, syscall.EWOULDBLOCK):
			var s sendingFile
			if json.NewDecoder(f).Decode(&s) == nil && s.JobID != "" {
				now = append(now, tools.Sending{JobID: s.JobID, DeviceID: s.DeviceID, Machine: s.Machine, Name: s.Name, SpaceID: s.SpaceID, Since: s.Since})
			}
		}
		_ = f.Close()
	}
	slices.SortFunc(now, func(a, b tools.Sending) int { return cmp.Compare(a.Since, b.Since) })
	return now
}
