//go:build darwin

package hardware

import (
	"os"
	"path/filepath"
	"testing"
)

func TestXcode(t *testing.T) {
	const tools = "/Library/Developer/CommandLineTools"
	app := func(name string) string { return "/Applications/" + name + ".app/Contents/Developer" }
	for _, c := range []struct {
		name, installed, chosen string
		want                    bool
	}{
		{"none", "", "", false},
		{"the command line tools only", tools, tools, false},
		{"Xcode", app("Xcode"), "", true},
		{"Xcode beside the tools", app("Xcode"), tools, true},
		{"Xcode-beta only", app("Xcode-beta"), app("Xcode-beta") + "/", true},
		{"an Xcode that was deleted", "", app("Xcode"), false},
	} {
		root := t.TempDir()
		for _, dir := range []string{"var/db", c.installed} {
			if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if c.chosen != "" {
			if err := os.Symlink(c.chosen, filepath.Join(root, "var/db/xcode_select_link")); err != nil {
				t.Fatal(err)
			}
		}
		if got := Read(t.Context(), Options{Root: root}).Xcode; got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}
