package tray

import (
	"strings"
	"unicode/utf16"
)

// Windows shows no text beside a tray icon, so there the icon says what the menu bar's title says on a Mac, and the
// tooltip says it in words.

// iconNames are the icons in icons/, one for each state. icons_test.go draws them.
var iconNames = []string{"connected", "syncing", "paused", "offline", "stopped"}

// iconName is the icon for m.
func iconName(m Menu) string {
	switch {
	case !m.CanAct:
		return "stopped"
	case strings.HasSuffix(m.Title, "(offline)"):
		return "offline"
	case m.Paused:
		return "paused"
	case strings.HasSuffix(m.Title, "(syncing)"):
		return "syncing"
	}
	return "connected"
}

// maxTooltip is how much of a tooltip Windows shows, in its own characters.
// https://learn.microsoft.com/en-us/windows/win32/api/shellapi/ns-shellapi-notifyicondataw
const maxTooltip = 127

// tooltip is the state, the menu's first line and the first note.
func tooltip(m Menu) string {
	s := "Lunafold"
	if name := iconName(m); name == "syncing" || name == "paused" {
		s += " (" + name + ")" // the other states are in the line below
	}
	s += "\n" + m.Status
	if len(m.Notes) > 0 {
		s += "\n" + m.Notes[0]
	}
	if len(utf16.Encode([]rune(s))) <= maxTooltip {
		return s
	}
	n := 0
	for i, r := range s {
		if n += utf16.RuneLen(r); n >= maxTooltip { // one is for the dots
			return s[:i] + "…"
		}
	}
	return s
}
