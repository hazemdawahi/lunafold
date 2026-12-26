package tools

import (
	"context"
	"crypto"
	"errors"
	"path/filepath"
	"runtime"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
)

const uvReleases = "https://github.com/astral-sh/uv/releases/download/"

// uvArchives are the archives of uv contract.ProjectUv with their SHA-256, as its maker publishes them beside each one.
var uvArchives = map[string]struct{ target, sum string }{
	"darwin/arm64": {"aarch64-apple-darwin", "9f29a3f22aff771cb5695eb5e3f77e359177e6d09ea0278b0aa3928ec6b63fb1"},
	"darwin/amd64": {"x86_64-apple-darwin", "07fdb9ee2c47f75a690aa112499a47795d16f4d4c6003e1fb039d129a7f75f45"},
	"linux/arm64":  {"aarch64-unknown-linux-musl", "b2e6fd5c9810c7a510850c23d53b673c46c38cbdf88c20c20a4e2f2fcc6c699c"},
	"linux/amd64":  {"x86_64-unknown-linux-musl", "faea6f7a44be208b108a0356a889cad02491e558920276c8622cf8c9d2caca08"},
}

// UvFolder is where the uv of a computer lies once Uv got it: a folder for the PATH.
func UvFolder(data string) string {
	return toolPath(machine.Machine{Data: data}, "uv", contract.ProjectUv, ".bin")
}

// Uv gives the program uv of a computer, which only the server's image has (§11.4). The sum that it must have is in this
// program.
func Uv(ctx context.Context, m machine.Machine) (program string, err error) {
	t, err := uv(ctx, m)
	return filepath.Join(t.Bin, "uv"), err
}

func uv(ctx context.Context, m machine.Machine) (Tool, error) {
	t := Tool{Name: "uv", Version: contract.ProjectUv, Bin: UvFolder(m.Data), State: machine.There}
	if ready(filepath.Join(t.Bin, "uv")) {
		return t, nil
	}
	from, ok := uvArchives[runtime.GOOS+"/"+runtime.GOARCH]
	if !ok {
		return Tool{}, errors.New("its maker has none for this system that Lunafold knows")
	}
	if _, err := m.UserFolder("tools", 0o755); err != nil {
		return Tool{}, err
	}
	unlock, err := m.Lock(ctx, "tool-uv")
	if err != nil {
		return Tool{}, err
	}
	defer unlock()
	if ready(filepath.Join(t.Bin, "uv")) {
		return t, nil
	}
	f, err := fetch(ctx, m, "uv", uvReleases+t.Version+"/uv-"+from.target+".tar.gz", sum{crypto.SHA256, from.sum})
	if err != nil {
		return Tool{}, err
	}
	defer f.Close()
	if err := look(f, nil); err != nil {
		return Tool{}, err
	}
	t.State = machine.Made
	return t, place(ctx, m, f, "uv", t.Version, "uv", "uv", "uvx", "uvx")
}
