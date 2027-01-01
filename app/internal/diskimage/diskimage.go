// Package diskimage has what the tests need that mount a disk image on a Mac. No program uses it.
package diskimage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// patience is how long a slow Mac may hold a disk that nobody uses any more.
var patience = 90 * time.Second

// eject takes an image away by its device.
var eject = func(device string) error { return Run("detach", "-force", device) }

// LetGo takes the disk away that is mounted at on, by detach. It asks again while the system still holds the disk, and an
// error is none when the disk is gone all the same.
//
// A busy Mac can take a disk out of its folder and keep the image attached. The test's folder goes next, and the image's file with
// it: what is attached without a file holds up each disk that is mounted after it. So such an image goes by its device. One that the
// system never lets go of is named, and no error: the disk is out of its folder, and nothing of the test is left to go wrong.
func LetGo(on string, detach func() error) error {
	place, _ := filepath.EvalSymlinks(on)
	file := ""
	for _, i := range attached(info()) {
		if slices.Contains(i.places, place) {
			file = i.file
		}
	}
	for end := time.Now().Add(patience); ; time.Sleep(500 * time.Millisecond) {
		err, gone := detach(), !mounted(on)
		if gone {
			err = nil
			for _, i := range attached(info()) {
				if i.file == file {
					err = errors.Join(err, eject(i.devices[0]))
				}
			}
		}
		if err == nil || time.Now().After(end) {
			if err != nil && gone {
				fmt.Fprintln(os.Stderr, "this Mac keeps the image of a test's disk that is out of its folder:", err)
				err = nil
			}
			return err
		}
	}
}

// Run is hdiutil with args. One that does not come to its end is stopped: the test says so then, and does not wait for ever.
func Run(args ...string) error {
	_, err := Output(args...)
	return err
}

// Output is Run with what hdiutil says. One runs at a time on a Mac, also of tests in other programs: several at once keep each other's
// disks busy.
func Output(args ...string) (string, error) {
	done, err := alone()
	if err != nil {
		return "", err
	}
	defer done()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/hdiutil", args...)
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.Output()
	if err != nil {
		var said *exec.ExitError
		_ = errors.As(err, &said)
		err = errors.Join(fmt.Errorf("hdiutil %s: %w", strings.Join(args, " "), err), ctx.Err())
		if said != nil && len(said.Stderr) > 0 {
			err = fmt.Errorf("%w (%s)", err, strings.TrimSpace(string(said.Stderr)))
		}
	}
	return string(out), err
}

// image is one that is attached: its file, its devices from the whole disk on, and the folders where its disks are.
type image struct {
	file            string
	devices, places []string
}

func info() string {
	out, _ := Output("info")
	return out
}

// attached are the images in the words of `hdiutil info`.
func attached(info string) (all []image) {
	for _, part := range strings.Split(info, "\n====") {
		var i image
		for line := range strings.Lines(part) {
			words := strings.Split(strings.TrimRight(line, "\n"), "\t")
			if key, file, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(key) == "image-path" {
				i.file = strings.TrimSpace(file)
			} else if strings.HasPrefix(line, "/dev/") {
				i.devices = append(i.devices, strings.TrimSpace(words[0]))
				if at := strings.TrimSpace(words[len(words)-1]); len(words) > 2 && at != "" {
					i.places = append(i.places, at)
				}
			}
		}
		if i.file != "" && len(i.devices) > 0 {
			all = append(all, i)
		}
	}
	return all
}

// mounted: another disk is at on than the one that its folder lies on.
func mounted(on string) bool {
	at, err := os.Stat(on)
	above, err2 := os.Stat(filepath.Dir(on))
	return err == nil && err2 == nil && device(at) != device(above)
}
