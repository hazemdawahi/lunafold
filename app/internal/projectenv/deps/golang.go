package deps

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/mod/modfile"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
)

// go mod download writes what it finds missing into go.sum and go.work.sum, so it works on copies.
const goDownload = `set -e
tmp=$1 kind=$2
rm -rf "$tmp"; mkdir -p "$tmp"
if [ "$kind" = work ]; then
  cat > "$tmp/go.work"
  if [ -f go.work.sum ]; then cp go.work.sum "$tmp/"; fi
  GOWORK="$tmp/go.work" go mod download
else
  cp go.mod "$tmp/"
  if [ -f go.sum ]; then cp go.sum "$tmp/"; fi
  GOWORK=off go mod download "-modfile=$tmp/go.mod"
fi
mkdir -p "$GOMODCACHE/cache" # a module without packages leaves none
rm -rf "$tmp"`

// golang fetches the modules into the cache on the volume. Nothing of it lies in the project, so there is no mark.
func (j *job) golang(ctx context.Context) (Done, error) {
	if j.read(j.in("vendor/modules.txt")) != "" {
		return Done{State: machine.There}, nil
	}
	digest, err := j.digest()
	if err != nil {
		return Done{}, err
	}
	var r record
	path, err := load(j.m, "packages-"+key(j.dir, "go"), &r)
	if err != nil {
		return Done{}, err
	}
	store := filepath.Join(j.m.Data, "tools", "cache", "go")
	if _, err := os.Stat(filepath.Join(store, "cache")); r.Made && r.Digest == digest && err == nil {
		return Done{State: machine.There}, nil
	}
	tmp := store + "-" + key(j.dir)
	c := j.command(nil, "sh", "-c", goDownload, "sh", tmp, "mod")
	if text := j.read(j.in("go.work")); text != "" {
		if c.Stdin, err = j.absolute(text); err != nil {
			return Done{}, err
		}
		c.Args[len(c.Args)-1] = "work"
	}
	if err := j.m.Do(ctx, c); err != nil {
		c.Args, c.Stdin = []string{"rm", "-rf", tmp}, nil
		return Done{}, errors.Join(err, j.m.Clean(ctx, c))
	}
	r = record{Folder: j.dir, Digest: digest, Manager: j.u.Manager, Made: true}
	return Done{State: machine.Made}, save(path, r)
}

// absolute is a go.work that means the same in another folder.
func (j *job) absolute(text string) ([]byte, error) {
	w, err := modfile.ParseWork("go.work", []byte(text), nil)
	if err != nil {
		return nil, err
	}
	local := func(path string) bool {
		return strings.HasPrefix(path, "./") || strings.HasPrefix(path, "../") || path == "." || path == ".."
	}
	var uses []*modfile.Use
	for _, u := range w.Use {
		if !filepath.IsAbs(u.Path) {
			u = &modfile.Use{Path: filepath.Join(j.dir, u.Path), ModulePath: u.ModulePath}
		}
		uses = append(uses, u)
	}
	w.SetUse(uses)
	for _, r := range w.Replace {
		if r.New.Version == "" && local(r.New.Path) {
			if err := w.AddReplace(r.Old.Path, r.Old.Version, filepath.Join(j.dir, r.New.Path), ""); err != nil {
				return nil, err
			}
		}
	}
	w.Cleanup()
	return modfile.Format(w.Syntax), nil
}
