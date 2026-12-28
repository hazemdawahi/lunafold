package needs

import (
	"cmp"
	"context"
	"maps"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
)

// group is the start of names that hold an address in parts, and the kind that it tells.
type group struct {
	start string
	kind  Kind
}

var (
	envFiles     = []string{".env.development.local", ".env.local", ".env.development", ".env"}
	exampleFiles = []string{".env.example", ".env.sample", ".env.template", ".env.dist"}
	// otherExamples are the names of example files in folders that have none of these. committedFile is one whose values are
	// the project's own: it lacks none.
	otherExamples = regexp.MustCompile(`^\.?env(?:[._-](?:local|dev|development))?[._-](?:example|sample|template|dist)(?:[._-][a-z]+)?$|` +
		`^\.?(?:example|sample|template)[._-]env$`)
	committedFile = "app.env"
	envName       = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

	// addressNames usually hold an address, the main one first.
	addressNames = []string{"DATABASE_URL", "DATABASE_URI", "DATABASE_DSN", "DB_URL", "DB_URI", "DB_DSN", "POSTGRES_URL", "POSTGRES_URI",
		"POSTGRES_DSN", "POSTGRESQL_URL", "PG_URL", "SQLALCHEMY_DATABASE_URI", "SQLALCHEMY_DATABASE_URL", "DIRECT_URL", "DIRECT_DATABASE_URL",
		"DATABASE_DIRECT_URL", "DATABASE_URL_UNPOOLED", "POSTGRES_PRISMA_URL", "POSTGRES_URL_NON_POOLING", "SHADOW_DATABASE_URL",
		"TEST_DATABASE_URL", "DATABASE_TEST_URL", "REDIS_URL", "REDIS_URI", "REDIS_DSN", "CACHE_URL", "KV_URL", "BROKER_URL",
		"CELERY_BROKER_URL", "CELERY_RESULT_BACKEND", "MYSQL_URL", "MONGO_URL", "MONGO_URI", "MONGODB_URL", "MONGODB_URI"}
	// DB_ and its like do not say of what kind the database is.
	groups = []group{{"PG", Postgres}, {"POSTGRES_", Postgres}, {"POSTGRESQL_", Postgres}, {"DB_", ""}, {"DATABASE_", ""}, {"REDIS_", Redis},
		{"MYSQL_", MySQL}, {"MARIADB_", MySQL}, {"MONGO_", MongoDB}, {"MONGODB_", MongoDB}}
	groupHost = regexp.MustCompile(`^((?:[A-Z0-9_]+_)?(PG|POSTGRES_|POSTGRESQL_|DB_|DATABASE_|REDIS_|MYSQL_|MARIADB_|MONGO_|MONGODB_))(?:HOST|PORT|ADDR|ADDRESS)$`)

	hostNames     = []string{"HOST", "SERVER", "HOSTNAME", "ADDR", "ADDRESS"} // the last two with a port
	portNames     = []string{"PORT"}
	userNames     = []string{"USER", "USERNAME"}
	passwordNames = []string{"PASSWORD", "PASS"}
	databaseParts = []string{"DATABASE", "DB", "NAME", "DBNAME", "DB_NAME"}
	kindNames     = []string{"CONNECTION", "TYPE", "ENGINE", "DIALECT", "DRIVER", "CLIENT"}

	// databaseNames are those that the images of databases read.
	databaseNames = []string{"POSTGRES_USER", "POSTGRES_PASSWORD", "POSTGRES_DB", "POSTGRES_USER_FILE", "POSTGRES_DB_FILE", "POSTGRESQL_USERNAME",
		"POSTGRESQL_PASSWORD", "POSTGRESQL_DATABASE", "REDIS_PASSWORD"}

	defaultPort = map[Kind]int{Postgres: 5432, Redis: 6379, MySQL: 3306, MongoDB: 27017}
	schemes     = map[string]Kind{"postgres": Postgres, "postgresql": Postgres, "redis": Redis, "rediss": Redis, "mysql": MySQL,
		"mysql2": MySQL, "mariadb": MySQL, "mongodb": MongoDB}

	// postgresClient is a program that talks to Postgres, in the list of a project's packages.
	postgresClient = regexp.MustCompile(`(?m)(?:^\s*|"|^require )(pg|psycopg2?(?:-binary)?|asyncpg|github\.com/(?:lib/pq|jackc/pgx(?:/v[0-9]+)?))(?:["\[\s=<>~!;]|$)`)
)

