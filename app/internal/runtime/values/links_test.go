//go:build !windows

package values

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// An environment file that is a link counts as the file that it leads to, but only for what stays out of conversations while
// our own sessions are off: no server gets it (values.md §4.1, §6.7). A pipe behind a link is not opened: a password manager
// can stand at its other end.
func TestALinkCountsOnlyForWhatStaysOut(t *testing.T) {
	for _, typed := range []bool{true, false} {
		t.Run(fmt.Sprintf("typed %v", typed), func(t *testing.T) {
			h := newHub()
			s := newServer(t, h, "dev_box")
			h.allow("*", "*")
			d := newDesk(t, h, "dev_mac", s)
			d.w.Computer.Typed = typed
			d.edit(t, "shop/.env", "KEY=s3cret-own\n")
			d.write(t, "shop/apps/api/shared.txt", "KEY=s3cret-other-name\n")
			out, at := t.TempDir(), func(rel string) string { return filepath.Join(d.space, rel) }
			pipe := at("shop/pipe")
			if err := errors.Join(
				os.WriteFile(filepath.Join(out, "site.env"), []byte("KEY=s3cret-outside\n"), 0o600),
				os.WriteFile(filepath.Join(out, "large"), []byte("KEY=s3cret-large\n"+strings.Repeat("#", contract.ValueFileMaxBytes)), 0o600),
				os.Symlink(filepath.Join(out, "site.env"), at("shop/.env.local")),
				os.Symlink(filepath.Join(out, "large"), at("shop/.env.large")),
				os.Symlink("shared.txt", at("shop/apps/api/.env")),
				os.Symlink("pipe", at("shop/.env.pipe")),
				os.Symlink("gone", at("shop/.env.gone")),
				os.Symlink("apps", at("shop/.env.folder")),
				syscall.Mkfifo(pipe, 0o600)); err != nil {
				t.Fatal(err)
			}
			opened := make(chan error, 1)
			go func() { // the other end waits until somebody opens the pipe to read it
				f, err := os.OpenFile(pipe, os.O_WRONLY, 0)
				opened <- errors.Join(err, f.Close())
			}()
			time.Sleep(50 * time.Millisecond)

			space := contract.LocalSpace{SpaceID: spc, Path: d.space}
			if err := d.w.Computer.LearnAround(t.Context(), []contract.LocalSpace{space}); err != nil {
				t.Error(err)
			}
			for _, folder := range []string{"shop", "shop/apps/api"} {
				if err := errors.Join(d.w.Computer.Learn(t.Context(), space, folder), d.w.Computer.LearnHere(t.Context(), space, folder)); err != nil {
					t.Error(err)
				}
			}
			want := []string{"s3cret-own"}
			if typed {
				want = []string{"s3cret-other-name", "s3cret-outside", "s3cret-own"}
			}
			if !slices.Equal(d.secrets, want) {
				t.Errorf("kept out are %q, want %q", d.secrets, want)
			}
			d.ticks(t, 4) // it stands still
			d.welcome(t)
			d.asked(t, "what goes to a server", "projects", "values", "devices", "put shop/.env")

			if len(opened) > 0 {
				t.Error("the pipe was opened")
			}
			f, err := os.OpenFile(pipe, os.O_RDONLY|syscall.O_NONBLOCK, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			<-opened
		})
	}
}
