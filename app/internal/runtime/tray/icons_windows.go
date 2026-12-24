package tray

import (
	"embed"
	"fmt"
)

//go:embed icons/*.ico
var icons embed.FS

// iconFor is the .ico for m, for systray.SetIcon.
func iconFor(m Menu) []byte {
	raw, err := icons.ReadFile("icons/" + iconName(m) + ".ico")
	if err != nil {
		panic(fmt.Sprintf("tray: %v", err)) // built in, and TestIconsAreDrawnHere looks at each
	}
	return raw
}