// place is a folder with environment files or example files.
type place struct {
	folder   string
	files    []string       // the environment files to ask for, below the project
	example  map[string]ask // what the example files say, by name
	names    []string       // the names in them, in order
	examples bool           // a name that no environment file has gets its value from an example file
}

// address is where a file says that a service is, before it is known whether that is this machine.
type address struct {
	Service
	host     string
	name, in string // "DATABASE_URL", ".env"
	group    bool   // it stands in parts, such as DB_HOST and DB_PORT
	example  bool   // an example file has it
	tls      bool
}

type servicesLook struct {
	*look
	compose compose
	found   []address
	held    map[Kind]bool // the search for this kind has ended
}

// services finds the databases. For each kind the first of these counts that names one: the environment files, the Compose
// file's ports, the example files, and last a database of the Compose file that has no port.
func (l *look) services(ctx context.Context) {
	l.findPlaces()
	l.missing(ctx)
	s := servicesLook{look: l, compose: l.compose(ctx), held: map[Kind]bool{}}
	names := slices.Clone(s.compose.uses)
	for _, p := range l.places {
		names = append(names, p.names...)
	}
	slices.Sort(names)
	names = slices.Compact(names)
	names = names[:min(len(names), machine.ProjectNameLookupsMax)]
	written := func(examples bool) (all []address) {
		for _, p := range l.places {
			if p.examples = examples; ctx.Err() == nil {
				all = append(all, s.addresses(p, names)...)
			}
		}
		return all
	}

	var published, closed []address
	for _, name := range s.compose.names {
		c := s.compose.services[name]
		if a, ok := c.address(name, c.in); ok && a.Kind != "" {
			published = append(published, a)
		} else if a.Port = defaultPort[a.Kind]; !c.odd && !c.build && (a.Kind == Postgres || a.Kind == Redis) {
			closed = append(closed, a)
		}
	}
	s.take(written(false))
	s.take(published)
	examples := written(true)
	for i := range examples {
		examples[i].Guessed = examples[i].example
	}
	s.take(examples)
	for _, a := range closed {
		a.Guessed = true
		if !s.held[a.Kind] {
			s.say(a.in, "The service "+shown(a.name)+" is a "+a.Kind.Title()+" without a port on this machine, and no file says where the "+
				"project looks for it, so Lunafold starts it at the usual port "+strconv.Itoa(a.Port)+".")
			s.take([]address{a})
		}
	}
	s.sayCompose()
	s.finish()
	if len(s.held) == 0 {
		s.sayClient()
	}
}

// findPlaces looks for environment files in the project's folder, in each unit's and in every other one that has some.
func (l *look) findPlaces() {
	for _, f := range l.order {
		p := &place{folder: f.path, example: map[string]ask{}}
		ours := f.path == "" || slices.ContainsFunc(l.n.Units, func(u Unit) bool { return u.Folder == f.path })
		for _, name := range envFiles {
			if ours || l.has(f, name) {
				p.files = append(p.files, path.Join(f.path, name))
			}
		}
		for _, file := range l.examples(f) {
			for _, v := range readEnv(l.read(file)) {
				if _, twice := p.example[v[0]]; !twice && len(p.names) < machine.ProjectNameLookupsMax && envName.MatchString(v[0]) {
					p.example[v[0]] = ask{v[1], file}
					p.names = append(p.names, v[0])
				}
			}
		}
		if len(l.places) < machine.ProjectNamesMax && (len(p.files) > 0 || len(p.names) > 0) {
			l.places = append(l.places, p)
		}
	}
}

// examples are the example files of a folder, by the usual names or else the only one by another.
func (l *look) examples(f *folder) (all []string) {
	for _, name := range exampleFiles {
		if l.has(f, name) {
			all = append(all, path.Join(f.path, name))
		}
	}
	if len(all) == 0 {
		for _, name := range slices.Sorted(maps.Keys(f.names)) {
			if otherExamples.MatchString(name) && l.has(f, name) {
				all = append(all, path.Join(f.path, name))
			}
		}
		if len(all) > 1 {
			if l.first(f, envFiles...) == "" {
				l.say("", "The project has several examples of its environment, so Lunafold reads none of them: "+several(all)+".")
			}
			all = nil
		}
	}
	if own := l.first(f, committedFile); own != "" {
		all = append(all, own)
	}
	return all
}

