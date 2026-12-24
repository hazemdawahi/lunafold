//go:build !windows

package needs

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The eight real projects of machine/test/projects, where a file dot.<name> is .<name>.
func TestTheProjectsOfTheBench(t *testing.T) {
	for name, want := range map[string]struct {
		units, services []string
		missing         []Missing
	}{
		"django":  {units: []string{`. python ""  pip@ `}},
		"express": {[]string{`. node "22" .nvmrc npm@ package-lock.json`}, []string{"postgres:5432 plants/green-secret/plants asked= [] (DATABASE_URL in .env)"}, nil},
		"fastapi": {[]string{`. python ">=3.14" pyproject.toml uv@ uv.lock`}, []string{"postgres:5434 tasks/change this/tasks asked= [] (POSTGRES_SERVER in .env)"}, nil},
		"flask":   {[]string{`. python "3.12" .python-version pip@ `}, []string{"redis:6380 /p@ss-word/0 asked= [] (REDIS_URL in .env)"}, nil},
		"go":      {[]string{`. go "1.27.3" go.mod go@ go.sum`}, []string{"postgres:5432 birds/birds/birds asked= [] (DATABASE_URL in .env)"}, nil},
		"next": {[]string{`. node ""  pnpm@10.34.10 pnpm-lock.yaml`}, []string{"postgres:5433 notes/notes/notes asked=17 [vector] (DATABASE_URL in .env.local)"},
			[]Missing{{"MAIL_KEY", false}}},
		"two": {[]string{`api python ">=3.12,<3.14" api/pyproject.toml poetry@2.5.3 api/poetry.lock`, `web node ""  npm@ web/package-lock.json`},
			[]string{"postgres:5435 books/books/books asked= [] (PGHOST in api/.env)"}, nil},
		"vite": {units: []string{`. node ">=22.12" package.json yarn@ yarn.lock`}},
	} {
		t.Run(name, func(t *testing.T) {
			from := filepath.Join("..", "..", "..", "..", "machine", "test", "projects", name)
			files := map[string]string{}
			err := filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
				if err != nil || !d.Type().IsRegular() {
					return err
				}
				b, err := os.ReadFile(p)
				rel, _ := filepath.Rel(from, p)
				if after, ok := strings.CutPrefix(filepath.Base(rel), "dot."); ok {
					rel = filepath.Join(filepath.Dir(rel), "."+after)
				}
				files[rel] = string(b)
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			n := lookAt(t, files)
			same(t, "units", units(n), want.units)
			same(t, "services", databases(n), want.services)
			same(t, "missing", n.Missing, want.missing)
			if len(n.Other) > 0 {
				t.Errorf("said %q", others(n))
			}
		})
	}
}
