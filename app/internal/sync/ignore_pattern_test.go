package sync

import (
	"os"
	"path/filepath"
	"testing"
)

// GitIgnores follows git's order: a deeper .gitignore and a later line win, and a folder inside an ignored one is
// ignored whatever its own rules say.
func TestGitIgnores(t *testing.T) {
	root := t.TempDir()
	for p, text := range map[string]string{
		".gitignore":          "node_modules/\n/dist\n# lib\n",
		"kept/.gitignore":     "!node_modules/\n",
		"dist/.gitignore":     "!sub/\n",
		"web/pkg/.gitignore":  "/only-here\n",
		"other/x/placeholder": "",
	} {
		if err := os.MkdirAll(filepath.Join(root, filepath.Dir(p)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, p), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for rel, want := range map[string]bool{
		"node_modules": true, "web/node_modules": true, "kept/node_modules": false, "dist": true, "dist/sub": true,
		"web/dist": false, "lib": false, "web/pkg/only-here": true, "web/only-here": false, "other/x": false,
	} {
		if got := GitIgnores(root, rel); got != want {
			t.Errorf("%s: %v, want %v", rel, got, want)
		}
	}
}