// missing finds the names that the example files have and no environment file, and with that the folders whose Compose file
// gets its values from an example.
func (l *look) missing(ctx context.Context) {
	at, left := map[string]int{}, machine.ProjectNameLookupsMax
	var all []Missing
	for _, p := range l.places {
		p.examples = true
		for _, name := range p.names {
			if left--; left < 0 || ctx.Err() != nil {
				break
			}
			for _, file := range p.files {
				if _, ok := l.get(file, name); ok {
					p.examples = false
				}
			}
			has := slices.ContainsFunc(l.places, func(q *place) bool {
				return slices.ContainsFunc(q.files, func(file string) bool { _, ok := l.get(file, name); return ok })
			})
			a := p.example[name]
			if has || path.Base(a.in) == committedFile {
				continue
			}
			if i, twice := at[name]; twice {
				all[i].Example = all[i].Example || a.version != ""
				continue
			}
			at[name] = len(all)
			all = append(all, Missing{name, a.version != ""})
		}
	}
	slices.SortStableFunc(all, func(a, b Missing) int {
		if a.Example == b.Example {
			return 0
		} else if b.Example {
			return -1
		}
		return 1
	})
	l.n.Missing = all[:min(len(all), machine.ProjectNamesMax)]
}

// value is what a name has at a place, as it stands there: in the environment files, else in the example files when they
// count.
func (l *look) value(p *place, name string) (v, in string, ok bool) {
	for _, file := range p.files {
		if v, ok = l.get(file, name); ok {
			return v, file, true
		}
	}
	if a, ok := p.example[name]; ok && p.examples {
		return a.version, a.in, true
	}
	return "", "", false
}

// readEnv reads the names and values of an example file: NAME=value, with an optional export, quotes and comments. What
// stands behind a quote without an end is left out, so that no part of a value passes for a name.
func readEnv(b []byte) (all [][2]string) {
	s := strings.TrimPrefix(string(b), "\ufeff")
	for s != "" {
		line := s[:lineEnd(s)]
		s = strings.TrimPrefix(s[len(line):], "\n")
		name, v, ok := strings.Cut(line, "=")
		name = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(name), "export "))
		if !ok || strings.HasPrefix(name, "#") {
			continue
		}
		v = strings.TrimSpace(v)
		if v != "" && strings.IndexByte("\"'`", v[0]) >= 0 {
			quote := v[:1]
			text, _, ended := strings.Cut(v[1:], quote)
			if !ended {
				if _, s, ended = strings.Cut(s, quote); !ended {
					return all
				}
				s = strings.TrimPrefix(s[lineEnd(s):], "\n")
				text = "" // no address runs over several lines
			}
			v = text
		} else if i := strings.IndexByte(v, '#'); i == 0 || i > 0 && (v[i-1] == ' ' || v[i-1] == '\t') {
			v = strings.TrimSpace(v[:i])
		}
		all = append(all, [2]string{name, v})
	}
	return all
}

// filler counts what is still filled in, since values can name each other without an end.
type filler struct {
	*look
	at   *place
	left int
}

// fill puts the values of ${NAME} and its forms into a text; a name without a value gives nothing, as in every tool. In a
// Compose file $NAME and $$ count too. ok is false for a form that it does not know.
func (l *look) fill(at *place, s string, inCompose bool) (string, bool) {
	f := filler{l, at, 200}
	return f.fill(s, inCompose, 0)
}

