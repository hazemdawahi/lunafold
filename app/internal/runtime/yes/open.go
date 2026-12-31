package yes

import (
	"context"
	"encoding/json"
	"html"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/proc"
)

// openBrowser opens the page's address so that it stands in no list of processes: whoever reads it there could answer first.
// On a Mac the address goes to osascript's stdin. Elsewhere a file that only this user can read sends the browser on, in the
// home folder: a browser from a snap reads neither /tmp nor a hidden folder. gone takes it away.
func openBrowser(goos string) func(ctx context.Context, address string) (gone func(), err error) {
	return func(ctx context.Context, address string) (func(), error) {
		gone := func() {}
		if goos == "darwin" {
			link, err := json.Marshal(address)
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
		dir, err := os.MkdirTemp(home, "lunafold-page-")
		if err != nil {
			return gone, err
		}
		gone = func() { _ = os.RemoveAll(dir) }
		time.AfterFunc(openFileFor, gone) // a page can stay open for long
		file := filepath.Join(dir, "lunafold.html")
		text := `<!doctype html><meta charset="utf-8"><title>Lunafold</title><meta http-equiv="refresh" content="0; url=` + html.EscapeString(address) + "\">\n"
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			return gone, err
		}
		opener := []string{"xdg-open", file}
		if goos == "windows" {
			opener = []string{"rundll32.exe", "url.dll,FileProtocolHandler", file}
		}
		// The opener can be the browser itself, so nobody waits for its end.
		cmd := proc.Command(context.WithoutCancel(ctx), opener[0], opener[1:]...)
		if err := cmd.Start(); err != nil {
			return gone, err
		}
		go func() { _ = cmd.Wait() }()
		return gone, nil
	}
}

const openFileFor = time.Minute
