package sync

import (
	"runtime"
	"testing"
)

// The rules for another part of the program are those the sync itself follows (state.md §10.1 to §10.3).
func TestFolderRules(t *testing.T) {
	top := NewFolderRules().In("", []byte("dist/\nlogs/**\nSecrets/\n.env\n"), nil, []byte("excluded/\n"))
	app := top.In("app", []byte("!dist/\nlocal/\n"), []byte("big/\n!local/\n.env.private\n"), nil)
	for p, want := range map[string]bool{
		"app": false, "dist": true, "excluded": true, "node_modules": true, ".venv": true, ".vercel": true, "logs": false, "logs/x": true,
		"Secrets": true, "secrets": runtime.GOOS == "darwin", "a\\b": true,
	} {
		if got := top.LeavesOut(p); got != want {
			t.Errorf("at the top %q is left out: %v, want %v", p, got, want)
		}
	}
	for p, want := range map[string]bool{"app/dist": false, "app/local": false, "app/big": true, "app/src": false} {
		if got := app.LeavesOut(p); got != want {
			t.Errorf("in app %q is left out: %v, want %v", p, got, want)
		}
	}
	// A .gitignore names environment files in nearly every project and says nothing about them; a .lunafoldignore does.
	for p, want := range map[string]bool{"app/.env": false, "app/.env.private": true, "app/sub/.env.private": true} {
		if got := app.Names(p); got != want {
			t.Errorf("a .lunafoldignore names %q: %v, want %v", p, got, want)
		}
	}
	for p, want := range map[string]bool{"shop/.env": true, "a/keys/b/.env.local": true, "shop/.env.local": false, "keys": false} {
		if got := Allowed([]string{".env", "keys/", "!shop/.env"}, p); got != want {
			t.Errorf("Allowed(%q) = %v", p, got)
		}
	}
	for p, want := range map[string]bool{"a/b": true, "": false, "/a": false, "a/": false, "a/../b": false, "a\x00": false, "e\u0301": false} {
		if got := ValidPath(p); got != want {
			t.Errorf("ValidPath(%q) = %v", p, got)
		}
	}
}
