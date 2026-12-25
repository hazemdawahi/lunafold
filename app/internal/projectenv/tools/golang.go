package tools

import (
	"bytes"
	"cmp"
	"context"
	"crypto"
	"errors"
	"runtime"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
)

const goList = "https://go.dev/dl/"

// golang gives a Go: the image's own, else one of <Data>/tools/go, else the newest. When the project asks for a newer one, Go
// fetches that itself, as go.dev/doc/toolchain says, and checks it.
func golang(ctx context.Context, m machine.Machine, dir, asked string) (Tool, error) {
	t := Tool{Name: "go", State: machine.There, Env: goEnv(m)}
	have := func() bool {
		for _, v := range versions(m, "go", "bin/go") {
			t.Version, t.Bin = v, toolPath(m, "go", v, "bin")
			return true
		}
		return false
	}
	// GOTOOLCHAIN came with Go 1.21.
	own, err := m.Ask(ctx, machine.Command{Name: "tools", Dir: toolPath(m), Args: []string{"go", "env", "GOVERSION"},
		Env: []string{"GOTOOLCHAIN=local"}})
	if own, _, _ = strings.Cut(strings.TrimPrefix(own, "go"), " "); err == nil {
		if fits, _ := needs.Fits(needs.Go, "1.21.0", own); fits {
			t.Version = own
		}
	}
	if t.Version == "" && !have() {
		unlock, err := m.Lock(ctx, "tool-go")
		if err != nil {
			return Tool{}, err
		}
		defer unlock()
		if !have() {
			if err := newGo(ctx, m, &t); err != nil {
				return Tool{}, err
			}
		}
	}
	if fits, read := needs.Fits(needs.Go, asked, t.Version); fits || !read || asked == "" {
		return t, nil
	}
	var out bytes.Buffer
	c := machine.Command{Name: "tools", Dir: dir, Args: []string{"go", "env", "GOVERSION"}, Env: append([]string{"GOTOOLCHAIN=auto"}, t.Env...),
		Stdout: &out, Limit: machine.ProjectToolLimitMs * time.Millisecond, Room: machine.ProjectToolRoomBytes}
	if t.Bin != "" {
		c.Path = []string{t.Bin}
	}
	if err := m.Do(ctx, c); err != nil {
		return Tool{}, errors.New(machine.Words(err))
	}
	v, _, _ := strings.Cut(strings.TrimPrefix(strings.TrimSpace(out.String()), "go"), " ")
	t.Version = cmp.Or(v, t.Version)
	return t, nil
}

func goEnv(m machine.Machine) []string { return []string{"GOMODCACHE=" + cache(m, "go")} }

func newGo(ctx context.Context, m machine.Machine, t *Tool) error {
	var list []struct {
		Version string
		Stable  bool
		Files   []struct{ Filename, OS, Arch, SHA256, Kind string }
	}
	if err := getJSON(ctx, m, goList+"?mode=json", &list); err != nil {
		return err
	}
	best, file, s := "", "", sum{}
	for _, r := range list {
		v := strings.TrimPrefix(r.Version, "go")
		if !r.Stable || !exact.MatchString(v) || best != "" && compare(v, best) < 0 {
			continue
		}
		for _, f := range r.Files {
			if f.OS == runtime.GOOS && f.Arch == runtime.GOARCH && f.Kind == "archive" && len(f.SHA256) == 64 &&
				strings.HasPrefix(f.Filename, "go"+v+".") && !strings.Contains(f.Filename, "/") {
				best, file, s = v, f.Filename, sum{crypto.SHA256, f.SHA256}
			}
		}
	}
	if best == "" {
		return errors.New("go.dev has no Go for this system")
	}
	f, err := fetch(ctx, m, "go", goList+file, s)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := look(f, nil); err != nil {
		return err
	}
	t.State, t.Version, t.Bin = machine.Made, best, toolPath(m, "go", best, "bin")
	return place(ctx, m, f, "go", best)
}