func (f *filler) fill(s string, inCompose bool, deep int) (string, bool) {
	var out strings.Builder
	for {
		i := strings.IndexByte(s, '$')
		if i < 0 || i == len(s)-1 {
			out.WriteString(s)
			return out.String(), true
		}
		out.WriteString(s[:i])
		s = s[i+1:]
		if s[0] != '{' && !inCompose {
			out.WriteByte('$')
			continue
		}
		if f.left--; f.left < 0 || deep > 5 || out.Len() > 1<<16 {
			return "", false
		}
		if s[0] == '$' {
			out.WriteByte('$')
			s = s[1:]
			continue
		}
		braces := s[0] == '{'
		s = strings.TrimPrefix(s, "{")
		n := 0
		for n < len(s) && s[n] != '-' && bare(s[n]) {
			n++
		}
		name, word := s[:n], ""
		if s = s[n:]; !envName.MatchString(name) {
			return "", false
		}
		if braces {
			end, open := 0, 1
			for ; end < len(s); end++ {
				if s[end] == '}' {
					open--
				} else if strings.HasPrefix(s[end:], "${") {
					open++
				}
				if open == 0 {
					break
				}
			}
			if end == len(s) {
				return "", false
			}
			word, s = s[:end], s[end+1:]
		}
		v, _, ok := f.value(f.at, name)
		if root := f.places[0]; !ok && f.at != root {
			v, _, ok = f.value(root, name)
		}
		v, known := f.fill(v, false, deep+1)
		if strings.HasPrefix(word, ":") {
			ok, word = ok && v != "", word[1:]
			if word == "" {
				return "", false
			}
		}
		if word != "" {
			other, fine := f.fill(word[1:], inCompose, deep+1)
			switch word[0] {
			case '-':
				if !ok {
					v, known = other, fine
				}
			case '+':
				if v = ""; ok {
					v, known = other, fine
				}
			case '?':
			default:
				return "", false
			}
		}
		if !known {
			return "", false
		}
		out.WriteString(v)
	}
}

// addresses returns every address that a place has, whole ones first.
func (s *servicesLook) addresses(p *place, more []string) (all []address) {
	add := func(a address) {
		a.example = a.in == p.example[a.name].in
		all = append(all, a)
	}
	for i, name := range slices.Concat(addressNames, more) {
		if i >= len(addressNames) && slices.Contains(addressNames, name) {
			continue
		}
		v, in, _ := s.value(p, name)
		scheme, _, _ := strings.Cut(v, "://")
		scheme, _, _ = strings.Cut(strings.ToLower(scheme), "+")
		kind := schemes[scheme]
		if kind == "" || !strings.Contains(v, "://") {
			continue
		}
		text, ok := s.fill(p, v, false)
		a := address{}
		if ok {
			a, ok = parseAddress(text)
		}
		if a.Kind, a.name, a.in = kind, name, in; !ok {
			a.host = ""
		}
		add(a)
	}
	starts := slices.Clone(groups)
	for _, name := range more {
		if m := groupHost.FindStringSubmatch(name); m != nil {
			g := groups[slices.IndexFunc(groups, func(g group) bool { return g.start == m[2] })]
			g.start = m[1]
			if !slices.Contains(starts, g) {
				starts = append(starts, g)
			}
		}
	}
	for _, g := range starts {
		if a, ok := s.group(p, g); ok {
			add(a)
		}
	}
	return all
}

// group reads an address in parts. ok is false when it has neither a host nor a port.
func (s *servicesLook) group(p *place, g group) (a address, ok bool) {
	part := func(names []string) string {
		for _, n := range names {
			if v, in, _ := s.value(p, g.start+n); v != "" {
				text, fine := s.fill(p, v, false)
				if a.name == "" {
					a.name, a.in = g.start+n, in
				}
				if fine {
					return text
				}
			}
		}
		return ""
	}
	host, port := part(hostNames), part(portNames)
	if host == "" && port == "" || strings.Contains(host, "://") {
		return a, false
	}
	a.group, a.Kind = true, g.kind
	if a.host = host; strings.Count(host, ":") == 1 {
		a.host, port, _ = strings.Cut(host, ":")
	}
	if a.Kind == "" {
		word := strings.ToLower(part(kindNames))
		for _, k := range []struct {
			word string
			kind Kind
		}{{"postgres", Postgres}, {"pgsql", Postgres}, {"pg", Postgres}, {"mysql", MySQL}, {"maria", MySQL}, {"mongo", MongoDB}} {
			if strings.Contains(word, k.word) {
				a.Kind = k.kind
				break
			}
		}
		for kind, usual := range defaultPort {
			if word == "" && port == strconv.Itoa(usual) {
				a.Kind = kind
			}
		}
		if only := s.compose.onlyDatabase(); word == "" && a.Kind == "" {
			a.Kind = only
		}
		if a.Kind == "" && word != "" {
			return a, false // SQLite, or one that this package does not know
		}
	}
	a.User, a.Password, a.Database = part(userNames), Secret(part(passwordNames)), part(databaseParts)
	a.host = cmp.Or(a.host, "localhost")
	if a.Port = defaultPort[a.Kind]; port != "" {
		if a.Port = portOf(port); a.Port == 0 {
			a.host = ""
		}
	}
	return a, true
}

