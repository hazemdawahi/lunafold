package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// D-433: config.json that an editor holds for a moment is saved, one that it keeps is not, and is whole.
func TestUpdateWhileAnEditorHoldsTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := Save(path, validConfig()); err != nil {
		t.Fatal(err)
	}
	rename := func(name string, held time.Duration) error {
		editor, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer editor.Close()
		defer time.AfterFunc(held, func() { _ = editor.Close() }).Stop()
		return Update(path, func(c *contract.LaptopConfig) error { c.DeviceName = name; return nil })
	}
	if err := rename("one", time.Second); err != nil {
		t.Fatalf("held for a second: %v", err)
	}
	if err := rename("two", time.Hour); err == nil {
		t.Fatal("a file that stays held was replaced")
	}
	if c, _, err := Load(path); err != nil || c.DeviceName != "one" {
		t.Fatalf("after it: %q %v", c.DeviceName, err)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "*")); len(left) != 1 {
		t.Fatalf("left behind: %v", left)
	}
}
