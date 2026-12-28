package databases

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Note is what this computer's list says of a container (§11.1), without the space: files are absolute, those of c or of the wish
// that Lunafold started it with. ok is false when it makes no note: it never ran, has no port here, or Compose was called in
// a way that its files do not tell. One that runs has the day of now, so that the list does not change at every look.
func Note(c Container, files []string) (n contract.ListedDatabase, ok bool) {
	if c.Files != nil {
		files = c.Files
	}
	if c.Kind == "" || c.Started.IsZero() || len(files) == 0 || slices.ContainsFunc(files, func(f string) bool { return !plainFile(f) }) {
		return n, false
	}
	at := c.Finished
	if c.Running {
		at = time.Now().UTC().Truncate(24 * time.Hour)
	}
	n = contract.ListedDatabase{Files: files, Service: c.Service, Kind: c.Kind, At: max(0, at.UnixMilli())}
	if c.Kind == contract.DatabaseSupabase {
		return n, true
	}
	return n, c.Port > 0 && !c.EnvFile && serviceRe.MatchString(c.Service) && sameFolder(c.Dir, filepath.Dir(files[0])) && named(c.Project, files)
}

var (
	serviceRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`) // as in the list (contract.ListedDatabase)
	oddInName = regexp.MustCompile(`[^a-z0-9_-]+`)
	// takesIn finds in a Compose file a key include, extends or label_file, and one that can hide its letters: behind \x or \u, as an
	// alias (`*name :`), behind a "?", or with a tag that reads base64 (`!!binary`). What Compose makes of the file is checked all
	// the same.
	takesIn = regexp.MustCompile(`(?:^|[\s{,\[?])(?:["']?(?:include|extends|label_file)["']?|"(?:[^"\\\n]|\\.)*\\[xuU](?:[^"\\\n]|\\.)*"|\*[^\s,\[\]{}]+)\s*:` +
		`|(?:(?m:^)[ \t]*(?:-[ \t]+)*|[{,\[]\s*)\?(?:\s|$)|(?:^|[\s{,\[?])!(?:[A-Za-z0-9_-]*!|<)|(?m:^)%TAG`)
	// commentsRe are the lines that are a comment for sure. One with a quotation mark can be the end of a longer text, with a key
	// behind it.
	commentsRe = regexp.MustCompile(`(?m)^[ \t]*#[^"'\n]*$`)
	// oddEnds are the other line ends of YAML, where a comment ends too, and a byte order mark in the middle.
	oddEnds = regexp.MustCompile(`\r(?:[^\n]|$)|[\x{85}\x{2028}\x{2029}\x{feff}]`)
)

// another reports whether a Compose file takes in another one, or cannot be searched for it. It is asked before Compose reads
// anything.
func another(text string) bool {
	text = strings.TrimPrefix(text, "\ufeff")
	return !utf8.ValidString(text) || oddEnds.MatchString(text) || takesIn.MatchString(commentsRe.ReplaceAllString(text, ""))
}

// named reports whether the next computer gives the project the same name: it is the folder's own as Compose makes it, or it
// stands in the files or in the .env beside the first.
func named(project string, files []string) bool {
	dir := filepath.Dir(files[0])
	if project == "" {
		return false
	}
	if project == strings.TrimLeft(oddInName.ReplaceAllString(strings.ToLower(filepath.Base(dir)), ""), "_-") {
		return true
	}
	word := regexp.MustCompile(`(?:^|[^A-Za-z0-9_-])` + regexp.QuoteMeta(project) + `(?:$|[^A-Za-z0-9_-])`)
	return slices.ContainsFunc(append(slices.Clone(files), filepath.Join(dir, ".env")), func(f string) bool {
		text, err := readFile(f)
		return err == nil && word.MatchString(text)
	})
}

func plainFile(name string) bool {
	st, err := os.Stat(name)
	return filepath.IsAbs(name) && err == nil && st.Mode().IsRegular()
}

// sameFolder is also true for one folder by two names: by a link, or in other letters on a Mac.
func sameFolder(a, b string) bool {
	if a == "" || b == "" || filepath.Clean(a) == filepath.Clean(b) {
		return a != "" && b != ""
	}
	at, err := os.Stat(a)
	bt, err2 := os.Stat(b)
	return err == nil && err2 == nil && os.SameFile(at, bt)
}

// Own is the container of a folder and a service, whoever started it, one that runs first; of Supabase service is "".
func Own(all []Container, dir, service string) (c Container, ok bool) {
	for _, one := range all {
		mine := one.Service == service && one.Project != "" && (service != "" || one.Kind == contract.DatabaseSupabase)
		if mine && (!ok || one.Running && !c.Running) && sameFolder(one.Dir, dir) {
			c, ok = one, true
		}
	}
	return c, ok
}

// Had are the kinds of database that this computer has from its owner, running or not: of Homebrew below each of prefixes, also
// where its program is gone ("" is skipped), of Postgres.app, and of the installers of Data. It is never nil. What Lunafold
// installed lies below a prefix too, so with prefixes it is asked before that.
func Had(home string, prefixes ...string) []contract.DatabaseKind {
	places := map[contract.DatabaseKind][]string{contract.DatabasePostgres: append([]string{filepath.Join(home, "Library", "Application Support", "Postgres")}, Data[contract.DatabasePostgres]...),
		contract.DatabaseRedis: slices.Clone(Data[contract.DatabaseRedis])}
	for _, prefix := range prefixes {
		if prefix == "" {
			continue
		}
		clusters, _ := filepath.Glob(filepath.Join(prefix, "var", "postgres*"))
		places[contract.DatabasePostgres] = append(places[contract.DatabasePostgres], clusters...)
		for _, name := range []string{"var/db/redis", "var/db/valkey", "etc/redis.conf", "etc/valkey.conf"} {
			places[contract.DatabaseRedis] = append(places[contract.DatabaseRedis], filepath.Join(prefix, name))
		}
	}
	had := []contract.DatabaseKind{}
	for _, kind := range []contract.DatabaseKind{contract.DatabasePostgres, contract.DatabaseRedis} {
		if slices.ContainsFunc(places[kind], func(at string) bool { _, err := os.Lstat(at); return err == nil }) {
			had = append(had, kind)
		}
	}
	return had
}