// onlyDatabase is the kind of the databases in the Compose file, "" when there are several or none.
func (c compose) onlyDatabase() (kind Kind) {
	for _, s := range c.services {
		if s.kind != "" && s.kind != Redis && s.kind != kind {
			if kind != "" {
				return ""
			}
			kind = s.kind
		}
	}
	return kind
}

func portOf(s string) int {
	n, err := strconv.ParseUint(s, 10, 16)
	if err != nil {
		return 0
	}
	return int(n)
}

// decode puts the characters behind percent signs back; a percent sign that is none of these stays.
func decode(s string) string {
	if t, err := url.PathUnescape(s); err == nil {
		return t
	}
	return s
}

// parseAddress reads the address of a database as its clients do. No error has the text in it: ok is false.
func parseAddress(s string) (a address, ok bool) {
	scheme, rest, ok := strings.Cut(s, "://")
	scheme, _, _ = strings.Cut(strings.ToLower(scheme), "+")
	a.Kind = schemes[scheme]
	if !ok || a.Kind == "" || strings.ContainsAny(s, "\x00\r\n") {
		return a, false
	}
	rest, _, _ = strings.Cut(rest, "#")
	rest, query, _ := strings.Cut(rest, "?")
	host, name, _ := strings.Cut(rest, "/")
	if strings.Contains(name, "@") {
		return a, false // a "/" in a password: tools read that in different ways
	}
	if i := strings.LastIndexByte(host, '@'); i >= 0 {
		user, password, _ := strings.Cut(host[:i], ":")
		a.User, a.Password, host = decode(user), Secret(decode(password)), host[i+1:]
	}
	port := ""
	if end := strings.IndexByte(host, ']'); strings.HasPrefix(host, "[") && end > 0 {
		host, port = host[1:end], strings.TrimPrefix(host[end+1:], ":")
	} else {
		host, port, _ = strings.Cut(host, ":")
	}
	a.host, a.Database = decode(host), decode(name)
	for pair := range strings.SplitSeq(query, "&") {
		k, v, _ := strings.Cut(pair, "=")
		v = decode(v)
		switch strings.ToLower(k) {
		case "host", "hostaddr":
			if !loopback(a.host) && a.host != "" {
				continue // one elsewhere is enough
			}
			a.host = v
		case "port":
			port = v
		case "sslmode":
			a.tls = v == "require" || strings.HasPrefix(v, "verify-")
		}
	}
	if a.Port = defaultPort[a.Kind]; port != "" {
		a.Port = portOf(port)
	}
	a.tls = a.tls || scheme == "rediss"
	return a, a.host != "" && a.Port > 0
}

func loopback(host string) bool {
	switch strings.ToLower(host) {
	case "localhost", "127.0.0.1", "::1", "0.0.0.0", "::": // the last two are every address of this machine
		return true
	}
	return false
}

// take sorts what one source has: what is on this machine is found, the rest is said. A kind that an earlier source had is
// passed over.
func (s *servicesLook) take(all []address) {
	had := map[Kind]bool{}
	for _, a := range all {
		if a.Kind != "" && s.held[a.Kind] {
			continue
		}
		what := a.Kind.Title()
		_, inCompose := s.compose.services[a.host]
		switch where := a.where(); {
		case a.host == "":
			if !a.example { // there it only shows the form: postgres://USER:PASSWORD@HOST:PORT/NAME
				s.say(a.in, where+" names a "+what+" address that Lunafold could not read.")
			}
			continue
		case inCompose:
			s.say(a.in, where+" names the host "+shown(a.host)+", a service of the Compose file. That name does not answer here: a "+what+
				" on this machine answers at 127.0.0.1.")
			continue // the Compose file may give this machine a port
		case !loopback(a.host):
			s.say(a.in, where+" names a "+what+" that is not on this machine. Lunafold leaves it alone.")
		case a.Kind == "":
			s.say(a.in, where+" names a database, but not of what kind, so Lunafold does not start one.")
		case a.Kind == MySQL || a.Kind == MongoDB:
			s.say(a.in, where+" names a "+what+". Lunafold starts only Postgres and Redis.")
		default:
			s.found = append(s.found, a)
			if a.tls {
				s.say(a.in, where+" asks for TLS, which a "+what+" on this machine does not have.")
			}
		}
		had[a.Kind] = true
	}
	for kind := range had {
		s.held[kind] = true
	}
}

