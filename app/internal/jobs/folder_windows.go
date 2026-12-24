package jobs

import (
	"errors"
	"io/fs"
	"os"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// No jobs on a Windows computer yet: no folder opens, so a command runs without a keeper and nobody finds a job.

var errNotPlain = errors.New("not a plain file of its folder's owner")

type dir struct{}

func openDir(string) (*dir, error) { return nil, errors.ErrUnsupported }

func (*dir) close()                          {}
func (*dir) at(string) bool                  { return false }
func (*dir) gone(string) bool                { return false }
func (*dir) is(string, *os.File) bool        { return false }
func (*dir) open(string) (*os.File, error)   { return nil, errors.ErrUnsupported }
func (*dir) append(string) (*os.File, error) { return nil, errors.ErrUnsupported }
func (*dir) create(string) (*os.File, error) { return nil, errors.ErrUnsupported }
func (*dir) touch(string) error              { return errors.ErrUnsupported }
func (*dir) rename(_, _ string) error        { return errors.ErrUnsupported }
func (*dir) remove(string) error             { return errors.ErrUnsupported }
func (*dir) names() ([]string, error)        { return nil, errors.ErrUnsupported }
func (*dir) sync() error                     { return errors.ErrUnsupported }

func lockRecord(*os.File) error                { return errors.ErrUnsupported }
func recordHolder(*os.File) (int, bool, error) { return 0, false, errors.ErrUnsupported }
func flock(*os.File) error                     { return errors.ErrUnsupported }
func flocked(*os.File) bool                    { return false }
func foreign(*os.File) bool                    { return false }
func wake(int)                                 {}

func signalStop(*os.Process, contract.JobStopper) error { return errors.ErrUnsupported }

// OnDisk is how many bytes of a file the disk holds.
func OnDisk(st fs.FileInfo) int64 { return st.Size() }

// Gone is the part of an output that was given back to the disk: here none ever is.
func Gone(*os.File) *contract.JobSpan { return nil }
