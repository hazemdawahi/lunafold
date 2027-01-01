package yes

import (
	"context"
	"html"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
)

// openBrowser opens the page's address so that it stands in no list of processes: whoever reads it there could answer first.
// On a Mac the address goes to osascript's stdin. Elsewhere a file that only this user can read sends the browser on, in the
// home folder: a browser from a snap reads neither /tmp nor a hidden folder. gone takes it away.
func openBrowser(goos string) func(ctx context.Context, address string) (gone func(), err error) {
	return func(ctx context.Context, address string) (func(), error) {
		gone := func() {}
		if goos == "darwin" {
			link, err := contract.Marshal(address) // AppleScript does not know \u0026
			if err != nil {
				return gone, err
			}
			cmd := proc.Command(ctx, "/usr/bin/osascript", "-")
			cmd.Stdin = strings.NewReader("open location " + string(link) + "\n")
			return gone, cmd.Run()
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return gone, err
		}
		RemoveOldPages(home)
		dir, err := os.MkdirTemp(home, pageFolder)
		if err != nil {
			return gone, err
		}
		gone = func() { _ = os.RemoveAll(dir) }
		time.AfterFunc(openFileFor, gone) // a page can stay open for long
		file := filepath.Join(dir, pageFile)
		text := `<!doctype html><meta charset="utf-8"><title>Lunafold</title><meta http-equiv="refresh" content="0; url=` + html.EscapeString(address) + "\">\n"
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			return gone, err
		}
		return gone, startOpener(ctx, goos, file)
	}
}

// startOpener has the system open a file or an address. The opener can be the browser itself, so nobody waits for its end.
func startOpener(ctx context.Context, goos, what string) error {
	opener, err := openerOf(goos, what)
	if err != nil {
		return err
	}
	cmd := proc.Command(context.WithoutCancel(ctx), opener[0], opener[1:]...)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func openerOf(goos, what string) ([]string, error) {
	if goos != "windows" {
		return []string{"xdg-open", what}, nil
	}
	rundll32, err := systemProgram("rundll32.exe") // another one on the PATH would get the file with the code
	return []string{rundll32, "url.dll,FileProtocolHandler", what}, err
}

const openFileFor = time.Minute

// pageFolder with a number behind it is the folder of such a file.
const pageFolder, pageFile = "lunafold-page-", "lunafold.html"

// RemoveOldPages takes away what a program left in the home folder that ended before its minute was over: its own file alone, and
// the folder once it is empty.
func RemoveOldPages(home string) {
	entries, _ := os.ReadDir(home)
	for _, e := range entries {
		number, ours := strings.CutPrefix(e.Name(), pageFolder)
		if _, err := strconv.ParseUint(number, 10, 64); !ours || err != nil || !e.IsDir() {
			continue
		}
		dir := filepath.Join(home, e.Name())
		if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > openFileFor {
			_ = os.Remove(filepath.Join(dir, pageFile))
			_ = os.Remove(dir)
		}
	}
}

// OpenFileFor is how long a program that called Browse with a secret lets the browser have to start, when gone is not nil.
const OpenFileFor = openFileFor

// Browse opens an address in this computer's browser. One with a secret in it stands in no list of processes. gone is not nil when
// that left a file, which the browser has to read first: it goes with gone, or after OpenFileFor while this program runs.
func Browse(ctx context.Context, address string, secret bool) (gone func(), err error) {
	if !secret && runtime.GOOS != "darwin" {
		return nil, startOpener(ctx, runtime.GOOS, address)
	}
	gone, err = openBrowser(runtime.GOOS)(ctx, address)
	if err != nil || runtime.GOOS == "darwin" {
		gone()
		gone = nil
	}
	return gone, err
}