// where says where an address stands, without its value.
func (a address) where() string { return shown(a.name) + " in " + cmp.Or(shownPath(a.in), "a file") }

// finish makes one service of each different address and puts what the Compose file knows to it.
func (s *servicesLook) finish() {
	whole := map[[2]any]bool{} // the ports with an address that has all its parts
	for i := range s.found {
		a := &s.found[i]
		for _, name := range s.compose.names {
			c, ok := s.compose.services[name].address(name, "")
			if ok && a.group && a.User == "" && c.Kind == a.Kind && c.Port == a.Port {
				a.User, a.Database = c.User, cmp.Or(a.Database, c.Database)
				a.Password = cmp.Or(a.Password, c.Password)
			}
		}
		whole[[2]any{a.Kind, a.Port}] = whole[[2]any{a.Kind, a.Port}] || a.User != "" && a.Database != ""
	}
	for _, a := range s.found {
		if a.Kind == Postgres && a.group && (a.User == "" || a.Database == "") && whole[[2]any{a.Kind, a.Port}] {
			continue // the same server, said once more in parts
		}
		if a.Kind == Postgres {
			a.Database = cmp.Or(a.Database, a.User)
		}
		same := slices.IndexFunc(s.n.Services, func(b Service) bool {
			return a.Kind == b.Kind && a.Port == b.Port && (a.Kind == Postgres && a.User == b.User && a.Database == b.Database ||
				a.Kind == Redis && (a.Password == b.Password || a.Password == "" || b.Password == ""))
		})
		if same >= 0 {
			b := &s.n.Services[same]
			b.Password = cmp.Or(b.Password, a.Password)
			b.Guessed = b.Guessed && a.Guessed
			continue
		}
		if len(s.n.Services) == machine.ProjectServicesMax {
			s.say("", "The project names more databases than Lunafold starts.")
			return
		}
		if c := s.compose.like(a); c != nil {
			a.Asked, a.Extensions = c.asked, c.extensions
		}
		a.From = a.where()
		s.n.Services = append(s.n.Services, a.Service)
	}
}

// like is the service of the Compose file that an address means: the one at its port, else the only one of its kind.
func (c compose) like(a address) (found *composed) {
	n := 0
	for _, name := range c.names {
		s := c.services[name]
		if s.kind != a.Kind {
			continue
		}
		if b, ok := s.address("", ""); ok && b.Port == a.Port {
			return s
		}
		n++
		found = s
	}
	if n != 1 {
		return nil
	}
	return found
}

// sayCompose says what the Compose file has and Lunafold does not start.
func (s *servicesLook) sayCompose() {
	var odd, others []string
	for _, name := range s.compose.names {
		switch c := s.compose.services[name]; {
		case c.build:
		case c.kind == "" && c.image:
			others = append(others, name)
		case c.kind == "" && c.odd:
			odd = append(odd, name)
		case c.kind == "" || s.held[c.kind]:
		case c.kind == MySQL || c.kind == MongoDB:
			s.say(c.in, "The service "+shown(name)+" is a "+c.kind.Title()+". Lunafold starts only Postgres and Redis.")
		case c.odd:
			odd = append(odd, name)
		}
	}
	if len(odd) > 0 {
		s.say(s.compose.in, "Lunafold could not read all of these services and does not start them: "+several(odd)+".")
	}
	if len(others) > 0 {
		s.say(s.compose.in, "Lunafold does not start these services: "+several(others)+".")
	}
}

// sayClient says that the project talks to a Postgres which no file of it names.
func (s *servicesLook) sayClient() {
	for _, u := range s.n.Units {
		for _, p := range u.Reads {
			if m := postgresClient.FindSubmatch(s.read(p)); m != nil && p != u.Lock {
				s.say(p, "The project has a client of Postgres, "+shown(string(m[1]))+", and no file says where its database is, so Lunafold starts none.")
				return
			}
		}
	}
}
