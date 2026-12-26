//go:build lunafold_tray && !windows

package tray

// look does nothing: the menu bar shows the title.
func look(Menu) {}
