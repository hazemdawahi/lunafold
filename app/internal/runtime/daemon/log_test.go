package daemon

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The daemon's whole log goes through logsafe (D-563), as the runner's does: a value of its own first
// lines that could name a path is gone too.
func TestRunKeepsPathsOutOfItsOwnLines(t *testing.T) {
	e := newEnv(t)
	data, err := os.ReadFile(e.paths.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	config := strings.Replace(string(data), "{", `{"overrides":{"secret-project/x":1},`, 1)
	if err := os.WriteFile(e.paths.ConfigFile, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = e.secrets.Delete(context.Background(), contract.KeychainDeviceToken) // so Run ends after these lines
	var out bytes.Buffer
	e.opts.Logger = slog.New(slog.NewJSONHandler(&out, nil))
	if err := Run(context.Background(), e.opts); err == nil {
		t.Fatal("the daemon ran without a device token")
	}
	got := out.String()
	if !strings.Contains(got, `"msg":"config warning"`) || strings.Contains(got, "secret-project") {
		t.Errorf("no warning, or one with a path: %s", got)
	}
}
