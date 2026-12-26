//go:build lunafold_tray

package tray

import (
	"fmt"
	"log"
	"os"
	"path/filepath"

	"fyne.io/systray"
)

// loaded are the files of the icons that systray has read: it keeps each icon under the name of its file.
var loaded = map[string]bool{}

// look shows m by the icon and its tooltip: Windows' tray has no place for a title. One goroutine at a time calls it.
func look(m Menu) {
	systray.SetTooltip(tooltip(m))
	// Windows reads an icon from a file. systray.SetIcon would leave each of them in the user's temp folder for good.
	file := filepath.Join(os.TempDir(), fmt.Sprintf("lunafold-%d-%s.ico", os.Getpid(), iconName(m)))
	if !loaded[file] {
		defer os.Remove(file)
		if err := os.WriteFile(file, iconFor(m), 0o600); err != nil {
			log.Printf("tray: no icon: %v", err)
			return
		}
	}
	if err := systray.SetIconFromFilePath(file); err != nil {
		log.Printf("tray: no icon: %v", err)
		return
	}
	loaded[file] = true
}
