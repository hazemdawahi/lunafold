//go:build !windows

package agentstate

// Only a PC has a folder under several spellings (winpaths_windows.go).
func canonicalPath(path string) string    { return path }
func otherSpellings(path string) []string { return nil }
